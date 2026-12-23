package agents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
)

const (
	deskSession = "11111111-2222-4333-8444-555555555555"
	termSession = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
)

func newHistoryManager(t *testing.T) (*Manager, *fakeLauncher, string) {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	l := newFakeLauncher(t)
	projects := t.TempDir()
	m := New(db, Options{Launcher: l, ClaudeProjects: projects})
	t.Cleanup(m.Close)
	return m, l, projects
}

// writeTranscript writes a session file as Claude Code lays it out, and
// dates it at mod.
func writeTranscript(t *testing.T, projects, cwd, id string, mod time.Time, recs ...map[string]any) string {
	t.Helper()
	dir := filepath.Join(projects, strings.ReplaceAll(cwd, "/", "-"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, r := range recs {
		if _, ok := r["sessionId"]; !ok {
			r["sessionId"] = id
		}
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
	return path
}

func userRec(uuid, parent, cwd, entry string, content any, extra map[string]any) map[string]any {
	r := map[string]any{"type": "user", "uuid": uuid, "parentUuid": parent, "cwd": cwd, "entrypoint": entry,
		"timestamp": "2026-11-10T10:00:00Z", "message": map[string]any{"role": "user", "content": content}}
	for k, v := range extra {
		r[k] = v
	}
	if parent == "" {
		r["parentUuid"] = nil
	}
	return r
}

func asstRec(uuid, parent string, blocks ...map[string]any) map[string]any {
	return map[string]any{"type": "assistant", "uuid": uuid, "parentUuid": parent, "timestamp": "2026-11-10T10:00:05Z",
		"message": map[string]any{"role": "assistant", "content": blocks}}
}

func text(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

// desktopTranscript is a Claude desktop session: a question, a command and
// its result, an answer that was rewound and answered again, and what the
// person never typed (a reminder, a subagent's turn, a meta line).
func desktopTranscript(t *testing.T, projects, cwd string, mod time.Time) {
	writeTranscript(t, projects, cwd, deskSession, mod,
		map[string]any{"type": "custom-title", "customTitle": "旧名字"},
		userRec("u1", "", cwd, "claude-desktop", "看看磁盘还剩多少<system-reminder>hidden</system-reminder>", map[string]any{"origin": map[string]any{"kind": "human"}}),
		asstRec("a1", "u1", map[string]any{"type": "thinking", "thinking": "hmm"},
			map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]any{"command": "df -h"}}),
		userRec("u2", "a1", cwd, "claude-desktop", []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "/dev/disk1 45% used"}}, nil),
		asstRec("a2-old", "u2", text("这是被撤回的回答")),
		map[string]any{"type": "user", "uuid": "side", "parentUuid": "a2-old", "isSidechain": true, "message": map[string]any{"role": "user", "content": "subagent work"}},
		userRec("meta", "u2", cwd, "claude-desktop", "Caveat: meta", map[string]any{"isMeta": true}),
		asstRec("a2", "meta", text("还剩 55%。")),
		map[string]any{"type": "custom-title", "customTitle": "Mac mini 存储空间检查"},
	)
}

func TestSessionsListWhatRanOutsideRWC(t *testing.T) {
	m, _, projects := newHistoryManager(t)
	cwd := t.TempDir()
	old := time.Now().Add(-time.Hour)
	desktopTranscript(t, projects, cwd, old)
	writeTranscript(t, projects, cwd, termSession, time.Now(),
		userRec("t1", "", cwd, "cli", []any{text("fix the build")}, nil),
		asstRec("t2", "t1", text("Done.")))
	// Too old, and a file with no conversation in it.
	writeTranscript(t, projects, cwd, "99999999-2222-4333-8444-555555555555", time.Now().Add(-40*24*time.Hour),
		userRec("x", "", cwd, "cli", "ancient", nil))
	writeTranscript(t, projects, cwd, "88888888-2222-4333-8444-555555555555", old,
		map[string]any{"type": "file-history-snapshot", "messageId": "m"})

	ss, err := m.Sessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 2 {
		t.Fatalf("sessions = %+v", ss)
	}
	term, desk := ss[0], ss[1]
	if term.ID != termSession || term.Source != SourceTerminal || !term.Active || term.Title != "fix the build" {
		t.Errorf("terminal session = %+v", term)
	}
	if desk.ID != deskSession || desk.Source != SourceDesktop || desk.Active {
		t.Errorf("desktop session = %+v", desk)
	}
	if desk.Title != "Mac mini 存储空间检查" || desk.Cwd != cwd || desk.LastText != "还剩 55%。" {
		t.Errorf("desktop session = %+v", desk)
	}
}

