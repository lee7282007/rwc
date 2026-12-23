// Package agents runs the AI tools on this computer — Claude Code today,
// Codex next — on the owner's behalf, so the phone can start a conversation,
// follow it as it streams, answer what the tool asks, and resume it later.
//
// The shape follows T3 Code (github.com/pingdotgg/t3code): the computer that
// owns the workspace runs the tool and keeps the conversation; clients only
// send commands and read the timeline. A thread outlives the tool's process:
// the process may exit (idle, a restart, a crash) and the next message
// resumes the tool's own session.
//
// Every change to a thread goes through Manager.apply, which stores the new
// timeline entries and the thread's new state in one transaction and then
// wakes whoever waits on that thread. Streaming text is the one thing kept
// only in memory (Partial): it is replaced by the stored message once the
// tool finishes saying it.
package agents

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/lee7282007/rwc/server/checkpoint"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/fsprobe"
	"github.com/lee7282007/rwc/server/model"
)

// Providers and permission modes.
const (
	ProviderClaude = "claude"

	ModeAuto        = "auto"              // Claude judges what is safe, asks about the rest
	ModePlan        = "plan"              // read and propose only
	ModeDefault     = "default"           // ask before edits and commands
	ModeAcceptEdits = "acceptEdits"       // edit files freely, ask before commands
	ModeBypass      = "bypassPermissions" // ask nothing
)

// Thread states.
const (
	StatusStarting = "starting"
	StatusRunning  = "running"
	StatusWaiting  = "waiting"
	StatusIdle     = "idle"
	StatusStopped  = "stopped"
	StatusError    = "error"
	// StatusQueued: its messages wait while another host changes the
	// project; they start, in order, when it is done.
	StatusQueued = "queued"
)

// SettingOperate is the setting that lets a phone start and steer the AI on
// this computer. It is off until the owner turns it on at the computer.
const SettingOperate = "operate_enabled"

const (
	maxMessageLen = 100_000
	maxOutputLen  = 16_000
	maxInputLen   = 32_000
	// DefaultIdleStop is how long a finished conversation's process is kept
	// for a quick follow-up before it is stopped; the next message resumes.
	DefaultIdleStop = 30 * time.Minute
)

// Errors a handler turns into answers.
var (
	ErrNotFound        = database.ErrAgentThreadNotFound
	ErrNotLive         = errors.New("这个对话现在没有在运行")
	ErrNoSuchRequest   = errors.New("没有这个待处理的请求，可能已经处理过了")
	ErrProviderMissing = errors.New("这台电脑上没有找到 Claude Code")
)

// BadRequest is a request the owner can fix.
type BadRequest struct{ Msg string }

func (e *BadRequest) Error() string { return e.Msg }

func bad(format string, a ...any) error { return &BadRequest{Msg: fmt.Sprintf(format, a...)} }

// Store is what the manager keeps threads in; *database.DB.
type Store interface {
	CreateAgentThread(t *model.AgentThread, commandID string) (*model.AgentThread, bool, error)
	ClaimAgentCommand(commandID, threadID string) (bool, error)
	GetAgentThread(id string) (*model.AgentThread, error)
	ListAgentThreads(limit int) ([]model.AgentThread, error)
	AppendAgentEvents(t *model.AgentThread, evs []model.AgentEvent) ([]model.AgentEvent, error)
	RenameAgentThread(id, title string) error
	ArchiveAgentThread(id string, archived bool) error
	DeleteAgentThread(id string) error
	AgentEvents(threadID string, after int64, limit int) ([]model.AgentEvent, error)
	StopLiveAgentThreads() (int, error)
	// AgentImports maps each import:<session> command to its thread.
	AgentImports() (map[string]string, error)
	AgentSetting(key string) (string, error)
	SetAgentSetting(key, value string) error
}

// Partial is the text the tool is saying right now, before it is stored.
// V counts every change, so a client that has seen V waits for the next.
type Partial struct {
	Text     string `json:"text"`
	Thinking string `json:"thinking,omitempty"`
	V        int64  `json:"v"`
}

// View is a thread with the timeline entries a client has not seen yet.
type View struct {
	Thread  *model.AgentThread `json:"thread"`
	Events  []model.AgentEvent `json:"events"`
	Partial Partial            `json:"partial"`
}

