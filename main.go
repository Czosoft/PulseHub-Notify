package main

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	_ "golang.org/x/crypto/x509roots/fallback"
)

//go:embed index.html app.js style.css pulse.svg
var assets embed.FS

func save(path string, s any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".saving*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "请求格式不正确，请刷新后重试。", 400)
		return false
	}
	return true
}

func (m *monitor) get(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	v := struct {
		Config     config
		Recipients []recipientInfo
		Status     status
	}{m.settings.Config, []recipientInfo{}, m.status}
	for _, r := range m.settings.Recipients {
		v.Recipients = append(v.Recipients, r.recipientInfo)
	}
	m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (m *monitor) put(w http.ResponseWriter, r *http.Request) {
	var s settings
	if !readJSON(w, r, &s) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.Recipients == nil {
		http.Error(w, "请刷新通知中心后再保存。", 400)
		return
	}
	s.Config.migrateRecoveryRules()
	if err := s.validateRecipients(m.settings.Recipients); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	allowed := map[string]bool{}
	for _, d := range m.status.Devices {
		allowed[d.ID] = true
	}
	for _, g := range m.settings.Config.Groups {
		for _, id := range g.Devices {
			allowed[id] = true
		}
	}
	if err := s.Config.validate(allowed); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if err := save(m.path, s); err != nil {
		http.Error(w, "无法保存，请检查插件数据目录权限。", 500)
		return
	}
	m.settings = s
	m.generation++
	m.baseline()
	w.WriteHeader(204)
}

func (m *monitor) test(w http.ResponseWriter, r *http.Request) {
	var req recipient
	if !readJSON(w, r, &req) {
		return
	}
	m.sendManual(w, r, req, message{Title: "PulseHub · 测试通知", Content: "这是一条测试消息。收到此消息表示微信推送通道可用。", Event: "测试通知"}, true)
}

func (m *monitor) custom(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Target         recipient
		Title, Content string
	}
	if !readJSON(w, r, &req) {
		return
	}
	title, content := strings.TrimSpace(req.Title), strings.TrimSpace(req.Content)
	if title == "" || utf8.RuneCountInString(title) > 100 || strings.IndexFunc(title, unicode.IsControl) >= 0 {
		http.Error(w, "请填写单行标题，最多 100 个字。", 400)
		return
	}
	if content == "" || utf8.RuneCountInString(content) > 2000 {
		http.Error(w, "请填写通知正文，最多 2000 个字。", 400)
		return
	}
	m.sendManual(w, r, req.Target, message{Title: title, Content: content, Event: "自定义通知"}, false)
}

func (m *monitor) sendManual(w http.ResponseWriter, r *http.Request, target recipient, job message, test bool) {
	m.mu.Lock()
	if err := target.resolve(m.settings.Recipients); err != nil {
		m.mu.Unlock()
		http.Error(w, err.Error(), 400)
		return
	}
	if test && !m.allowTest(target, time.Now()) {
		m.mu.Unlock()
		http.Error(w, "同一接收目标请间隔 30 秒再测试。", 429)
		return
	}
	m.mu.Unlock()
	err := m.send(r.Context(), target, job)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	w.WriteHeader(204)
}

func (m *monitor) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Pulse-Plugin", "notify")
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /api/config", m.get)
	mux.HandleFunc("PUT /api/config", m.put)
	mux.HandleFunc("POST /api/test", m.test)
	mux.HandleFunc("POST /api/custom", m.custom)
	mux.HandleFunc("GET /api/history", m.history.list)
	mux.HandleFunc("PUT /api/history", m.history.configure)
	mux.Handle("GET /", http.FileServerFS(assets))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'; object-src 'none'")
		if strings.HasPrefix(r.URL.Path, "/api/") && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+m.key)) != 1 {
			http.Error(w, "管理密钥无效，请重新登录。", 401)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func main() {
	var pair struct{ Cert, Key string }
	b, err := os.ReadFile("/dashboard.json")
	if err != nil || json.Unmarshal(b, &pair) != nil {
		log.Fatal("missing Hub dashboard certificate")
	}
	cert, err := tls.X509KeyPair([]byte(pair.Cert), []byte(pair.Key))
	if err != nil {
		log.Fatal(err)
	}
	ip := os.Getenv("HUB_IP")
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil || ip == "" || leaf.VerifyHostname(ip) != nil {
		log.Fatal("certificate does not match HUB_IP")
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	transport := &http.Transport{TLSClientConfig: &tls.Config{ServerName: ip, RootCAs: roots, MinVersion: tls.VersionTLS12}}
	raw, err := os.ReadFile("/data/hub.token")
	key := strings.TrimSpace(string(raw))
	if _, e := hex.DecodeString(key); err != nil || e != nil || len(key) != 64 {
		log.Fatal("invalid Hub token file")
	}
	m := &monitor{key: key, path: "/data/notify.json", hub: &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: noRedirect}, channel: newPushPlus()}
	m.settings.Config = config{Groups: []group{{Name: "默认组", Rules: []string{"down", "down_ok_sent"}, Cooldown: 10}}}
	b, err = os.ReadFile(m.path)
	if err == nil {
		saved, decodeErr := loadSettings(b)
		if decodeErr != nil {
			log.Fatal("invalid notify.json")
		}
		m.settings = saved
	} else if !errors.Is(err, os.ErrNotExist) {
		log.Fatal(err)
	}
	m.history.init(filepath.Dir(m.path))
	go m.run(context.Background())
	server := &http.Server{Addr: ":8443", Handler: m.handler(), TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	log.Fatal(server.ListenAndServeTLS("", ""))
}
