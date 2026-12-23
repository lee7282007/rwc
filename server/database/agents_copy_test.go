package database

import (
	"path/filepath"
	"testing"
)

// 电脑上的 AI moves to a database of its own (step 4): the conversations,
// their timelines and the Claude login come along once, and rwc.db
// keeps its copy.
func TestTheAIsTablesMoveToTheirOwnDatabaseOnce(t *testing.T) {
	core, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	for _, q := range []string{
		`INSERT INTO agent_threads (id, provider, cwd, title, status, mode, created_at, updated_at) VALUES ('t1', 'claude', '/tmp/p', '整理录音', 'stopped', 'auto', 1, 2)`,
		`INSERT INTO agent_events (thread_id, seq, kind, data, at) VALUES ('t1', 1, 'message', '{"text":"hi"}', 1)`,
		`INSERT INTO agent_commands (id, thread_id, at) VALUES ('c1', 't1', 1)`,
	} {
		if _, err := core.conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := core.SetAgentSetting("claude_oauth_token", "tok"); err != nil {
		t.Fatal(err)
	}

	ai, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ai.Close()
	n, err := ai.CopyAgentsFrom(core.Path())
	if err != nil || n != 1 {
		t.Fatalf("copied %d, %v", n, err)
	}
	th, err := ai.GetAgentThread("t1")
	if err != nil || th.Title != "整理录音" {
		t.Fatalf("thread %+v, %v", th, err)
	}
	if evs, err := ai.AgentEvents("t1", 0, 10); err != nil || len(evs) != 1 {
		t.Fatalf("events %v, %v", evs, err)
	}
	if v, _ := ai.AgentSetting("claude_oauth_token"); v != "tok" {
		t.Fatalf("login %q", v)
	}
	if ok, err := ai.ClaimAgentCommand("c1", "t1"); err != nil || ok {
		t.Fatalf("a command carried out before was carried out again: %v %v", ok, err)
	}

	// Once: a conversation started since is not copied over, nor duplicated.
	core.conn.Exec(`INSERT INTO agent_threads (id, provider, cwd, status, mode, created_at, updated_at) VALUES ('t2', 'claude', '/tmp/p', 'stopped', 'auto', 3, 4)`)
	if n, err := ai.CopyAgentsFrom(core.Path()); err != nil || n != 0 {
		t.Fatalf("second copy %d, %v", n, err)
	}
	if _, err := ai.GetAgentThread("t2"); err == nil {
		t.Fatal("copied a second time")
	}
	// rwc.db keeps its own.
	if _, err := core.GetAgentThread("t1"); err != nil {
		t.Fatalf("the old copy went: %v", err)
	}
}

func TestANewComputerHasNothingToMove(t *testing.T) {
	ai, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ai.Close()
	if n, err := ai.CopyAgentsFrom(filepath.Join(t.TempDir(), "rwc.db")); err != nil || n != 0 {
		t.Fatalf("copied %d, %v", n, err)
	}
	if v, _ := ai.AgentSetting(agentsCopiedKey); v != "none" {
		t.Fatalf("mark %q", v)
	}
}
