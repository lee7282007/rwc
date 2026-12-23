package database

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func addTestMemo(t *testing.T, db *DB, text, owner, assignee string) *model.Memo {
	t.Helper()
	m := &model.Memo{Text: text, OwnerUserID: owner, Assignee: assignee, CreatedBy: model.MemoOwnerAuthor}
	if err := db.CreateMemo(m); err != nil {
		t.Fatal(err)
	}
	return m
}

func memoStr(s string) *string { return &s }

func memoTexts(ms []*model.Memo) string {
	s := ""
	for i, m := range ms {
		if i > 0 {
			s += ","
		}
		s += m.Text
	}
	return s
}

func TestMemoLifecycle(t *testing.T) {
	db := burstDB(t)
	m := addTestMemo(t, db, "整理会议纪要", "u1", "")
	if m.ID == 0 || m.Status != model.MemoTodo {
		t.Fatalf("created = %+v", m)
	}

	got, err := db.UpdateMemo(m.ID, "u1", MemoChange{Status: memoStr(model.MemoDoing), ClaimedBy: memoStr("Mac mini · Claude Code")})
	if err != nil || got.Status != model.MemoDoing || got.ClaimedBy != "Mac mini · Claude Code" || got.DoneAt != nil {
		t.Fatalf("claimed = %+v, %v", got, err)
	}
	if _, err := db.AddMemoLog(m.ID, "u1", "Mac mini · Claude Code", "纪要已写进 docs/meeting.md"); err != nil {
		t.Fatal(err)
	}
	got, _ = db.UpdateMemo(m.ID, "u1", MemoChange{Status: memoStr(model.MemoDone)})
	if got.Status != model.MemoDone || got.DoneAt == nil || got.ClaimedBy != "Mac mini · Claude Code" {
		t.Errorf("done = %+v", got)
	}
	if got.LogCount != 1 || len(got.Logs) != 1 || got.Logs[0].Author != "Mac mini · Claude Code" {
		t.Errorf("logs = %d %+v", got.LogCount, got.Logs)
	}

	// Reopened: back to to-do, nobody on it, not done.
	got, _ = db.UpdateMemo(m.ID, "u1", MemoChange{Status: memoStr(model.MemoTodo)})
	if got.Status != model.MemoTodo || got.DoneAt != nil || got.ClaimedBy != "" {
		t.Errorf("reopened = %+v", got)
	}
}

