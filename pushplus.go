package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

type message struct{ Title, Content, Device, Group, Event, Recipient, Topic string }
type sender interface {
	Send(context.Context, string, message) error
}

type pushPlus struct{ client *http.Client }

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (p pushPlus) Send(ctx context.Context, token string, m message) error {
	payload := map[string]string{
		"token": token, "title": m.Title, "content": m.Content, "channel": "wechat", "template": "txt",
	}
	if m.Topic != "" {
		payload["topic"] = m.Topic
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://www.pushplus.plus/send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return errors.New("无法连接 PushPlus，请检查外网和 DNS")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("PushPlus HTTP %d", resp.StatusCode)
	}
	var result struct{ Code int }
	if json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&result) != nil || result.Code == 0 {
		return errors.New("PushPlus 返回格式异常")
	}
	// Use local messages because provider msg/data can echo credentials.
	// https://www.pushplus.plus/doc/guide/code.html
	var reason string
	switch result.Code {
	case 200:
		return nil
	case 905:
		reason = "发送账号尚未实名认证，请在 PushPlus「个人中心 → 个人资料」完成认证后重试。"
	case 903:
		reason = "消息 Token 无效，请核对 PushPlus 账号中的消息 Token。"
	case 900:
		reason = "账号发送受限，请暂停推送并在 PushPlus 查看限制原因。"
	case 888:
		reason = "账号积分不足，请在 PushPlus 查看积分余额。"
	case 500:
		reason = "PushPlus 服务异常，请稍后重试。"
	default:
		reason = "请根据返回码查看 PushPlus 官方文档。"
	}
	return fmt.Errorf("PushPlus 未受理（%d）。%s", result.Code, reason)
}

func newPushPlus() sender {
	return pushPlus{&http.Client{Timeout: 8 * time.Second, CheckRedirect: noRedirect}}
}
