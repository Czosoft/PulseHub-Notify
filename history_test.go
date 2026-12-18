package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHistoryDeliveryAndRetention(t *testing.T) {
	data := t.TempDir()
	sent := 0
	m := monitor{key: "admin", generation: 8, channel: pushPlus{&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		sent++
		return response(`{"code":905,"msg":"private-token"}`), nil
	})}}}
	m.history.init(data)
	h := m.handler()
	request := func(method, path, body string, code int) historyPage {
		t.Helper()
		r := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer admin")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code || strings.Contains(w.Body.String(), "private-token") {
			t.Fatal(path, w.Code, w.Body.String())
		}
		var p historyPage
		if code == 200 && json.Unmarshal(w.Body.Bytes(), &p) != nil {
			t.Fatal(w.Body.String())
		}
		return p
	}
	for _, method := range []string{"GET", "PUT"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/api/history", nil))
		if w.Code != 401 {
			t.Fatal("history exposed")
		}
	}
	if p := request("GET", "history", "", 200); p.Policy != (logPolicy{true, 30}) || len(p.Rows) != 0 {
		t.Fatal(p)
	}
	request("PUT", "history", `{"Enabled":true,"Days":-1}`, 400)
	request("PUT", "history", `{"Enabled":true}`, 400)
	request("GET", "history?from=2026-01-02&to=2026-01-01", "", 400)
	request("POST", "test", `{"ID":"one","Name":"测试","Token":"private-token"}`, 502)
	p := request("GET", "history", "", 200)
	if len(p.Rows) != 1 || p.Rows[0].Accepted || !strings.Contains(p.Rows[0].Result, "905") || p.Rows[0].Event != "测试通知" {
		t.Fatal(p)
	}
	if _, err := time.ParseInLocation(time.DateTime+".000", p.Rows[0].At, china); err != nil {
		t.Fatalf("manual notification missing milliseconds: %q", p.Rows[0].At)
	}
	request("PUT", "history", `{"Enabled":true,"Days":0}`, 204)
	now := time.Now().In(china)
	m.history.record(now.AddDate(-2, 0, 0), message{Device: "old"}, true, "ok")
	m.history.record(now.AddDate(0, 0, -1), message{Device: "yesterday"}, true, "ok")
	m.history.init(data)
	if p = request("GET", "history", "", 200); p.Policy.Days != 0 || len(p.Rows) != 3 {
		t.Fatal(p)
	}
	request("PUT", "history", `{"Enabled":false,"Days":2}`, 204)
	m.history.init(data)
	m.nextTest = nil
	request("POST", "test", `{"ID":"one","Name":"测试","Token":"private-token"}`, 502)
	if p = request("GET", "history", "", 200); sent != 2 || len(p.Rows) != 2 || p.Policy.Enabled || p.Rows[1].Device != "yesterday" || m.generation != 8 {
		t.Fatal(p, sent)
	}
	m.history.cleanup(now.AddDate(0, 0, 1))
	if p = request("GET", "history", "", 200); len(p.Rows) != 1 {
		t.Fatal(p)
	}
	if _, err := os.Stat(filepath.Join(data, "history", now.AddDate(-2, 0, 0).Format(time.DateOnly)+".jsonl")); !os.IsNotExist(err) {
		t.Fatal("expired file retained")
	}
}

func TestHistoryPagingAndGroupFilters(t *testing.T) {
	m := monitor{settings: settings{Config: config{Enabled: true, Groups: []group{{Name: "AB", Devices: []string{"id"}, Rules: []string{"down"}}}}}}
	m.history.init(t.TempDir())
	now := time.Date(2026, 12, 18, 14, 47, 27, 0, china)
	m.changes([]device{{ID: "id", State: "ok"}}, now)
	jobs := m.changes([]device{{ID: "id", Name: "C.70", Origin: "north", State: "down"}}, now)
	if len(jobs) != 1 {
		t.Fatal(jobs)
	}
	job := jobs[0].message
	job.Group = jobs[0].groups[0].Name
	for i := 0; i < 25; i++ {
		job.Title = fmt.Sprint(i)
		m.history.record(now.Add(time.Duration(i)*time.Millisecond), job, true, "已受理")
	}
	page := func(q string) historyPage {
		t.Helper()
		w := httptest.NewRecorder()
		m.history.list(w, httptest.NewRequest("GET", "/api/history?"+q, nil))
		var p historyPage
		if json.Unmarshal(w.Body.Bytes(), &p) != nil {
			t.Fatal(w.Body.String())
		}
		return p
	}
	query := "from=" + now.Format(time.DateOnly) + "&group=ab&device=c.70&result=accepted"
	p := page(query)
	if len(p.Rows) != 20 || p.Rows[0].Title != "24" || p.Next == "" || p.Rows[0].Event != "设备离线" {
		t.Fatal(p)
	}
	if p.Rows[0].At != "2026-12-18 14:47:27.024" || p.Rows[19].At != "2026-12-18 14:47:27.005" {
		t.Fatalf("lost millisecond precision: %s, %s", p.Rows[0].At, p.Rows[19].At)
	}
	m.history.record(now.Add(25*time.Millisecond), job, true, "ok")
	more := page(query + "&before=" + p.Next)
	if len(more.Rows) != 5 || more.Rows[0].Title != "4" || more.Rows[4].Title != "0" || more.Rows[4].At != "2026-12-18 14:47:27.000" || more.Next != "" {
		t.Fatal(more)
	}
	for _, q := range []string{"group=CD", "device=absent", "result=failed", "to=" + now.AddDate(0, 0, -1).Format(time.DateOnly)} {
		if len(page(q).Rows) != 0 {
			t.Fatal(q)
		}
	}
}
