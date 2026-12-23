package database

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func TestAgentThreadKeepsResumePointAndNote(t *testing.T) {
	db := openTestDB(t)
	now := time.Now().UTC()
	th := &model.AgentThread{ID: "t1", Provider: "claude", Cwd: "/p", Status: "idle", Mode: "auto",
		Pending: []model.AgentPending{}, CreatedAt: now, UpdatedAt: now}
	if _, _, err := db.CreateAgentThread(th, ""); err != nil {
		t.Fatal(err)
	}
	th.ResumeAt = "uuid-3"
	th.NextNote = "（文件已退回）"
	if _, err := db.AppendAgentEvents(th, []model.AgentEvent{{Kind: model.AgentEvRewind}}); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetAgentThread("t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ResumeAt != "uuid-3" || got.NextNote != "（文件已退回）" {
		t.Fatalf("thread = %+v", got)
	}
}

func TestAgentThreadColumnsAreAddedToAnOldTable(t *testing.T) {
	db := openTestDB(t)
	if _, err := db.conn.Exec(`ALTER TABLE agent_threads DROP COLUMN resume_at`); err != nil {
		t.Fatal(err)
	}
	if err := db.migrateAgents(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.conn.Exec(`UPDATE agent_threads SET resume_at = '' WHERE 0`); err != nil {
		t.Fatalf("resume_at not back: %v", err)
	}
}
