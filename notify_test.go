package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}

func TestTransitions(t *testing.T) {
	m := monitor{settings: settings{Config: config{Enabled: true, Groups: []group{{Name: "test", Rules: []string{"down", "warn", "down_ok", "stale"}, Devices: []string{"a"}, Cooldown: 10}}}}}
	check := func(sec int64, state string, want string) {
		t.Helper()
		jobs := m.changes([]device{{ID: "a", Name: "server", State: state}, {ID: "b", State: state}}, time.Unix(sec, 0))
		if want == "" && len(jobs) == 0 {
			return
		}
		if want == "" || len(jobs) != 1 || !strings.Contains(jobs[0].Title, want) {
			t.Fatalf("at %d: %+v", sec, jobs)
		}
	}
	check(0, "pending", "")
	check(15, "ok", "")
	check(30, "down", "设备离线")
	check(60, "down", "")
	check(90, "ok", "离线恢复")
	check(120, "down", "")
	check(135, "warn", "资源告警")
	check(150, "stale", "来源失联")
	check(650, "down", "设备离线")
	m.previous = nil
	check(700, "warn", "")
}

func TestConfigAndPushPlus(t *testing.T) {
	var sent int
	mock := transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://www.pushplus.plus/send" || r.Method != "POST" || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected destination or Hub token leak")
		}
		var body map[string]string
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["token"] != "example-token" || body["channel"] != "wechat" || body["content"] == "" {
			t.Fatal("invalid payload")
		}
		sent++
		if sent == 1 {
			return response(`{"code":200,"data":"id"}`), nil
		}
		if sent == 2 {
			return response(`{"code":905,"msg":"example-token","data":"example-token"}`), nil
		}
		return response(`{"code":600,"msg":"example-token"}`), nil
	})
	m := monitor{key: "test-key", path: filepath.Join(t.TempDir(), "notify.json"), channel: pushPlus{&http.Client{Transport: mock}}}
	m.status.Devices = []device{{ID: "one", State: "ok"}}
	h := m.handler()
	request := func(method, path, key, body string, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code || strings.Contains(w.Body.String(), "example-token") {
			t.Fatalf("%s: code %d or secret exposed", path, w.Code)
		}
		return w.Body.String()
	}
	request("GET", "/api/config", "", "", 401)
	request("POST", "/api/test", "bad", "{}", 401)
	request("PUT", "/api/config", "test-key", `{"Config":{"Enabled":true}}`, 400)
	body := `{"Config":{"Enabled":true,"Groups":[{"Name":"test","Devices":["one"],"Rules":["down"],"Recipients":["r1"]}]},"Recipients":[{"ID":"r1","Name":"测试","Token":"example-token"}]}`
	request("PUT", "/api/config", "test-key", strings.Replace(body, "one", "fake", 1), 400)
	request("PUT", "/api/config", "test-key", body, 204)
	request("PUT", "/api/config", "test-key", strings.Replace(body, "example-token", "", 1), 204)
	request("GET", "/api/config", "test-key", "", 200)
	request("POST", "/api/test", "test-key", `{"ID":"r1","Name":"测试"}`, 204)
	request("POST", "/api/test", "test-key", `{"ID":"r1","Name":"测试"}`, 429)
	m.nextTest = nil
	failure := request("POST", "/api/test", "test-key", `{"ID":"r1","Name":"测试"}`, 502)
	status := request("GET", "/api/config", "test-key", "", 200)
	for _, text := range []string{failure, status} {
		if !strings.Contains(text, "905") || !strings.Contains(text, "实名认证") || strings.Contains(text, "发送额度") {
			t.Fatal("missing or misleading account verification guidance")
		}
	}
	m.nextTest = nil
	if result := request("POST", "/api/test", "test-key", `{"ID":"r1","Name":"测试"}`, 502); !strings.Contains(result, "600") || strings.Contains(result, "Token") {
		t.Fatal("generic rejection should preserve the code without guessing the cause")
	}
	if sent != 3 {
		t.Fatal("unexpected extra deliveries")
	}
}