// Manager owns the tool processes of this computer.
type Manager struct {
	// queued are messages waiting for their project, which another host is
	// changing now, by thread (queue.go).
	queueMu sync.Mutex
	queued  map[string][]queuedMsg

	store       Store
	launcher    Launcher
	idleStop    time.Duration
	silentAfter time.Duration

	// claudeProjects is where Claude Code keeps its transcripts.
	claudeProjects string
	sessions       sessionCache

	writeMu sync.Mutex // serialises apply: read thread, change it, store

	mu       sync.Mutex
	runs     map[string]*claudeRun
	locks    map[string]*sync.Mutex // per thread: start, send, stop
	notify   map[string]chan struct{}
	partials map[string]Partial
	// allow holds each conversation's 本次对话都允许 rules; commands the
	// slash commands its Claude Code listed, lastCommands the latest of any.
	allow        map[string][]*allowRule
	commands     map[string][]Command
	lastCommands []Command
	mentions     mentionCache // each project's files, for @ in the box
	listCh       chan struct{}
	version      int64
	closed       bool

	instMu  sync.Mutex
	inst    Install
	instErr error
	instAt  time.Time

	stopReaper chan struct{}

	// titleFn sums up a first message as a title; nil names conversations
	// by their first words only (Options.AutoTitle).
	titleFn func(ctx context.Context, text string) (string, error)

	term    TermRunner
	loginMu sync.Mutex
	login   *loginRun // waiting for its code

	probeMu  sync.Mutex // one quota probe at a time
	probeAt  time.Time
	probeErr string

	// What loginNow reads, guarded by authMu: the last probe's outcome
	// and what Claude Code last said about its own login.
	authMu       sync.Mutex
	lastProbeAt  time.Time
	lastProbeErr string
	cliIn        bool
	cliAt        time.Time

	projSync ProjectSync     // guarded by mu
	mover    Mover           // guarded by mu
	moving   map[string]bool // threads being handed over; guarded by mu

	// idleSt is what idle compaction and moving before the quota runs out
	// keep (autocompact.go).
	idleOnce    sync.Once
	idleSt      *idleState
	turns       turns
	checkpoints bool
	stopWait    time.Duration          // how long to wait for a stopped process; 0 is the default
	gates       map[string]*sync.Mutex // guarded by mu; see gate
	cpWarned    map[string]bool        // guarded by mu; conversations told checkpoints fail
	// cpTooBig are the folders (cleaned) where a checkpoint took longer
	// than its timeout; none is tried there again in this run. Guarded by mu.
	cpTooBig map[string]bool
	// cpTimeout bounds a turn's checkpoint; 0 is checkpointTimeout. Guarded
	// by mu; tests set it.
	cpTimeout time.Duration
	// applyFiles puts a folder back (checkpoint.Repo.Apply); tests replace it.
	applyFiles func(ctx context.Context, repo *checkpoint.Repo, from, to string) error
}

// Options configure a Manager; the zero value is the real computer.
type Options struct {
	Launcher Launcher
	IdleStop time.Duration
	// SilentAfter is how long a just-started tool may say nothing before
	// the owner is told why it might be stuck.
	SilentAfter time.Duration
	// ClaudeProjects is where Claude Code's transcripts are read from;
	// empty is its own default, ~/.claude/projects.
	ClaudeProjects string
	// Term runs Claude Code's login in a terminal.
	Term TermRunner
	// Checkpoints keeps a snapshot of the project after each turn, which a
	// conversation can be rewound to (package checkpoint).
	Checkpoints bool
	// AutoTitle names each conversation the owner starts after its first
	// message, summed up by Claude's small model (title.go), in place of
	// its first words cut off.
	AutoTitle bool
}

// DefaultSilentAfter is when a tool that has printed nothing gets a note.
const DefaultSilentAfter = 45 * time.Second

// New starts a manager. Threads the node was running when it last stopped
// are marked stopped: their processes are gone.
func New(store Store, opts Options) *Manager {
	if opts.Launcher == nil {
		opts.Launcher = ExecLauncher{}
	}
	if opts.IdleStop <= 0 {
		opts.IdleStop = DefaultIdleStop
	}
	if opts.SilentAfter <= 0 {
		opts.SilentAfter = DefaultSilentAfter
	}
	if opts.ClaudeProjects == "" {
		opts.ClaudeProjects = defaultClaudeProjects()
	}
	if opts.Term == nil {
		el, _ := opts.Launcher.(ExecLauncher)
		opts.Term = el.Term
	}
	m := &Manager{
		store:          store,
		launcher:       opts.Launcher,
		idleStop:       opts.IdleStop,
		silentAfter:    opts.SilentAfter,
		claudeProjects: opts.ClaudeProjects,
		checkpoints:    opts.Checkpoints,
		gates:          map[string]*sync.Mutex{},
		cpWarned:       map[string]bool{},
		cpTooBig:       map[string]bool{},
		runs:           map[string]*claudeRun{},
		locks:          map[string]*sync.Mutex{},
		notify:         map[string]chan struct{}{},
		partials:       map[string]Partial{},
		allow:          map[string][]*allowRule{},
		commands:       map[string][]Command{},
		listCh:         make(chan struct{}),
		stopReaper:     make(chan struct{}),
		term:           opts.Term,
	}
	if opts.AutoTitle {
		m.titleFn = m.SummarizeTitle
	}
	stopped := interrupted(store)
	if n, err := store.StopLiveAgentThreads(); err != nil {
		log.Printf("agents: marking stopped threads: %v", err)
	} else if n > 0 {
		log.Printf("agents: %d conversation(s) were running when the node stopped; marked stopped", n)
	}
	go m.reap()
	go m.probeIdle()
	go m.catchUpLater(stopped)
	return m
}

// Close stops every tool process.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	runs := make([]*claudeRun, 0, len(m.runs))
	for _, r := range m.runs {
		runs = append(runs, r)
	}
	m.mu.Unlock()
	close(m.stopReaper)
	m.dropLogin(nil)
	for _, r := range runs {
		r.stop(2 * time.Second)
	}
}

// ── Host ────────────────────────────────────────────────────────────────

// ProviderInfo says whether a tool can run here.
type ProviderInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
	Problem   string `json:"problem,omitempty"`
}