func TestSessionFollowsTheLiveBranch(t *testing.T) {
	m, _, projects := newHistoryManager(t)
	cwd := t.TempDir()
	desktopTranscript(t, projects, cwd, time.Now().Add(-time.Hour))

	v, err := m.Session(context.Background(), deskSession, -1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(v.Events); got != "user,thinking,tool_call,tool_result,assistant" {
		t.Fatalf("events = %s", got)
	}
	if s := dataOf(t, v.Events[0])["text"]; s != "看看磁盘还剩多少" {
		t.Errorf("user text = %q", s)
	}
	if s := dataOf(t, v.Events[2])["summary"]; s != "df -h" {
		t.Errorf("tool summary = %q", s)
	}
	if s := dataOf(t, v.Events[4])["text"]; s != "还剩 55%。" {
		t.Errorf("answer = %q (the rewound one must not show)", s)
	}
	if v.Events[0].Seq != 1 || v.Events[4].Seq != 5 {
		t.Errorf("seqs = %d..%d", v.Events[0].Seq, v.Events[4].Seq)
	}

	if _, err := m.Session(context.Background(), "../../etc/passwd", -1, 0); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("a path for an id: %v", err)
	}
	if _, err := m.Session(context.Background(), termSession, -1, 0); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("missing session: %v", err)
	}
}

func TestSessionWaitsForTheTranscriptToGrow(t *testing.T) {
	m, _, projects := newHistoryManager(t)
	cwd := t.TempDir()
	path := writeTranscript(t, projects, cwd, termSession, time.Now(),
		userRec("t1", "", cwd, "cli", "hi", nil))
	v, err := m.Session(context.Background(), termSession, -1, 0)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		line, _ := json.Marshal(asstRec("t2", "t1", text("hello")))
		_, _ = f.Write(append(line, '\n'))
		f.Close()
	}()
	start := time.Now()
	v2, err := m.Session(context.Background(), termSession, v.Session.Size, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 4*time.Second || kinds(v2.Events) != "user,assistant" {
		t.Fatalf("after growing: %s in %v", kinds(v2.Events), time.Since(start))
	}
}

func TestContinueResumesTheSameSessionHere(t *testing.T) {
	m, l, projects := newHistoryManager(t)
	cwd := t.TempDir()
	desktopTranscript(t, projects, cwd, time.Now())

	// Written to just now: probably still open in the desktop app.
	if _, err := m.Continue(deskSession, false); !errors.Is(err, ErrActiveElsewhere) {
		t.Fatalf("active session: %v", err)
	}
	th, err := m.Continue(deskSession, true)
	if err != nil {
		t.Fatal(err)
	}
	if th.ProviderSession != deskSession || th.Cwd != cwd || th.Title != "Mac mini 存储空间检查" || th.Origin != "imported" || th.Live {
		t.Fatalf("thread = %+v", th)
	}
	again, err := m.Continue(deskSession, true)
	if err != nil || again.ID != th.ID {
		t.Fatalf("second continue = %v %v, want %s", again, err, th.ID)
	}

	v := until(t, m, th.ID, func(v *View) bool { return len(v.Events) > 0 })
	if got := kinds(v.Events); got != "notice,user,thinking,tool_call,tool_result,assistant,notice" {
		t.Fatalf("history = %s", got)
	}
	if !strings.Contains(dataOf(t, v.Events[0])["text"].(string), "Claude 桌面端") {
		t.Errorf("first note = %v", dataOf(t, v.Events[0]))
	}
	if v.Thread.LastText != "还剩 55%。" {
		t.Errorf("last text = %q", v.Thread.LastText)
	}

	// It is a rwc conversation now: no longer listed as an outside one.
	ss, _ := m.Sessions()
	for _, s := range ss {
		if s.ID == deskSession {
			t.Errorf("still listed: %+v", s)
		}
	}

	// The first message resumes the same Claude session in its folder.
	if _, err := m.Send(th.ID, "m1", "再看看内存"); err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	if got := p.expectUser(); got != "再看看内存" {
		t.Errorf("sent %q", got)
	}
	spec := l.launches()[0]
	if spec.Dir != cwd || !slices.Contains(spec.Args, "--resume") || !slices.Contains(spec.Args, deskSession) {
		t.Errorf("launch = %+v", spec)
	}
	// Claude may hand the resumed conversation a new id; it stays out of the
	// outside list either way.
	p.emit(map[string]any{"type": "system", "subtype": "init", "session_id": sessionID, "model": "m", "permissionMode": "default"})
	until(t, m, th.ID, func(v *View) bool { return v.Thread.ProviderSession == sessionID })
	ss, _ = m.Sessions()
	for _, s := range ss {
		if s.ID == deskSession {
			t.Errorf("listed again after a new session id: %+v", s)
		}
	}
}

func TestContinueNeedsTheFolder(t *testing.T) {
	m, _, projects := newHistoryManager(t)
	gone := filepath.Join(t.TempDir(), "gone")
	writeTranscript(t, projects, gone, termSession, time.Now().Add(-time.Hour),
		userRec("t1", "", gone, "cli", "hi", nil))
	var br *BadRequest
	if _, err := m.Continue(termSession, false); !errors.As(err, &br) {
		t.Fatalf("missing folder: %v", err)
	}
	if _, err := m.Continue("not-a-session", false); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("bad id: %v", err)
	}
}
