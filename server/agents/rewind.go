package agents

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/lee7282007/rwc/server/checkpoint"
	"github.com/lee7282007/rwc/server/model"
)

// RewindRequest goes back to checkpoint CP: the files, the conversation,
// or both.
type RewindRequest struct {
	CommandID    string `json:"command_id"`
	CP           int    `json:"cp"`
	Files        bool   `json:"files"`
	Conversation bool   `json:"conversation"`
}

func busy(status string) bool {
	return status == StatusStarting || status == StatusRunning || status == StatusWaiting
}

// legacyRefusal is why a conversation cannot go back to a checkpoint 0
// taken in the middle of it.
const legacyRefusal = "这个检查点是在对话中途开始记的，只能退文件"

// halfDone is a put-back that failed and could not be undone either: the
// folder is half way. Ref keeps how it was before, to recover it by hand.
// The project is still handed back as usual (endTurnAs): the 主节点 does
// not take its files from this host, only its memory and the lease.
type halfDone struct {
	err, back error
	ref       string
}

func (h *halfDone) Error() string {
	return fmt.Sprintf("%v；改回原样也没成功：%v。文件夹现在只改了一半，改之前的样子存在检查点仓库（%s）的 %s 里",
		h.err, h.back, checkpoint.Dir, h.ref)
}

// applyOrRevert turns the folder from snapshot from into snapshot to; if
// that fails, it puts it back to from. The putting back has a time of its
// own: when the first try ran out of time, ctx has too. When both fail it
// is a *halfDone naming ref.
func applyOrRevert(ctx context.Context, apply func(ctx context.Context, from, to string) error, from, to, ref string) error {
	err := apply(ctx, from, to)
	if err == nil {
		return nil
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkpointTimeout)
	defer cancel()
	if back := apply(rctx, to, from); back != nil {
		return &halfDone{err: err, back: back, ref: ref}
	}
	return err
}

// turnLabel names the moment a checkpoint keeps: "对话开始前",
// "第 3 轮结束时".
func turnLabel(turn int) string {
	if turn == 0 {
		return "对话开始前"
	}
	return fmt.Sprintf("第 %d 轮结束时", turn)
}

// Rewind takes conversation id back to checkpoint req.CP. Its files are
// put back as they were then, a snapshot of them as they are now kept for
// UndoRewind; its conversation goes on from there in a session of its
// own, what came after folded away. It holds the conversation's gate from
// reading the timeline to the end, so it sees the last turn's checkpoint.
// If the old process will not go, nothing is changed. The same CommandID
// again changes nothing.
func (m *Manager) Rewind(id string, req RewindRequest) (*model.AgentThread, error) {
	if !req.Files && !req.Conversation {
		return nil, bad("要选退文件、退对话，还是两个都退")
	}
	if !m.checkpoints {
		return nil, bad("这台电脑没有打开检查点")
	}
	l := m.lock(id)
	l.Lock()
	defer l.Unlock()
	t, err := m.store.GetAgentThread(id)
	if err != nil {
		return nil, err
	}
	if busy(t.Status) {
		return nil, bad("这个对话正在运行，先停止再退回")
	}
	if req.Conversation {
		// Refused before the process is stopped; checked again under the gate.
		if tl, err := m.readTimeline(id); err == nil {
			if c, ok := tl.cp(req.CP); ok && c.Legacy {
				return nil, bad(legacyRefusal)
			}
		}
	}
	if req.Conversation {
		// First of all, before the folder is pulled, the command claimed or
		// any file touched: a process that will not go leaves everything as
		// it was, and its own end-of-turn push cannot take the place of
		// this rewind's. A message sent right after finds no process in
		// its way.
		if t, err = m.stopAndWait(id, t); err != nil {
			return nil, err
		}
	}
	// The folder is pulled first when files go back, then the gate is held
	// from reading the timeline to the end: a turn that has just ended is
	// either wholly in it (checkpoint and all) or not yet idle.
	if req.Files {
		key := "rewind:" + id // its own, not a turn's
		if err := m.beginTurnAs(t, key); err != nil {
			return nil, err
		}
		defer m.endTurnAs(id, key)
	}
	g := m.gate(id)
	g.Lock()
	defer g.Unlock()
	t, err = m.store.GetAgentThread(id)
	if err != nil {
		return nil, err
	}
	if busy(t.Status) {
		return nil, bad("这个对话正在运行，先停止再退回")
	}
	tl, err := m.readTimeline(id)
	if err != nil {
		return nil, err
	}
	target, ok := tl.cp(req.CP)
	if !ok {
		return nil, bad("没有这个检查点，或者它已经被退掉了")
	}
	if req.Conversation && target.Legacy {
		return nil, bad(legacyRefusal)
	}
	if req.Files {
		if other := m.otherTurnIn(t); other != "" {
			return nil, bad("「%s」正在这个项目里运行，现在不能退文件，只能退对话", other)
		}
	}
	fresh, err := m.store.ClaimAgentCommand(req.CommandID, id)
	if err != nil {
		return nil, err
	}
	if !fresh {
		return m.Thread(id)
	}

	d := rewindData{ToCP: req.CP, Files: req.Files, Conversation: req.Conversation, UndoCP: -1}
	if req.Files {
		undo, err := m.restoreFilesLocked(t, target.Commit)
		if err != nil {
			why := err.Error()
			_, _ = m.apply(id, func(*model.AgentThread) []model.AgentEvent {
				return []model.AgentEvent{ev(model.AgentEvError, "", map[string]any{"text": "没能退回文件：" + why})}
			})
			return nil, err
		}
		d.UndoCP = undo
	}
	if req.Conversation {
		d.PrevSession, d.PrevResumeAt = t.ProviderSession, t.ResumeAt
		d.HiddenFrom, d.HiddenTo = target.Seq+1, t.LastSeq
	}
	label := turnLabel(target.Turn)
	return m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
		if req.Conversation {
			// The session the checkpoint's message is in: after a fork it
			// is no longer the conversation's session now.
			if target.Session != "" {
				t.ProviderSession = target.Session
			}
			if target.MessageUUID == "" || t.ProviderSession == "" {
				t.ProviderSession, t.ResumeAt = "", ""
			} else {
				t.ResumeAt = target.MessageUUID
			}
		}
		switch {
		case req.Files && req.Conversation:
			t.NextNote = ""
		case req.Files:
			t.NextNote = "（文件已退回到" + label + "的状态，这之后的改动都撤掉了。）"
		default:
			t.NextNote = "（对话退回到了" + label + "，但这之后对文件的改动还在。）"
		}
		return []model.AgentEvent{ev(model.AgentEvRewind, "", d)}
	})
}

