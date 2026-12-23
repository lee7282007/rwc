package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/fsprobe"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

// When the Claude plan's quota runs out in the middle of a conversation, the
// conversation moves on to another host: the turn's changes are pushed to
// the 主节点 first (ProjectSync), then the Claude session's transcript goes
// to the host with the most quota left, which resumes the same session in
// its copy of the project and carries on. Both conversations say so.

// Mover hands a conversation to another host.
type Mover interface {
	// Move starts req on the best other host; it returns that host's name
	// and the conversation it started there.
	Move(ctx context.Context, req MoveRequest) (host, thread string, err error)
}

// MoveRequest is a conversation leaving this host.
type MoveRequest struct {
	Thread     string // here
	Cwd        string // the project folder here
	Session    string // Claude Code's session id
	Transcript []byte // the session's file
	Mode       string
	Model      string
	Effort     string
	Title      string
	From       string // this host's name, filled in by the Mover
	// Host, when set, is the one host to move to (picked by the owner);
	// otherwise the Mover picks the one with the most quota left.
	Host string
	// MinLeft is the least share of quota a host must have left to take
	// it (0: any with some left). A move before the quota runs out sets it,
	// so the conversation does not land somewhere about as spent.
	MinLeft float64
	// Used, when set, is how much of this host's quota was used (0–100):
	// the move came before it ran out.
	Used int
}

// moveTimeout bounds a move: the other host may first pull the project.
const moveTimeout = 2 * time.Hour

// SetMover turns on moving conversations when the quota runs out.
func (m *Manager) SetMover(mv Mover) {
	m.mu.Lock()
	m.mover = mv
	m.mu.Unlock()
}

// quotaSpent records that the plan refused a turn, so no host picks this
// one until the quota comes back.
func (m *Manager) quotaSpent(now time.Time) {
	q := Quota{Status: "rejected", SeenAt: now}
	if old := m.Quota(); old != nil {
		q = *old
		q.Status, q.SeenAt = "rejected", now
	}
	if !q.ResetsAt.After(now) {
		// The soonest window to reset is when it comes back, at a guess.
		q.ResetsAt = now.Add(time.Hour)
		for _, w := range []*QuotaWindow{q.FiveHour, q.SevenDay} {
			if w != nil && w.ResetsAt.After(now) && w.Utilization >= 0.9 && w.ResetsAt.Before(q.ResetsAt.Add(7*24*time.Hour)) {
				q.ResetsAt = w.ResetsAt
				break
			}
		}
	}
	q.Left = 0
	m.noteQuota(q)
}

// moveOut hands thread id to another host after its quota ran out.
func (m *Manager) moveOut(id string) { m.moveWhy(id, "", nil) }

// MoveTo hands conversation id to host, picked by the owner: it goes on
// there with its whole history, as when the quota runs out. It returns at
// once; the conversation says how the move went, and ends with a notice
// pointing at the new one (moved_to). Refused while a turn is running.
func (m *Manager) MoveTo(id, host string) error {
	host = strings.TrimSpace(host)
	if host == "" {
		return bad("要说清楚转到哪台电脑")
	}
	m.mu.Lock()
	mv := m.mover
	m.mu.Unlock()
	if mv == nil {
		return bad("这台电脑上的 rwc 不能把对话转到别的电脑")
	}
	t, err := m.store.GetAgentThread(id)
	if err != nil {
		return err
	}
	if t.ProviderSession == "" {
		return bad("这个对话还没真正开始，没有可以转走的记录")
	}
	busy := t.Status == StatusRunning || t.Status == StatusStarting
	if r := m.run(id); r != nil {
		r.smu.Lock()
		busy = busy || r.busy || len(r.inputs) > 0
		r.smu.Unlock()
	}
	if busy {
		return bad("这一轮还没做完：等它做完，或先打断，再换电脑")
	}
	go m.moveWhy(id, host, nil)
	return nil
}