// HostInfo describes this computer to the phone.
type HostInfo struct {
	Name           string         `json:"name"`
	Platform       string         `json:"platform"`
	OperateEnabled bool           `json:"operate_enabled"`
	Providers      []ProviderInfo `json:"providers"`
	Modes          []string       `json:"modes"`
	// Quota is the Claude account's plan as last reported here; QuotaProblem
	// says why the last probe for it failed.
	Quota        *Quota `json:"quota,omitempty"`
	QuotaProblem string `json:"quota_problem,omitempty"`
	// ProjectSync says this node keeps project folders the same as the
	// 主节点's around each turn, so any host can take any project.
	ProjectSync bool `json:"project_sync,omitempty"`
	// Login says whether the Claude account here works; nil without
	// Claude Code.
	Login *LoginStatus `json:"login,omitempty"`
}

var (
	hostNameOnce sync.Once
	hostNameVal  string
)

// hostName is what the owner calls this computer: a Mac's Computer Name
// (Alice的Mac mini) rather than its network name (home-mac-mini), and the
// host name elsewhere.
func hostName() string {
	hostNameOnce.Do(func() {
		if runtime.GOOS == "darwin" {
			if out, err := exec.Command("scutil", "--get", "ComputerName").Output(); err == nil {
				hostNameVal = strings.TrimSpace(string(out))
			}
		}
		if hostNameVal == "" {
			name, _ := os.Hostname()
			hostNameVal = strings.TrimSuffix(name, ".local")
		}
	})
	return hostNameVal
}

// Host reports this computer and its tools.
func (m *Manager) Host() HostInfo {
	claude := ProviderInfo{ID: ProviderClaude, Name: "Claude Code"}
	if inst, err := m.install(); err != nil {
		claude.Problem = err.Error()
	} else {
		claude.Available = true
		claude.Version = inst.Version
	}
	var login *LoginStatus
	if claude.Available {
		login = m.loginNow()
	}
	return HostInfo{
		Name:           hostName(),
		Platform:       runtime.GOOS,
		OperateEnabled: m.OperateEnabled(),
		Providers:      []ProviderInfo{claude},
		Modes:          []string{ModeAuto, ModeDefault, ModeAcceptEdits, ModePlan, ModeBypass},
		Quota:          m.Quota(),
		QuotaProblem:   m.QuotaProblem(),
		ProjectSync:    m.projectSync() != nil,
		Login:          login,
	}
}

// OperateEnabled is whether phones may start and steer the AI here.
func (m *Manager) OperateEnabled() bool {
	v, err := m.store.AgentSetting(SettingOperate)
	return err == nil && v == "1"
}

// SetOperateEnabled turns phone control on or off. Turning it off also stops
// every running conversation, so nothing keeps acting on an earlier order.
func (m *Manager) SetOperateEnabled(on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	if err := m.store.SetAgentSetting(SettingOperate, v); err != nil {
		return err
	}
	if !on {
		m.mu.Lock()
		ids := make([]string, 0, len(m.runs))
		for id := range m.runs {
			ids = append(ids, id)
		}
		m.mu.Unlock()
		for _, id := range ids {
			_ = m.Stop(id)
		}
	}
	m.signal("")
	return nil
}

func (m *Manager) install() (Install, error) {
	m.instMu.Lock()
	defer m.instMu.Unlock()
	if !m.instAt.IsZero() && time.Since(m.instAt) < 5*time.Minute {
		return m.inst, m.instErr
	}
	m.inst, m.instErr = m.launcher.Find(ProviderClaude)
	m.instAt = time.Now()
	return m.inst, m.instErr
}

// ── Reading ─────────────────────────────────────────────────────────────

// List returns the threads, most recent first, and a version that WaitList
// takes to wait for the next change.
func (m *Manager) List() ([]model.AgentThread, int64, error) {
	m.mu.Lock()
	v := m.version
	m.mu.Unlock()
	ts, err := m.store.ListAgentThreads(200)
	if err != nil {
		return nil, 0, err
	}
	m.mu.Lock()
	for i := range ts {
		_, ts[i].Live = m.runs[ts[i].ID]
	}
	m.mu.Unlock()
	return ts, v, nil
}

// WaitList returns once the list changed after version since, or after wait.
func (m *Manager) WaitList(ctx context.Context, since int64, wait time.Duration) ([]model.AgentThread, int64, error) {
	deadline := time.Now().Add(wait)
	for {
		m.mu.Lock()
		ch, v := m.listCh, m.version
		m.mu.Unlock()
		if v != since || wait <= 0 || !time.Now().Before(deadline) {
			return m.List()
		}
		select {
		case <-ch:
			// Several changes usually come together (a turn's last message,
			// then its end); answer once for all of them.
			sleepCtx(ctx, 150*time.Millisecond)
		case <-time.After(time.Until(deadline)):
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		}
	}
}

// Thread returns one thread.
func (m *Manager) Thread(id string) (*model.AgentThread, error) {
	t, err := m.store.GetAgentThread(id)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	_, t.Live = m.runs[id]
	m.mu.Unlock()
	return t, nil
}

