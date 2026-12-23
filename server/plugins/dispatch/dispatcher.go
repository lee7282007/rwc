// Package dispatch is 调度助手: one conversation, on the account's 主节点,
// with a chat model that hands the owner's requests to Claude Code on the
// account's hosts, follows them, and reports back.
package dispatch

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/lee7282007/rwc/server/sharedcfg"
	"strings"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/model"
)

type Options struct {
	Dir      string // its database
	LLM      LLM
	Hosts    Hosts
	Agents   Agents
	Settings func() Settings
	// Projects is the 项目名册 (no memory): where each project's files are.
	Projects func() ([]sharedcfg.Project, error)
	Logf     func(format string, args ...any)
	// Notify tells the owner's phone what the assistant said of its own
	// accord, when a task moved on; nil tells nothing.
	Notify func(text string)
	// PollWait is how long each long poll on a task holds; RetryAfter the
	// first pause after a host could not be reached. Tests shorten them.
	PollWait   time.Duration
	RetryAfter time.Duration
}

type Dispatcher struct {
	opts   Options
	store  *Store
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	version  int64
	changed  chan struct{}
	jobs     []job
	thinking bool
	watching map[int64]bool
	wake     chan struct{}
}

// job is a reason to let the model speak: the owner said something
// (seq is that entry), or a task moved on.
type job struct {
	user bool
	seq  int64
}

const (
	maxRounds     = 8 // tool rounds in one turn
	historyWindow = 60
	maxBackoff    = 2 * time.Minute
	taskSuffix    = "\n\n（做完后，在最后用三五句话总结：做了什么、结果怎样、改了哪些文件、还有什么需要用户决定。不要提交或推送代码，除非上面明确要求了。）"
)

