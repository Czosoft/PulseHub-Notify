package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

type device struct {
	ID, Name, State, Origin, Region, Service string
}
type config struct {
	Enabled bool
	Groups  []group
}
type group struct {
	Name                       string
	Paused                     bool
	Devices, Rules, Recipients []string
	Cooldown                   int
}
type settings struct {
	Config     config
	Recipients []recipient
}
type status struct {
	Devices []device
	Synced  int64
	Problem string
	Last    string
}
type monitor struct {
	history    historyStore
	mu         sync.Mutex
	key, path  string
	hub        *http.Client
	channel    sender
	settings   settings
	status     status
	previous   map[string]string
	attempts   map[string]*alertAttempt
	sent       map[[3]string]int64
	nextTest   map[[32]byte]time.Time
	generation int
	queue      chan delivery
}

// The poller pairs each alert/recovery transition with one attempt. Only the FIFO
// delivery worker reads or writes accepted, even if recovery is already queued.
type alertAttempt struct {
	groups   []*group
	accepted map[string]bool
}

type delivery struct {
	rule, deviceID string
	at             int64
	attempt        *alertAttempt
	version        int
	message
	groups []*group
}

var events = map[string]string{
	"down": "设备离线", "warn": "资源告警", "stale": "来源失联",
	"down_ok": "离线恢复", "warn_ok": "资源告警恢复", "stale_ok": "来源失联恢复",
}
var china = time.FixedZone("UTC+8", 8*3600)

func (m *monitor) readHub(ctx context.Context) ([]device, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://hub:8080/api/nodes", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+m.key)
	res, err := m.hub.Do(req)
	if err != nil {
		return nil, errors.New("无法连接 Hub，请检查网络和证书。")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("Hub 返回 HTTP %d，请检查管理密钥。", res.StatusCode)
	}
	var data struct{ Nodes []device }
	if json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&data) != nil || data.Nodes == nil {
		return nil, errors.New("Hub 设备数据不完整。")
	}
	slices.SortFunc(data.Nodes, func(a, b device) int { return strings.Compare(a.Origin+a.Name, b.Origin+b.Name) })
	return data.Nodes, nil
}

func (m *monitor) baseline() {
	m.previous = make(map[string]string)
	for _, d := range m.status.Devices {
		m.previous[d.ID] = d.State
	}
	m.sent = make(map[[3]string]int64)
	m.attempts = make(map[string]*alertAttempt)
}

// Caller holds m.mu. A skipped conditional recovery must not consume cooldown.
func (m *monitor) allowEvent(g *group, id, rule string, now int64) bool {
	key := [3]string{g.Name, id, rule}
	if at, ok := m.sent[key]; ok && now-at < int64(g.Cooldown)*60 {
		return false
	}
	m.sent[key] = now
	return true
}

// Only successful snapshots advance the state machine. A lost connection to
// the Hub is not evidence that every observed device is offline.
func (m *monitor) changes(devices []device, now time.Time) []delivery {
	m.status.Devices = devices
	m.status.Synced = now.Unix()
	m.status.Problem = ""
	c := m.settings.Config
	if !c.Enabled || m.previous == nil {
		m.baseline()
		return nil
	}
	byDevice := map[string][]*group{}
	for i := range c.Groups {
		g := &c.Groups[i]
		if !g.Paused {
			for _, id := range g.Devices {
				byDevice[id] = append(byDevice[id], g)
			}
		}
	}
	current := make(map[string]string, len(devices))
	var messages []delivery
	for _, d := range devices {
		current[d.ID] = d.State
		prev := m.previous[d.ID]
		if prev == d.State {
			continue
		}
		// Only the immediately preceding alert can authorize a recovery.
		attempt := m.attempts[d.ID]
		delete(m.attempts, d.ID)
		if prev == "" {
			continue
		}
		rule := d.State
		if d.State == "ok" {
			if prev != "warn" && prev != "stale" && prev != "down" {
				continue
			}
			rule = prev + "_ok"
		} else if d.State != "warn" && d.State != "stale" && d.State != "down" {
			continue
		}
		var matched []*group
		for _, g := range byDevice[d.ID] {
			if d.State == "ok" && slices.Contains(g.Rules, rule+"_sent") {
				if attempt != nil && slices.Contains(attempt.groups, g) {
					matched = append(matched, g)
				}
				continue
			}
			if slices.Contains(g.Rules, rule) && m.allowEvent(g, d.ID, rule, now.Unix()) {
				matched = append(matched, g)
			}
		}
		if len(matched) == 0 {
			continue
		}
		if d.State != "ok" {
			attempt = &alertAttempt{groups: matched, accepted: make(map[string]bool)}
			m.attempts[d.ID] = attempt
		}
		name := d.Name
		if d.Origin != "" {
			name = d.Origin + " / " + name
		}
		event := events[rule]
		detail := map[string]string{"down": "已连续 90 秒未收到心跳", "warn": "CPU、内存或磁盘使用率达到 90%", "stale": "来源 Hub 同步中断，设备状态未知", "ok": "已收到正常心跳，资源使用率低于告警阈值"}[d.State]
		job := message{Title: "PulseHub · " + event + " · " + name, Content: name + "\n" + detail + "\n北京时间 " + now.In(china).Format(time.DateTime), Device: name, Event: event}
		messages = append(messages, delivery{version: m.generation, message: job, groups: matched, rule: rule, deviceID: d.ID, at: now.Unix(), attempt: attempt})
	}
	for id := range m.attempts {
		if _, present := current[id]; !present {
			delete(m.attempts, id)
		}
	}
	m.previous = current
	return messages
}

func (m *monitor) poll(ctx context.Context) {
	nodes, err := m.readHub(ctx)
	m.mu.Lock()
	if err != nil {
		m.status.Problem = err.Error()
		m.mu.Unlock()
		return
	}
	jobs := m.changes(nodes, time.Now())
	for _, job := range jobs {
		select {
		case m.queue <- job:
		default:
			m.status.Last = "发送队列已满，已跳过部分通知"
		}
	}
	m.mu.Unlock()
}

func (m *monitor) deliver(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case item := <-m.queue:
			m.dispatch(ctx, item)
		}
	}
}

func (m *monitor) send(ctx context.Context, r recipient, job message) error {
	job.Recipient = r.Name
	job.Topic = r.Topic
	err := m.channel.Send(ctx, r.Token, job)
	result := "PushPlus 已受理"
	if err != nil {
		result = err.Error()
	}
	now := time.Now().In(china)
	m.history.record(now, job, err == nil, result)
	m.mu.Lock()
	m.status.Last = now.Format("01-02 15:04:05.000") + " · " + job.Title + " · " + r.Name + " · " + result
	m.mu.Unlock()
	return err
}

func (m *monitor) run(ctx context.Context) {
	m.queue = make(chan delivery, 128)
	go m.deliver(ctx)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		m.history.cleanup(time.Now())
		m.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