// Wait returns the thread's entries after seq after. When there are none it
// waits up to wait for one, or for the streaming text to move past pv.
func (m *Manager) Wait(ctx context.Context, id string, after, pv int64, wait time.Duration) (*View, error) {
	deadline := time.Now().Add(wait)
	for {
		ch := m.watch(id)
		t, err := m.Thread(id)
		if err != nil {
			return nil, err
		}
		evs, err := m.store.AgentEvents(id, after, 500)
		if err != nil {
			return nil, err
		}
		p := m.partial(id)
		if len(evs) > 0 || p.V != pv || wait <= 0 || !time.Now().Before(deadline) {
			return &View{Thread: t, Events: evs, Partial: p}, nil
		}
		select {
		case <-ch:
			// Text streams in many small pieces; send them a few at a time.
			sleepCtx(ctx, 200*time.Millisecond)
		case <-time.After(time.Until(deadline)):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

func (m *Manager) watch(id string) chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch, ok := m.notify[id]
	if !ok {
		ch = make(chan struct{})
		m.notify[id] = ch
	}
	return ch
}

// signal wakes whoever waits on thread id, and on the list unless id is "".
func (m *Manager) signal(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ch, ok := m.notify[id]; ok {
		close(ch)
		delete(m.notify, id)
	}
	close(m.listCh)
	m.listCh = make(chan struct{})
	m.version++
}

func (m *Manager) partial(id string) Partial {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.partials[id]
}

func (m *Manager) setPartial(id, text, thinking string) {
	m.mu.Lock()
	p := m.partials[id]
	if p.Text == text && p.Thinking == thinking {
		m.mu.Unlock()
		return
	}
	p.Text, p.Thinking = text, thinking
	p.V++
	m.partials[id] = p
	ch, ok := m.notify[id]
	if ok {
		close(ch)
		delete(m.notify, id)
	}
	m.mu.Unlock()
}

// ── Changing ────────────────────────────────────────────────────────────

// apply changes thread id: fn edits the thread and returns the entries to
// add. Both are stored together, then waiters wake.
func (m *Manager) apply(id string, fn func(t *model.AgentThread) []model.AgentEvent) (*model.AgentThread, error) {
	m.writeMu.Lock()
	t, err := m.store.GetAgentThread(id)
	if err != nil {
		m.writeMu.Unlock()
		return nil, err
	}
	evs := fn(t)
	clearPartial := false
	for _, ev := range evs {
		if ev.Kind == model.AgentEvAssistant {
			clearPartial = true
		}
	}
	_, err = m.store.AppendAgentEvents(t, evs)
	if err == nil && clearPartial {
		m.mu.Lock()
		if p := m.partials[id]; p.Text != "" {
			m.partials[id] = Partial{V: p.V + 1}
		}
		m.mu.Unlock()
	}
	m.writeMu.Unlock()
	if err != nil {
		return nil, err
	}
	m.signal(id)
	m.mu.Lock()
	_, t.Live = m.runs[id]
	m.mu.Unlock()
	return t, nil
}

func (m *Manager) lock(id string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.locks[id]
	if !ok {
		l = &sync.Mutex{}
		m.locks[id] = l
	}
	return l
}

func (m *Manager) run(id string) *claudeRun {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runs[id]
}

// CreateRequest starts a conversation.
type CreateRequest struct {
	CommandID string `json:"command_id"`
	Provider  string `json:"provider"`
	Cwd       string `json:"cwd"`
	Text      string `json:"text"`
	Mode      string `json:"mode"`
	Model     string `json:"model"`
	Effort    string `json:"effort"`
	Files     []File `json:"files"`
	Origin    string `json:"-"`
}

// Create starts a conversation in req.Cwd with its first message. Sending
// the same CommandID again returns the conversation it already started.
func (m *Manager) Create(req CreateRequest) (*model.AgentThread, error) {
	if req.Provider == "" {
		req.Provider = ProviderClaude
	}
	if req.Provider != ProviderClaude {
		return nil, bad("还不支持 %s", req.Provider)
	}
	if req.Mode == "" {
		req.Mode = ModeAuto
	}
	if !validMode(req.Mode) {
		return nil, bad("不认识的权限模式 %q", req.Mode)
	}
	text := strings.TrimSpace(req.Text)
	if err := checkMessage(text, req.Files); err != nil {
		return nil, err
	}
	if !validModel(req.Model) {
		return nil, bad("模型名不对")
	}
	if !validEffort(req.Effort) {
		return nil, bad("不认识的思考强度 %q", req.Effort)
	}
	cwd := filepath.Clean(strings.TrimSpace(req.Cwd))
	if !filepath.IsAbs(cwd) {
		return nil, bad("项目目录要写完整路径")
	}
	if !fsprobe.IsDir(cwd) {
		return nil, bad("这台电脑上没有目录 %s，或者它所在的盘没有响应", cwd)
	}
	if _, err := m.install(); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	t := &model.AgentThread{
		ID:        newID(),
		Provider:  req.Provider,
		Cwd:       cwd,
		Title:     titleOf(firstLine(text, req.Files)),
		Status:    StatusStarting,
		Mode:      req.Mode,
		Model:     req.Model,
		Effort:    req.Effort,
		Origin:    req.Origin,
		Pending:   []model.AgentPending{},
		CreatedAt: now,
		UpdatedAt: now,
	}
	stored, fresh, err := m.store.CreateAgentThread(t, req.CommandID)
	if err != nil {
		return nil, err
	}
	if !fresh {
		return m.Thread(stored.ID)
	}
	m.signal("")
	if m.titleFn != nil && ownerStarted(req.Origin) && text != "" {
		go m.autoTitle(t.ID, t.Title, text)
	}
	l := m.lock(t.ID)
	l.Lock()
	defer l.Unlock()
	return m.sendLocked(t.ID, userMsg{text: text, files: req.Files})
}

// Send adds a message to a conversation, with any files: the tool gets it
// as its next turn, or right away when it is idle. A stopped conversation
// is resumed.
func (m *Manager) Send(id, commandID, text string, files ...File) (*model.AgentThread, error) {
	text = strings.TrimSpace(text)
	if err := checkMessage(text, files); err != nil {
		return nil, err
	}
	if _, err := m.store.GetAgentThread(id); err != nil {
		return nil, err
	}
	l := m.lock(id)
	l.Lock()
	defer l.Unlock()
	// Before the command is claimed: if the old process will not go, a
	// retry with the same id still works.
	if r := m.run(id); r != nil && r.stopping() {
		if !m.waitGone(id, r, m.stopWaitFor()) {
			return nil, errors.New("上一个进程还没退出，请稍后再发")
		}
	}
	fresh, err := m.store.ClaimAgentCommand(commandID, id)
	if err != nil {
		return nil, err
	}
	if !fresh {
		return m.Thread(id)
	}
	return m.sendLocked(id, userMsg{text: text, files: files})
}

// userMsg is what the owner says: text, files, or both.
type userMsg struct {
	text  string
	files []File
	// hidden: for Claude only, not shown to the owner (the note a moved
	// conversation goes on with).
	hidden bool
}

func checkMessage(text string, files []File) error {
	if text == "" && len(files) == 0 {
		return bad("消息不能为空")
	}
	if len(text) > maxMessageLen {
		return bad("一条消息最多 %d 字节", maxMessageLen)
	}
	return checkFiles(files)
}

// firstLine is what a conversation is named after: its first words, or
// the first file sent.
func firstLine(text string, files []File) string {
	if text == "" && len(files) > 0 {
		return fileName(files[0].Name)
	}
	return text
}

// sendLocked starts the tool if it is not running, then hands it msg.
// The caller holds the thread's lock.
func (m *Manager) sendLocked(id string, msg userMsg) (*model.AgentThread, error) {
	// A process being stopped is as good as gone: the message must not be
	// written to it, so wait for it to leave and start a new one.
	if r := m.run(id); r != nil && r.stopping() {
		if !m.waitGone(id, r, m.stopWaitFor()) {
			return nil, errors.New("上一个进程还没退出，请稍后再发")
		}
	}
	t, err := m.store.GetAgentThread(id)
	if err != nil {
		return nil, err
	}
	// A message after one that waits for its project waits behind it.
	if m.hasQueue(id) {
		return m.queueMsg(id, msg, "")
	}
	// The project is pulled before Claude Code starts, so it reads the
	// latest CLAUDE.md and memory too.
	if err := m.beginTurn(t); err != nil {
		if isBusy(err) {
			return m.queueMsg(id, msg, err.Error())
		}
		msg := err.Error()
		_, _ = m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
			if m.run(id) == nil {
				t.Status = StatusError
				t.Error = msg
			}
			return []model.AgentEvent{ev(model.AgentEvError, "", map[string]any{"text": "没能开始这一轮：" + msg})}
		})
		return nil, err
	}
	// The last turn's checkpoint is stored before this one starts; the
	// first turn's folder is stored as it was before anything happened.
	return m.deliverLocked(id, t, msg, nil)
}

