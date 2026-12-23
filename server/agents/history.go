package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/fsprobe"
	"github.com/lee7282007/rwc/server/model"
)

// Conversations Claude Code had on this computer outside rwc — in the
// Claude desktop app, in a terminal — are read from its own transcripts
// under ~/.claude/projects. The phone lists them, reads them as they grow,
// and can carry one on here: that makes a rwc thread that resumes the
// same Claude session, with the transcript's recent history copied in.
//
// The transcripts are Claude Code's private format and can be hundreds of
// megabytes, so only a window at each end of a file is ever read, and what a
// file says is cached until it changes. T3 Code does the same import
// (AgentSessionImporter); the lessons from its issues shaped this one: list
// sessions whenever asked, not once at setup; follow the transcript's live
// branch, not every record; refresh a session that grew; and say when it is
// probably still open somewhere else, since Claude Code itself has no lock
// against two processes writing one session.

// Where a session was started.
const (
	SourceDesktop  = "desktop"  // the Claude desktop app
	SourceTerminal = "terminal" // claude in a terminal
	SourceIDE      = "ide"      // an editor extension
	SourceOther    = "other"    // a script or another app (claude -p, the SDK)
)

// DiskSession is a Claude Code conversation found on this computer.
type DiskSession struct {
	ID        string    `json:"id"`
	Provider  string    `json:"provider"`
	Cwd       string    `json:"cwd"`
	Title     string    `json:"title"`
	Source    string    `json:"source"`
	LastText  string    `json:"last_text,omitempty"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updated_at"`
	// Active is whether its transcript was written to just now: it is
	// probably still open where it was started.
	Active bool `json:"active"`
}

// SessionView is a session's recent history on its live branch.
type SessionView struct {
	Session DiskSession        `json:"session"`
	Events  []model.AgentEvent `json:"events"`
}

var (
	// ErrSessionNotFound is a session id with no transcript here.
	ErrSessionNotFound = errors.New("这台电脑上没有这个对话")
	// ErrActiveElsewhere refuses to carry on a session another program is
	// writing to; the owner may insist.
	ErrActiveElsewhere = errors.New("这个对话刚刚还在别处进行，可能还开着。两边同时继续会互相打乱")
)

const (
	// activeWindow is how recently a transcript was written to for its
	// session to count as still open.
	activeWindow = 90 * time.Second
	// sessionMaxAge bounds the list to recent work.
	sessionMaxAge = 30 * 24 * time.Hour
	maxSessions   = 60
	headWindow    = 2 << 20
	metaTail      = 1 << 20
	viewTail      = 6 << 20
	maxViewEvents = 400
	// maxImported is how much history a carried-on session brings along.
	maxImported = 200
	// importPrefix marks the command that carried a session on, so doing it
	// twice gives the same thread.
	importPrefix = "import:"
)

var sessionIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// defaultClaudeProjects is where Claude Code keeps its transcripts.
func defaultClaudeProjects() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "projects")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "projects")
}

type metaEntry struct {
	size int64
	mod  time.Time
	s    DiskSession
	ok   bool
}

type sessionCache struct {
	mu      sync.Mutex
	entries map[string]metaEntry
}

func (c *sessionCache) meta(path string, info os.FileInfo) (DiskSession, bool) {
	c.mu.Lock()
	e, hit := c.entries[path]
	c.mu.Unlock()
	if hit && e.size == info.Size() && e.mod.Equal(info.ModTime()) {
		return e.s, e.ok
	}
	s, ok := readSessionMeta(path, info)
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]metaEntry{}
	}
	c.entries[path] = metaEntry{size: info.Size(), mod: info.ModTime(), s: s, ok: ok}
	c.mu.Unlock()
	return s, ok
}