func TestListMemosOrdersOpenFirstAndScopes(t *testing.T) {
	db := burstDB(t)
	a := addTestMemo(t, db, "a", "u1", "")
	addTestMemo(t, db, "b", "u1", "Mac mini · Claude Code")
	c := addTestMemo(t, db, "c", "u1", "")
	addTestMemo(t, db, "theirs", "u2", "")
	addTestMemo(t, db, "for codex", "u1", "Windows · Codex")
	db.UpdateMemo(a.ID, "u1", MemoChange{Status: memoStr(model.MemoDone)})
	db.UpdateMemo(c.ID, "u1", MemoChange{Status: memoStr(model.MemoDoing)})

	all, err := db.ListMemos(MemoFilter{Owner: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := memoTexts(all); got != "c,for codex,b,a" {
		t.Errorf("order = %s", got)
	}
	open, _ := db.ListMemos(MemoFilter{Owner: "u1", Statuses: []string{model.MemoTodo, model.MemoDoing}})
	if got := memoTexts(open); got != "c,for codex,b" {
		t.Errorf("open = %s", got)
	}
	// A host sees what is assigned to it and what is assigned to no one.
	mine, _ := db.ListMemos(MemoFilter{Owner: "u1", Assignee: "Mac mini"})
	if got := memoTexts(mine); got != "c,b,a" {
		t.Errorf("for Mac mini = %s", got)
	}
	if every, _ := db.ListMemos(MemoFilter{}); len(every) != 5 {
		t.Errorf("node owner sees %d", len(every))
	}
}

// Several tools reaching for the same item at once: exactly one gets it.
func TestClaimMemoGoesToOneAgentOnly(t *testing.T) {
	db := burstDB(t)
	m := addTestMemo(t, db, "整理照片", "u1", "")
	agents := []string{"Mac mini · Claude Code", "Windows · Claude Code", "Windows · Codex", "Mac mini · Codex"}
	errs := make(chan error, len(agents))
	var wg sync.WaitGroup
	for _, a := range agents {
		wg.Add(1)
		go func(a string) {
			defer wg.Done()
			_, err := db.ClaimMemo(m.ID, "u1", a)
			errs <- err
		}(a)
	}
	wg.Wait()
	close(errs)
	won, taken := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			won++
		case errors.Is(err, ErrMemoTaken):
			taken++
		default:
			t.Errorf("claim = %v", err)
		}
	}
	if won != 1 || taken != len(agents)-1 {
		t.Fatalf("won %d, taken %d", won, taken)
	}

	got, _ := db.GetMemo(m.ID, "u1")
	if got.Status != model.MemoDoing || got.ClaimedBy == "" {
		t.Fatalf("after = %+v", got)
	}
	// The one on it may take it again; the others are told who has it.
	if _, err := db.ClaimMemo(m.ID, "u1", got.ClaimedBy); err != nil {
		t.Errorf("again by %s = %v", got.ClaimedBy, err)
	}
	other := agents[0]
	if other == got.ClaimedBy {
		other = agents[1]
	}
	if cur, err := db.ClaimMemo(m.ID, "u1", other); !errors.Is(err, ErrMemoTaken) || cur.ClaimedBy != got.ClaimedBy {
		t.Errorf("by %s = %+v, %v", other, cur, err)
	}
	db.UpdateMemo(m.ID, "u1", MemoChange{Status: memoStr(model.MemoDone)})
	if _, err := db.ClaimMemo(m.ID, "u1", other); !errors.Is(err, ErrMemoDone) {
		t.Errorf("done = %v", err)
	}
	if _, err := db.ClaimMemo(m.ID, "u2", other); !errors.Is(err, ErrMemoNotFound) {
		t.Errorf("other account = %v", err)
	}
}

// An agent asks, the item waits on the owner; the owner's reply puts it back
// in progress with a reply to read, until the agent writes again.
func TestAskingTheOwnerWaitsForTheReply(t *testing.T) {
	db := burstDB(t)
	const mac = "Mac mini · Claude Code"
	m := addTestMemo(t, db, "导出会议纪要", "u1", mac)
	if _, err := db.AskMemoOwner(m.ID, "u1", mac, "导出成 Markdown 还是 Word？"); !errors.Is(err, ErrMemoNotYours) {
		t.Errorf("ask before claiming = %v", err)
	}
	db.ClaimMemo(m.ID, "u1", mac)
	if _, err := db.AskMemoOwner(m.ID, "u1", "Windows · Codex", "?"); !errors.Is(err, ErrMemoNotYours) {
		t.Errorf("ask by someone else = %v", err)
	}

	got, err := db.AskMemoOwner(m.ID, "u1", mac, "导出成 Markdown 还是 Word？")
	if err != nil || got.Status != model.MemoWaiting || got.Replied || len(got.Logs) != 1 || got.Logs[0].Author != mac {
		t.Fatalf("asked = %+v, %v", got, err)
	}
	open, _ := db.ListMemos(MemoFilter{Owner: "u1", Statuses: []string{model.MemoWaiting}})
	if len(open) != 1 {
		t.Errorf("waiting = %d", len(open))
	}

	db.AddMemoLog(m.ID, "u1", model.MemoOwnerAuthor, "Markdown")
	got, _ = db.GetMemo(m.ID, "u1")
	if got.Status != model.MemoDoing || !got.Replied || got.ClaimedBy != mac {
		t.Errorf("replied = %+v", got)
	}
	db.AddMemoLog(m.ID, "u1", mac, "好，导出成 Markdown")
	if got, _ = db.GetMemo(m.ID, "u1"); got.Replied {
		t.Errorf("still replied after the agent wrote: %+v", got)
	}
	// A note by the owner on an item nobody is on is not a reply to anyone.
	n := addTestMemo(t, db, "x", "u1", "")
	db.AddMemoLog(n.ID, "u1", model.MemoOwnerAuthor, "补充一句")
	if got, _ := db.GetMemo(n.ID, "u1"); got.Replied || got.Status != model.MemoTodo {
		t.Errorf("unclaimed = %+v", got)
	}
}

