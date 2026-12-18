package main

import (
	"strings"
	"testing"
	"time"
)

func TestGroupRouting(t *testing.T) {
	m := monitor{settings: settings{Config: config{Enabled: true, Groups: []group{
		{Name: "AB", Devices: []string{"A", "B"}, Rules: []string{"down", "ok"}, Cooldown: 10},
		{Name: "CD", Devices: []string{"C", "D"}, Rules: []string{"warn"}, Cooldown: 0},
		{Name: "暂停", Devices: []string{"E"}, Rules: []string{"down", "ok", "warn"}, Paused: true},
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
