package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// The original disk format kept the single rule set directly under Config.
// Migrate only on read. The next explicit save writes the grouped format.
func loadSettings(raw []byte) (settings, error) {
	var disk struct {
		settings
		Token string
	}
	if err := json.Unmarshal(raw, &disk); err != nil {
		return settings{}, err
	}
	saved := disk.settings
	if saved.Config.Groups == nil {
		var legacy struct{ Config group }
		if err := json.Unmarshal(raw, &legacy); err != nil {
			return settings{}, err
		}
		legacy.Config.Name = "默认组"
		saved.Config.Groups = []group{legacy.Config}
	}
	if saved.Recipients == nil && disk.Token != "" {
		saved.Recipients = []recipient{{recipientInfo{"default", "默认接收人", ""}, disk.Token}}
		for i := range saved.Config.Groups {
			saved.Config.Groups[i].Recipients = []string{"default"}
		}
	}
	if err := saved.validateRecipients(nil); err != nil {
		return settings{}, err
	}
	return saved, saved.Config.validate(nil)
}

func (c config) validate(allowed map[string]bool) error {
	if len(c.Groups) == 0 {
		return errors.New("请保留至少一个通知组。")
	}
	names := map[string]bool{}
	for i, g := range c.Groups {
		name := strings.TrimSpace(g.Name)
		if name == "" || utf8.RuneCountInString(name) > 32 || strings.ContainsAny(name, "\r\n\t") || names[name] {
			return fmt.Errorf("第 %d 组需要一个不重复的名称，最多 32 个字。", i+1)
		}
		names[name] = true
		if g.Cooldown < 0 || g.Cooldown > 1440 {
			return fmt.Errorf("「%s」的通知间隔应为 0 至 1440 分钟。", name)
		}
		if c.Enabled && !g.Paused && (len(g.Devices) == 0 || len(g.Rules) == 0) {
			return fmt.Errorf("请为「%s」至少选择一台设备和一条规则，或暂停该组。", name)
		}
		for _, rule := range g.Rules {
			if events[rule] == "" {
				return fmt.Errorf("「%s」的发送规则无效。", name)
			}
		}
		seen := map[string]bool{}
		for _, id := range g.Devices {
			if id == "" || allowed != nil && !allowed[id] {
				return fmt.Errorf("「%s」包含未知设备，请刷新后再试。", name)
			}
			if seen[id] {
				return fmt.Errorf("「%s」内重复选择了同一台设备。", name)
			}
			seen[id] = true
		}
	}
	return nil
}