// deliverLocked starts the tool if need be and hands it msg; the turn has
// begun (beginTurn). pre, when set, is a queued message whose entry and
// files are already stored. The caller holds the thread's lock.
func (m *Manager) deliverLocked(id string, t *model.AgentThread, msg userMsg, pre *queuedMsg) (*model.AgentThread, error) {
	var err error
	g := m.gate(id)
	g.Lock()
	m.checkpointLocked(id, true, "")
	g.Unlock()
	r := m.run(id)
	if r == nil {
		r, err = m.start(t)
		if err != nil {
			msg := err.Error()
			_, _ = m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
				t.Status = StatusError
				t.Error = msg
				return []model.AgentEvent{ev(model.AgentEvError, "", map[string]any{"text": "没能启动 Claude Code：" + msg})}
			})
			go m.endTurn(id)
			return nil, err
		}
	}
	var infos []FileInfo
	var pictures []any
	var paths []string
	if pre != nil {
		infos, pictures, paths = pre.infos, pre.pictures, pre.paths
	} else {
		infos, pictures, paths, err = m.keepFiles(id, msg.files)
	}
	if err != nil {
		why := err.Error()
		_, _ = m.apply(id, func(*model.AgentThread) []model.AgentEvent {
			return []model.AgentEvent{ev(model.AgentEvError, "", map[string]any{"text": "文件没存下来：" + why})}
		})
		return nil, err
	}
	// Stored before Claude Code sees it, so its answer can never land on the
	// timeline ahead of the question.
	note := ""
	t, err = m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
		if len(t.Pending) == 0 {
			t.Status = StatusRunning
		}
		t.Error = ""
		note, t.NextNote = t.NextNote, ""
		if pre != nil {
			return nil // its entry is on the timeline since it was queued
		}
		data := map[string]any{"text": msg.text}
		if msg.hidden {
			data["hidden"] = true
		}
		if len(infos) > 0 {
			data["files"] = infos
		}
		return []model.AgentEvent{ev(model.AgentEvUser, "", data)}
	})
	if err != nil {
		return nil, err
	}
	text := withPaths(msg.text, paths)
	if note != "" {
		text = note + "\n\n" + text
	}
	if err := r.sendUser(text, pictures...); err != nil {
		msg := err.Error()
		_, _ = m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
			if note != "" && t.NextNote == "" {
				t.NextNote = note // not told yet; goes with the next message
			}
			return []model.AgentEvent{ev(model.AgentEvError, "", map[string]any{"text": "消息没送到：" + msg})}
		})
		return nil, err
	}
	return t, nil
}

