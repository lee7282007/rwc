package agents

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func rateLimitLine(status string, five, seven float64, resets time.Time) map[string]any {
	return map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{
		"status": status, "resetsAt": resets.Unix(), "rateLimitType": "five_hour",
		"unifiedWindows": map[string]any{
			"five_hour": map[string]any{"utilization": five, "resetsAt": resets.Unix()},
			"seven_day": map[string]any{"utilization": seven, "resetsAt": resets.Add(72 * time.Hour).Unix()},
		}}}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestEveryRunLeavesTheQuotaBehind(t *testing.T) {
	m, l, _ := newTestManager(t)
	if m.Host().Quota != nil {
		t.Fatal("a quota before Claude Code ever ran")
	}
	th := create(t, m, "hi")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	p.emit(rateLimitLine("allowed", 0.6, 0.33, time.Now().Add(2*time.Hour)))
	p.emit(resultLine())
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	q := m.Host().Quota
	if q == nil || q.Status != "allowed" || !near(q.FiveHour.Utilization, 0.6) || !near(q.SevenDay.Utilization, 0.33) {
		t.Fatalf("quota = %+v", q)
	}
	if !near(q.Left, 0.4) {
		t.Errorf("left = %v, want the tighter window's 0.4", q.Left)
	}
}

func TestAWindowPastItsResetIsFreeAgain(t *testing.T) {
	now := time.Now()
	q := Quota{Status: "allowed",
		FiveHour: &QuotaWindow{Utilization: 0.9, ResetsAt: now.Add(-time.Minute)},
		SevenDay: &QuotaWindow{Utilization: 0.25, ResetsAt: now.Add(time.Hour)}}
	if got := q.left(now); !near(got, 0.75) {
		t.Fatalf("left = %v, want 0.75 once the five-hour window reset", got)
	}
	q.Status, q.ResetsAt = "rejected", now.Add(time.Hour)
	if got := q.left(now); got != 0 {
		t.Fatalf("left = %v while rejected", got)
	}
	if got := q.left(now.Add(2 * time.Hour)); !near(got, 1) {
		t.Fatalf("left = %v after everything reset", got)
	}
}

func TestAProbeAsksTheSmallestModelAndKeepsNoSession(t *testing.T) {
	m, l, _ := newTestManager(t)
	l.outlive = true
	got := make(chan *Quota, 1)
	go func() {
		q, err := m.ProbeQuota(context.Background())
		if err != nil {
			t.Error(err)
		}
		got <- q
	}()
	p := l.proc()
	p.emit(initLine())
	p.emit(rateLimitLine("allowed_warning", 0.85, 0.5, time.Now().Add(time.Hour)))
	p.exit(nil)
	q := <-got
	if q == nil || q.Status != "allowed_warning" || !near(q.Left, 0.15) {
		t.Fatalf("probe quota = %+v", q)
	}
	args := l.launches()[0].Args
	for _, want := range []string{"haiku", "--no-session-persistence", "--max-turns"} {
		if !slices.Contains(args, want) {
			t.Errorf("probe args %v lack %s", args, want)
		}
	}
	if m.Host().Quota == nil {
		t.Error("the probe's quota was not kept")
	}
}

func TestAFailedProbeSaysWhy(t *testing.T) {
	m, l, _ := newTestManager(t)
	l.outlive = true
	done := make(chan error, 1)
	go func() {
		_, err := m.ProbeQuota(context.Background())
		done <- err
	}()
	p := l.proc()
	p.emit(map[string]any{"type": "assistant", "error": "authentication_failed", "parent_tool_use_id": nil,
		"message": map[string]any{"id": "m", "role": "assistant", "content": []any{}}})
	p.exit(nil)
	if err := <-done; err == nil {
		t.Fatal("probe without a login succeeded")
	}
	if pr := m.Host().QuotaProblem; !strings.Contains(pr, "登录") {
		t.Fatalf("quota problem = %q", pr)
	}
}