// moveWhy hands thread id to host, or to the host with the most quota left
// when host is "": its quota ran out here, or with low set, nearly did.
func (m *Manager) moveWhy(id, host string, low *moveLow) {
	m.mu.Lock()
	mv := m.mover
	m.mu.Unlock()
	if mv == nil {
		return
	}
	picked := host != ""
	// One move at a time: a quota that runs out while a picked move
	// compacts here does not start a second one.
	m.mu.Lock()
	if m.moving[id] {
		m.mu.Unlock()
		return
	}
	if m.moving == nil {
		m.moving = map[string]bool{}
	}
	m.moving[id] = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.moving, id)
		m.mu.Unlock()
	}()
	t, err := m.store.GetAgentThread(id)
	if err != nil || t.ProviderSession == "" {
		return
	}
	note := func(data map[string]any) {
		_, _ = m.apply(id, func(*model.AgentThread) []model.AgentEvent {
			return []model.AgentEvent{ev(model.AgentEvNotice, "", data)}
		})
	}
	why := "这台的 Claude 限额用完了，"
	switch {
	case picked:
		why = ""
	case low != nil:
		why = low.text()
	}
	path, _, err := m.sessionFile(t.ProviderSession)
	if err != nil {
		note(map[string]any{"text": why + "找不到这个对话的记录，没法转到别的节点"})
		return
	}
	transcript, err := os.ReadFile(path)
	if err != nil {
		note(map[string]any{"text": why + "读不了这个对话的记录：" + err.Error()})
		return
	}
	// Moved by hand or before the quota runs out, a long conversation is
	// compacted here first: Claude has it cached on this host's account and
	// reads it for a tenth of the price; on the other host none of it is
	// cached. (When the quota ran out here it cannot be; the other host
	// compacts it.)
	if (picked || low != nil) && contextBytes(transcript) > compactMovedOver {
		note(map[string]any{"text": why + "对话很长，先在这台压缩上下文再转过去，省额度…"})
		if m.compactHere(id) {
			if b, err := os.ReadFile(path); err == nil {
				transcript = b
			}
		}
	}
	switch {
	case picked:
		note(map[string]any{"text": "正在转到 " + host + " 接着做…"})
	default:
		note(map[string]any{"text": why + "正在转到限额最多的节点接着做，所有记录一起带过去…"})
	}
	req := MoveRequest{
		Thread: id, Cwd: t.Cwd, Session: t.ProviderSession, Transcript: transcript,
		Mode: t.Mode, Model: t.Model, Effort: t.Effort, Title: t.Title, Host: host,
	}
	if low != nil {
		req.MinLeft, req.Used = moveMinLeft, low.used
	}
	ctx, cancel := context.WithTimeout(context.Background(), moveTimeout)
	defer cancel()
	host, thread, err := mv.Move(ctx, req)
	if err != nil {
		log.Printf("agents: moving %s: %v", id, err)
		switch {
		case picked:
			note(map[string]any{"text": "没能转到 " + host + "：" + err.Error() + "。对话还在这里，可以接着发消息"})
		case low != nil:
			note(map[string]any{"text": "没能转到别的节点：" + err.Error() + "。先留在这里接着做，半小时后再试"})
		default:
			note(map[string]any{"text": "没能转到别的节点：" + err.Error() + "。限额恢复后在这里发消息就能接着做"})
		}
		return
	}
	note(map[string]any{
		"text":     "已转到 " + host + " 接着做，在那里继续这个对话",
		"moved_to": map[string]string{"host": host, "thread": thread},
	})
	// The session goes on there; one copy at a time. This one is filed
	// away, so the lists show the conversation once: the copy there has
	// all of it.
	_ = m.Stop(id)
	m.forgetTurnEnd(id)
	m.writeMu.Lock()
	_ = m.store.ArchiveAgentThread(id, true)
	m.writeMu.Unlock()
	m.signal(id)
	m.signal("")
}

// TakeoverRequest is a conversation arriving from another host whose quota
// ran out.
type TakeoverRequest struct {
	CommandID  string `json:"command_id"`
	Cwd        string `json:"cwd"`        // the project folder here
	Session    string `json:"session_id"` // Claude Code's session id
	Transcript string `json:"transcript"` // the session's file there
	From       string `json:"from"`       // the host it comes from
	FromCwd    string `json:"from_cwd"`   // the project folder there
	Mode       string `json:"mode"`
	Model      string `json:"model"`
	Effort     string `json:"effort"`
	Title      string `json:"title"`
	// Picked: the owner moved it by hand, not a run-out quota.
	Picked bool `json:"picked"`
	// Used, when set, is how much of the quota there was used (0–100): it
	// moved before the quota ran out.
	Used int `json:"used,omitempty"`
}