// waitGone waits up to d for r to be wholly over (out of the running set,
// its end recorded and its turn pushed); false if it is not by then.
func (m *Manager) waitGone(id string, r *claudeRun, d time.Duration) bool {
	select {
	case <-r.ended:
		return true
	case <-time.After(d):
		return false
	}
}

func (m *Manager) start(t *model.AgentThread) (*claudeRun, error) {
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return nil, errors.New("节点正在关闭")
	}
	inst, err := m.install()
	if err != nil {
		return nil, err
	}
	r, err := startClaude(m, inst, t)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.runs[t.ID] = r
	m.mu.Unlock()
	go r.loop()
	return r, nil
}

// runEnded is called once a tool process has exited.
func (m *Manager) runEnded(r *claudeRun, waitErr error, stderrTail string) {
	m.mu.Lock()
	if m.runs[r.threadID] == r {
		delete(m.runs, r.threadID)
	}
	delete(m.partials, r.threadID)
	m.mu.Unlock()
	_, err := m.apply(r.threadID, func(t *model.AgentThread) []model.AgentEvent {
		var evs []model.AgentEvent
		if waitErr != nil && !r.stopping() {
			msg := "Claude Code 意外退出了"
			if tail := strings.TrimSpace(stderrTail); tail != "" {
				msg += "：" + truncate(tail, 600)
			}
			evs = append(evs, ev(model.AgentEvError, "", map[string]any{"text": msg}))
		}
		r.smu.Lock()
		quiet := r.restartAfterTurn
		inited := r.inited
		r.smu.Unlock()
		if r.resumeAt != "" && !inited && !r.stopping() && t.ResumeAt == r.resumeAt {
			// The fork never came up (the message it was to be cut at is
			// not in the session); the next message goes on from the whole
			// of the original conversation.
			t.ResumeAt = ""
			evs = append(evs, ev(model.AgentEvNotice, "", map[string]any{"text": "没能从退回的那一轮接着聊，下一条消息会接着完整的原对话。"}))
		}
		switch {
		case t.Status == StatusError:
		case quiet && t.Status == StatusIdle:
			// Stopped to pick up a new mode; nothing changed for the owner.
		default:
			t.Status = StatusStopped
		}
		if len(t.Pending) > 0 {
			t.Pending = []model.AgentPending{}
			evs = append(evs, ev(model.AgentEvNotice, "", map[string]any{"text": "进程已退出，没回答的请求作废了"}))
		}
		return evs
	})
	if err != nil && !errors.Is(err, ErrNotFound) {
		log.Printf("agents: %s ended: %v", r.threadID, err)
	}
	// Here, not in a goroutine: whoever waits for r.ended finds the push
	// of this process's turn done and no stray one coming.
	m.endTurn(r.threadID)
	close(r.ended)
}

// Interrupt stops the turn in progress; the conversation stays open.
func (m *Manager) Interrupt(id string) (*model.AgentThread, error) {
	r := m.run(id)
	if r == nil {
		return nil, ErrNotLive
	}
	if err := r.interrupt(); err != nil {
		return nil, err
	}
	return m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
		return []model.AgentEvent{ev(model.AgentEvNotice, "", map[string]any{"text": "你打断了这一轮"})}
	})
}

// Decision answers one pending request.
type Decision struct {
	Allow   bool   `json:"allow"`
	Message string `json:"message"`
	// Always allows the same again for the rest of the conversation
	// (本次对话都允许), as the pending request's Always says.
	Always bool `json:"always,omitempty"`
}

// Respond answers what the tool is waiting on. For a question, Message is
// the owner's answer.
func (m *Manager) Respond(id, requestID string, d Decision) (*model.AgentThread, error) {
	t, err := m.store.GetAgentThread(id)
	if err != nil {
		return nil, err
	}
	var p *model.AgentPending
	for i := range t.Pending {
		if t.Pending[i].RequestID == requestID {
			p = &t.Pending[i]
		}
	}
	if p == nil {
		return nil, ErrNoSuchRequest
	}
	r := m.run(id)
	if r == nil {
		return nil, ErrNotLive
	}
	msg := strings.TrimSpace(d.Message)
	allow := d.Allow
	if p.Kind == "question" {
		// Answers go back as the tool's result: the model reads them and
		// carries on. Claude's own question form is not filled in for it.
		allow = false
		if msg == "" {
			msg = "用户没有回答，跳过了这个问题。"
		} else {
			msg = "用户在手机上回答：" + msg
		}
	} else if !allow && msg == "" {
		msg = "用户在手机上拒绝了。"
	}
	var rule *allowRule
	if allow && d.Always && p.Kind == "tool" {
		rule = r.ruleOf(requestID)
	}
	if err := r.respond(requestID, allow, msg); err != nil {
		return nil, err
	}
	decision := "deny"
	if allow {
		decision = "allow"
	} else if p.Kind == "question" {
		decision = "answer"
	}
	answered := map[string]bool{requestID: true}
	var also []string
	if rule != nil {
		m.addAllow(id, rule)
		// What else it is waiting on that the rule covers goes ahead too.
		for _, rid := range r.covered(rule) {
			if r.respond(rid, true, "") == nil {
				answered[rid] = true
				also = append(also, rid)
			}
		}
	}
	return m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
		keep := t.Pending[:0]
		for _, q := range t.Pending {
			if !answered[q.RequestID] {
				keep = append(keep, q)
			}
		}
		t.Pending = keep
		if len(t.Pending) == 0 && t.Status == StatusWaiting {
			t.Status = StatusRunning
		}
		data := map[string]any{"request_id": requestID, "decision": decision, "message": strings.TrimSpace(d.Message)}
		if rule != nil {
			data["always"] = rule.Label
		}
		evs := []model.AgentEvent{ev(model.AgentEvApprovalDone, requestID, data)}
		for _, rid := range also {
			evs = append(evs, ev(model.AgentEvApprovalDone, rid, map[string]any{
				"request_id": rid, "decision": "allow", "auto": true,
			}))
		}
		return evs
	})
}

