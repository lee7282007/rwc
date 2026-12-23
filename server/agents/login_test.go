package agents

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
)

const testToken = "sk-ant-oat01-Ab3_x-9QwErTyUiOpAsDfGhJkLzXcVbNm0123456789"

// fakeSetupToken plays "claude setup-token" in its terminal: it shows the
// link, waits for a code and Enter, and shows what answer gives for it.
type fakeSetupToken struct {
	answer func(code string) string
	exit   bool // after answering, instead of waiting to be stopped

	mu    sync.Mutex
	specs []Spec
	codes []string
}

func (f *fakeSetupToken) run(ctx context.Context, spec Spec, in io.Reader, out io.Writer) error {
	f.mu.Lock()
	f.specs = append(f.specs, spec)
	f.mu.Unlock()
	// As Claude Code 2.1.283 draws it, codes and all.
	io.WriteString(out, "\x1b[?25l\x1b[2K\x1b[1GWelcome to Claude Code v2.1.283\r\n"+
		"Browser didn't open? Use the url below to sign in (c to copy)\r\n\r\n"+
		"\x1b[2mhttps://claude.com/cai/oauth/authorize?code=true&client_id=9d1c&response_type=code&state=xyz\x1b[22m\r\n\r\n"+
		"Paste code here if prompted > ")
	var typed []byte
	buf := make([]byte, 64)
	for !bytes.ContainsRune(typed, '\r') {
		n, err := in.Read(buf)
		if err != nil {
			return err
		}
		typed = append(typed, buf[:n]...)
	}
	code := strings.TrimSuffix(string(typed), "\r")
	f.mu.Lock()
	f.codes = append(f.codes, code)
	f.mu.Unlock()
	io.WriteString(out, f.answer(code))
	if f.exit {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

func newLoginManager(t *testing.T, f *fakeSetupToken) (*Manager, *fakeLauncher, *database.DB) {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	l := newFakeLauncher(t)
	m := New(db, Options{Launcher: l, Term: f.run})
	t.Cleanup(m.Close)
	return m, l, db
}

func envHas(env []string, kv string) bool {
	for _, e := range env {
		if e == kv {
			return true
		}
	}
	return false
}

func hasTokenEnv(env []string) bool {
	for _, e := range env {
		if strings.HasPrefix(e, tokenEnv+"=") {
			return true
		}
	}
	return false
}

func TestLoggingInFromRWCRunsConversationsOnThatAccount(t *testing.T) {
	f := &fakeSetupToken{answer: func(code string) string {
		if code != "abc123#xyz" {
			return "\r\nOAuth error: Invalid code\r\n"
		}
		return "\r\n\x1b[32m✓\x1b[39m Long-lived authentication token created successfully!\r\n\r\n" +
			"Your OAuth token (valid for 1 year):\r\n\r\n\x1b[1m" + testToken + "\x1b[22m\r\n\r\n" +
			"Store this token securely. Use this token by setting: export CLAUDE_CODE_OAUTH_TOKEN=<token>\r\n"
	}}
	m, l, _ := newLoginManager(t, f)
	if m.Login().HasToken {
		t.Fatal("a fresh node already has a token")
	}

	p, err := m.StartLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p.URL != "https://claude.com/cai/oauth/authorize?code=true&client_id=9d1c&response_type=code&state=xyz" {
		t.Fatalf("link = %q", p.URL)
	}
	if got := m.Login().Pending; got == nil || got.ID != p.ID || got.URL != p.URL {
		t.Fatalf("pending = %+v", got)
	}
	if s := f.specs[0]; len(s.Args) != 1 || s.Args[0] != "setup-token" || hasTokenEnv(s.Env) {
		t.Fatalf("login ran %v with token env %v", s.Args, hasTokenEnv(s.Env))
	}

	// The page shows the code with spaces around it when copied.
	info, err := m.FinishLogin(context.Background(), p.ID, "  abc123#xyz\n", " 新账号 a@b.com ")
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasToken || info.Label != "新账号 a@b.com" || info.Pending != nil {
		t.Fatalf("after login: %+v", info)
	}
	if d := time.Until(*info.ExpiresAt); d < 364*24*time.Hour || d > 366*24*time.Hour {
		t.Fatalf("expires in %v", d)
	}

	create(t, m, "hi")
	l.proc().expectInit()
	if env := l.launches()[0].Env; !envHas(env, tokenEnv+"="+testToken) {
		t.Fatal("the conversation does not run on the token")
	}

	if err := m.Logout(); err != nil {
		t.Fatal(err)
	}
	if m.Login().HasToken {
		t.Fatal("still logged in after logout")
	}
	create(t, m, "again")
	l.proc().expectInit()
	if hasTokenEnv(l.launches()[1].Env) {
		t.Fatal("after logout a conversation still gets the token")
	}
}

func TestAWrongCodeSaysWhatClaudeCodeSaid(t *testing.T) {
	f := &fakeSetupToken{exit: true, answer: func(string) string {
		return "\r\n\x1b[31mOAuth error: Invalid code\x1b[39m\r\n"
	}}
	m, _, _ := newLoginManager(t, f)
	p, err := m.StartLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.FinishLogin(context.Background(), p.ID, "wrong", "")
	lf, ok := err.(*LoginFailed)
	if !ok || !strings.Contains(lf.Msg, "OAuth error: Invalid code") {
		t.Fatalf("err = %v", err)
	}
	if m.Login().HasToken {
		t.Fatal("a failed login kept a token")
	}
	// Claude Code has exited: another code says so instead of hanging.
	if _, err := m.FinishLogin(context.Background(), p.ID, "again", ""); err == nil {
		t.Fatal("a second code was taken by a login that is over")
	} else if _, ok := err.(*LoginFailed); !ok {
		t.Fatalf("second try err = %v", err)
	}
}

func TestSigningInOnThePageTheBrowserOpenedNeedsNoCode(t *testing.T) {
	// The page Claude Code opened here sends the sign-in straight back: the
	// token shows up without any code, and Claude Code exits.
	auto := func(ctx context.Context, spec Spec, in io.Reader, out io.Writer) error {
		io.WriteString(out, "Browser didn't open? Use the url below to sign in\r\n"+
			"https://claude.com/cai/oauth/authorize?code=true&state=s\r\n")
		time.Sleep(50 * time.Millisecond)
		io.WriteString(out, "\r\n✓ Long-lived authentication token created successfully!\r\n\r\n"+testToken+"\r\n")
		return nil
	}
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := New(db, Options{Launcher: newFakeLauncher(t), Term: auto})
	defer m.Close()

	p, err := m.StartLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !m.Login().HasToken {
		if time.Now().After(deadline) {
			t.Fatal("the token that came by itself was not kept")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if m.Login().Pending != nil {
		t.Fatal("still waiting for a code after the token came")
	}
	if m.token() != testToken {
		t.Fatalf("token = %q", m.token())
	}
	// The dialog then only names the account.
	info, err := m.FinishLogin(context.Background(), p.ID, "", "家里的号")
	if err != nil || info.Label != "家里的号" {
		t.Fatalf("labelling: %+v, %v", info, err)
	}
}

func TestOnlyTheLatestLoginTakesACode(t *testing.T) {
	f := &fakeSetupToken{answer: func(string) string { return testToken }}
	m, _, _ := newLoginManager(t, f)
	first, err := m.StartLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.StartLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.FinishLogin(context.Background(), first.ID, "code", ""); err != ErrNoLogin {
		t.Fatalf("the dropped login took a code: %v", err)
	}
	m.CancelLogin(second.ID)
	if m.Login().Pending != nil {
		t.Fatal("a cancelled login is still pending")
	}
}

func TestAnExpiredRWCLoginSaysToLogInAgainThere(t *testing.T) {
	m, l, db := newTestManager(t)
	if err := db.SetAgentSetting(settingToken, testToken); err != nil {
		t.Fatal(err)
	}
	th := create(t, m, "hi")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "error": "authentication_failed", "is_api_error_message": true,
		"message": map[string]any{"id": "m1", "content": []any{map[string]any{"type": "text", "text": "Invalid API key"}}}})
	p.emit(resultLine())

	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	if msg := dataOf(t, v.Events[1])["text"].(string); msg != tokenLoginHint {
		t.Fatalf("error text %q", msg)
	}
}