// Sessions lists the recent Claude Code conversations on this computer that
// rwc does not already hold, most recent first.
func (m *Manager) Sessions() ([]DiskSession, error) {
	files, err := filepath.Glob(filepath.Join(m.claudeProjects, "*", "*.jsonl"))
	if err != nil {
		return nil, err
	}
	type cand struct {
		path string
		info os.FileInfo
	}
	cutoff := time.Now().Add(-sessionMaxAge)
	var cands []cand
	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil || info.IsDir() || info.ModTime().Before(cutoff) {
			continue
		}
		if !sessionIDRe.MatchString(strings.TrimSuffix(filepath.Base(f), ".jsonl")) {
			continue
		}
		cands = append(cands, cand{f, info})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].info.ModTime().After(cands[j].info.ModTime()) })

	held, err := m.heldSessions()
	if err != nil {
		return nil, err
	}
	out := []DiskSession{}
	for _, c := range cands {
		if len(out) >= maxSessions {
			break
		}
		id := strings.TrimSuffix(filepath.Base(c.path), ".jsonl")
		if held[id] {
			continue
		}
		s, ok := m.sessions.meta(c.path, c.info)
		if !ok {
			continue
		}
		s.Active = time.Since(c.info.ModTime()) < activeWindow
		out = append(out, s)
	}
	return out, nil
}

// heldSessions are the Claude sessions rwc threads already stand for:
// the ones they run and the ones they were carried on from.
func (m *Manager) heldSessions() (map[string]bool, error) {
	held := map[string]bool{}
	ts, err := m.store.ListAgentThreads(500)
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		if t.ProviderSession != "" {
			held[t.ProviderSession] = true
		}
	}
	imports, err := m.store.AgentImports()
	if err != nil {
		return nil, err
	}
	for cmd := range imports {
		held[strings.TrimPrefix(cmd, importPrefix)] = true
	}
	return held, nil
}

func (m *Manager) sessionFile(id string) (string, os.FileInfo, error) {
	if !sessionIDRe.MatchString(id) {
		return "", nil, ErrSessionNotFound
	}
	files, _ := filepath.Glob(filepath.Join(m.claudeProjects, "*", id+".jsonl"))
	var best string
	var bestInfo os.FileInfo
	for _, f := range files {
		if info, err := os.Stat(f); err == nil && !info.IsDir() && (bestInfo == nil || info.ModTime().After(bestInfo.ModTime())) {
			best, bestInfo = f, info
		}
	}
	if best == "" {
		return "", nil, ErrSessionNotFound
	}
	return best, bestInfo, nil
}

// Session reads one session's recent history. With wait > 0 and a size the
// client has already seen, it waits for the transcript to change first.
func (m *Manager) Session(ctx context.Context, id string, seenSize int64, wait time.Duration) (*SessionView, error) {
	path, info, err := m.sessionFile(id)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for wait > 0 && info.Size() == seenSize && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
		if path, info, err = m.sessionFile(id); err != nil {
			return nil, err
		}
	}
	s, ok := m.sessions.meta(path, info)
	if !ok {
		s = DiskSession{ID: id, Provider: ProviderClaude, Size: info.Size(), UpdatedAt: info.ModTime().UTC()}
	}
	s.Active = time.Since(info.ModTime()) < activeWindow
	evs := readSessionEvents(path, info.Size())
	if len(evs) > maxViewEvents {
		evs = evs[len(evs)-maxViewEvents:]
	}
	for i := range evs {
		evs[i].Seq = int64(i + 1)
	}
	return &SessionView{Session: s, Events: evs}, nil
}

