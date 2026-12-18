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
	sent       map[[3]string]int64
	nextTest   map[[32]byte]time.Time
	generation int
	queue      chan delivery
}

type delivery struct {
	version int
	message
	groups []*group
}

var events = map[string]string{"ok": "恢复正常", "down": "设备离线", "warn": "资源告警", "stale": "来源失联"}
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
		if prev == "" || prev == d.State || events[d.State] == "" {
			continue
		}
		if d.State == "ok" && prev == "pending" {
			continue
		}
		var matched []*group
		for _, g := range byDevice[d.ID] {
			if !slices.Contains(g.Rules, d.State) {
				continue
			}
			key := [3]string{g.Name, d.ID, d.State}
			if at, ok := m.sent[key]; ok && now.Unix()-at < int64(g.Cooldown)*60 {
				continue
			}
			m.sent[key] = now.Unix()
			matched = append(matched, g)
		}
		if len(matched) == 0 {
			continue
		}
		name := d.Name
		if d.Origin != "" {
			name = d.Origin + " / " + name
		}
		event := events[d.State]
		detail := map[string]string{"down": "已连续 90 秒未收到心跳", "warn": "CPU、内存或磁盘使用率达到 90%", "stale": "来源 Hub 同步中断，设备状态未知", "ok": "已收到正常心跳，资源使用率低于告警阈值"}[d.State]
		job := message{Title: "PulseHub · " + event + " · " + name, Content: name + "\n" + detail + "\n北京时间 " + now.In(china).Format(time.DateTime), Device: name, Event: event}
		messages = append(messages, delivery{version: m.generation, message: job, groups: matched})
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