// SetModel changes the model the conversation runs on. Claude Code takes
// the model when it starts, so the process is started again with it: at
// once when the conversation is idle, else after the turn under way (the
// session goes on, nothing is lost). "" is Claude Code's default.
func (m *Manager) SetModel(id, mdl string) (*model.AgentThread, error) {
	mdl = strings.TrimSpace(mdl)
	if !validModel(mdl) {
		return nil, bad("模型名不对")
	}
	old, err := m.store.GetAgentThread(id)
	if err != nil {
		return nil, err
	}
	if old.Model == mdl {
		return m.Thread(id)
	}
	restartNow, later := false, false
	if r := m.run(id); r != nil {
		r.smu.Lock()
		if r.busy || len(r.inputs) > 0 {
			r.restartAfterTurn, r.modelChanged, later = true, true, true
		} else {
			restartNow = true
		}
		r.smu.Unlock()
	}
	t, err := m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
		t.Model = mdl
		text := "模型改成了「" + ModelLabel(mdl) + "」"
		if later {
			text += "，这一轮做完后生效"
		}
		return []model.AgentEvent{ev(model.AgentEvNotice, "", map[string]any{"text": text})}
	})
	if err == nil && restartNow {
		if r := m.run(id); r != nil {
			r.smu.Lock()
			r.restartAfterTurn = true // ends quietly: the thread stays idle
			r.smu.Unlock()
			r.stop(3 * time.Second)
		}
	}
	return t, err
}

// SetEffort changes how hard the model thinks, the way SetModel changes
// the model: Claude Code takes it when it starts.
func (m *Manager) SetEffort(id, effort string) (*model.AgentThread, error) {
	effort = strings.TrimSpace(effort)
	if !validEffort(effort) {
		return nil, bad("不认识的思考强度 %q", effort)
	}
	old, err := m.store.GetAgentThread(id)
	if err != nil {
		return nil, err
	}
	if old.Effort == effort {
		return m.Thread(id)
	}
	restartNow, later := false, false
	if r := m.run(id); r != nil {
		r.smu.Lock()
		if r.busy || len(r.inputs) > 0 {
			r.restartAfterTurn, r.modelChanged, later = true, true, true
		} else {
			restartNow = true
		}
		r.smu.Unlock()
	}
	t, err := m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
		t.Effort = effort
		text := "思考强度改成了「" + EffortLabel(effort) + "」"
		if later {
			text += "，这一轮做完后生效"
		}
		return []model.AgentEvent{ev(model.AgentEvNotice, "", map[string]any{"text": text})}
	})
	if err == nil && restartNow {
		if r := m.run(id); r != nil {
			r.smu.Lock()
			r.restartAfterTurn = true
			r.smu.Unlock()
			r.stop(3 * time.Second)
		}
	}
	return t, err
}

func validEffort(e string) bool {
	switch e {
	case "", "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

// EffortLabel is how an effort level is named to the owner.
func EffortLabel(e string) string {
	switch e {
	case "":
		return "Medium"
	case "xhigh":
		return "Extra"
	}
	return strings.ToUpper(e[:1]) + e[1:]
}

// ModelLabel is how a model is named to the owner.
func ModelLabel(mdl string) string {
	switch strings.ToLower(mdl) {
	case "":
		return "默认"
	case "opus":
		return "Opus"
	case "sonnet":
		return "Sonnet"
	case "haiku":
		return "Haiku"
	}
	return mdl
}

// SetMode changes what the tool may do without asking, from its next step.
func (m *Manager) SetMode(id, mode string) (*model.AgentThread, error) {
	if !validMode(mode) {
		return nil, bad("不认识的权限模式 %q", mode)
	}
	if _, err := m.store.GetAgentThread(id); err != nil {
		return nil, err
	}
	restartNow, later := false, false
	if r := m.run(id); r != nil {
		if err := r.control(map[string]any{"subtype": "set_permission_mode", "mode": mode}); err != nil {
			return nil, err
		}
		// The ask rules are read once, when Claude Code starts: a mode that
		// asks about other tools needs a new process, which the next
		// message resumes the conversation in.
		r.smu.Lock()
		if !sameRules(r.rulesMode, mode) {
			if r.busy || len(r.inputs) > 0 {
				r.restartAfterTurn, later = true, true
			} else {
				restartNow = true
			}
		} else if !r.modelChanged {
			r.restartAfterTurn = false
		}
		r.smu.Unlock()
	}
	t, err := m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
		if t.Mode == mode {
			return nil
		}
		t.Mode = mode
		text := "权限模式改成了「" + ModeLabel(mode) + "」"
		if later {
			text += "，这一轮做完后生效"
		}
		return []model.AgentEvent{ev(model.AgentEvNotice, "", map[string]any{"text": text})}
	})
	if err == nil && restartNow {
		if r := m.run(id); r != nil {
			r.smu.Lock()
			r.restartAfterTurn = true // ends quietly: the thread stays idle
			r.smu.Unlock()
			r.stop(3 * time.Second)
		}
	}
	return t, err
}

