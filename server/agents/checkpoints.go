package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/checkpoint"
	"github.com/lee7282007/rwc/server/model"
)

// checkpointTimeout bounds one snapshot or one rewind of a folder.
const checkpointTimeout = 60 * time.Second

// tooBigNote is told once a folder's checkpoint took longer than that: a
// slow or stalled drive as much as a large project.
const tooBigNote = "存检查点超过了 60 秒，这次运行里先不给这个项目存检查点（盘慢或项目太大都可能）"

func (m *Manager) cpTimeoutFor() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cpTimeout > 0 {
		return m.cpTimeout
	}
	return checkpointTimeout
}

// apply puts repo's folder back from snapshot from to snapshot to.
func (m *Manager) applyTo(ctx context.Context, repo *checkpoint.Repo, from, to string) error {
	if m.applyFiles != nil {
		return m.applyFiles(ctx, repo, from, to)
	}
	return repo.Apply(ctx, from, to)
}

func cpRef(thread string, k int) string   { return fmt.Sprintf("refs/rwc/%s/cp/%d", thread, k) }
func undoRef(thread string, k int) string { return fmt.Sprintf("refs/rwc/%s/undo/%d", thread, k) }

// baseRef is the snapshot the folder is in now as far as the conversation
// knows: its last checkpoint, or what a rewind put back. A turn's changes
// are counted from it.
func baseRef(thread string) string { return "refs/rwc/" + thread + "/base" }

// cpData is a checkpoint event's data.
type cpData struct {
	CP           int      `json:"cp"`
	Commit       string   `json:"commit"`
	From         string   `json:"from,omitempty"`
	MessageUUID  string   `json:"message_uuid,omitempty"`
	Files        int      `json:"files"`
	Added        int      `json:"added"`
	Removed      int      `json:"removed"`
	SkippedLarge []string `json:"skipped_large,omitempty"`
	// Session is the conversation's session when it was taken (after the
	// turn, for a turn's): MessageUUID is a message of that session.
	Session string `json:"session,omitempty"`
	// Legacy: checkpoint 0 taken in the middle of a conversation older than
	// checkpoints. The conversation before it has none to go back to, so
	// only the files can be rewound to it.
	Legacy bool `json:"legacy,omitempty"`
}

// gate is held while a conversation's folder is snapshotted or rewound, and
// a message waits for it: the next turn never starts while the last one is
// still being stored.
func (m *Manager) gate(id string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	g := m.gates[id]
	if g == nil {
		g = &sync.Mutex{}
		m.gates[id] = g
	}
	return g
}

// maxRefNum is the highest number among refs ending in /<n>, with its
// commit; -1 when there is none.
func maxRefNum(refs map[string]string) (int, string) {
	best, commit := -1, ""
	for name, sha := range refs {
		if k, err := strconv.Atoi(path.Base(name)); err == nil && k > best {
			best, commit = k, sha
		}
	}
	return best, commit
}

// checkpointLocked snapshots conversation id's folder as its next
// checkpoint and puts it on the timeline. first takes checkpoint 0 only,
// and only when there is none yet; a turn's checkpoint is never number 0,
// even when checkpoint 0 could not be taken. uuid is the tool's last
// message of the turn. The caller holds gate(id). A failure is told, never
// returned: the conversation goes on without this checkpoint. A folder
// where one took longer than the timeout gets none for the rest of this
// run.
func (m *Manager) checkpointLocked(id string, first bool, uuid string) {
	if !m.checkpoints {
		return
	}
	t, err := m.store.GetAgentThread(id)
	if err != nil {
		return
	}
	dir := filepath.Clean(t.Cwd)
	tell := func(text string) {
		m.mu.Lock()
		told := m.cpWarned[id]
		m.cpWarned[id] = true
		m.mu.Unlock()
		if told {
			return
		}
		_, _ = m.apply(id, func(*model.AgentThread) []model.AgentEvent {
			return []model.AgentEvent{ev(model.AgentEvNotice, "", map[string]any{"text": text})}
		})
	}
	m.mu.Lock()
	tooBig := m.cpTooBig[dir]
	m.mu.Unlock()
	if tooBig {
		tell(tooBigNote)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), m.cpTimeoutFor())
	defer cancel()
	fail := func(err error) {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			m.mu.Lock()
			m.cpTooBig[dir] = true
			m.mu.Unlock()
			tell(tooBigNote)
			return
		}
		what := "这一轮没能存检查点："
		if first {
			what = "没能存开始前的检查点："
		}
		tell(what + err.Error())
	}
	repo, err := m.openCheckpoints(t.Cwd)
	if err != nil {
		fail(err)
		return
	}
	refs, err := repo.Refs(ctx, "refs/rwc/"+id+"/cp/")
	if err != nil {
		fail(err)
		return
	}
	k, last := maxRefNum(refs)
	if first && k >= 0 {
		return
	}
	base, err := repo.Ref(ctx, baseRef(id))
	if err != nil {
		fail(err)
		return
	}
	if base == "" {
		base = last
	}
	snap, err := repo.Snapshot(ctx, base)
	if err != nil {
		fail(err)
		return
	}
	d := cpData{CP: k + 1, Commit: snap.Commit, From: base, MessageUUID: uuid, SkippedLarge: snap.SkippedLarge,
		Session: t.ProviderSession, Legacy: first && t.ProviderSession != ""}
	if !first && d.CP == 0 {
		d.CP = 1 // checkpoint 0 is the folder before the conversation; that one is lost
	}
	if base != "" {
		changes, err := repo.Diff(ctx, base, snap.Commit)
		if err != nil {
			fail(err)
			return
		}
		d.Files = len(changes)
		for _, c := range changes {
			d.Added += c.Added
			d.Removed += c.Removed
		}
	}
	if err := repo.SetRef(ctx, cpRef(id, d.CP), snap.Commit); err != nil {
		fail(err)
		return
	}
	if err := repo.SetRef(ctx, baseRef(id), snap.Commit); err != nil {
		fail(err)
		return
	}
	m.mu.Lock()
	delete(m.cpWarned, id)
	m.mu.Unlock()
	_, _ = m.apply(id, func(*model.AgentThread) []model.AgentEvent {
		return []model.AgentEvent{ev(model.AgentEvCheckpoint, "", d)}
	})
}