// otherTurnIn is the title of another conversation running in t's folder
// now; "" when there is none.
func (m *Manager) otherTurnIn(t *model.AgentThread) string {
	m.mu.Lock()
	ids := make([]string, 0, len(m.runs))
	for id := range m.runs {
		if id != t.ID {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	dir := filepath.Clean(t.Cwd)
	for _, id := range ids {
		o, err := m.store.GetAgentThread(id)
		if err == nil && filepath.Clean(o.Cwd) == dir && busy(o.Status) {
			if o.Title == "" {
				return "另一个对话"
			}
			return o.Title
		}
	}
	return ""
}

// restoreFilesLocked puts t's folder back as snapshot target has it. The
// caller has pulled the folder from the 主节点 (beginTurn, pushed back
// by endTurn after) and holds the conversation's gate. What it was before
// is kept as undo checkpoint undoCP; a restore that fails half way is put
// back to it.
func (m *Manager) restoreFilesLocked(t *model.AgentThread, target string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), checkpointTimeout)
	defer cancel()
	repo, err := m.openCheckpoints(t.Cwd)
	if err != nil {
		return -1, err
	}
	before, err := repo.Snapshot(ctx, "")
	if err != nil {
		return -1, err
	}
	refs, err := repo.Refs(ctx, "refs/rwc/"+t.ID+"/undo/")
	if err != nil {
		return -1, err
	}
	k, _ := maxRefNum(refs)
	k++
	if err := repo.SetRef(ctx, undoRef(t.ID, k), before.Commit); err != nil {
		return -1, err
	}
	apply := func(ctx context.Context, from, to string) error { return m.applyTo(ctx, repo, from, to) }
	if err := applyOrRevert(ctx, apply, before.Commit, target, undoRef(t.ID, k)); err != nil {
		return -1, err
	}
	if err := repo.SetRef(ctx, baseRef(t.ID), target); err != nil {
		return -1, err
	}
	return k, nil
}

// stopWaitFor is how long to wait for a stopped process to leave: the kill
// comes at 3s, and the run may then wait up to 2s for its stderr.
func (m *Manager) stopWaitFor() time.Duration {
	if m.stopWait > 0 {
		return m.stopWait
	}
	return 8 * time.Second
}

// stopAndWait stops conversation id's process and waits for it to go, then
// re-reads the thread. If it will not go, it is an error and nothing has
// been changed. The caller holds the conversation's lock.
func (m *Manager) stopAndWait(id string, t *model.AgentThread) (*model.AgentThread, error) {
	r := m.run(id)
	if r == nil {
		return t, nil
	}
	r.stop(3 * time.Second)
	if !m.waitGone(id, r, m.stopWaitFor()) {
		return nil, errors.New("上一个进程还没退出，请稍后再试")
	}
	return m.store.GetAgentThread(id)
}

