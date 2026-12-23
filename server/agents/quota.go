package agents

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"strings"
	"time"
)

// Claude Code's plan quota for the account this computer runs it as. Every
// run reports it (stream-json rate_limit_event), so rwc keeps the last
// report and starts work on the computer with the most left. A computer that
// has not run Claude Code for an hour is asked with a one-word probe.

const (
	settingQuota = "claude_quota"
	// QuotaStale is how old a quota gets before the computer probes again.
	QuotaStale   = time.Hour
	probeTimeout = 2 * time.Minute
	probeEvery   = 10 * time.Minute
)

// QuotaWindow is one of the plan's rolling windows.
type QuotaWindow struct {
	Utilization float64   `json:"utilization"` // 0–1 of the window used
	ResetsAt    time.Time `json:"resets_at"`
}

// Quota is what Claude Code last said about the account's plan.
type Quota struct {
	// Status is allowed, allowed_warning or rejected (used up until ResetsAt).
	Status   string       `json:"status,omitempty"`
	ResetsAt time.Time    `json:"resets_at,omitempty"`
	FiveHour *QuotaWindow `json:"five_hour,omitempty"`
	SevenDay *QuotaWindow `json:"seven_day,omitempty"`
	SeenAt   time.Time    `json:"seen_at"`
	// Left is the share of the tighter window still free at the time it
	// was read out (0–1); rwc picks the computer with the most.
	Left float64 `json:"left"`
}

// left works Left out at now: a window past its reset is free again.
func (q Quota) left(now time.Time) float64 {
	if q.Status == "rejected" && now.Before(q.ResetsAt) {
		return 0
	}
	left := 1.0
	for _, w := range []*QuotaWindow{q.FiveHour, q.SevenDay} {
		if w != nil && now.Before(w.ResetsAt) {
			left = math.Min(left, 1-w.Utilization)
		}
	}
	return math.Max(left, 0)
}

// quotaFrom reads a rate_limit_event's rate_limit_info.
func quotaFrom(raw json.RawMessage, now time.Time) (Quota, bool) {
	var info struct {
		Status   string `json:"status"`
		ResetsAt int64  `json:"resetsAt"`
		Windows  map[string]struct {
			Utilization float64 `json:"utilization"`
			ResetsAt    int64   `json:"resetsAt"`
		} `json:"unifiedWindows"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &info) != nil || info.Status == "" {
		return Quota{}, false
	}
	q := Quota{Status: info.Status, SeenAt: now}
	if info.ResetsAt > 0 {
		q.ResetsAt = time.Unix(info.ResetsAt, 0)
	}
	window := func(name string) *QuotaWindow {
		w, ok := info.Windows[name]
		if !ok {
			return nil
		}
		return &QuotaWindow{Utilization: w.Utilization, ResetsAt: time.Unix(w.ResetsAt, 0)}
	}
	q.FiveHour, q.SevenDay = window("five_hour"), window("seven_day")
	return q, true
}

// Quota is the last quota Claude Code reported here, nil when none yet.
func (m *Manager) Quota() *Quota {
	v, err := m.store.AgentSetting(settingQuota)
	if err != nil || v == "" {
		return nil
	}
	var q Quota
	if json.Unmarshal([]byte(v), &q) != nil {
		return nil
	}
	q.Left = q.left(time.Now())
	return &q
}

func (m *Manager) noteQuota(q Quota) {
	b, _ := json.Marshal(q)
	if err := m.store.SetAgentSetting(settingQuota, string(b)); err != nil {
		log.Printf("agents: keeping the quota: %v", err)
	}
}

// QuotaProblem is why the last probe failed, "" when it did not.
func (m *Manager) QuotaProblem() string {
	m.probeMu.Lock()
	defer m.probeMu.Unlock()
	return m.probeErr
}

// ProbeQuota asks Claude Code for the quota with the smallest model and a
// one-word prompt, keeping nothing of the session.
func (m *Manager) ProbeQuota(ctx context.Context) (*Quota, error) {
	m.probeMu.Lock()
	defer m.probeMu.Unlock()
	q, err := m.probe(ctx)
	m.probeAt = time.Now()
	m.noteProbe(m.probeAt, err)
	if err != nil {
		m.probeErr = err.Error()
		return nil, err
	}
	m.probeErr = ""
	m.noteQuota(q)
	return m.Quota(), nil
}

func (m *Manager) probe(ctx context.Context) (Quota, error) {
	inst, err := m.install()
	if err != nil {
		return Quota{}, err
	}
	dir := inst.Home
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	p, err := m.launcher.Launch(Spec{
		Path: inst.Path,
		Args: []string{"-p", "ok", "--output-format", "stream-json", "--verbose",
			"--model", "haiku", "--max-turns", "1", "--no-session-persistence"},
		Dir: dir,
		Env: m.claudeEnv(inst.Env),
	})
	if err != nil {
		return Quota{}, err
	}
	_ = p.Stdin().Close()
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	go func() {
		<-ctx.Done()
		_ = p.Kill()
	}()
	var q Quota
	var found bool
	var apiErr string
	sc := bufio.NewScanner(p.Stdout())
	sc.Buffer(make([]byte, 64*1024), 32*1024*1024)
	for sc.Scan() {
		var msg cliMsg
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		switch msg.Type {
		case "rate_limit_event":
			q, found = quotaFrom(msg.RateLimitInfo, time.Now())
		case "assistant":
			if msg.Error != "" {
				apiErr = msg.Error
			}
		}
	}
	_ = p.Wait()
	switch {
	case found:
		return q, nil
	case ctx.Err() != nil:
		return Quota{}, errors.New("Claude Code 两分钟内没有回答")
	case apiErr != "":
		return Quota{}, fmt.Errorf("%s", apiErrorText(apiErr, "", m.token() != ""))
	}
	return Quota{}, errors.New("Claude Code 没有报告限额")
}

// probeIdle keeps the quota fresh: an hour after the last report, when no
// conversation is running, it probes; a failed probe waits an hour too.
func (m *Manager) probeIdle() {
	tick := time.NewTicker(probeEvery)
	defer tick.Stop()
	for {
		select {
		case <-m.stopReaper:
			return
		case <-tick.C:
		}
		if q := m.Quota(); q != nil && time.Since(q.SeenAt) < QuotaStale {
			continue
		}
		m.probeMu.Lock()
		recent := time.Since(m.probeAt) < QuotaStale
		m.probeMu.Unlock()
		m.mu.Lock()
		busy := len(m.runs) > 0
		m.mu.Unlock()
		if recent || busy {
			continue
		}
		if _, err := m.install(); err != nil {
			continue
		}
		if _, err := m.ProbeQuota(context.Background()); err != nil {
			log.Printf("agents: quota probe: %v", strings.TrimSpace(err.Error()))
		}
	}
}
