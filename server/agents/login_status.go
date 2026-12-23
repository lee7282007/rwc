package agents

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"time"
)

// LoginStatus says whether the Claude account rwc runs Claude Code as
// on this computer works, for the phone's 电脑 page (2026-11-22).
type LoginStatus struct {
	State string `json:"state"` // ok, expired, none, unchecked
	// Via is "rwc" for the login rwc keeps here, "claude" for
	// Claude Code's own.
	Via   string `json:"via,omitempty"`
	Label string `json:"label,omitempty"`
	// CheckedAt is when the account last answered (ok), or when the check
	// that found it out failed (expired, none).
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	Problem   string     `json:"problem,omitempty"`
}

const (
	LoginOK        = "ok"
	LoginExpired   = "expired"
	LoginNone      = "none"
	LoginUnchecked = "unchecked"
)

// loginFacts is what LoginStatus is worked out from.
type loginFacts struct {
	hasToken bool
	label    string
	// cliKnown: Claude Code's own login was read (no rwc login);
	// cliIn is what it said, cliAt when.
	cliKnown bool
	cliIn    bool
	cliAt    time.Time
	probeAt  time.Time
	probeErr string
	// lastOK is when the account last reported its quota: a probe or a
	// conversation that ran.
	lastOK time.Time
}

func isAuthProblem(s string) bool {
	return s == loginHint || s == tokenLoginHint || s == orgHint
}

func loginState(f loginFacts, now time.Time) LoginStatus {
	s := LoginStatus{Via: "claude"}
	if f.hasToken {
		// No expiry date: Anthropic does not say when a login ends (the
		// year rwc notes is its own guess), so only an answer or a
		// refusal tells.
		s.Via, s.Label = "rwc", f.label
	} else if f.cliKnown && !f.cliIn && !f.cliAt.Before(f.lastOK) {
		at := f.cliAt
		s.State, s.Problem, s.CheckedAt = LoginNone, loginHint, &at
		return s
	}
	if isAuthProblem(f.probeErr) && f.probeAt.After(f.lastOK) {
		at := f.probeAt
		s.State, s.Problem, s.CheckedAt = LoginExpired, f.probeErr, &at
		return s
	}
	if !f.lastOK.IsZero() {
		at := f.lastOK
		s.State, s.CheckedAt = LoginOK, &at
		return s
	}
	s.State = LoginUnchecked
	return s
}

// loginNow is this computer's LoginStatus from what it knows already; it
// runs nothing.
func (m *Manager) loginNow() *LoginStatus {
	f := loginFacts{}
	if li := m.Login(); li.HasToken {
		f.hasToken, f.label = true, li.Label
	}
	m.authMu.Lock()
	f.cliKnown, f.cliIn, f.cliAt = !m.cliAt.IsZero(), m.cliIn, m.cliAt
	f.probeAt, f.probeErr = m.lastProbeAt, m.lastProbeErr
	m.authMu.Unlock()
	if q := m.Quota(); q != nil {
		f.lastOK = q.SeenAt
	}
	s := loginState(f, time.Now())
	return &s
}

// noteProbe keeps a quota probe's outcome for loginNow, apart from probeMu,
// which a running probe holds for up to two minutes.
func (m *Manager) noteProbe(at time.Time, err error) {
	m.authMu.Lock()
	defer m.authMu.Unlock()
	m.lastProbeAt, m.lastProbeErr = at, ""
	if err != nil {
		m.lastProbeErr = err.Error()
	}
}

// CheckCLILogin asks Claude Code whether it is logged in here, when
// rwc keeps no login of its own; false means it said it is not, and
// there is no point probing. It costs nothing on the account.
func (m *Manager) CheckCLILogin(ctx context.Context) bool {
	if m.token() != "" {
		return true
	}
	inst, err := m.install()
	if err != nil {
		return true
	}
	in, ok := m.cliStatus(ctx, inst)
	if !ok {
		return true
	}
	m.authMu.Lock()
	m.cliIn, m.cliAt = in, time.Now()
	m.authMu.Unlock()
	return in
}

func (m *Manager) cliStatus(ctx context.Context, inst Install) (loggedIn, ok bool) {
	dir := inst.Home
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	p, err := m.launcher.Launch(Spec{
		Path: inst.Path,
		Args: []string{"auth", "status", "--json"},
		Dir:  dir,
		Env:  m.claudeEnv(inst.Env),
	})
	if err != nil {
		return false, false
	}
	_ = p.Stdin().Close()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	go func() {
		<-ctx.Done()
		_ = p.Kill()
	}()
	data, _ := io.ReadAll(bufio.NewReader(p.Stdout()))
	_ = p.Wait()
	var out struct {
		LoggedIn *bool `json:"loggedIn"`
	}
	if json.Unmarshal(data, &out) != nil || out.LoggedIn == nil {
		return false, false
	}
	return *out.LoggedIn, true
}