// maxTitleRunes bounds a conversation's name.
const maxTitleRunes = 60

// Rename gives a conversation the owner's own name for it. It changes only
// the name: the conversation keeps its place in the list and its process.
func (m *Manager) Rename(id, title string) (*model.AgentThread, error) {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return nil, bad("名字不能为空")
	}
	if utf8.RuneCountInString(title) > maxTitleRunes {
		return nil, bad("名字最多 %d 个字", maxTitleRunes)
	}
	m.writeMu.Lock()
	err := m.store.RenameAgentThread(id, title)
	m.writeMu.Unlock()
	if err != nil {
		return nil, err
	}
	m.signal(id)
	return m.Thread(id)
}

// Delete stops a conversation and removes it from rwc: its entries
// and its place in the lists. Claude Code's own record of the session and
// the project's files stay where they are.
func (m *Manager) Delete(id string) error {
	if _, err := m.store.GetAgentThread(id); err != nil {
		return err
	}
	if err := m.Stop(id); err != nil {
		return err
	}
	l := m.lock(id)
	l.Lock()
	defer l.Unlock()
	if r := m.run(id); r != nil && !m.waitGone(id, r, m.stopWaitFor()) {
		return errors.New("这个对话的进程还没退出，请稍后再删")
	}
	m.writeMu.Lock()
	err := m.store.DeleteAgentThread(id)
	m.writeMu.Unlock()
	if err != nil {
		return err
	}
	m.signal(id)
	m.signal("")
	return nil
}

// Archive files a conversation away (archived true) or brings it back. A
// running one is stopped first: an archived conversation is not left
// working out of sight.
func (m *Manager) Archive(id string, archived bool) (*model.AgentThread, error) {
	if _, err := m.store.GetAgentThread(id); err != nil {
		return nil, err
	}
	if archived {
		if err := m.Stop(id); err != nil {
			return nil, err
		}
	}
	m.writeMu.Lock()
	err := m.store.ArchiveAgentThread(id, archived)
	m.writeMu.Unlock()
	if err != nil {
		return nil, err
	}
	m.signal(id)
	return m.Thread(id)
}

// Stop ends the tool's process. The conversation stays; the next message
// resumes it.
func (m *Manager) Stop(id string) error {
	l := m.lock(id)
	l.Lock()
	defer l.Unlock()
	r := m.run(id)
	if r == nil {
		return nil
	}
	r.stop(3 * time.Second)
	return nil
}

// reap stops processes of conversations that sat finished for idleStop.
func (m *Manager) reap() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-m.stopReaper:
			return
		case <-tick.C:
		}
		m.idleCompact(time.Now())
		m.mu.Lock()
		var idle []string
		for id, r := range m.runs {
			if r.idleSince(m.idleStop) {
				idle = append(idle, id)
			}
		}
		m.mu.Unlock()
		for _, id := range idle {
			t, err := m.store.GetAgentThread(id)
			if err == nil && t.Status == StatusIdle {
				_ = m.Stop(id)
			}
		}
	}
}

// ── Helpers ─────────────────────────────────────────────────────────────

func validMode(mode string) bool {
	switch mode {
	case ModeAuto, ModePlan, ModeDefault, ModeAcceptEdits, ModeBypass:
		return true
	}
	return false
}

// ModeLabel is how the owner sees a mode.
func ModeLabel(mode string) string {
	switch mode {
	case ModeAuto:
		return "Auto"
	case ModePlan:
		return "计划模式"
	case ModeDefault:
		return "逐项批准"
	case ModeAcceptEdits:
		return "自动接受编辑"
	case ModeBypass:
		return "跳过所有权限"
	}
	return mode
}

func validModel(m string) bool {
	if m == "" {
		return true
	}
	if len(m) > 80 {
		return false
	}
	for _, c := range m {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '[' || c == ']') {
			return false
		}
	}
	return true
}

func newID() string {
	var b [9]byte
	_, _ = rand.Read(b[:])
	return "t_" + hex.EncodeToString(b[:])
}

func titleOf(text string) string {
	line := strings.TrimSpace(strings.SplitN(text, "\n", 2)[0])
	return truncate(line, 40)
}

// truncate cuts s to n runes, marking the cut.
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

func ev(kind, item string, data any) model.AgentEvent {
	b, err := json.Marshal(data)
	if err != nil {
		b = []byte(`{}`)
	}
	return model.AgentEvent{Kind: kind, ItemID: item, Data: b}
}
