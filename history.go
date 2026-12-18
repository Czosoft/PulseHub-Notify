package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type logPolicy struct {
	Enabled bool
	Days    int
}

type pushRecord struct {
	message
	At, Channel, Result string
	Accepted            bool
}

type historyStore struct {
	mu                       sync.Mutex
	dir, configPath, checked string
	policy                   logPolicy
	problem, cleanupProblem  string
}

func (h *historyStore) init(data string) {
	h.dir = filepath.Join(data, "history")
	h.configPath = filepath.Join(data, "history.json")
	h.policy = logPolicy{true, 30}
	b, err := os.ReadFile(h.configPath)
	if !errors.Is(err, os.ErrNotExist) {
		var p logPolicy
		if err != nil || json.Unmarshal(b, &p) != nil || p.Days < 0 || p.Days > 36500 {
			h.policy = logPolicy{}
			h.problem = "日志设置读取失败，已暂停记录和清理。请重新保存日志设置。"
		} else {
			h.policy = p
		}
	}
	h.cleanup(time.Now())
}

func (h *historyStore) record(now time.Time, job message, accepted bool, result string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.policy.Enabled {
		return
	}
	now = now.In(china)
	row := pushRecord{job, now.Format(time.DateTime + ".000"), "PushPlus 微信", result, accepted}
	h.problem = "部分推送记录写入失败，请检查数据目录权限和剩余空间。"
	if os.MkdirAll(h.dir, 0700) != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(h.dir, now.Format(time.DateOnly)+".jsonl"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return
	}
	err = json.NewEncoder(f).Encode(row)
	if closeErr := f.Close(); err == nil && closeErr == nil {
		h.problem = ""
	}
}

func isDay(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

func (h *historyStore) days() ([]string, error) {
	entries, err := os.ReadDir(h.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var days []string
	for _, entry := range entries {
		day, ok := strings.CutSuffix(entry.Name(), ".jsonl")
		if ok && entry.Type().IsRegular() && isDay(day) {
			days = append(days, day)
		}
	}
	return days, nil
}

// Days counts Beijing calendar days including today. Only our dated files expire.
func (h *historyStore) cleanup(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneLocked(now.In(china))
}
func (h *historyStore) pruneLocked(now time.Time) {
	today := now.Format(time.DateOnly)
	if h.checked == today {
		return
	}
	h.checked = today
	h.cleanupProblem = ""
	if h.policy.Days == 0 {
		return
	}
	cutoff := now.AddDate(0, 0, 1-h.policy.Days).Format(time.DateOnly)
	days, err := h.days()
	for _, day := range days {
		if day >= cutoff {
			break
		}
		if e := os.Remove(filepath.Join(h.dir, day+".jsonl")); e != nil && !errors.Is(e, os.ErrNotExist) {
			err = e
		}
	}
	if err != nil {
		h.cleanupProblem = "部分过期日志未能清理，请检查数据目录权限。"
		h.checked = ""
	}
}

func (h *historyStore) configure(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled *bool
		Days    *int
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Enabled == nil || req.Days == nil || *req.Days < 0 || *req.Days > 36500 {
		http.Error(w, "请填写 0 到 36500 之间的整数天数。", 400)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	p := logPolicy{*req.Enabled, *req.Days}
	if save(h.configPath, p) != nil {
		http.Error(w, "日志设置保存失败，请检查数据目录权限。", 500)
		return
	}
	h.policy = p
	h.checked = ""
	h.problem = ""
	h.pruneLocked(time.Now().In(china))
	w.WriteHeader(204)
}

const pageSize = 20

type historyPage struct {
	Policy  logPolicy
	Problem string
	Rows    []pushRecord
	Next    string
}
type historyFilter struct {
	from, to, device, group, recipient, result, before string
	line                                               int
}

func (h *historyStore) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := historyFilter{from: q.Get("from"), to: q.Get("to"), device: strings.ToLower(q.Get("device")), group: strings.ToLower(q.Get("group")), recipient: strings.ToLower(q.Get("recipient")), result: q.Get("result")}
	if filter.from != "" && !isDay(filter.from) || filter.to != "" && (!isDay(filter.to) || filter.from > filter.to) || !slices.Contains([]string{"", "accepted", "failed"}, filter.result) {
		http.Error(w, "请检查日期范围和推送结果。", 400)
		return
	}
	if cursor := q.Get("before"); cursor != "" {
		day, line, _ := strings.Cut(cursor, ":")
		n, err := strconv.Atoi(line)
		if !isDay(day) || err != nil || n < 1 {
			http.Error(w, "分页位置无效，请重新查询。", 400)
			return
		}
		filter.before, filter.line = day, n
	}
	h.mu.Lock()
	page := historyPage{Policy: h.policy, Problem: h.problem + h.cleanupProblem, Rows: []pushRecord{}}
	h.mu.Unlock()
	days, err := h.days()
	slices.Reverse(days)
	for _, day := range days {
		if day < filter.from {
			break
		}
		if filter.to != "" && day > filter.to || filter.before != "" && day > filter.before {
			continue
		}
		if err = h.scanDay(r.Context(), day, filter, &page); err != nil || page.Next != "" {
			break
		}
	}
	if err != nil {
		http.Error(w, "推送记录读取失败，请检查数据目录或重试。", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(page)
}

// Keep only the last matching rows of each day. A day + line cursor is stable
// when new deliveries arrive between pages, even within the same second.
func (h *historyStore) scanDay(ctx context.Context, day string, q historyFilter, out *historyPage) error {
	h.mu.Lock()
	f, err := os.Open(filepath.Join(h.dir, day+".jsonl"))
	if err != nil {
		h.mu.Unlock()
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	h.mu.Unlock()
	if err != nil {
		return err
	}
	scan := bufio.NewScanner(io.LimitReader(f, info.Size()))
	type match struct {
		row  pushRecord
		line int
	}
	var recent [pageSize + 1]match
	count := 0
	for line := 1; scan.Scan(); line++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if q.before == day && line >= q.line {
			break
		}
		var row pushRecord
		if json.Unmarshal(scan.Bytes(), &row) != nil {
			if !strings.Contains(out.Problem, "损坏") {
				out.Problem += "已跳过损坏的记录。"
			}
			continue
		}
		if q.result != "" && (q.result == "accepted") != row.Accepted || !strings.Contains(strings.ToLower(row.Device), q.device) || !strings.Contains(strings.ToLower(row.Group), q.group) || !strings.Contains(strings.ToLower(row.Recipient), q.recipient) {
			continue
		}
		recent[count%len(recent)] = match{row, line}
		count++
	}
	if err := scan.Err(); err != nil {
		return err
	}
	for i := count - 1; i >= 0; i-- {
		entry := recent[i%len(recent)]
		if len(out.Rows) == pageSize {
			out.Next = day + ":" + strconv.Itoa(entry.line+1)
			break
		}
		out.Rows = append(out.Rows, entry.row)
	}
	return nil
}
