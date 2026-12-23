package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRegistrationBackoffGrowsAndIsCapped(t *testing.T) {
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second}
	for attempt, d := range want {
		if got := registrationBackoff(attempt); got != d {
			t.Errorf("attempt %d: backoff = %s, want %s", attempt, got, d)
		}
	}
	// Never give up, but never hammer the registry either.
	if got := registrationBackoff(50); got != 5*time.Minute {
		t.Errorf("late attempt: backoff = %s, want the 5m cap", got)
	}
}

func TestHeartbeatTrackerIsQuietWhileHealthy(t *testing.T) {
	var tr heartbeatTracker
	now := time.Date(2026, 9, 15, 5, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		if msg := tr.observe(now.Add(time.Duration(i)*time.Minute), nil); msg != "" {
			t.Fatalf("healthy beat %d logged %q; a steady node must not fill the log", i, msg)
		}
	}
}

// The point of the tracker: a stop in heartbeats must leave a line saying when
// it began and why, and a matching line when it ends.
func TestHeartbeatTrackerRecordsTheOutageAndTheRecovery(t *testing.T) {
	var tr heartbeatTracker
	t0 := time.Date(2026, 9, 15, 5, 34, 0, 0, time.UTC)
	tr.observe(t0, nil)

	msg := tr.observe(t0.Add(time.Minute), errors.New("dial tcp: i/o timeout"))
	if !strings.Contains(msg, "failing") || !strings.Contains(msg, "i/o timeout") {
		t.Errorf("first failure logged %q, want the start of the outage and its error", msg)
	}

	// The next few failures stay quiet.
	for i := 2; i < 6; i++ {
		if msg := tr.observe(t0.Add(time.Duration(i)*time.Minute), errors.New("dial tcp: i/o timeout")); msg != "" {
			t.Errorf("failure at minute %d logged %q, want quiet until the reminder interval", i, msg)
		}
	}

	// A long outage gets a periodic reminder, so the log shows it was continuous.
	if msg := tr.observe(t0.Add(12*time.Minute), errors.New("dial tcp: i/o timeout")); !strings.Contains(msg, "still failing") {
		t.Errorf("12 minutes in logged %q, want a still-failing reminder", msg)
	}

	msg = tr.observe(t0.Add(40*time.Minute), nil)
	if !strings.Contains(msg, "recovered") || !strings.Contains(msg, "39m") {
		t.Errorf("recovery logged %q, want recovered with the 39m outage length", msg)
	}
	if msg := tr.observe(t0.Add(41*time.Minute), nil); msg != "" {
		t.Errorf("beat after recovery logged %q, want quiet again", msg)
	}
}