func TestHubOutageAndDisable(t *testing.T) {
	m := monitor{key: "test-key", queue: make(chan delivery, 4), settings: settings{Config: config{Enabled: true, Groups: []group{{Name: "test", Devices: []string{"one"}, Rules: []string{"down"}}}}}}
	state := "ok"
	m.hub = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/nodes" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Fatal("invalid Hub request")
		}
		if state == "" {
			return response("bad"), nil
		}
		return response(`{"Nodes":[{"ID":"one","Name":"db","State":"` + state + `"}]}`), nil
	})}
	m.poll(context.Background())
	state = ""
	m.poll(context.Background())
	if m.status.Problem == "" || len(m.queue) != 0 || m.previous["one"] != "ok" {
		t.Fatal("outage changed device state")
	}
	state = "down"
	m.poll(context.Background())
	if len(m.queue) != 1 {
		t.Fatal("lost transition")
	}
	m.settings.Config.Enabled = false
	state = "ok"
	m.poll(context.Background())
	state = "down"
	m.poll(context.Background())
	if len(m.queue) != 1 {
		t.Fatal("delivery while disabled")
	}
}

func TestCustomNotifications(t *testing.T) {
	var calls []map[string]string
	m := monitor{key: "admin", channel: pushPlus{&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		var data map[string]string
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, data)
		if data["topic"] != "" {
			return response("{\"code\":903}"), nil
		}
		return response("{\"code\":200}"), nil
	})}}}
	m.settings.Recipients = []recipient{{recipientInfo{"one", "个人", ""}, "private-token"}, {recipientInfo{"two", "值班", "ops"}, "private-team"}}
	m.history.init(t.TempDir())
	h := m.handler()
	post := func(key string, target recipientInfo, title, content string, want int) {
		t.Helper()
		data, _ := json.Marshal(map[string]any{"Target": target, "Title": title, "Content": content})
		req := httptest.NewRequest("POST", "/api/custom", strings.NewReader(string(data)))
		req.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want || strings.Contains(w.Body.String(), "private-") {
			t.Fatalf("status %d, expected %d", w.Code, want)
		}
	}
	one, two := m.settings.Recipients[0].recipientInfo, m.settings.Recipients[1].recipientInfo
	post("", one, "通知", "内容", 401)
	post("admin", one, "  ", "内容", 400)
	post("admin", one, "通知", "\n ", 400)
	post("admin", one, "多\n行", "内容", 400)
	post("admin", one, strings.Repeat("字", 101), "内容", 400)
	post("admin", one, "通知", strings.Repeat("字", 2001), 400)
	post("admin", recipientInfo{"missing", "无", ""}, "通知", "内容", 400)
	post("admin", one, " 维护 ", "第一行\n第二行", 204)
	post("admin", two, "群发", "维护结束", 502)
	if len(calls) != 2 || calls[0]["token"] != "private-token" || calls[0]["topic"] != "" || calls[0]["title"] != "维护" || calls[0]["content"] != "第一行\n第二行" || calls[1]["token"] != "private-team" || calls[1]["topic"] != "ops" {
		t.Fatal("unexpected custom delivery")
	}
	w := httptest.NewRecorder()
	m.history.list(w, httptest.NewRequest("GET", "/api/history", nil))
	var page historyPage
	if json.Unmarshal(w.Body.Bytes(), &page) != nil || strings.Contains(w.Body.String(), "private-") || len(page.Rows) != 2 || page.Rows[0].Accepted || page.Rows[0].Topic != "ops" || !page.Rows[1].Accepted || page.Rows[1].Event != "自定义通知" || page.Rows[1].Recipient != "个人" || page.Rows[1].Content != "第一行\n第二行" {
		t.Fatal("unexpected custom notification history")
	}
}