func TestWaitingItemsComeFirst(t *testing.T) {
	db := burstDB(t)
	const mac = "Mac mini · Claude Code"
	addTestMemo(t, db, "todo", "u1", "")
	doing := addTestMemo(t, db, "doing", "u1", "")
	ask := addTestMemo(t, db, "ask", "u1", "")
	db.ClaimMemo(doing.ID, "u1", mac)
	db.ClaimMemo(ask.ID, "u1", mac)
	db.AskMemoOwner(ask.ID, "u1", mac, "?")
	all, _ := db.ListMemos(MemoFilter{Owner: "u1"})
	if got := memoTexts(all); got != "ask,doing,todo" {
		t.Errorf("order = %s", got)
	}
}

func TestMemoWorkersAreSeenPerAccount(t *testing.T) {
	db := burstDB(t)
	if ws, err := db.ListMemoWorkers("u1"); err != nil || len(ws) != 0 {
		t.Fatalf("empty = %v %v", ws, err)
	}
	db.TouchMemoWorker("u1", "Windows · Codex")
	time.Sleep(5 * time.Millisecond)
	db.TouchMemoWorker("u1", "Mac mini · Claude Code")
	db.TouchMemoWorker("u2", "Theirs · Codex")
	time.Sleep(5 * time.Millisecond)
	db.TouchMemoWorker("u1", "Windows · Codex") // seen again: now the latest

	ws, _ := db.ListMemoWorkers("u1")
	if len(ws) != 2 || ws[0].Name != "Windows · Codex" || ws[1].Name != "Mac mini · Claude Code" {
		t.Fatalf("u1 = %+v", ws)
	}
	if ws[0].LastSeen.IsZero() || !ws[0].LastSeen.After(ws[1].LastSeen) {
		t.Errorf("times = %+v", ws)
	}
	if every, _ := db.ListMemoWorkers(""); len(every) != 3 {
		t.Errorf("node owner sees %d", len(every))
	}
}

// A done item sent back goes to whoever did it, with the reason as a reply
// to read; one nobody took goes back to do. Looked over, it stays put away
// only while done.
func TestReopenAndAcceptADoneItem(t *testing.T) {
	db := burstDB(t)
	const mac = "Mac mini · Claude Code"
	m := addTestMemo(t, db, "导出会议纪要", "u1", "")
	if _, err := db.ReopenMemo(m.ID, "u1", "why"); !errors.Is(err, ErrMemoNotDone) {
		t.Errorf("reopen an open item = %v", err)
	}
	if _, err := db.AcceptMemo(m.ID, "u1"); !errors.Is(err, ErrMemoNotDone) {
		t.Errorf("accept an open item = %v", err)
	}
	db.ClaimMemo(m.ID, "u1", mac)
	db.AddMemoLog(m.ID, "u1", mac, "导出到 ~/notes/")
	db.UpdateMemo(m.ID, "u1", MemoChange{Status: memoStr(model.MemoDone)})

	got, err := db.ReopenMemo(m.ID, "u1", "少了一场")
	if err != nil || got.Status != model.MemoDoing || got.ClaimedBy != mac || !got.Replied || got.DoneAt != nil {
		t.Fatalf("reopened = %+v, %v", got, err)
	}
	if got.LastLog == nil || got.LastLog.Author != model.MemoOwnerAuthor || got.LastLog.Text != "没做好，重开：少了一场" {
		t.Errorf("last note = %+v", got.LastLog)
	}
	// Its tool takes it up again where it left off.
	if _, err := db.ClaimMemo(m.ID, "u1", mac); err != nil {
		t.Errorf("claim again = %v", err)
	}

	db.UpdateMemo(m.ID, "u1", MemoChange{Status: memoStr(model.MemoDone)})
	if got, err = db.AcceptMemo(m.ID, "u1"); err != nil || got.AcceptedAt == nil {
		t.Fatalf("accepted = %+v, %v", got, err)
	}
	if got, _ = db.UpdateMemo(m.ID, "u1", MemoChange{Text: memoStr("导出 11 月会议纪要")}); got.AcceptedAt == nil {
		t.Errorf("an edit unaccepted it: %+v", got)
	}
	if got, _ = db.UpdateMemo(m.ID, "u1", MemoChange{Status: memoStr(model.MemoTodo)}); got.AcceptedAt != nil {
		t.Errorf("open again but still accepted: %+v", got)
	}

	nobody := addTestMemo(t, db, "买电池", "u1", "")
	db.UpdateMemo(nobody.ID, "u1", MemoChange{Status: memoStr(model.MemoDone)})
	if got, _ := db.ReopenMemo(nobody.ID, "u1", "没买到"); got.Status != model.MemoTodo || got.Replied {
		t.Errorf("reopened, nobody on it = %+v", got)
	}
	if _, err := db.ReopenMemo(nobody.ID, "u2", "x"); !errors.Is(err, ErrMemoNotFound) {
		t.Errorf("other account = %v", err)
	}
}