// Continue carries a session on in rwc: a thread that resumes the same
// Claude session in its folder, starting with the session's recent history.
// The tool starts with the first message sent to it. Doing it again returns
// the same thread. A session written to just now is refused unless force.
func (m *Manager) Continue(id string, force bool) (*model.AgentThread, error) {
	imports, err := m.store.AgentImports()
	if err != nil {
		return nil, err
	}
	if tid, ok := imports[importPrefix+id]; ok {
		return m.Thread(tid)
	}
	path, info, err := m.sessionFile(id)
	if err != nil {
		return nil, err
	}
	if time.Since(info.ModTime()) < activeWindow && !force {
		return nil, ErrActiveElsewhere
	}
	s, ok := m.sessions.meta(path, info)
	if !ok || s.Cwd == "" {
		return nil, bad("这个对话的记录里找不到项目目录，没法接着做")
	}
	if !fsprobe.IsDir(s.Cwd) {
		return nil, bad("这台电脑上已经没有目录 %s", s.Cwd)
	}
	now := time.Now().UTC()
	title := s.Title
	if title == "" {
		title = "接着做的对话"
	}
	t := &model.AgentThread{
		ID:              newID(),
		Provider:        ProviderClaude,
		ProviderSession: id,
		Cwd:             s.Cwd,
		Title:           truncate(title, maxTitleRunes),
		Status:          StatusIdle,
		Mode:            ModeDefault,
		Origin:          "imported",
		Pending:         []model.AgentPending{},
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	stored, fresh, err := m.store.CreateAgentThread(t, importPrefix+id)
	if err != nil {
		return nil, err
	}
	if !fresh {
		return m.Thread(stored.ID)
	}
	history := readSessionEvents(path, info.Size())
	if len(history) > maxImported {
		history = history[len(history)-maxImported:]
	}
	evs := make([]model.AgentEvent, 0, len(history)+2)
	evs = append(evs, ev(model.AgentEvNotice, "", map[string]any{
		"text": "下面是这个对话在" + SourceLabel(s.Source) + "里的记录。在这里发消息，会接着同一个 Claude Code 对话做。",
	}))
	for _, e := range history {
		e.Seq = 0
		evs = append(evs, e)
	}
	evs = append(evs, ev(model.AgentEvNotice, "", map[string]any{"text": "以上是之前的记录"}))
	return m.apply(t.ID, func(t *model.AgentThread) []model.AgentEvent {
		t.LastText = s.LastText
		return evs
	})
}

// SourceLabel is how the owner names where a session was started.
func SourceLabel(source string) string {
	switch source {
	case SourceDesktop:
		return "Claude 桌面端"
	case SourceTerminal:
		return "终端"
	case SourceIDE:
		return "编辑器"
	}
	return "其他程序"
}

func sourceOf(entrypoint string) string {
	switch {
	case entrypoint == "claude-desktop":
		return SourceDesktop
	case entrypoint == "cli":
		return SourceTerminal
	case strings.Contains(entrypoint, "vscode"), strings.Contains(entrypoint, "jetbrains"), strings.Contains(entrypoint, "ide"):
		return SourceIDE
	}
	return SourceOther
}

// ── Reading transcripts ─────────────────────────────────────────────────

// tRecord is the part of a transcript line rwc reads.
type tRecord struct {
	Type              string          `json:"type"`
	UUID              string          `json:"uuid"`
	ParentUUID        *string         `json:"parentUuid"`
	LogicalParentUUID string          `json:"logicalParentUuid"`
	SessionID         string          `json:"sessionId"`
	Cwd               string          `json:"cwd"`
	Entrypoint        string          `json:"entrypoint"`
	IsSidechain       bool            `json:"isSidechain"`
	IsMeta            bool            `json:"isMeta"`
	IsCompactSummary  bool            `json:"isCompactSummary"`
	IsAPIError        bool            `json:"isApiErrorMessage"`
	Error             string          `json:"error"`
	PromptSource      string          `json:"promptSource"`
	Origin            *tOrigin        `json:"origin"`
	Timestamp         time.Time       `json:"timestamp"`
	Message           json.RawMessage `json:"message"`
	CustomTitle       string          `json:"customTitle"`
}

type tOrigin struct {
	Kind string `json:"kind"`
}

// readWindow returns the whole lines in n bytes of f from off; a line cut by
// either edge of the window is dropped.
func readWindow(f *os.File, size, off, n int64) [][]byte {
	if off < 0 {
		off = 0
	}
	if off+n > size {
		n = size - off
	}
	if n <= 0 {
		return nil
	}
	buf := make([]byte, n)
	got, err := f.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	buf = buf[:got]
	if off > 0 {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return nil
		}
		buf = buf[i+1:]
	}
	if off+int64(got) < size {
		i := bytes.LastIndexByte(buf, '\n')
		if i < 0 {
			return nil
		}
		buf = buf[:i]
	}
	var lines [][]byte
	for _, l := range bytes.Split(buf, []byte{'\n'}) {
		if len(bytes.TrimSpace(l)) > 0 {
			lines = append(lines, l)
		}
	}
	return lines
}

