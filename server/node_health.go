//go:build !lite

package main

import (
	"fmt"
	"time"
)

// registrationBackoff is how long to wait before retrying node registration.
//
// Registration used to be tried once: a failure returned early, so the
// heartbeat loop and the remote tunnel were never started and the node stayed
// alive but unreachable until someone restarted it. That is exactly what a
// start at login looks like when the network isn't up yet.
func registrationBackoff(attempt int) time.Duration {
	const (
		first   = 5 * time.Second
		ceiling = 5 * time.Minute
	)
	if attempt >= 16 {
		return ceiling
	}
	d := first << attempt
	if d > ceiling {
		return ceiling
	}
	return d
}

// heartbeatTracker turns a stream of heartbeat results into log lines only at
// the moments that matter: when heartbeats start failing, periodically while
// they keep failing, and when they recover. A node that stops reporting then
// leaves a record of when it lost the registry and for how long.
type heartbeatTracker struct {
	failingSince time.Time
	lastReminder time.Time
}

const heartbeatReminderEvery = 10 * time.Minute

func (t *heartbeatTracker) observe(now time.Time, err error) string {
	if err == nil {
		if t.failingSince.IsZero() {
			return ""
		}
		outage := now.Sub(t.failingSince).Truncate(time.Minute)
		t.failingSince, t.lastReminder = time.Time{}, time.Time{}
		return fmt.Sprintf("Registry: heartbeat recovered after %s", outage)
	}

	if t.failingSince.IsZero() {
		t.failingSince, t.lastReminder = now, now
		return fmt.Sprintf("Registry: heartbeat failing since %s: %v",
			now.UTC().Format(time.RFC3339), err)
	}
	if now.Sub(t.lastReminder) >= heartbeatReminderEvery {
		t.lastReminder = now
		return fmt.Sprintf("Registry: heartbeat still failing for %s: %v",
			now.Sub(t.failingSince).Truncate(time.Minute), err)
	}
	return ""
}