// undoable is why the rewind at seq cannot be taken back, or "".
func (tl *timeline) undoable(seq int64) string {
	if _, ok := tl.rewinds[seq]; !ok {
		return "没有这次退回"
	}
	if tl.undone[seq] {
		return "这次退回已经撤销过了"
	}
	if tl.userAfter(seq) {
		return "退回之后又聊过了，不能再撤销"
	}
	for s := range tl.rewinds {
		if s > seq && !tl.undone[s] {
			return "后面还有一次退回没撤销，先撤销那一次"
		}
	}
	return ""
}

// UndoRewind takes back the rewind at seq: the files as they were before
// it, the conversation's session as it was. Only once, and only while
// nothing was said since. It follows Rewind's order: the old process goes
// first, the folder is pulled under a registration of its own, the gate is
// held from reading the timeline to the end, and the command is claimed
// only after everything that can refuse or time out.
func (m *Manager) UndoRewind(id string, seq int64, commandID string) (*model.AgentThread, error) {
	l := m.lock(id)
	l.Lock()
	defer l.Unlock()
	t, err := m.store.GetAgentThread(id)
	if err != nil {
		return nil, err
	}
	if busy(t.Status) {
		return nil, bad("这个对话正在运行，先停止再撤销")
	}
	tl, err := m.readTimeline(id)
	if err != nil {
		return nil, err
	}
	if why := tl.undoable(seq); why != "" {
		return nil, bad("%s", why)
	}
	d := tl.rewinds[seq]
	if d.Conversation {
		if t, err = m.stopAndWait(id, t); err != nil {
			return nil, err
		}
	}
	if d.Files {
		key := "rewind:" + id
		if err := m.beginTurnAs(t, key); err != nil {
			return nil, err
		}
		defer m.endTurnAs(id, key)
	}
	g := m.gate(id)
	g.Lock()
	defer g.Unlock()
	if t, err = m.store.GetAgentThread(id); err != nil {
		return nil, err
	}
	if busy(t.Status) {
		return nil, bad("这个对话正在运行，先停止再撤销")
	}
	if tl, err = m.readTimeline(id); err != nil {
		return nil, err
	}
	if why := tl.undoable(seq); why != "" {
		return nil, bad("%s", why)
	}
	if d.Files {
		if other := m.otherTurnIn(t); other != "" {
			return nil, bad("「%s」正在这个项目里运行，现在不能撤销", other)
		}
	}
	fresh, err := m.store.ClaimAgentCommand(commandID, id)
	if err != nil {
		return nil, err
	}
	if !fresh {
		return m.Thread(id)
	}
	if d.Files && d.UndoCP >= 0 {
		if err := m.putBackLocked(t, undoRef(id, d.UndoCP)); err != nil {
			why := err.Error()
			_, _ = m.apply(id, func(*model.AgentThread) []model.AgentEvent {
				return []model.AgentEvent{ev(model.AgentEvError, "", map[string]any{"text": "没能撤销：" + why})}
			})
			return nil, err
		}
	}
	return m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
		if d.Conversation {
			t.ProviderSession, t.ResumeAt = d.PrevSession, d.PrevResumeAt
		}
		t.NextNote = ""
		return []model.AgentEvent{ev(model.AgentEvRewindUndone, "", map[string]any{"seq": seq})}
	})
}

// putBackLocked puts t's folder back as snapshot ref points at, the way
// restoreFilesLocked does, without keeping another undo. The caller holds
// the gate and a sync registration (beginTurnAs).
func (m *Manager) putBackLocked(t *model.AgentThread, ref string) error {
	ctx, cancel := context.WithTimeout(context.Background(), checkpointTimeout)
	defer cancel()
	repo, err := m.openCheckpoints(t.Cwd)
	if err != nil {
		return err
	}
	target, err := repo.Ref(ctx, ref)
	if err != nil {
		return err
	}
	if target == "" {
		return fmt.Errorf("找不到退回前的快照")
	}
	now, err := repo.Snapshot(ctx, "")
	if err != nil {
		return err
	}
	// Kept under a ref, so a put-back that is left half way can be
	// recovered by hand.
	keep := fmt.Sprintf("refs/rwc/%s/before-undo/%d", t.ID, time.Now().UnixNano())
	if err := repo.SetRef(ctx, keep, now.Commit); err != nil {
		return err
	}
	apply := func(ctx context.Context, from, to string) error { return m.applyTo(ctx, repo, from, to) }
	if err := applyOrRevert(ctx, apply, now.Commit, target, keep); err != nil {
		return err
	}
	return repo.SetRef(ctx, baseRef(t.ID), target)
}