func parseRecords(lines [][]byte) []tRecord {
	out := make([]tRecord, 0, len(lines))
	for _, l := range lines {
		var r tRecord
		if json.Unmarshal(l, &r) == nil && r.Type != "" {
			out = append(out, r)
		}
	}
	return out
}

// readSessionMeta reads what the list shows: where the session ran, its
// name, what it said last. False for a file with no conversation in it.
func readSessionMeta(path string, info os.FileInfo) (DiskSession, bool) {
	s := DiskSession{
		ID:        strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		Provider:  ProviderClaude,
		Size:      info.Size(),
		UpdatedAt: info.ModTime().UTC(),
	}
	f, err := os.Open(path)
	if err != nil {
		return s, false
	}
	defer f.Close()
	size := info.Size()
	head := parseRecords(readWindow(f, size, 0, headWindow))
	var tail []tRecord
	if size > headWindow {
		tail = parseRecords(readWindow(f, size, size-metaTail, metaTail))
	} else {
		tail = head
	}
	entry, firstPrompt := "", ""
	for _, r := range head {
		if s.Cwd == "" && r.Cwd != "" && filepath.IsAbs(r.Cwd) {
			s.Cwd = filepath.Clean(r.Cwd)
		}
		if entry == "" && r.Entrypoint != "" {
			entry = r.Entrypoint
		}
		if r.Type == "custom-title" && r.CustomTitle != "" {
			s.Title = r.CustomTitle
		}
		if firstPrompt == "" && r.Type == "user" && !r.IsSidechain {
			if text, _ := userText(&r); text != "" {
				firstPrompt = text
			}
		}
	}
	for _, r := range tail {
		if r.Type == "custom-title" && r.CustomTitle != "" {
			s.Title = r.CustomTitle
		}
		if r.Type == "assistant" && !r.IsSidechain && !r.IsAPIError {
			var c cliContent
			if json.Unmarshal(r.Message, &c) == nil {
				for _, b := range c.Content {
					if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
						s.LastText = truncate(strings.TrimSpace(b.Text), 200)
					}
				}
			}
		}
	}
	if s.Title == "" {
		s.Title = titleOf(firstPrompt)
	}
	s.Source = sourceOf(entry)
	return s, s.Title != "" || s.LastText != ""
}

// readSessionEvents turns the end of a transcript into timeline entries,
// following its live branch: a rewind leaves the abandoned turns in the file,
// and only the chain that leads to the newest message is the conversation.
func readSessionEvents(path string, size int64) []model.AgentEvent {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	recs := parseRecords(readWindow(f, size, size-viewTail, viewTail))
	byUUID := make(map[string]int, len(recs))
	leaf := -1
	for i, r := range recs {
		if r.UUID == "" {
			continue
		}
		byUUID[r.UUID] = i
		if (r.Type == "user" || r.Type == "assistant") && !r.IsSidechain {
			leaf = i
		}
	}
	if leaf < 0 {
		return nil
	}
	var chain []int
	seen := map[int]bool{}
	for i, ok := leaf, true; ok && !seen[i]; {
		seen[i] = true
		chain = append(chain, i)
		r := recs[i]
		next := r.LogicalParentUUID
		if r.ParentUUID != nil && *r.ParentUUID != "" {
			next = *r.ParentUUID
		}
		if next == "" {
			break
		}
		i, ok = byUUID[next]
	}
	var evs []model.AgentEvent
	for k := len(chain) - 1; k >= 0; k-- {
		evs = append(evs, recordEvents(&recs[chain[k]])...)
	}
	return evs
}

