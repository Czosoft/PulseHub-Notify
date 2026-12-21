package main

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGroupRouting(t *testing.T) {
	m := monitor{settings: settings{Config: config{Enabled: true, Groups: []group{
		{Name: "AB", Devices: []string{"A", "B"}, Rules: []string{"down", "down_ok"}, Cooldown: 10},
		{Name: "CD", Devices: []string{"C", "D"}, Rules: []string{"warn"}, Cooldown: 0},
		{Name: "暂停", Devices: []string{"E"}, Rules: []string{"down", "down_ok", "warn"}, Paused: true},
	}}}}
	check := func(sec int64, state, want string) {
		t.Helper()
		var nodes []device
		for _, id := range []string{"A", "B", "C", "D", "E", "F"} {
			nodes = append(nodes, device{ID: id, Name: id, State: state})
		}
		var got string
		for _, msg := range m.changes(nodes, time.Unix(sec, 0)) {
			got += strings.Split(msg.Content, "\n")[0]
		}
		if got != want {
			t.Fatalf("%s: got %q, want %q", state, got, want)
		}
	}
	check(0, "ok", "")
	check(15, "down", "AB")
	check(30, "ok", "AB")
	check(45, "warn", "CD")
	check(60, "down", "")
	check(75, "warn", "CD")
	check(90, "ok", "")
	check(630, "down", "AB")
}

func TestLegacySettings(t *testing.T) {
	s, err := loadSettings([]byte(`{"Token":"keep","Config":{"Enabled":true,"Devices":["A","B"],"Rules":["warn"],"Cooldown":0}}`))
	if err != nil || len(s.Recipients) != 1 || s.Recipients[0].Token != "keep" || len(s.Config.Groups[0].Recipients) != 1 || s.Config.Groups[0].Recipients[0] != "default" || !s.Config.Enabled || len(s.Config.Groups) != 1 {
		t.Fatalf("migration: %v", err)
	}
	g := s.Config.Groups[0]
	if g.Name != "默认组" || len(g.Devices) != 2 || len(g.Rules) != 1 || g.Rules[0] != "warn" || g.Cooldown != 0 {
		t.Fatal("legacy settings changed")
	}
	s.Config.Groups = append(s.Config.Groups, group{Name: "CD", Devices: []string{"A"}, Rules: []string{"down"}})
	if err := s.Config.validate(nil); err != nil {
		t.Fatal(err)
	}
	s.Config.Groups[1].Devices = []string{"A", "A"}
	if s.Config.validate(nil) == nil {
		t.Fatal("duplicate assignment within one group accepted")
	}
}

func TestRecoveryRules(t *testing.T) {
	for _, tc := range []struct {
		rules []string
		valid bool
	}{
		{[]string{"down_ok_sent"}, false},
		{[]string{"down", "down_ok_sent", "down_ok"}, false},
		{[]string{"down", "down_ok_sent", "ok"}, false},
		{[]string{"down", "down_ok_sent", "warn", "warn_ok"}, true},
		{[]string{"down_ok"}, true},
		{[]string{"warn_ok"}, true},
		{[]string{"stale_ok"}, true},
		{[]string{"stale", "warn_ok_sent"}, false},
		{[]string{"warn", "stale_ok_sent"}, false},
		{[]string{"warn", "warn_ok", "warn_ok_sent"}, false},
		{[]string{"stale", "stale_ok", "stale_ok_sent"}, false},
		{[]string{"warn", "warn_ok_sent", "stale", "stale_ok_sent", "down", "down_ok_sent"}, true},
		{[]string{"warn", "warn_ok", "stale", "stale_ok"}, true},
	} {
		c := config{Enabled: true, Groups: []group{{Name: "A", Devices: []string{"x"}, Rules: tc.rules}}}
		if err := c.validate(nil); (err == nil) != tc.valid {
			t.Errorf("%v: %v", tc.rules, err)
		}
	}
}

func TestSplitRecoveryMigration(t *testing.T) {
	s, err := loadSettings([]byte(`{"Token":"example","Config":{"Enabled":true,"Groups":[
 {"Name":"资源","Devices":["x"],"Rules":["down","warn","alarm_ok","down_ok_sent"]},
 {"Name":"来源","Devices":["x"],"Rules":["stale","alarm_ok"]},
 {"Name":"早期","Devices":["x"],"Rules":["warn","stale","ok"]},
 {"Name":"仅恢复","Devices":["x"],"Rules":["alarm_ok"]},
 {"Name":"仅告警","Devices":["x"],"Rules":["warn","stale"]},
 {"Name":"仅上线","Devices":["x"],"Rules":["ok"]}
 ]}}`))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{
		{"down", "warn", "down_ok_sent", "warn_ok"},
		{"stale", "stale_ok"},
		{"warn", "stale", "warn_ok", "stale_ok", "down_ok"},
		nil, {"warn", "stale"}, {"down_ok"},
	} {
		g := s.Config.Groups[i]
		if !slices.Equal(g.Rules, want) || g.Paused != (i == 3) {
			t.Fatalf("unexpected migration: %+v", g)
		}
	}
	// Both recoveries occur within the same cooldown window.
	for i := range s.Config.Groups {
		s.Config.Groups[i].Cooldown = 10
	}
	m := monitor{settings: s}
	check := func(sec int64, state string, want ...string) {
		t.Helper()
		var got []string
		for _, job := range m.changes([]device{{ID: "x", State: state}}, time.Unix(sec, 0)) {
			for _, g := range job.groups {
				got = append(got, job.Event+"/"+g.Name)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("at %d: got %v, want %v", sec, got, want)
		}
	}
	check(0, "ok")
	check(15, "warn", "资源告警/资源", "资源告警/早期", "资源告警/仅告警")
	check(30, "ok", "资源告警恢复/资源", "资源告警恢复/早期")
	check(45, "stale", "来源失联/来源", "来源失联/早期", "来源失联/仅告警")
	check(60, "ok", "来源失联恢复/来源", "来源失联恢复/早期")
	check(75, "warn")
	check(90, "ok")
}
