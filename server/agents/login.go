package agents

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Logging Claude Code in from rwc.
//
// Claude Code keeps its own login in the system keychain, which only a
// terminal on the computer itself can change. Instead rwc runs
// "claude setup-token" in a terminal of its own: it prints a link, the owner
// signs in there with the account this computer should use and pastes back
// the code the page shows, and Claude Code prints a token that lasts a year.
// On the computer itself Claude Code also opens the browser on a page whose
// sign-in comes straight back to it, with no code to paste; the token is
// kept whichever way it comes.
// The token stays on this computer and goes to the conversations rwc
// starts as CLAUDE_CODE_OAUTH_TOKEN. Each computer has its own account; the
// owner's own terminal and the Claude app keep their own logins.

const (
	settingToken      = "claude_oauth_token"
	settingTokenLabel = "claude_oauth_label"
	settingTokenAt    = "claude_oauth_at"

	tokenEnv  = "CLAUDE_CODE_OAUTH_TOKEN"
	tokenLife = 365 * 24 * time.Hour
	// loginTTL is how long a started login waits for its code.
	loginTTL = 15 * time.Minute
	// loginWait bounds how long one request waits on Claude Code.
	loginWait = 35 * time.Second
	// A terminal this wide keeps the link and the token on one line each.
	termCols, termRows = 1000, 50
)

var (
	loginURLRe   = regexp.MustCompile(`https://\S+/oauth/authorize\?\S+`)
	loginTokenRe = regexp.MustCompile(`sk-ant-oat\d+-[A-Za-z0-9_-]{20,}`)
	termCodeRe   = regexp.MustCompile(`\x1b\[[0-9;?<=>]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()][0-9A-Za-z]|\x1b[=>78DEHMc]`)
)

// ErrNoLogin means the login the code was meant for is over.
var ErrNoLogin = errors.New("这次登录已经结束或过期了，请重新点「登录」")

// LoginFailed is Claude Code not doing its part of a login.
type LoginFailed struct{ Msg string }

func (e *LoginFailed) Error() string { return e.Msg }

// LoginInfo is the account rwc's conversations run on here.
type LoginInfo struct {
	// HasToken is false when conversations use Claude Code's own login.
	HasToken  bool          `json:"has_token"`
	Label     string        `json:"label,omitempty"`
	CreatedAt *time.Time    `json:"created_at,omitempty"`
	ExpiresAt *time.Time    `json:"expires_at,omitempty"`
	Pending   *LoginPending `json:"pending,omitempty"`
}

// LoginPending is a login waiting for the code from its link.
type LoginPending struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// TermRunner runs a program in a terminal until it ends or ctx is done:
// what is read from in is typed into it, and what it shows goes to out.
type TermRunner func(ctx context.Context, spec Spec, in io.Reader, out io.Writer) error

type loginRun struct {
	id     string
	url    string
	in     *io.PipeWriter
	out    *screen
	cancel context.CancelFunc
	done   chan struct{} // Claude Code has exited
	// settled closes once the token is kept, or the login ended without one.
	settled chan struct{}

	// Under Manager.loginMu.
	label   string
	got     bool
	saveErr error
}

func (r *loginRun) over() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// awaitToken waits for Claude Code to show the token; "" when it exits
// without one.
func (r *loginRun) awaitToken() string {
	for {
		text, _, changed := r.out.text(0)
		if s := loginTokenRe.FindString(text); s != "" {
			return s
		}
		select {
		case <-changed:
		case <-r.done:
			text, _, _ := r.out.text(0)
			return loginTokenRe.FindString(text)
		}
	}
}