// maxTranscript bounds a transcript brought from another host.
const maxTranscript = 64 << 20

// Takeover carries a conversation from another host on here: its Claude
// session is put where Claude Code finds it for cwd, a conversation that
// resumes it is started with the history shown, and it is told to go on.
// The same CommandID returns the conversation it already started.
func (m *Manager) Takeover(req TakeoverRequest) (*model.AgentThread, error) {
	if !sessionIDRe.MatchString(req.Session) {
		return nil, bad("对话编号不对")
	}
	if req.CommandID == "" {
		return nil, bad("缺少 command_id")
	}
	if len(req.Transcript) == 0 || len(req.Transcript) > maxTranscript {
		return nil, bad("对话记录是空的或太大")
	}
	if req.Mode == "" {
		req.Mode = ModeAuto
	}
	if !validMode(req.Mode) || !validModel(req.Model) {
		return nil, bad("权限模式或模型不对")
	}
	cwd := filepath.Clean(req.Cwd)
	if !filepath.IsAbs(cwd) || !fsprobe.IsDir(cwd) {
		return nil, bad("这台电脑上没有目录 %s", req.Cwd)
	}
	if _, err := m.install(); err != nil {
		return nil, err
	}
	path, err := m.placeTranscript(cwd, req)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	title := req.Title
	if title == "" {
		title = "接着做的对话"
	}
	t := &model.AgentThread{
		ID:              newID(),
		Provider:        ProviderClaude,
		ProviderSession: req.Session,
		Cwd:             cwd,
		Title:           truncate(title, maxTitleRunes),
		Status:          StatusIdle,
		Mode:            req.Mode,
		Model:           req.Model,
		Effort:          req.Effort,
		Origin:          "moved",
		Pending:         []model.AgentPending{},
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	stored, fresh, err := m.store.CreateAgentThread(t, req.CommandID)
	if err != nil {
		return nil, err
	}
	if !fresh {
		return m.Thread(stored.ID)
	}
	from := req.From
	if from == "" {
		from = "另一台电脑"
	}
	info, _ := os.Stat(path)
	history := readSessionEvents(path, info.Size())
	if len(history) > maxImported {
		history = history[len(history)-maxImported:]
	}
	evs := make([]model.AgentEvent, 0, len(history)+2)
	evs = append(evs, ev(model.AgentEvNotice, "", map[string]any{
		"text":       "这个对话从 " + from + " 转过来" + movedWhy(req.Picked, req.Used) + "。下面是在那里的记录。",
		"moved_from": map[string]string{"host": from},
	}))
	for _, e := range history {
		e.Seq = 0
		evs = append(evs, e)
	}
	evs = append(evs, ev(model.AgentEvNotice, "", map[string]any{"text": "以上是在 " + from + " 上的记录，下面在这台接着做"}))
	compact := contextBytes([]byte(req.Transcript)) > compactMovedOver
	if compact {
		evs = append(evs, ev(model.AgentEvNotice, "", map[string]any{"text": "对话很长，先压缩上下文再接着做，省额度"}))
	}
	if _, err := m.apply(t.ID, func(*model.AgentThread) []model.AgentEvent { return evs }); err != nil {
		return nil, err
	}
	m.signal("")
	l := m.lock(t.ID)
	l.Lock()
	defer l.Unlock()
	// A long conversation is compacted first: the Claude account here has
	// none of it cached, and every call would otherwise read all of it
	// again. Claude Code runs the two in order, the second after the first.
	if compact {
		if _, err := m.sendLocked(t.ID, userMsg{text: "/compact", hidden: true}); err != nil {
			return nil, err
		}
	}
	return m.sendLocked(t.ID, userMsg{text: goOn(from, req.FromCwd, cwd, req.Picked, req.Used), hidden: true})
}

// compactPoll is how often compactHere looks whether the compact is done;
// compactWait is how long it waits at most.
var (
	compactPoll = time.Second
	compactWait = 20 * time.Minute
)

// compactHere runs /compact in conversation id and waits for it to be done;
// false if it could not start or is not done in time.
func (m *Manager) compactHere(id string) bool {
	l := m.lock(id)
	l.Lock()
	_, err := m.sendLocked(id, userMsg{text: "/compact", hidden: true})
	l.Unlock()
	if err != nil {
		return false
	}
	for end := time.Now().Add(compactWait); time.Now().Before(end); {
		time.Sleep(compactPoll)
		t, err := m.store.GetAgentThread(id)
		if err != nil {
			return false
		}
		switch t.Status {
		case StatusRunning, StatusStarting, StatusQueued:
			continue
		}
		if r := m.run(id); r != nil {
			r.smu.Lock()
			busy := r.busy || len(r.inputs) > 0
			r.smu.Unlock()
			if busy {
				continue
			}
		}
		return t.Status != StatusError
	}
	return false
}

// contextBytes is how much of a Claude Code transcript Claude reads when it
// resumes: what came after its last compact (the whole file if never).
func contextBytes(transcript []byte) int {
	i := bytes.LastIndex(transcript, []byte(`"compact_boundary"`))
	if i < 0 {
		return len(transcript)
	}
	return len(transcript) - (bytes.LastIndexByte(transcript[:i], '\n') + 1)
}

// compactMovedOver is the transcript size (bytes) above which a moved
// conversation is compacted before it goes on: about 2 MB, tens of
// thousands of tokens, where compacting costs less than carrying it on.
var compactMovedOver = 2 << 20

// goOn is the message that tells Claude to carry on here.
func goOn(from, fromCwd, cwd string, picked bool, used int) string {
	s := fmt.Sprintf("（rwc：%s 上的 Claude 限额用完了，这个对话转到这台电脑接着做。", from)
	switch {
	case picked:
		s = fmt.Sprintf("（rwc：用户把这个对话从 %s 转到这台电脑接着做。", from)
	case used > 0:
		s = fmt.Sprintf("（rwc：%s 上的 Claude 限额已用了 %d%%，这个对话转到这台电脑接着做。", from, used)
	}
	if fromCwd != "" && fromCwd != cwd {
		s += fmt.Sprintf("项目文件夹在这台是 %s（在 %s 上是 %s），文件已经同步过来，之前提到的路径换成这里的。", cwd, from, fromCwd)
	}
	return s + "请接着把刚才没做完的事做完。）"
}

func movedWhy(picked bool, used int) string {
	switch {
	case picked:
		return ""
	case used > 0:
		return fmt.Sprintf("：那台的 Claude 限额已用了 %d%%", used)
	}
	return "：那台的 Claude 限额用完了"
}

// isGoOn: the note a moved conversation went on with (goOn), which the
// owner is not shown, also when read back from Claude's own record.
func isGoOn(text string) bool {
	return strings.HasPrefix(text, "（rwc：") && strings.Contains(text, "转到这台电脑接着做")
}

// placeTranscript writes the session where Claude Code looks for it when
// resuming in cwd, with the folder it records changed to cwd.
func (m *Manager) placeTranscript(cwd string, req TakeoverRequest) (string, error) {
	data := req.Transcript
	if req.FromCwd != "" && req.FromCwd != cwd {
		oldQ, _ := json.Marshal(req.FromCwd)
		newQ, _ := json.Marshal(cwd)
		data = strings.ReplaceAll(data, `"cwd":`+string(oldQ), `"cwd":`+string(newQ))
	}
	ref := filepath.Dir(m.claudeProjects) // ~/.claude
	dir := filepath.Join(m.claudeProjects, sharedcfg.ProjectKey(cwd))
	for _, d := range []string{m.claudeProjects, dir} {
		if _, err := os.Stat(d); errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(d, 0o700); err != nil {
				return "", err
			}
			_ = chownLike(d, ref)
		}
	}
	path := filepath.Join(dir, req.Session+".jsonl")
	tmp := path + ".rwc-tmp"
	if err := os.WriteFile(tmp, []byte(data), 0o600); err != nil {
		return "", err
	}
	_ = chownLike(tmp, ref)
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return path, nil
}