func New(opts Options) (*Dispatcher, error) {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	if opts.PollWait <= 0 {
		opts.PollWait = 25 * time.Second
	}
	if opts.RetryAfter <= 0 {
		opts.RetryAfter = 5 * time.Second
	}
	st, err := OpenStore(opts.Dir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &Dispatcher{opts: opts, store: st, ctx: ctx, cancel: cancel,
		changed: make(chan struct{}), watching: map[int64]bool{}, wake: make(chan struct{}, 1)}
	d.version = st.LastSeq()
	d.wg.Add(1)
	go d.worker()
	// Tasks still running when the node stopped are followed again.
	if tasks, err := st.Tasks(50); err == nil {
		for _, t := range tasks {
			if t.Active() {
				d.watch(t.ID)
			}
		}
	}
	return d, nil
}

func (d *Dispatcher) Close() {
	d.cancel()
	d.wg.Wait()
	d.store.Close()
}

func (d *Dispatcher) bumpLocked() {
	d.version++
	close(d.changed)
	d.changed = make(chan struct{})
}

func (d *Dispatcher) bump() {
	d.mu.Lock()
	d.bumpLocked()
	d.mu.Unlock()
}

func (d *Dispatcher) add(m Msg) (Msg, bool) {
	m, fresh, err := d.store.Add(m)
	if err != nil {
		d.opts.Logf("dispatch: save message: %v", err)
		return m, false
	}
	if fresh {
		d.bump()
	}
	return m, fresh
}

func (d *Dispatcher) enqueue(j job) {
	d.mu.Lock()
	d.jobs = append(d.jobs, j)
	d.mu.Unlock()
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Post is something the owner said. The same commandID again returns the
// entry already saved and starts nothing.
func (d *Dispatcher) Post(commandID, text string) (Msg, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Msg{}, errors.New("没有内容")
	}
	if len([]rune(text)) > 8000 {
		return Msg{}, errors.New("一次说的太长了")
	}
	m, fresh := d.add(Msg{Role: RoleUser, Text: text, CommandID: commandID})
	if m.Seq == 0 {
		return m, errors.New("没能保存")
	}
	if fresh {
		d.enqueue(job{user: true, seq: m.Seq})
	}
	return m, nil
}

// Snapshot is what the phone shows.
type Snapshot struct {
	Messages []Msg   `json:"messages"`
	Tasks    []*Task `json:"tasks"`
	Version  int64   `json:"version"`
	Thinking bool    `json:"thinking"`
}

// Wait returns the visible entries after seq. With wait > 0 it holds until
// something changed after version (a new entry, a task moving, the model
// starting or stopping to think).
func (d *Dispatcher) Wait(ctx context.Context, after, version int64, wait time.Duration) (*Snapshot, error) {
	deadline := time.Now().Add(wait)
	for {
		d.mu.Lock()
		v, ch, thinking := d.version, d.changed, d.thinking
		d.mu.Unlock()
		if v != version || wait <= 0 || !time.Now().Before(deadline) {
			msgs, err := d.store.After(after, 500)
			if err != nil {
				return nil, err
			}
			vis := []Msg{}
			for _, m := range msgs {
				if m.Visible() {
					vis = append(vis, m)
				}
			}
			tasks, err := d.store.Tasks(30)
			if err != nil {
				return nil, err
			}
			return &Snapshot{Messages: vis, Tasks: tasks, Version: v, Thinking: thinking}, nil
		}
		select {
		case <-ch:
		case <-time.After(time.Until(deadline)):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// ── the model's turns ─────────────────────────────────────────────────

func (d *Dispatcher) worker() {
	defer d.wg.Done()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-d.wake:
		}
		for {
			d.mu.Lock()
			jobs := d.jobs
			d.jobs = nil
			d.thinking = len(jobs) > 0
			d.bumpLocked()
			d.mu.Unlock()
			if len(jobs) == 0 {
				break
			}
			// Several reasons at once make one turn: the history has them all.
			j := job{}
			for _, x := range jobs {
				if x.user {
					j.user = true
					if x.seq > j.seq {
						j.seq = x.seq
					}
				}
			}
			d.turn(j)
			if d.ctx.Err() != nil {
				return
			}
		}
	}
}

func (d *Dispatcher) turn(j job) {
	ctx, cancel := context.WithTimeout(d.ctx, 10*time.Minute)
	defer cancel()
	tools := toolDefs()
	for round := 0; round < maxRounds; round++ {
		msgs := d.prompt(ctx)
		reply, err := d.opts.LLM.Chat(ctx, msgs, tools)
		if err != nil {
			if d.ctx.Err() != nil {
				return
			}
			d.opts.Logf("dispatch: model: %v", err)
			d.add(Msg{Role: RoleAssistant, Text: "出错了：" + err.Error(), Error: true})
			if !j.user {
				d.notify("出错了：" + err.Error())
			}
			return
		}
		text := strings.TrimSpace(reply.Content)
		if len(reply.ToolCalls) == 0 {
			if text == "" {
				text = "（模型没有回答）"
			}
			d.add(Msg{Role: RoleAssistant, Text: text})
			if !j.user {
				d.notify(text)
			}
			return
		}
		d.add(Msg{Role: RoleAssistant, Text: text, ToolCalls: reply.ToolCalls})
		for _, c := range reply.ToolCalls {
			out := d.callTool(ctx, j, c)
			d.add(Msg{Role: RoleTool, Text: out, ToolCallID: c.ID})
		}
	}
	d.add(Msg{Role: RoleAssistant, Text: "这件事步骤太多，我先停在这里。你再说一下接下来要怎么做。"})
}

// prompt is the instructions plus the recent conversation, in the API's shape.
func (d *Dispatcher) prompt(ctx context.Context) []Message {
	msgs := []Message{{Role: "system", Content: d.systemPrompt()}}
	all, err := d.store.Last(historyWindow)
	if err != nil {
		d.opts.Logf("dispatch: history: %v", err)
	}
	// Cards are for the phone; one saved by start_task sits between the
	// call and its answer.
	hist := all[:0]
	for _, m := range all {
		if m.Role != RoleCard {
			hist = append(hist, m)
		}
	}
	// Start at something the owner or a task said, so no tool answer is
	// left without the call it answers.
	for len(hist) > 0 && hist[0].Role != RoleUser && hist[0].Role != RoleEvent {
		hist = hist[1:]
	}
	for i := 0; i < len(hist); i++ {
		m := hist[i]
		switch m.Role {
		case RoleUser:
			msgs = append(msgs, Message{Role: "user", Content: m.Text})
		case RoleEvent:
			msgs = append(msgs, Message{Role: "user", Content: "【系统通知：任务进展，不是用户说的话】\n" + m.Text})
		case RoleAssistant:
			if m.Error {
				continue
			}
			am := Message{Role: "assistant", Content: m.Text}
			if len(m.ToolCalls) > 0 {
				// Keep the calls only with every answer right after them
				// (a turn cut short by a restart leaves some unanswered).
				answers := []Message{}
				k := i + 1
				for ; k < len(hist) && hist[k].Role == RoleTool; k++ {
					answers = append(answers, Message{Role: "tool", Content: hist[k].Text, ToolCallID: hist[k].ToolCallID})
				}
				if answered(m.ToolCalls, answers) {
					am.ToolCalls = m.ToolCalls
					msgs = append(msgs, am)
					msgs = append(msgs, answers...)
				} else if am.Content != "" {
					msgs = append(msgs, am)
				}
				i = k - 1
				continue
			}
			if am.Content != "" {
				msgs = append(msgs, am)
			}
		}
	}
	return msgs
}

func answered(calls []ToolCall, answers []Message) bool {
	if len(calls) != len(answers) {
		return false
	}
	got := map[string]bool{}
	for _, a := range answers {
		got[a.ToolCallID] = true
	}
	for _, c := range calls {
		if !got[c.ID] {
			return false
		}
	}
	return true
}

func (d *Dispatcher) systemPrompt() string {
	var b strings.Builder
	b.WriteString(`你是「任我存」（rwc）的调度助手，运行在用户的主节点上。用户在手机上和你说话，内容多半是语音转成的文字，可能有错别字和同音字，按意思理解。
你的工作：把用户要做的事交给合适主机上的 Claude Code 去做（start_task），盯着它做，做完后用简短的话告诉用户结果。用户问的简单问题你可以直接回答。

规则：
- 回复要短，像说话一样，一般一两句，会被朗读出来。不要用 Markdown、表格、代码块、列表符号；路径、命令、长串英文能不念就不念。
- 派任务要知道两件事：哪台主机、哪个项目目录（绝对路径）。用户说的项目先对照下面的「项目名册」，主机和目录就用名册里写的项目文件位置；有几个位置时，用在主机列表里、能派任务的那台，一般是主节点红盘上的那份。
- 不要因为某台电脑最近打开过同名的文件夹就派过去：子节点上按项目名建的文件夹只放项目记忆，项目文件不在那里。名册里没有的项目，再用 list_projects 查，查不到再问用户。
- 派之前用 list_hosts 看那台主机的 Claude 额度：已经用完或快用完就不要派，告诉用户，问是换一台还是等恢复。换到别的主机时，在任务说明里写清项目文件在哪台主机的哪个目录、要经主机互联去那里改。
- 用户让你「记住」「记下来」的规则，用 remember 记下，记下了才能说记住了；用户说某条不用了，用 forget 删掉。下面「用户让你记住的」每条都要照做。
- 主节点是主要备份，照片、录音、数据库和解析都在它上面；子节点放二级备份，也可以跑任务。用户没说主机时，按项目在哪台主机上来定。
- 给 Claude Code 的任务说明（prompt）要清楚完整：目标、要做什么、约束。用户没要求时，加上「不要提交、不要推送」。
- 同一台主机的同一个项目同时只能有一个任务；它还在做时，用 send_to_task 接着说，或者等它做完。
- 主机上的 AI 请求权限（运行命令、改文件等）时，用一句话告诉用户它要做什么，问允不允许。只有用户在之后明确同意，才能调用 answer_request 允许；不能替用户决定，也不能把之前的同意用到新的请求上。
- 【系统通知】是任务的进展，不是用户说的话：把结果压成一两句告诉用户，需要用户决定的事要问出来。不要编造任务结果，只说任务实际返回的内容。
- 用户说「接着刚才那个」「那个任务」时，对照下面的任务列表和对话判断是哪个；拿不准就问。
- 用户要接着做以前的对话（不在下面的任务列表里，可能是在电脑上的 Claude 桌面端、终端或 rwc 里开的）时，用 find_conversations 按项目名、话题找，挑最对得上的一个用 continue_conversation 接着说；对得上的有好几个、或一个都对不上时，用一句话说出候选，问用户是哪个。不要为这种事另开 start_task。
`)
	if d.opts.Settings().NoConfirm {
		b.WriteString("- 用户设置了直接派：意思清楚就直接派，不用先复述确认。\n")
	} else {
		b.WriteString("- 派任务前先用一句话复述「派到哪台主机、哪个项目、做什么」，等用户说好再派。用户的话已经说得很明确并且说了「直接做」时可以不复述。\n")
	}
	b.WriteString("\n现在是 " + time.Now().Format("2006-01-02 15:04") + "。\n")
	b.WriteString("\n主机：\n")
	hosts := d.opts.Hosts.List()
	if len(hosts) == 0 {
		b.WriteString("（主机互联没有打开，看不到主机）\n")
	}
	for _, h := range hosts {
		fmt.Fprintf(&b, "- %s  %s  %s  %s", h.Name, roleText(h.Role), osText(h.OS), onlineText(h.Online))
		if h.Self {
			b.WriteString("  （就是你所在的这台）")
		}
		if h.Port == 0 {
			b.WriteString("  （没有运行 rwc 桌面端，不能派任务）")
		}
		b.WriteString("\n")
	}
	if r := d.rosterText(); r != "" {
		b.WriteString("\n项目名册（项目文件在哪以这里为准）：\n" + r)
	}
	if n := d.notesText(); n != "" {
		b.WriteString("\n用户让你记住的：\n" + n)
	}
	tasks, _ := d.store.Tasks(10)
	if len(tasks) > 0 {
		b.WriteString("\n最近的任务（新的在前）：\n")
		for _, t := range tasks {
			b.WriteString("- " + taskLine(t) + "\n")
		}
	}
	return b.String()
}

func roleText(r string) string {
	if r == "primary" {
		return "主节点"
	}
	return "子节点"
}

func osText(os string) string {
	switch os {
	case "darwin":
		return "Mac"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	}
	return os
}

func onlineText(on bool) string {
	if on {
		return "在线"
	}
	return "离线"
}

func statusText(s string) string {
	switch s {
	case "starting":
		return "正在启动"
	case "running":
		return "正在做"
	case "waiting":
		return "等用户批准"
	case "idle":
		return "做完了"
	case "stopped":
		return "已停止"
	case "error":
		return "出错了"
	}
	return s
}

func taskLine(t *Task) string {
	s := fmt.Sprintf("任务 #%d  %s · Claude Code · %s  「%s」  %s", t.ID, t.Host, t.Cwd, t.Title, statusText(t.Status))
	for _, p := range t.Pending {
		s += fmt.Sprintf("（等批准：%s，request_id=%s）", p.Summary, p.RequestID)
	}
	return s
}

// ── following the tasks ────────────────────────────────────────────────

func (d *Dispatcher) watch(id int64) {
	d.mu.Lock()
	if d.watching[id] {
		d.mu.Unlock()
		return
	}
	d.watching[id] = true
	d.mu.Unlock()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer func() {
			d.mu.Lock()
			delete(d.watching, id)
			d.mu.Unlock()
		}()
		d.follow(id)
	}()
}

func (d *Dispatcher) follow(id int64) {
	backoff := d.opts.RetryAfter
	pv := int64(-1)
	for d.ctx.Err() == nil {
		t, err := d.store.Task(id)
		if err != nil {
			return
		}
		h := d.hostFor(t)
		v, err := d.opts.Agents.View(d.ctx, h, t.ThreadID, t.SeenSeq, pv, d.opts.PollWait)
		if err != nil {
			if d.ctx.Err() != nil {
				return
			}
			var he *HostError
			if errors.As(err, &he) && he.Code == "not_found" {
				t.Status, t.Error = "error", "主机上找不到这个对话了"
				_ = d.store.SaveTask(t)
				d.bump()
				return
			}
			select {
			case <-time.After(backoff):
			case <-d.ctx.Done():
				return
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}
		backoff = d.opts.RetryAfter
		pv = v.Partial.V
		if d.absorb(t, v) {
			return
		}
	}
}

// absorb takes in what a task's conversation did since last time, tells
// the model what matters, and reports whether there is nothing left to
// follow.
func (d *Dispatcher) absorb(t *Task, v *agents.View) bool {
	var notes []string
	lastSaid := ""
	for _, e := range v.Events {
		var data struct {
			Text    string `json:"text"`
			Result  string `json:"result"`
			IsError bool   `json:"is_error"`
		}
		_ = json.Unmarshal(e.Data, &data)
		switch e.Kind {
		case model.AgentEvAssistant:
			lastSaid = data.Text
		case model.AgentEvTurnDone:
			said := strings.TrimSpace(data.Result)
			if said == "" {
				said = lastSaid
			}
			if said == "" && v.Thread != nil {
				said = v.Thread.LastText
			}
			how := "这一轮做完了"
			if data.IsError {
				how = "这一轮出错结束了"
			}
			notes = append(notes, fmt.Sprintf("任务 #%d（%s · %s）%s。它最后说：\n%s", t.ID, t.Host, t.Cwd, how, truncate(said, 3000)))
		case model.AgentEvError:
			notes = append(notes, fmt.Sprintf("任务 #%d（%s）出错：%s", t.ID, t.Host, truncate(data.Text, 1000)))
		}
		if e.Seq > t.SeenSeq {
			t.SeenSeq = e.Seq
		}
	}
	changed := len(v.Events) > 0
	if th := v.Thread; th != nil {
		if th.Status != t.Status || th.LastText != t.LastText || th.Error != t.Error || len(th.Pending) != len(t.Pending) {
			changed = true
		}
		t.Status, t.LastText, t.Error = th.Status, th.LastText, th.Error
		t.Pending = th.Pending
		if t.Pending == nil {
			t.Pending = []model.AgentPending{}
		}
	}
	var asked []string
	for _, p := range t.Pending {
		if _, told := t.Announced[p.RequestID]; told {
			continue
		}
		what := p.Summary
		if what == "" {
			what = p.Tool
		}
		if p.Kind == "question" {
			notes = append(notes, fmt.Sprintf("任务 #%d（%s）在问用户：%s（request_id=%s，用户回答后用 answer_request 把回答作为 message 传回，allow=true）", t.ID, t.Host, what, p.RequestID))
		} else {
			notes = append(notes, fmt.Sprintf("任务 #%d（%s）在等用户批准：%s（工具 %s，request_id=%s）", t.ID, t.Host, what, p.Tool, p.RequestID))
		}
		asked = append(asked, p.RequestID)
	}
	if len(notes) > 0 {
		m, _ := d.add(Msg{Role: RoleEvent, Text: strings.Join(notes, "\n\n"), TaskID: t.ID})
		for _, rid := range asked {
			t.Announced[rid] = m.Seq
		}
		d.enqueue(job{})
		changed = true
	}
	if changed {
		if err := d.store.SaveTask(t); err != nil {
			d.opts.Logf("dispatch: save task: %v", err)
		}
		d.bump()
	}
	return !t.Active()
}

func (d *Dispatcher) hostFor(t *Task) Host {
	for _, h := range d.opts.Hosts.List() {
		if h.NodeID == t.NodeID {
			return h
		}
	}
	// Not in the map right now: try where it was.
	return Host{NodeID: t.NodeID, Name: t.Host, Port: meshhosts.DefaultServicePort}
}

// Respond answers a task's request from the phone's own buttons: the owner
// decided directly, so it goes straight to the host.
func (d *Dispatcher) Respond(ctx context.Context, taskID int64, requestID string, allow bool, message string) (*Task, error) {
	t, err := d.store.Task(taskID)
	if err != nil {
		return nil, err
	}
	th, err := d.opts.Agents.Respond(ctx, d.hostFor(t), t.ThreadID, requestID, agents.Decision{Allow: allow, Message: message})
	if err != nil {
		return nil, err
	}
	what := requestID
	for _, p := range t.Pending {
		if p.RequestID == requestID {
			what = p.Summary
		}
	}
	verdict := "允许了"
	if !allow {
		verdict = "没有允许"
	}
	d.add(Msg{Role: RoleUser, Text: fmt.Sprintf("（在手机上点了按钮）任务 #%d：%s「%s」", t.ID, verdict, what)})
	d.update(t, th)
	d.watch(t.ID)
	return t, nil
}

func (d *Dispatcher) update(t *Task, th *model.AgentThread) {
	if th == nil {
		return
	}
	t.Status, t.LastText, t.Error = th.Status, th.LastText, th.Error
	t.Pending = th.Pending
	if t.Pending == nil {
		t.Pending = []model.AgentPending{}
	}
	if err := d.store.SaveTask(t); err != nil {
		d.opts.Logf("dispatch: save task: %v", err)
	}
	d.bump()
}

// Task returns one task.
func (d *Dispatcher) Task(id int64) (*Task, error) { return d.store.Task(id) }

// HostByNode finds a host for the phone's proxied conversation screen.
func (d *Dispatcher) HostByNode(nodeID string) (Host, bool) {
	for _, h := range d.opts.Hosts.List() {
		if h.NodeID == nodeID {
			return h, true
		}
	}
	return Host{}, false
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// notify passes what the assistant said unasked to the owner's phone. While
// the owner is talking, they are looking: only a turn a task started tells.
func (d *Dispatcher) notify(text string) {
	if d.opts.Notify != nil {
		d.opts.Notify(text)
	}
}