// waitFor waits for re in what the terminal showed after byte from.
func (r *loginRun) waitFor(ctx context.Context, from int, re *regexp.Regexp, what string) (string, error) {
	timer := time.NewTimer(loginWait)
	defer timer.Stop()
	for {
		text, _, changed := r.out.text(from)
		if s := re.FindString(text); s != "" {
			return s, nil
		}
		select {
		case <-changed:
		case <-r.done:
			text, _, _ := r.out.text(from)
			if s := re.FindString(text); s != "" {
				return s, nil
			}
			return "", &LoginFailed{Msg: "Claude Code 没给出" + what + "就退出了" + said(text)}
		case <-timer.C:
			text, _, _ := r.out.text(from)
			return "", &LoginFailed{Msg: "等了 35 秒，Claude Code 还没给出" + what + said(text)}
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// said is the last lines a program showed, for an error message.
func said(text string) string {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	if len(lines) == 0 {
		return ""
	}
	return "。它最后显示：" + truncate(strings.Join(lines, " / "), 300)
}

// screen collects what a terminal program shows.
type screen struct {
	mu  sync.Mutex
	buf []byte
	ch  chan struct{} // closed on the next write
}

func newScreen() *screen { return &screen{ch: make(chan struct{})} }

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	if len(s.buf) < 1<<20 {
		s.buf = append(s.buf, p...)
	}
	close(s.ch)
	s.ch = make(chan struct{})
	s.mu.Unlock()
	return len(p), nil
}

// text is what was shown after byte from, without terminal codes; size is
// where it ends, and changed fires on the next write.
func (s *screen) text(from int) (text string, size int, changed <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if from > len(s.buf) {
		from = len(s.buf)
	}
	// A code may move the cursor instead of printing spaces: keep words apart.
	t := termCodeRe.ReplaceAllString(string(s.buf[from:]), " ")
	return strings.ReplaceAll(t, "\r", "\n"), len(s.buf), s.ch
}

// Login reports the account conversations here run on.
func (m *Manager) Login() LoginInfo {
	info := LoginInfo{}
	if m.token() != "" {
		info.HasToken = true
		info.Label, _ = m.store.AgentSetting(settingTokenLabel)
		at, _ := m.store.AgentSetting(settingTokenAt)
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			exp := t.Add(tokenLife)
			info.CreatedAt, info.ExpiresAt = &t, &exp
		}
	}
	m.loginMu.Lock()
	if r := m.login; r != nil && !r.over() && !r.got {
		info.Pending = &LoginPending{ID: r.id, URL: r.url}
	}
	m.loginMu.Unlock()
	return info
}

func (m *Manager) saveToken(tok, label string) error {
	for _, kv := range [][2]string{
		{settingToken, tok},
		{settingTokenLabel, label},
		{settingTokenAt, time.Now().UTC().Format(time.RFC3339)},
	} {
		if err := m.store.SetAgentSetting(kv[0], kv[1]); err != nil {
			return err
		}
	}
	return nil
}

// keepToken saves the token as soon as Claude Code shows it, then ends the
// login.
func (m *Manager) keepToken(r *loginRun) {
	defer close(r.settled)
	tok := r.awaitToken()
	if tok == "" {
		text, _, _ := r.out.text(0)
		log.Printf("agents: claude setup-token ended without a token%s", said(text))
		return
	}
	m.loginMu.Lock()
	label := r.label
	m.loginMu.Unlock()
	err := m.saveToken(tok, label)
	m.loginMu.Lock()
	r.got, r.saveErr = err == nil, err
	m.loginMu.Unlock()
	r.cancel()
}

func (m *Manager) token() string {
	tok, _ := m.store.AgentSetting(settingToken)
	return tok
}

// DefaultEffort is how hard the model thinks when the owner picked
// nothing: medium, as the Claude app defaults to.
const DefaultEffort = "medium"

// compactEnv sets when Claude Code compacts a conversation: at 400k tokens,
// as the Claude app now does, rather than near the 1M window. A long
// conversation otherwise re-reads hundreds of thousands of tokens on every
// call and runs through the quota. A computer that sets it itself keeps its
// own; a Claude Code too old to know it ignores it.
const (
	compactEnv    = "CLAUDE_CODE_AUTO_COMPACT_WINDOW"
	compactWindow = "400000"
)

// claudeEnv is a conversation's environment: the token logged in from
// rwc, if any, in place of one the node inherited, and the compaction
// window.
func (m *Manager) claudeEnv(env []string) []string {
	tok := m.token()
	if env == nil {
		env = os.Environ()
	}
	env = withoutEnv(env, tokenEnv)
	if tok != "" {
		env = append(env, tokenEnv+"="+tok)
	}
	if !hasEnv(env, compactEnv) {
		env = append(env, compactEnv+"="+compactWindow)
	}
	return env
}

func hasEnv(env []string, key string) bool {
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); k == key {
			return true
		}
	}
	return false
}

func withoutEnv(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); k != key {
			out = append(out, kv)
		}
	}
	return out
}