// maxPatch is the biggest one file's diff that is sent; a bigger one only
// gets its line counts.
const maxPatch = 64 << 10

// rewindData is a rewind event's data.
type rewindData struct {
	ToCP         int    `json:"to_cp"`
	Files        bool   `json:"files"`
	Conversation bool   `json:"conversation"`
	UndoCP       int    `json:"undo_cp"` // -1 when the files were not rewound
	PrevSession  string `json:"prev_session,omitempty"`
	PrevResumeAt string `json:"prev_resume_at,omitempty"`
	// HiddenFrom..HiddenTo are the entries the conversation's rewind left
	// out; none for files alone.
	HiddenFrom int64 `json:"hidden_from,omitempty"`
	HiddenTo   int64 `json:"hidden_to,omitempty"`
}

// cpEntry is a checkpoint as the timeline has it.
type cpEntry struct {
	Seq    int64
	At     time.Time
	Turn   int  // the turn it ends among those still shown; 0 for the start
	Hidden bool // in a part of the conversation a rewind left out
	cpData
}

// timeline is what a conversation's entries say about its checkpoints.
type timeline struct {
	cps     []cpEntry
	rewinds map[int64]rewindData
	undone  map[int64]bool
	users   []int64 // seqs of the owner's messages
}

func (m *Manager) readTimeline(id string) (*timeline, error) {
	tl := &timeline{rewinds: map[int64]rewindData{}, undone: map[int64]bool{}}
	var after int64
	for {
		evs, err := m.store.AgentEvents(id, after, 1000)
		if err != nil {
			return nil, err
		}
		for _, e := range evs {
			switch e.Kind {
			case model.AgentEvCheckpoint:
				var d cpData
				if json.Unmarshal(e.Data, &d) == nil {
					tl.cps = append(tl.cps, cpEntry{Seq: e.Seq, At: e.At, cpData: d})
				}
			case model.AgentEvRewind:
				var d rewindData
				if json.Unmarshal(e.Data, &d) == nil {
					tl.rewinds[e.Seq] = d
				}
			case model.AgentEvRewindUndone:
				var d struct {
					Seq int64 `json:"seq"`
				}
				if json.Unmarshal(e.Data, &d) == nil {
					tl.undone[d.Seq] = true
				}
			case model.AgentEvUser:
				tl.users = append(tl.users, e.Seq)
			}
		}
		if len(evs) < 1000 {
			break
		}
		after = evs[len(evs)-1].Seq
	}
	turn := 0
	for i := range tl.cps {
		c := &tl.cps[i]
		for seq, r := range tl.rewinds {
			if r.Conversation && !tl.undone[seq] && c.Seq >= r.HiddenFrom && c.Seq <= r.HiddenTo {
				c.Hidden = true
			}
		}
		if !c.Hidden && c.CP > 0 {
			turn++
			c.Turn = turn
		}
	}
	return tl, nil
}

// cp is checkpoint k, unless a rewind of the conversation left it out.
func (tl *timeline) cp(k int) (cpEntry, bool) {
	for _, c := range tl.cps {
		if c.CP == k && !c.Hidden {
			return c, true
		}
	}
	return cpEntry{}, false
}

// userAfter reports whether the owner said something after seq.
func (tl *timeline) userAfter(seq int64) bool {
	for _, s := range tl.users {
		if s > seq {
			return true
		}
	}
	return false
}

