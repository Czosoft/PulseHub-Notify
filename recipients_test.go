package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRecipientRoutingAndMigration(t *testing.T) {
	old, err := loadSettings([]byte(`{"Config":{"Enabled":true,"Groups":[{"Name":"AB","Devices":["a"],"Rules":["down"]},{"Name":"CD","Devices":["c"],"Rules":["warn"]}]},"Token":"private-one"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range old.Config.Groups {
		if !slices.Equal(g.Recipients, []string{"default"}) {
			t.Fatal("legacy group lost its recipient")
		}
	}
	dir := t.TempDir()
	var sent []string
	m := monitor{settings: old, key: "admin", path: filepath.Join(dir, "notify.json"), channel: pushPlus{&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		var data map[string]string
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		if v, ok := data["topic"]; ok && v == "" {
			t.Fatal("empty topic should be omitted")
		}
		sent = append(sent, data["token"]+"/"+data["topic"])
		if data["token"] == "private-one" {
			return response(`{"code":903,"msg":"private-one"}`), nil
		}
		return response(`{"code":200}`), nil
	})}}}
	m.history.init(dir)
	h := m.handler()
	request := func(method, path, body string, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer admin")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code || strings.Contains(w.Body.String(), "private-") {
			t.Fatalf("%s status %d or credential disclosure", path, w.Code)
		}
		return w.Body.String()
	}
	request("GET", "config", "", 200)
	body := `{"Config":{"Enabled":true,"Groups":[{"Name":"AB","Devices":["a"],"Rules":["down"],"Recipients":["default","team"]},{"Name":"CD","Devices":["c"],"Rules":["warn"],"Recipients":["team"]}]},"Recipients":[{"ID":"default","Name":"我","Token":""},{"ID":"team","Name":"值班","Token":"private-two","Topic":"ops"}]}`
	request("PUT", "config", strings.Replace(body, `["team"]`, `[]`, 1), 400)
	request("PUT", "config", strings.Replace(body, `["team"]`, `["unknown"]`, 1), 400)
	request("PUT", "config", strings.Replace(body, `["team"]`, `["team","team"]`, 1), 400)
	request("PUT", "config", strings.Replace(body, `"private-two","Topic":"ops"`, `"private-one"`, 1), 400)
	request("PUT", "config", body, 204)
	request("GET", "config", "", 200)
	b, err := os.ReadFile(m.path)
	if err != nil {
		t.Fatal(err)
	}
	m.settings, err = loadSettings(b)
	if err != nil {
		t.Fatal(err)
	}
	sample := func(state string) []delivery {
		return m.changes([]device{{ID: "a", State: state}, {ID: "c", State: state}}, time.Now())
	}
	sample("ok")
	for _, job := range append(sample("down"), sample("warn")...) {
		m.dispatch(context.Background(), job)
		job.version--
		m.dispatch(context.Background(), job)
	}
	if !slices.Equal(sent, []string{"private-one/", "private-two/ops", "private-two/ops"}) {
		t.Fatal("wrong routing or failed recipient blocked others")
	}
	var page historyPage
	if json.Unmarshal([]byte(request("GET", "history?recipient=值班", "", 200)), &page) != nil || len(page.Rows) != 2 || !page.Rows[0].Accepted || page.Rows[0].Topic != "ops" {
		t.Fatal("missing topic history")
	}
	if json.Unmarshal([]byte(request("GET", "history?result=failed", "", 200)), &page) != nil || len(page.Rows) != 1 || page.Rows[0].Recipient != "我" {
		t.Fatal("incorrect failure attribution")
	}
	request("POST", "test", `{"ID":"default","Name":"我"}`, 502)
	request("POST", "test", `{"ID":"team","Name":"值班","Topic":"ops"}`, 204)
	request("POST", "test", `{"ID":"team","Name":"值班","Topic":"ops"}`, 429)
	if len(sent) != 5 || sent[4] != "private-two/ops" {
		t.Fatal("recipient test leaked to other destinations")
	}
}

type recordingSender struct{ sent []string }

func (s *recordingSender) Send(_ context.Context, _ string, msg message) error {
	s.sent = append(s.sent, msg.Recipient+"/"+msg.Group)
	return nil
}

func TestSharedDeviceRouting(t *testing.T) {
	out := &recordingSender{}
	m := monitor{channel: out, settings: settings{
		Recipients: []recipient{
			{recipientInfo{"default", "我", ""}, "token"},
			{recipientInfo{"team", "运维群", "ops"}, "token"},
		},
		Config: config{Enabled: true, Groups: []group{
			{Name: "A", Devices: []string{"x"}, Rules: []string{"down", "ok"}, Recipients: []string{"default"}, Cooldown: 10},
			{Name: "B", Devices: []string{"x"}, Rules: []string{"warn", "stale", "down"}, Recipients: []string{"default", "team"}, Cooldown: 1},
			{Name: "暂停", Devices: []string{"x"}, Rules: []string{"down", "ok"}, Recipients: []string{"team"}, Paused: true},
		}},
	}}
	m.history.init(t.TempDir())
	raw, err := json.Marshal(m.settings)
	if err != nil {
		t.Fatal(err)
	}
	m.settings, err = loadSettings(raw)
	if err != nil {
		t.Fatal(err)
	}
	check := func(sec int64, state string, want ...string) {
		t.Helper()
		out.sent = nil
		for _, job := range m.changes([]device{{ID: "x", Name: "server", State: state}}, time.Unix(sec, 0)) {
			m.dispatch(context.Background(), job)
		}
		if !slices.Equal(out.sent, want) {
			t.Fatalf("at %d: got %v, want %v", sec, out.sent, want)
		}
	}
	check(0, "ok")
	check(15, "down", "我/A、B", "运维群/B")
	for name, want := range map[string]int{"A": 1, "B": 2, "暂停": 0} {
		w := httptest.NewRecorder()
		m.history.list(w, httptest.NewRequest("GET", "/api/history?group="+name, nil))
		var page historyPage
		if json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Rows) != want {
			t.Fatalf("group %s: expected %d records, got %s", name, want, w.Body.String())
		}
	}
	check(30, "ok", "我/A")
	check(45, "warn", "我/B", "运维群/B")
	check(60, "down")
	check(75, "stale", "我/B", "运维群/B")
	check(90, "down", "我/B", "运维群/B")
	check(700, "down")
	check(715, "ok", "我/A")
	check(730, "down", "我/A、B", "运维群/B")
}

type recoverySender struct {
	sent []string
	fail map[string]bool
}

func (s *recoverySender) Send(_ context.Context, _ string, msg message) error {
	target := msg.Device + "/" + msg.Recipient
	s.sent = append(s.sent, msg.Event+"/"+target+"/"+msg.Group)
	if !strings.HasSuffix(msg.Event, "恢复") && s.fail[target] {
		return errors.New("alert request failed")
	}
	return nil
}

func TestRecoveryRouting(t *testing.T) {
	// Logging is disabled. Sample both transitions before the FIFO worker runs.
	out := &recoverySender{fail: map[string]bool{"x/B": true, "y/A": true, "y/B": true}}
	m := monitor{channel: out, settings: settings{
		Recipients: []recipient{{recipientInfo{"a", "A", ""}, "ta"}, {recipientInfo{"b", "B", ""}, "tb"}},
		Config: config{Enabled: true, Groups: []group{
			{Name: "配对", Devices: []string{"x", "y"}, Rules: []string{"down", "down_ok_sent", "warn", "warn_ok", "stale", "stale_ok"}, Recipients: []string{"a", "b"}},
			{Name: "全部", Devices: []string{"x"}, Rules: []string{"down_ok"}, Recipients: []string{"a", "b"}},
		}}}}
	var sec int64
	check := func(states []string, want ...string) {
		t.Helper()
		out.sent = nil
		var jobs []delivery
		for _, state := range states {
			sec += 15
			jobs = append(jobs, m.changes([]device{{ID: "x", Name: "x", State: state}, {ID: "y", Name: "y", State: state}}, time.Unix(sec, 0))...)
		}
		for _, job := range jobs {
			m.dispatch(context.Background(), job)
		}
		if !slices.Equal(out.sent, want) {
			t.Fatalf("%v: got %v, want %v", states, out.sent, want)
		}
	}
	check([]string{"pending", "ok"})
	check([]string{"down", "ok"}, "设备离线/x/A/配对", "设备离线/x/B/配对", "设备离线/y/A/配对", "设备离线/y/B/配对",
		"离线恢复/x/A/配对、全部", "离线恢复/x/B/全部")
	out.fail = map[string]bool{"x/A": true, "x/B": true, "y/B": true}
	check([]string{"down", "ok"}, "设备离线/x/A/配对", "设备离线/x/B/配对", "设备离线/y/A/配对", "设备离线/y/B/配对",
		"离线恢复/x/A/全部", "离线恢复/x/B/全部", "离线恢复/y/A/配对")
	for state, alarm := range map[string]string{"warn": "资源告警", "stale": "来源失联"} {
		check([]string{state, "ok"}, alarm+"/x/A/配对", alarm+"/x/B/配对", alarm+"/y/A/配对", alarm+"/y/B/配对",
			alarm+"恢复/x/A/配对", alarm+"恢复/x/B/配对", alarm+"恢复/y/A/配对", alarm+"恢复/y/B/配对")
	}
}

func TestOfflineAttemptLifetime(t *testing.T) {
	out := &recoverySender{}
	m := monitor{channel: out, settings: settings{
		Recipients: []recipient{{recipientInfo{"a", "A", ""}, "ta"}},
		Config: config{Enabled: true, Groups: []group{
			{Name: "慢", Devices: []string{"x"}, Rules: []string{"down", "down_ok_sent"}, Recipients: []string{"a"}, Cooldown: 10},
			{Name: "快", Devices: []string{"x"}, Rules: []string{"down", "down_ok_sent"}, Recipients: []string{"a"}},
		}}}}
	sample := func(sec int64, state string) []delivery {
		return m.changes([]device{{ID: "x", Name: "x", State: state}}, time.Unix(sec, 0))
	}
	check := func(sec int64, state string, want ...string) {
		t.Helper()
		out.sent = nil
		for _, job := range sample(sec, state) {
			m.dispatch(context.Background(), job)
		}
		if !slices.Equal(out.sent, want) {
			t.Fatalf("at %d: got %v, want %v", sec, out.sent, want)
		}
	}
	check(0, "down")
	check(15, "ok")
	out.fail = map[string]bool{"x/A": true}
	check(30, "down", "设备离线/x/A/慢、快")
	check(45, "ok")
	out.fail = nil
	check(60, "down", "设备离线/x/A/快")
	check(75, "ok", "离线恢复/x/A/快")
	check(630, "down", "设备离线/x/A/慢、快")
	check(645, "ok", "离线恢复/x/A/慢、快")
	sample(1300, "down") // dropped before dispatch
	check(1315, "ok")
	check(2000, "down", "设备离线/x/A/慢、快")
	m.baseline()
	check(2015, "ok")
	check(2030, "down", "设备离线/x/A/慢、快")
	m.changes(nil, time.Unix(2045, 0))
	check(2060, "down")
	check(2075, "ok")
}

func TestAdvancedRecoveryByAlert(t *testing.T) {
	out := &recoverySender{}
	m := monitor{channel: out, settings: settings{
		Recipients: []recipient{{recipientInfo{"a", "A", ""}, "ta"}, {recipientInfo{"b", "B", ""}, "tb"}},
		Config: config{Enabled: true, Groups: []group{
			{Name: "配对", Devices: []string{"x"}, Rules: []string{"warn", "warn_ok_sent", "stale", "stale_ok_sent"}, Recipients: []string{"a", "b"}},
			{Name: "仅恢复", Devices: []string{"x"}, Rules: []string{"warn_ok", "stale_ok"}, Recipients: []string{"b"}},
		}}}}
	var sec int64
	check := func(state string, want ...string) {
		t.Helper()
		out.sent = nil
		sec += 15
		for _, job := range m.changes([]device{{ID: "x", Name: "x", State: state}}, time.Unix(sec, 0)) {
			m.dispatch(context.Background(), job)
		}
		if !slices.Equal(out.sent, want) {
			t.Fatalf("at %d: got %v, want %v", sec, out.sent, want)
		}
	}
	check("ok")
	out.fail = map[string]bool{"x/B": true}
	check("warn", "资源告警/x/A/配对", "资源告警/x/B/配对")
	check("warn")
	check("ok", "资源告警恢复/x/A/配对", "资源告警恢复/x/B/仅恢复")
	check("warn", "资源告警/x/A/配对", "资源告警/x/B/配对")
	out.fail = map[string]bool{"x/A": true}
	check("stale", "来源失联/x/A/配对", "来源失联/x/B/配对")
	check("ok", "来源失联恢复/x/B/配对、仅恢复")
	out.fail = map[string]bool{"x/A": true, "x/B": true}
	check("stale", "来源失联/x/A/配对", "来源失联/x/B/配对")
	check("ok", "来源失联恢复/x/B/仅恢复")
	check("warn", "资源告警/x/A/配对", "资源告警/x/B/配对")
	check("ok", "资源告警恢复/x/B/仅恢复")
}