// systemTagRe matches what Claude Code adds to a prompt for the model, not
// for the person: reminders, hook output, slash-command plumbing.
var systemTagRe = regexp.MustCompile(`(?s)<(system-reminder|command-name|command-message|command-args|local-command-stdout|local-command-stderr|local-command-caveat)>.*?</(system-reminder|command-name|command-message|command-args|local-command-stdout|local-command-stderr|local-command-caveat)>`)

// userText is what the person typed in a user record; images is how many
// pictures came with it. Empty for tool results and for what Claude Code
// or another program put there.
func userText(r *tRecord) (text string, images int) {
	if r.IsMeta || r.IsCompactSummary || r.PromptSource == "system" {
		return "", 0
	}
	if r.Origin != nil && r.Origin.Kind != "" && r.Origin.Kind != "human" {
		return "", 0
	}
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(r.Message, &msg) != nil {
		return "", 0
	}
	var parts []string
	var s string
	if json.Unmarshal(msg.Content, &s) == nil {
		parts = append(parts, s)
	} else {
		var blocks []cliBlock
		_ = json.Unmarshal(msg.Content, &blocks)
		for _, b := range blocks {
			switch b.Type {
			case "text":
				parts = append(parts, b.Text)
			case "image":
				images++
			}
		}
	}
	text = strings.TrimSpace(systemTagRe.ReplaceAllString(strings.Join(parts, "\n"), ""))
	return text, images
}

func recordEvents(r *tRecord) []model.AgentEvent {
	at := r.Timestamp.UTC()
	stamp := func(e model.AgentEvent) model.AgentEvent {
		e.At = at
		return e
	}
	switch r.Type {
	case "user":
		var evs []model.AgentEvent
		text, images := userText(r)
		if images > 0 {
			if text != "" {
				text += "\n"
			}
			if images > 5 {
				images = 5
			}
			text += strings.Repeat("[图片]", images)
		}
		if text != "" {
			data := map[string]any{"text": truncate(text, maxMessageLen)}
			if isGoOn(text) || text == "/compact" {
				data["hidden"] = true
			}
			evs = append(evs, stamp(ev(model.AgentEvUser, r.UUID, data)))
		}
		var msg struct {
			Content []cliBlock `json:"content"`
		}
		if json.Unmarshal(r.Message, &msg) == nil {
			for _, b := range msg.Content {
				if b.Type == "tool_result" {
					evs = append(evs, stamp(ev(model.AgentEvToolResult, b.ToolUseID, map[string]any{
						"is_error": b.IsError, "output": truncate(resultText(b.Content), maxOutputLen),
					})))
				}
			}
		}
		return evs
	case "assistant":
		var c cliContent
		if json.Unmarshal(r.Message, &c) != nil {
			return nil
		}
		var evs []model.AgentEvent
		for i, b := range c.Content {
			switch b.Type {
			case "text":
				if strings.TrimSpace(b.Text) == "" {
					continue
				}
				kind, text := model.AgentEvAssistant, b.Text
				if r.IsAPIError {
					kind, text = model.AgentEvError, apiErrorText(r.Error, b.Text, false)
				}
				evs = append(evs, stamp(ev(kind, r.UUID+":"+strconv.Itoa(i), map[string]any{"text": text})))
			case "thinking":
				evs = append(evs, stamp(ev(model.AgentEvThinking, r.UUID+":"+strconv.Itoa(i), thinkingData(b.Thinking))))
			case "tool_use":
				evs = append(evs, stamp(ev(model.AgentEvToolCall, b.ID, map[string]any{
					"tool": b.Name, "summary": toolSummary(b.Name, b.Input), "input": clipJSON(b.Input, maxInputLen),
				})))
			}
		}
		return evs
	}
	return nil
}