// CheckpointInfo is one checkpoint as a client lists it.
type CheckpointInfo struct {
	CP           int       `json:"cp"`
	Seq          int64     `json:"seq"`
	Turn         int       `json:"turn"`
	At           time.Time `json:"at"`
	Files        int       `json:"files"`
	Added        int       `json:"added"`
	Removed      int       `json:"removed"`
	SkippedLarge []string  `json:"skipped_large,omitempty"`
	Hidden       bool      `json:"hidden"`
	Legacy       bool      `json:"legacy,omitempty"`
}

// Checkpoints lists conversation id's checkpoints, oldest first.
func (m *Manager) Checkpoints(id string) ([]CheckpointInfo, error) {
	if _, err := m.store.GetAgentThread(id); err != nil {
		return nil, err
	}
	tl, err := m.readTimeline(id)
	if err != nil {
		return nil, err
	}
	out := []CheckpointInfo{}
	for _, c := range tl.cps {
		out = append(out, CheckpointInfo{CP: c.CP, Seq: c.Seq, Turn: c.Turn, At: c.At, Files: c.Files,
			Added: c.Added, Removed: c.Removed, SkippedLarge: c.SkippedLarge, Hidden: c.Hidden, Legacy: c.Legacy})
	}
	return out, nil
}

// FileDiff is one file's change with its diff.
type FileDiff struct {
	checkpoint.Change
	Patch string `json:"patch,omitempty"`
	Cut   bool   `json:"cut,omitempty"` // the diff was too big to send
}

// CheckpointDiff is what a checkpoint changed, or what going back to it
// would change.
type CheckpointDiff struct {
	CP    int        `json:"cp"`
	Files []FileDiff `json:"files"`
	// Foreign, going back: files changed since the conversation's last
	// snapshot, by hand or by another conversation. They go back too.
	Foreign []string `json:"foreign,omitempty"`
	// Legacy: checkpoint CP was taken in the middle of an older
	// conversation; only the files can go back to it.
	Legacy bool `json:"legacy,omitempty"`
}

// CheckpointDiff is what turn cp changed; againstCurrent, what going back
// to checkpoint cp would change in the folder as it is now.
func (m *Manager) CheckpointDiff(id string, cp int, againstCurrent bool) (*CheckpointDiff, error) {
	t, err := m.store.GetAgentThread(id)
	if err != nil {
		return nil, err
	}
	tl, err := m.readTimeline(id)
	if err != nil {
		return nil, err
	}
	var c cpEntry
	found := false
	for _, e := range tl.cps {
		if e.CP == cp {
			c, found = e, true
		}
	}
	if !found {
		return nil, bad("没有第 %d 个检查点", cp)
	}
	ctx, cancel := context.WithTimeout(context.Background(), checkpointTimeout)
	defer cancel()
	repo, err := m.openCheckpoints(t.Cwd)
	if err != nil {
		return nil, err
	}
	from, to := c.From, c.Commit
	out := &CheckpointDiff{CP: cp, Files: []FileDiff{}, Legacy: c.Legacy}
	if againstCurrent {
		g := m.gate(id)
		g.Lock()
		now, err := repo.Snapshot(ctx, "")
		g.Unlock()
		if err != nil {
			return nil, err
		}
		from, to = now.Commit, c.Commit
		if base, err := repo.Ref(ctx, baseRef(id)); err == nil && base != "" {
			foreign, err := repo.Diff(ctx, base, now.Commit)
			if err != nil {
				return nil, err
			}
			for _, f := range foreign {
				out.Foreign = append(out.Foreign, f.Path)
			}
		}
	}
	if !againstCurrent && cp == 0 {
		return out, nil // the start changed nothing
	}
	changes, err := repo.Diff(ctx, from, to)
	if err != nil {
		return nil, err
	}
	for _, ch := range changes {
		fd := FileDiff{Change: ch}
		if !ch.Binary {
			fd.Patch, fd.Cut, err = repo.Patch(ctx, from, to, ch.Path, maxPatch)
			if err != nil {
				return nil, err
			}
		}
		out.Files = append(out.Files, fd)
	}
	return out, nil
}

// openCheckpoints is the project's checkpoint repository. On a server,
// where the node runs as root and Claude Code as the owner's account, the
// snapshots are taken and put back as that account.
func (m *Manager) openCheckpoints(cwd string) (*checkpoint.Repo, error) {
	if el, ok := m.launcher.(ExecLauncher); ok && el.User != nil {
		u := el.User
		return checkpoint.OpenAs(cwd, &checkpoint.Owner{Uid: u.Uid, Gid: u.Gid, Groups: u.Groups, Home: u.Home})
	}
	return checkpoint.Open(cwd)
}
