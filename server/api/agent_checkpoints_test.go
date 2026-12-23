package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/agents"
)

func TestCheckpointRoutes(t *testing.T) {
	r, m := newAgentsNodeWith(t, "owner-1", agents.Options{Checkpoints: true})
	if err := m.SetOperateEnabled(true); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := agentReq(t, r, localApp, http.MethodPost, "/api/agents/threads",
		map[string]any{"command_id": "c1", "cwd": dir, "text": "hi"})
	if w.Code != http.StatusOK {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var th map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &th)
	base := "/api/agents/threads/" + th["id"].(string)

	w = agentReq(t, r, bearer, http.MethodGet, base+"/checkpoints", nil)
	var list struct {
		Checkpoints []agents.CheckpointInfo `json:"checkpoints"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if w.Code != http.StatusOK || len(list.Checkpoints) != 1 || list.Checkpoints[0].CP != 0 {
		t.Fatalf("checkpoints: %d %s", w.Code, w.Body)
	}

	// Something the turn wrote; quietClaude never ends its turn, so stop it.
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if w := agentReq(t, r, localApp, http.MethodPost, base+"/stop", nil); w.Code != http.StatusOK {
		t.Fatalf("stop: %d %s", w.Code, w.Body)
	}
	// The process ends a moment after stop answers.
	deadline := time.Now().Add(3 * time.Second)
	for {
		cur, err := m.Thread(th["id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		if cur.Status == agents.StatusStopped {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never stopped: %s", cur.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}

	w = agentReq(t, r, bearer, http.MethodGet, base+"/checkpoints/0/diff?against=current", nil)
	var d agents.CheckpointDiff
	_ = json.Unmarshal(w.Body.Bytes(), &d)
	if w.Code != http.StatusOK || len(d.Files) != 1 || d.Files[0].Path != "b.txt" {
		t.Fatalf("diff: %d %s", w.Code, w.Body)
	}

	// Phone control off: the rewind is refused, looking is not.
	if err := m.SetOperateEnabled(false); err != nil {
		t.Fatal(err)
	}
	rewind := map[string]any{"command_id": "r1", "cp": 0, "files": true}
	if w := agentReq(t, r, bearer, http.MethodPost, base+"/rewind", rewind); w.Code == http.StatusOK {
		t.Fatalf("rewind without phone control: %d", w.Code)
	}
	if w := agentReq(t, r, bearer, http.MethodGet, base+"/checkpoints", nil); w.Code != http.StatusOK {
		t.Fatalf("looking needs phone control: %d", w.Code)
	}
	if err := m.SetOperateEnabled(true); err != nil {
		t.Fatal(err)
	}

	noID := map[string]any{"cp": 0, "files": true}
	if w := agentReq(t, r, bearer, http.MethodPost, base+"/rewind", noID); w.Code != http.StatusBadRequest {
		t.Fatalf("rewind without a command id: %d %s", w.Code, w.Body)
	}
	if w := agentReq(t, r, bearer, http.MethodPost, base+"/rewind", rewind); w.Code != http.StatusOK {
		t.Fatalf("rewind: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("b.txt still there: %v", err)
	}

	w = agentReq(t, r, bearer, http.MethodGet, base+"?after=0", nil)
	var view struct {
		Events []struct {
			Seq  int64  `json:"seq"`
			Kind string `json:"kind"`
		} `json:"events"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &view)
	var seq int64
	for _, e := range view.Events {
		if e.Kind == "rewind" {
			seq = e.Seq
		}
	}
	undo := base + "/rewind/" + itoa(seq) + "/undo"
	if w := agentReq(t, r, bearer, http.MethodPost, undo, map[string]any{}); w.Code != http.StatusBadRequest {
		t.Fatalf("undo without a command id: %d %s", w.Code, w.Body)
	}
	if w := agentReq(t, r, bearer, http.MethodPost, undo, map[string]any{"command_id": "u1"}); w.Code != http.StatusOK {
		t.Fatalf("undo: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatalf("b.txt not back: %v", err)
	}
	if w := agentReq(t, r, bearer, http.MethodPost, base+"/rewind/abc/undo", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("undo of seq abc: %d", w.Code)
	}
}