// One tool's items: the ones it took and the ones given to it by name.
func TestListMemosOfOneWorker(t *testing.T) {
	db := burstDB(t)
	const mac, win = "Mac mini · Claude Code", "Windows · Codex"
	took := addTestMemo(t, db, "took", "u1", "")
	db.ClaimMemo(took.ID, "u1", mac)
	addTestMemo(t, db, "given", "u1", mac)
	addTestMemo(t, db, "host only", "u1", "Mac mini")
	stolen := addTestMemo(t, db, "given, taken by another", "u1", mac)
	db.ClaimMemo(stolen.ID, "u1", win)
	addTestMemo(t, db, "anyone", "u1", "")

	got, err := db.ListMemos(MemoFilter{Owner: "u1", Worker: mac})
	if err != nil {
		t.Fatal(err)
	}
	if s := memoTexts(got); s != "took,given" {
		t.Errorf("mac's = %s", s)
	}
	if err := db.FillMemoLogs(got); err != nil {
		t.Fatal(err)
	}
	if got[0].LastLog != nil || len(got[0].Logs) != 0 {
		t.Errorf("no notes yet: %+v", got[0])
	}
}

func TestMemoOfAnotherAccountIsNotFound(t *testing.T) {
	db := burstDB(t)
	m := addTestMemo(t, db, "x", "u1", "")
	if _, err := db.GetMemo(m.ID, "u2"); !errors.Is(err, ErrMemoNotFound) {
		t.Errorf("get = %v", err)
	}
	if _, err := db.UpdateMemo(m.ID, "u2", MemoChange{Text: memoStr("y")}); !errors.Is(err, ErrMemoNotFound) {
		t.Errorf("update = %v", err)
	}
	if _, err := db.AddMemoLog(m.ID, "u2", "me", "hi"); !errors.Is(err, ErrMemoNotFound) {
		t.Errorf("log = %v", err)
	}
	if err := db.DeleteMemo(m.ID, "u2"); !errors.Is(err, ErrMemoNotFound) {
		t.Errorf("delete = %v", err)
	}
}

func TestDeleteMemoTakesItsLogs(t *testing.T) {
	db := burstDB(t)
	m := addTestMemo(t, db, "x", "u1", "")
	db.AddMemoLog(m.ID, "u1", "me", "note")
	if err := db.DeleteMemo(m.ID, "u1"); err != nil {
		t.Fatal(err)
	}
	var n int
	db.conn.QueryRow(`SELECT COUNT(*) FROM memo_logs WHERE memo_id = ?`, m.ID).Scan(&n)
	if n != 0 {
		t.Errorf("%d logs left", n)
	}
	if _, err := db.GetMemo(m.ID, ""); !errors.Is(err, ErrMemoNotFound) {
		t.Errorf("get after delete = %v", err)
	}
}
