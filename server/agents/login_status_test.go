package agents

import (
	"testing"
	"time"
)

func TestLoginState(t *testing.T) {
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	cases := []struct {
		name string
		f    loginFacts
		want string
		via  string
	}{
		{"never checked", loginFacts{}, LoginUnchecked, "claude"},
		{"quota seen", loginFacts{lastOK: ago(5 * time.Minute)}, LoginOK, "claude"},
		{"rwc login, working", loginFacts{hasToken: true, lastOK: ago(time.Minute)}, LoginOK, "rwc"},
		{"rwc login refused", loginFacts{hasToken: true, lastOK: ago(time.Hour), probeAt: ago(time.Minute), probeErr: tokenLoginHint}, LoginExpired, "rwc"},
		{"probe refused after the last answer", loginFacts{lastOK: ago(2 * time.Hour), probeAt: ago(time.Minute), probeErr: loginHint}, LoginExpired, "claude"},
		{"refused, then it answered again", loginFacts{lastOK: ago(time.Minute), probeAt: ago(time.Hour), probeErr: loginHint}, LoginOK, "claude"},
		{"probe timed out: still the last answer", loginFacts{lastOK: ago(time.Hour), probeAt: ago(time.Minute), probeErr: "Claude Code 两分钟内没有回答"}, LoginOK, "claude"},
		{"Claude Code says logged out", loginFacts{cliKnown: true, cliAt: ago(time.Minute), lastOK: ago(time.Hour)}, LoginNone, "claude"},
		{"logged out, then logged in and answered", loginFacts{cliKnown: true, cliAt: ago(time.Hour), lastOK: ago(time.Minute)}, LoginOK, "claude"},
	}
	for _, c := range cases {
		got := loginState(c.f, now)
		if got.State != c.want || got.Via != c.via {
			t.Errorf("%s: %+v, want %s via %s", c.name, got, c.want, c.via)
		}
		if (got.State == LoginExpired || got.State == LoginNone) && got.Problem == "" {
			t.Errorf("%s: no problem text", c.name)
		}
	}
}