// StartLogin runs "claude setup-token" and returns the link to sign in at.
// A login already waiting is dropped.
func (m *Manager) StartLogin(ctx context.Context) (LoginPending, error) {
	inst, err := m.install()
	if err != nil {
		return LoginPending{}, err
	}
	m.dropLogin(nil)
	rctx, cancel := context.WithTimeout(context.Background(), loginTTL)
	pr, pw := io.Pipe()
	r := &loginRun{id: newID(), in: pw, out: newScreen(), cancel: cancel, done: make(chan struct{}), settled: make(chan struct{})}
	home := inst.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	env := inst.Env
	if env == nil {
		env = os.Environ()
	}
	spec := Spec{Path: inst.Path, Args: []string{"setup-token"}, Dir: home, Env: withoutEnv(env, tokenEnv)}
	go func() {
		_ = m.term(rctx, spec, pr, r.out)
		pr.Close() // ends the copy into the terminal
		cancel()
		close(r.done)
	}()
	go m.keepToken(r)
	m.loginMu.Lock()
	m.login = r
	m.loginMu.Unlock()

	url, err := r.waitFor(ctx, 0, loginURLRe, "登录链接")
	if err != nil {
		m.dropLogin(r)
		return LoginPending{}, err
	}
	m.loginMu.Lock()
	r.url = url
	m.loginMu.Unlock()
	return LoginPending{ID: r.id, URL: url}, nil
}

// FinishLogin types the code from the sign-in page into the login id
// started and keeps the token Claude Code answers with, under label. When
// the token already came by itself, it only sets the label.
func (m *Manager) FinishLogin(ctx context.Context, id, code, label string) (LoginInfo, error) {
	code = strings.TrimSpace(code)
	label = truncate(strings.TrimSpace(label), 80)
	m.loginMu.Lock()
	r := m.login
	got := false
	if r != nil && r.id == id {
		r.label, got = label, r.got
	}
	m.loginMu.Unlock()
	if r == nil || r.id != id {
		return LoginInfo{}, ErrNoLogin
	}
	if got {
		return m.labelled(label)
	}
	if code == "" {
		return LoginInfo{}, bad("请把登录页上显示的授权码贴进来")
	}
	from := 0
	if !r.over() {
		_, from, _ = r.out.text(0)
		// Typed apart, the code is pasted text and the Enter submits it.
		if _, err := io.WriteString(r.in, code); err == nil {
			time.Sleep(300 * time.Millisecond)
			_, _ = io.WriteString(r.in, "\r")
		}
	}
	timer := time.NewTimer(loginWait)
	defer timer.Stop()
	select {
	case <-r.settled:
	case <-timer.C:
		text, _, _ := r.out.text(from)
		return LoginInfo{}, &LoginFailed{Msg: "等了 35 秒，Claude Code 还没给出登录令牌" + said(text)}
	case <-ctx.Done():
		return LoginInfo{}, ctx.Err()
	}
	m.loginMu.Lock()
	got, err := r.got, r.saveErr
	m.loginMu.Unlock()
	if err != nil {
		return LoginInfo{}, err
	}
	if !got {
		text, _, _ := r.out.text(from)
		return LoginInfo{}, &LoginFailed{Msg: "Claude Code 没给出登录令牌就退出了" + said(text)}
	}
	return m.labelled(label)
}

// labelled names the account just logged in, unless label is empty.
func (m *Manager) labelled(label string) (LoginInfo, error) {
	if label != "" {
		if err := m.store.SetAgentSetting(settingTokenLabel, label); err != nil {
			return LoginInfo{}, err
		}
	}
	return m.Login(), nil
}

// CancelLogin drops the login id started.
func (m *Manager) CancelLogin(id string) {
	m.loginMu.Lock()
	r := m.login
	m.loginMu.Unlock()
	if r != nil && r.id == id {
		m.dropLogin(r)
	}
}

// Logout forgets the token: conversations go back to Claude Code's own
// login.
func (m *Manager) Logout() error {
	for _, k := range []string{settingToken, settingTokenLabel, settingTokenAt} {
		if err := m.store.SetAgentSetting(k, ""); err != nil {
			return err
		}
	}
	return nil
}

// dropLogin ends r, or whichever login is waiting when r is nil.
func (m *Manager) dropLogin(r *loginRun) {
	m.loginMu.Lock()
	cur := m.login
	if cur != nil && (r == nil || cur == r) {
		m.login = nil
	} else {
		cur = nil
	}
	m.loginMu.Unlock()
	if cur != nil {
		cur.cancel()
		cur.in.Close()
	}
}
