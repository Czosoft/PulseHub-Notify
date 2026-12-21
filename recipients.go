package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Only recipientInfo may appear in the settings response.
type recipientInfo struct{ ID, Name, Topic string }
type recipient struct {
	recipientInfo
	Token string
}

var recipientID = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")

func (r *recipient) resolve(existing []recipient) error {
	r.Name = strings.TrimSpace(r.Name)
	r.Topic = strings.TrimSpace(r.Topic)
	r.Token = strings.TrimSpace(r.Token)
	if !recipientID.MatchString(r.ID) || r.Name == "" || utf8.RuneCountInString(r.Name) > 32 || strings.IndexFunc(r.Name, unicode.IsControl) >= 0 {
		return errors.New("请填写接收人名称，最多 32 个字。")
	}
	if r.Token == "" {
		for _, old := range existing {
			if old.ID == r.ID {
				r.Token = old.Token
				break
			}
		}
	}
	invalid := func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }
	if r.Token == "" || len(r.Token) > 256 || strings.IndexFunc(r.Token, invalid) >= 0 {
		return fmt.Errorf("请填写「%s」的有效消息 Token。", r.Name)
	}
	if len(r.Topic) > 128 || strings.IndexFunc(r.Topic, invalid) >= 0 {
		return fmt.Errorf("请检查「%s」的群组编码，不能包含空格。", r.Name)
	}
	return nil
}

func (s *settings) validateRecipients(existing []recipient) error {
	ids, names := map[string]bool{}, map[string]bool{}
	destinations := map[[2]string]bool{}
	for i := range s.Recipients {
		r := &s.Recipients[i]
		if err := r.resolve(existing); err != nil {
			return err
		}
		if ids[r.ID] || names[r.Name] {
			return errors.New("请为每位接收人使用不同的名称和标识。")
		}
		ids[r.ID], names[r.Name] = true, true
		dest := [2]string{r.Token, r.Topic}
		if destinations[dest] {
			return fmt.Errorf("「%s」的 Token 和群组编码与已有接收人重复。", r.Name)
		}
		destinations[dest] = true
	}
	for _, g := range s.Config.Groups {
		if s.Config.Enabled && !g.Paused && len(g.Recipients) == 0 {
			return fmt.Errorf("请为「%s」至少勾选一位接收人。", g.Name)
		}
		seen := map[string]bool{}
		for _, id := range g.Recipients {
			if !ids[id] || seen[id] {
				return fmt.Errorf("「%s」的接收人不存在或重复，请重新选择。", g.Name)
			}
			seen[id] = true
		}
	}
	return nil
}

// Settings are replaced as a whole. Never start another delivery from a
// superseded group, even if the previous recipient took several seconds.
func (m *monitor) dispatch(ctx context.Context, item delivery) {
	m.mu.Lock()
	if !m.settings.Config.Enabled || m.generation != item.version {
		m.mu.Unlock()
		return
	}
	recipients := m.settings.Recipients

	// One queue entry per device transition. Keep only the matching groups
	// for each destination so the history reflects the actual delivery.
	routes := make(map[string][]string)
	for _, g := range item.groups {
		conditional := slices.Contains(g.Rules, item.rule+"_sent")
		if conditional {
			if item.attempt == nil || !slices.ContainsFunc(g.Recipients, func(id string) bool { return item.attempt.accepted[id] }) ||
				!m.allowEvent(g, item.deviceID, item.rule, item.at) {
				continue
			}
		}
		for _, id := range g.Recipients {
			if !conditional || item.attempt.accepted[id] {
				routes[id] = append(routes[id], g.Name)
			}
		}
	}
	m.mu.Unlock()
	for _, r := range recipients {
		names := routes[r.ID]
		if len(names) == 0 {
			continue
		}
		m.mu.Lock()
		valid := m.generation == item.version
		m.mu.Unlock()
		if !valid || ctx.Err() != nil {
			return
		}
		job := item.message
		job.Group = strings.Join(names, "、")
		if err := m.send(ctx, r, job); err == nil && item.attempt != nil && !strings.HasSuffix(item.rule, "_ok") {
			item.attempt.accepted[r.ID] = true
		}
	}
}

// Per destination, so testing one receiver does not block a different one.
// Caller holds m.mu.
func (m *monitor) allowTest(r recipient, now time.Time) bool {
	if m.nextTest == nil {
		m.nextTest = make(map[[32]byte]time.Time)
	}
	for k, until := range m.nextTest {
		if !now.Before(until) {
			delete(m.nextTest, k)
		}
	}
	key := sha256.Sum256([]byte(r.Token + "\x00" + r.Topic))
	if now.Before(m.nextTest[key]) {
		return false
	}
	m.nextTest[key] = now.Add(30 * time.Second)
	return true
}
