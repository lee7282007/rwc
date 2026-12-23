package agents

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// Claude Code is driven through its stream-json mode, the protocol its own
// Agent SDK speaks (T3 Code uses that SDK; Go has none, so this speaks the
// protocol directly). One JSON object per line each way:
//
//	in:  {"type":"user","message":{"role":"user","content":[...]}}
//	in:  {"type":"control_request","request_id":…,"request":{"subtype":"initialize"|"interrupt"|"set_permission_mode",…}}
//	out: {"type":"system","subtype":"init",…}   once per process, with session_id
//	out: {"type":"stream_event","event":{…}}    text as it is written
//	out: {"type":"assistant","message":{…}}     a finished message: text, tool_use
//	out: {"type":"user","message":{…}}          tool results
//	out: {"type":"result",…}                    the turn is over
//	out: {"type":"control_request","request":{"subtype":"can_use_tool",…}}  approval, answered with a control_response
//
// --permission-prompt-tool stdio is what makes it ask over this pipe instead
// of deciding alone. The mode is always passed explicitly: the owner's own
// settings may default to bypassPermissions, and then nothing would ever be
// asked. The recorded sessions in testdata/claude pin this down; record new
// ones when Claude Code changes (see claude_test.go).

// askRules are the tools a mode always asks about. The owner's own Claude
// settings may allow tools outright ("allow": ["Bash", "Write"]), and an
// allowed tool is never asked about whatever the mode — so 逐项批准 would ask
// nothing. Claude Code weighs ask rules above allow rules, so passing these
// makes each mode mean what the phone says it means. 完全放开 adds none:
// it runs as the owner's own settings say.
func askRules(mode string) []string {
	switch mode {
	case ModePlan, ModeDefault:
		return []string{"Bash", "Write", "Edit", "MultiEdit", "NotebookEdit", "WebFetch"}
	case ModeAcceptEdits:
		return []string{"Bash", "WebFetch"}
	}
	return nil
}

func sameRules(a, b string) bool {
	return strings.Join(askRules(a), ",") == strings.Join(askRules(b), ",")
}

func claudeArgs(t *model.AgentThread) []string {
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		// The model's thinking as a summary to show, not withheld.
		"--thinking-display", "summarized",
		"--permission-prompt-tool", "stdio",
		"--permission-mode", t.Mode,
	}
	if ask := askRules(t.Mode); len(ask) > 0 {
		b, _ := json.Marshal(map[string]any{"permissions": map[string]any{"ask": ask}})
		args = append(args, "--settings", string(b))
	}
	if t.Model != "" {
		args = append(args, "--model", t.Model)
	}
	effort := t.Effort
	if effort == "" {
		effort = DefaultEffort
	}
	args = append(args, "--effort", effort)
	if t.ProviderSession != "" {
		args = append(args, "--resume", t.ProviderSession)
		// A rewound conversation: the session cut at that message, as a
		// session of its own (Claude Code's hidden flag, which its SDK's
		// resumeSessionAt uses).
		if t.ResumeAt != "" {
			args = append(args, "--resume-session-at", t.ResumeAt, "--fork-session")
		}
	}
	return args
}

type claudeRun struct {
	m        *Manager
	threadID string
	proc     Process
	viaToken bool // runs on the account logged in from rwc

	wmu     sync.Mutex // stdin
	stdin   io.WriteCloser
	nextReq int

	smu        sync.Mutex
	inputs     map[string]json.RawMessage // pending approval → the tool input to allow
	tools      map[string]string          // pending approval → its tool
	rules      map[string]*allowRule      // pending approval → what 本次对话都允许 adds
	seen       map[string]bool            // finished items already stored
	partialBuf strings.Builder
	partialThk strings.Builder // thinking still being written
	partialMsg string
	lastActive time.Time
	// ctxTokens is the context the last main reply read (its usage).
	ctxTokens int
	busy      bool
	halting   bool
	heard     bool // it has printed something
	exited    bool
	// rulesMode is the mode whose askRules this process was started with;
	// restartAfterTurn stops it at the end of the turn so the next message
	// starts one with the rules of the mode chosen since.
	rulesMode        string
	restartAfterTurn bool
	// modelChanged: the restart after the turn is for a new model, so a
	// mode change must not call it off.
	modelChanged bool
	// limitHit says the account's plan quota ran out during this turn;
	// limitText is what Claude Code said about it.
	limitHit  bool
	limitText string
	// lastUUID is the tool's last message of the session so far, which
	// --resume-session-at can cut the session at.
	lastUUID string
	// resumeAt is the ResumeAt this process was started with; inited says
	// it came up (its system/init arrived).
	resumeAt string
	inited   bool
	// ended is closed when runEnded is through.
	ended chan struct{}

	stderr *tailBuffer
}

// silentHint explains a tool that started but says nothing. On a Mac the
// usual cause is a privacy prompt: the tool runs as part of rwc, so
// macOS asks the owner, at the computer, before it may read folders such
// as Documents, and the tool waits until someone answers.
func silentHint(goos string) string {
	if goos == "darwin" {
		return "Claude Code 启动后一直没有回应。如果这台 Mac 上弹出了「rwc 想要访问…」的窗口，请在电脑上点「允许」，它就会接着做。"
	}
	return "Claude Code 启动后一直没有回应，请到这台电脑上看看是不是有窗口在等你确认。"
}

// watchSilence adds silentHint to the timeline if the tool printed nothing
// within the manager's silentAfter.
func (r *claudeRun) watchSilence() {
	time.Sleep(r.m.silentAfter)
	r.smu.Lock()
	quiet := !r.heard && !r.exited
	r.smu.Unlock()
	if !quiet {
		return
	}
	_, _ = r.m.apply(r.threadID, func(t *model.AgentThread) []model.AgentEvent {
		return []model.AgentEvent{ev(model.AgentEvNotice, "", map[string]any{"text": silentHint(runtime.GOOS)})}
	})
}

func startClaude(m *Manager, inst Install, t *model.AgentThread) (*claudeRun, error) {
	args := claudeArgs(t)
	// Files sent with messages are kept outside the project: Claude Code
	// may read them there without asking.
	ref := filepath.Dir(m.claudeProjects)
	if root := m.filesRoot(); makeDirs(ref, ref, root) == nil {
		args = append(args, "--add-dir", root)
	}
	p, err := m.launcher.Launch(Spec{Path: inst.Path, Args: args, Dir: t.Cwd, Env: m.claudeEnv(inst.Env)})
	if err != nil {
		return nil, err
	}
	resumeAt := ""
	if t.ProviderSession != "" {
		resumeAt = t.ResumeAt // what claudeArgs passed
	}
	r := &claudeRun{
		m:          m,
		threadID:   t.ID,
		proc:       p,
		viaToken:   m.token() != "",
		stdin:      p.Stdin(),
		inputs:     map[string]json.RawMessage{},
		tools:      map[string]string{},
		rules:      map[string]*allowRule{},
		seen:       map[string]bool{},
		lastActive: time.Now(),
		stderr:     newTailBuffer(4096),
		rulesMode:  t.Mode,
		resumeAt:   resumeAt,
		ended:      make(chan struct{}),
	}
	if err := r.control(map[string]any{"subtype": "initialize", "hooks": nil}); err != nil {
		_ = p.Kill()
		return nil, err
	}
	return r, nil
}

// loop reads the tool's output until it exits.
func (r *claudeRun) loop() {
	stderrDone := make(chan struct{})
	if se := r.proc.Stderr(); se != nil {
		go func() {
			_, _ = io.Copy(r.stderr, se)
			close(stderrDone)
		}()
	} else {
		close(stderrDone)
	}
	sc := bufio.NewScanner(r.proc.Stdout())
	// The initialize answer lists every command and skill: it runs long.
	sc.Buffer(make([]byte, 64*1024), 32*1024*1024)
	go r.watchSilence()
	for sc.Scan() {
		line := sc.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		r.smu.Lock()
		r.heard = true
		r.smu.Unlock()
		var msg cliMsg
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		r.handle(&msg)
	}
	if err := sc.Err(); err != nil {
		log.Printf("agents: %s: reading claude: %v", r.threadID, err)
	}
	// Wait closes the stderr pipe, so read what it said first; a child that
	// inherited the pipe could hold it open, hence the limit.
	select {
	case <-stderrDone:
	case <-time.After(2 * time.Second):
	}
	waitErr := r.proc.Wait()
	r.smu.Lock()
	r.exited = true
	r.smu.Unlock()
	r.m.runEnded(r, waitErr, r.stderr.String())
}

func (r *claudeRun) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if _, err := r.stdin.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("Claude Code 没在听了：%w", err)
	}
	return nil
}

func (r *claudeRun) control(req map[string]any) error {
	r.wmu.Lock()
	r.nextReq++
	id := fmt.Sprintf("pb_%d", r.nextReq)
	r.wmu.Unlock()
	return r.write(map[string]any{"type": "control_request", "request_id": id, "request": req})
}

// sendUser hands Claude Code a message: any pictures, then the text.
func (r *claudeRun) sendUser(text string, pictures ...any) error {
	r.smu.Lock()
	if !r.busy {
		r.limitHit, r.limitText = false, ""
	}
	r.busy = true
	r.lastActive = time.Now()
	r.smu.Unlock()
	content := append(append([]any{}, pictures...), map[string]any{"type": "text", "text": text})
	return r.write(map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": content},
		"parent_tool_use_id": nil,
		"session_id":         "",
	})
}

func (r *claudeRun) interrupt() error {
	return r.control(map[string]any{"subtype": "interrupt"})
}

func (r *claudeRun) respond(requestID string, allow bool, message string) error {
	r.smu.Lock()
	input, ok := r.inputs[requestID]
	delete(r.inputs, requestID)
	delete(r.tools, requestID)
	delete(r.rules, requestID)
	r.smu.Unlock()
	if !ok {
		return ErrNoSuchRequest
	}
	var resp map[string]any
	if allow {
		if len(input) == 0 {
			input = json.RawMessage(`{}`)
		}
		resp = map[string]any{"behavior": "allow", "updatedInput": input}
	} else {
		resp = map[string]any{"behavior": "deny", "message": message}
	}
	return r.write(map[string]any{
		"type":     "control_response",
		"response": map[string]any{"subtype": "success", "request_id": requestID, "response": resp},
	})
}

// ruleOf is what 本次对话都允许 adds for a pending request.
func (r *claudeRun) ruleOf(requestID string) *allowRule {
	r.smu.Lock()
	defer r.smu.Unlock()
	return r.rules[requestID]
}

// covered lists the pending requests a rule allows.
func (r *claudeRun) covered(rule *allowRule) []string {
	r.smu.Lock()
	defer r.smu.Unlock()
	var ids []string
	for id, tool := range r.tools {
		if rule.covers(tool, r.inputs[id]) {
			ids = append(ids, id)
		}
	}
	return ids
}

// stop closes the tool's input, which ends it; it is killed if it lingers.
func (r *claudeRun) stop(grace time.Duration) {
	r.smu.Lock()
	r.halting = true
	r.smu.Unlock()
	r.wmu.Lock()
	_ = r.stdin.Close()
	r.wmu.Unlock()
	go func() {
		time.Sleep(grace)
		if r.m.run(r.threadID) == r {
			_ = r.proc.Kill()
		}
	}()
}

func (r *claudeRun) stopping() bool {
	r.smu.Lock()
	defer r.smu.Unlock()
	return r.halting
}

func (r *claudeRun) idleSince(d time.Duration) bool {
	r.smu.Lock()
	defer r.smu.Unlock()
	return !r.busy && len(r.inputs) == 0 && time.Since(r.lastActive) > d
}

// ── Output ──────────────────────────────────────────────────────────────

type cliMsg struct {
	Type            string          `json:"type"`
	Subtype         string          `json:"subtype"`
	SessionID       string          `json:"session_id"`
	UUID            string          `json:"uuid"`
	Message         json.RawMessage `json:"message"`
	ParentToolUseID *string         `json:"parent_tool_use_id"`
	Event           json.RawMessage `json:"event"`
	RequestID       string          `json:"request_id"`
	Request         json.RawMessage `json:"request"`
	Response        json.RawMessage `json:"response"`
	RateLimitInfo   json.RawMessage `json:"rate_limit_info"`
	// system/compact_boundary
	CompactMetadata json.RawMessage `json:"compact_metadata"`

	// system/init, system/status
	Model          string `json:"model"`
	PermissionMode string `json:"permissionMode"`
	Version        string `json:"claude_code_version"`

	// assistant
	Error      string `json:"error"`
	IsAPIError bool   `json:"is_api_error_message"`

	// result
	IsError         bool    `json:"is_error"`
	Result          string  `json:"result"`
	DurationMs      int64   `json:"duration_ms"`
	TotalCostUSD    float64 `json:"total_cost_usd"`
	TerminalReason  string  `json:"terminal_reason"`
	APIErrorStatus  int     `json:"api_error_status"`
	QueuedTurnCount int     `json:"queued_turn_count"`
}

type cliContent struct {
	Role    string     `json:"role"`
	ID      string     `json:"id"`
	Content []cliBlock `json:"content"`
}

type cliBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

type cliStreamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message struct {
		ID string `json:"id"`
	} `json:"message"`
	ContentBlock struct {
		Type string `json:"type"`
	} `json:"content_block"`
	Delta struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	} `json:"delta"`
}

type cliPermissionRequest struct {
	Subtype   string          `json:"subtype"`
	ToolName  string          `json:"tool_name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
}

const loginHint = "这台电脑上的 Claude Code 没有登录，或者登录失效了。" + loginHow

// orgHint is for an account whose organization does not let its Claude
// subscription run Claude Code (error oauth_org_not_allowed).
const orgHint = "这台电脑上的 Claude Code 登录的账号不能用订阅来跑 Claude Code：它所在的组织关掉了这个权限。" + switchHow

// The same when the account is the one logged in from rwc.
const (
	tokenLoginHint = "rwc 给这台电脑登录的 Claude 账号失效了（令牌过期或被收回）。" + loginHow
	tokenOrgHint   = "rwc 给这台电脑登录的 Claude 账号不能用订阅来跑 Claude Code：它所在的组织关掉了这个权限。" + switchHow
)

const (
	loginHow  = "请在 rwc 桌面端的「项目」页点「Claude 账号」，给这台电脑登录" + onServer + "，然后再发一次。"
	switchHow = "请在 rwc 桌面端的「项目」页点「Claude 账号」，给这台电脑换一个能用的账号" + onServer + "，然后再发一次。"
	onServer  = "（没有 rwc 桌面端的服务器上，在它的终端里运行 rwc-server claude login）"
)

// apiErrorText is what the owner reads for an error Claude Code reports
// instead of an answer: what to do about the ones we know, the text as it
// came for the rest. viaToken says the account is rwc's login.
func apiErrorText(code, text string, viaToken bool) string {
	switch code {
	case "authentication_failed":
		return authHint(viaToken)
	case "oauth_org_not_allowed":
		hint := orgHint
		if viaToken {
			hint = tokenOrgHint
		}
		if text = strings.TrimSpace(text); text != "" {
			return hint + "\n（原文：" + text + "）"
		}
		return hint
	}
	return text
}

func authHint(viaToken bool) string {
	if viaToken {
		return tokenLoginHint
	}
	return loginHint
}

func (r *claudeRun) handle(msg *cliMsg) {
	if msg.UUID != "" && msg.ParentToolUseID == nil && (msg.Type == "assistant" || msg.Type == "user") {
		r.smu.Lock()
		r.lastUUID = msg.UUID
		r.smu.Unlock()
	}
	switch msg.Type {
	case "system":
		r.onSystem(msg)
	case "stream_event":
		if msg.ParentToolUseID == nil {
			r.onStream(msg)
		}
	case "assistant":
		if msg.ParentToolUseID == nil {
			if n := contextTokensOf(msg.Message); n > 0 {
				r.smu.Lock()
				r.ctxTokens = n
				r.smu.Unlock()
			}
			r.onAssistant(msg)
		} else {
			r.onSubagent(msg)
		}
	case "user":
		r.onToolResults(msg)
	case "control_response":
		if cmds, ok := commandsFrom(msg.Response); ok {
			r.m.setCommands(r.threadID, cmds)
		}
	case "result":
		r.onResult(msg)
	case "control_request":
		r.onControlRequest(msg)
	case "rate_limit_event":
		if q, ok := quotaFrom(msg.RateLimitInfo, time.Now()); ok {
			r.m.noteQuota(q)
		}
	}
}

func (r *claudeRun) onSystem(msg *cliMsg) {
	switch msg.Subtype {
	case "compact_boundary":
		// The context is the summary now: idle compaction must not count
		// the size it had before.
		r.smu.Lock()
		r.ctxTokens = compactedTokens(msg.CompactMetadata)
		r.smu.Unlock()
		return
	case "init":
		r.smu.Lock()
		r.inited = true
		r.smu.Unlock()
		_, _ = r.m.apply(r.threadID, func(t *model.AgentThread) []model.AgentEvent {
			changed := t.ProviderSession != msg.SessionID || t.Model != msg.Model
			t.ProviderSession = msg.SessionID
			if t.ResumeAt != "" {
				t.ResumeAt = "" // the fork is the session now
				changed = true
			}
			if msg.Model != "" {
				t.Model = msg.Model
			}
			if msg.PermissionMode != "" {
				t.Mode = msg.PermissionMode
			}
			if !changed {
				return nil
			}
			return []model.AgentEvent{ev(model.AgentEvSession, "", map[string]any{
				"session_id": msg.SessionID, "model": msg.Model, "mode": msg.PermissionMode, "version": msg.Version,
			})}
		})
	case "status":
		if msg.PermissionMode != "" {
			_, _ = r.m.apply(r.threadID, func(t *model.AgentThread) []model.AgentEvent {
				t.Mode = msg.PermissionMode
				return nil
			})
		}
	}
}

func (r *claudeRun) onStream(msg *cliMsg) {
	var se cliStreamEvent
	if json.Unmarshal(msg.Event, &se) != nil {
		return
	}
	r.smu.Lock()
	r.lastActive = time.Now()
	switch se.Type {
	case "message_start":
		r.partialMsg = se.Message.ID
		r.partialBuf.Reset()
		r.partialThk.Reset()
	case "content_block_start":
		if se.ContentBlock.Type == "text" && r.partialBuf.Len() > 0 {
			r.partialBuf.WriteString("\n\n")
		}
		if se.ContentBlock.Type == "thinking" && r.partialThk.Len() > 0 {
			r.partialThk.WriteString("\n\n")
		}
	case "content_block_delta":
		switch se.Delta.Type {
		case "text_delta":
			r.partialBuf.WriteString(se.Delta.Text)
		case "thinking_delta":
			r.partialThk.WriteString(se.Delta.Thinking)
		default:
			r.smu.Unlock()
			return
		}
	default:
		r.smu.Unlock()
		return
	}
	text, thinking := r.partialBuf.String(), r.partialThk.String()
	r.smu.Unlock()
	r.m.setPartial(r.threadID, text, thinking)
}

func (r *claudeRun) onAssistant(msg *cliMsg) {
	var c cliContent
	_ = json.Unmarshal(msg.Message, &c)
	if msg.IsAPIError {
		text := ""
		for _, b := range c.Content {
			text += b.Text
		}
		if msg.Error == "rate_limit" {
			r.smu.Lock()
			r.limitHit, r.limitText = true, text
			r.smu.Unlock()
		}
		text = apiErrorText(msg.Error, text, r.viaToken)
		_, _ = r.m.apply(r.threadID, func(t *model.AgentThread) []model.AgentEvent {
			return []model.AgentEvent{ev(model.AgentEvError, "", map[string]any{"text": text})}
		})
		return
	}
	var evs []model.AgentEvent
	var last string
	r.smu.Lock()
	for i, b := range c.Content {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) == "" {
				continue
			}
			key := fmt.Sprintf("%s:%d:%d", c.ID, i, len(b.Text))
			if r.seen[key] {
				continue
			}
			r.seen[key] = true
			evs = append(evs, ev(model.AgentEvAssistant, key, map[string]any{"text": b.Text}))
			last = b.Text
		case "thinking":
			key := fmt.Sprintf("%s:%d:think:%d", c.ID, i, len(b.Thinking))
			if r.seen[key] {
				continue
			}
			r.seen[key] = true
			evs = append(evs, ev(model.AgentEvThinking, key, thinkingData(b.Thinking)))
		case "tool_use":
			if r.seen[b.ID] {
				continue
			}
			r.seen[b.ID] = true
			evs = append(evs, ev(model.AgentEvToolCall, b.ID, map[string]any{
				"tool": b.Name, "summary": toolSummary(b.Name, b.Input), "input": clipJSON(b.Input, maxInputLen),
			}))
		}
	}
	r.partialBuf.Reset()
	r.partialThk.Reset()
	r.smu.Unlock()
	if len(evs) == 0 {
		return
	}
	_, _ = r.m.apply(r.threadID, func(t *model.AgentThread) []model.AgentEvent {
		if last != "" {
			t.LastText = truncate(strings.TrimSpace(last), 200)
		}
		return evs
	})
}

// onSubagent keeps what a subagent (the Task tool) does as tool calls
// under its Task call, data.parent: the owner follows its progress there.
// What it says is left out: its answer comes back as the Task's result.
func (r *claudeRun) onSubagent(msg *cliMsg) {
	var c cliContent
	if json.Unmarshal(msg.Message, &c) != nil || msg.IsAPIError {
		return
	}
	parent := *msg.ParentToolUseID
	var evs []model.AgentEvent
	r.smu.Lock()
	r.lastActive = time.Now()
	for _, b := range c.Content {
		if b.Type != "tool_use" || r.seen[b.ID] {
			continue
		}
		r.seen[b.ID] = true
		evs = append(evs, ev(model.AgentEvToolCall, b.ID, map[string]any{
			"tool": b.Name, "summary": toolSummary(b.Name, b.Input), "input": clipJSON(b.Input, maxInputLen),
			"parent": parent,
		}))
	}
	r.smu.Unlock()
	if len(evs) == 0 {
		return
	}
	_, _ = r.m.apply(r.threadID, func(t *model.AgentThread) []model.AgentEvent { return evs })
}

func (r *claudeRun) onToolResults(msg *cliMsg) {
	var c cliContent
	if json.Unmarshal(msg.Message, &c) != nil {
		return
	}
	var evs []model.AgentEvent
	for _, b := range c.Content {
		if b.Type != "tool_result" {
			continue
		}
		data := map[string]any{
			"is_error": b.IsError, "output": truncate(resultText(b.Content), maxOutputLen),
		}
		if msg.ParentToolUseID != nil {
			// A subagent's: what it read is not the conversation's to keep
			// whole.
			data["parent"] = *msg.ParentToolUseID
			data["output"] = truncate(resultText(b.Content), 2000)
		}
		evs = append(evs, ev(model.AgentEvToolResult, b.ToolUseID, data))
	}
	if len(evs) == 0 {
		return
	}
	_, _ = r.m.apply(r.threadID, func(t *model.AgentThread) []model.AgentEvent { return evs })
}

func (r *claudeRun) turnUUID() string {
	r.smu.Lock()
	defer r.smu.Unlock()
	return r.lastUUID
}

func (r *claudeRun) onResult(msg *cliMsg) {
	r.smu.Lock()
	r.busy = msg.QueuedTurnCount > 0
	r.lastActive = time.Now()
	r.partialBuf.Reset()
	r.partialThk.Reset()
	restart := r.restartAfterTurn && !r.busy && len(r.inputs) == 0
	done := !r.busy
	tokens := r.ctxTokens
	// The plan's quota ran out: the turn was refused, not just slow.
	spent := msg.IsError && (r.limitHit || msg.APIErrorStatus == 429) &&
		!modelLimit(r.limitText+" "+msg.Result)
	r.smu.Unlock()
	// The turn's checkpoint is stored right after its end, before a next
	// message can start another turn (sendLocked waits on the gate).
	var g *sync.Mutex
	if done && r.m.checkpoints {
		g = r.m.gate(r.threadID)
		g.Lock()
	}
	if spent {
		r.m.quotaSpent(time.Now())
	}
	if done {
		// After the turn is on the timeline, so the push comes after it,
		// and the move to another host after the push.
		defer func() {
			go func() {
				r.m.endTurn(r.threadID)
				r.m.noteTurnEnd(r.threadID, tokens, time.Now())
				if spent {
					r.m.moveOut(r.threadID)
				} else {
					r.m.moveIfLow(r.threadID)
				}
			}()
		}()
	}
	if restart {
		defer r.stop(3 * time.Second)
	}
	r.m.setPartial(r.threadID, "", "")
	_, _ = r.m.apply(r.threadID, func(t *model.AgentThread) []model.AgentEvent {
		switch {
		case len(t.Pending) > 0:
			t.Status = StatusWaiting
		case msg.QueuedTurnCount > 0:
			t.Status = StatusRunning
		default:
			t.Status = StatusIdle
		}
		if msg.IsError && msg.APIErrorStatus == 401 {
			t.Error = authHint(r.viaToken)
		}
		return []model.AgentEvent{ev(model.AgentEvTurnDone, "", map[string]any{
			"is_error":    msg.IsError,
			"result":      truncate(msg.Result, 2000),
			"duration_ms": msg.DurationMs,
			"cost_usd":    msg.TotalCostUSD,
			"reason":      msg.TerminalReason,
		})}
	})
	if g != nil {
		r.m.checkpointLocked(r.threadID, false, r.turnUUID())
		g.Unlock()
	}
}

// modelLimit reports whether a refusal is about one model rather than the
// plan ("Fable requires usage credits. Switch to another model…"): another
// model still works here, so the host's quota is not spent and the
// conversation does not move.
func modelLimit(text string) bool {
	t := strings.ToLower(text)
	for _, s := range []string{"usage credits", "switch to another model", "spend limit", "shared budget"} {
		if strings.Contains(t, s) {
			return true
		}
	}
	return strings.Contains(t, "limit") && (strings.Contains(t, "fable") || strings.Contains(t, "opus") || strings.Contains(t, "sonnet") || strings.Contains(t, "haiku"))
}

func (r *claudeRun) onControlRequest(msg *cliMsg) {
	var req cliPermissionRequest
	_ = json.Unmarshal(msg.Request, &req)
	if req.Subtype != "can_use_tool" {
		// Nothing else is offered to it; say so rather than leave it waiting.
		_ = r.write(map[string]any{
			"type":     "control_response",
			"response": map[string]any{"subtype": "error", "request_id": msg.RequestID, "error": "rwc does not handle " + req.Subtype},
		})
		return
	}
	kind := "tool"
	if req.ToolName == "AskUserQuestion" {
		kind = "question"
	}
	var rule *allowRule
	if kind == "tool" {
		rule = ruleFor(req.ToolName, req.Input)
	}
	r.smu.Lock()
	r.inputs[msg.RequestID] = req.Input
	r.tools[msg.RequestID] = req.ToolName
	if rule != nil {
		r.rules[msg.RequestID] = rule
	}
	r.lastActive = time.Now()
	r.smu.Unlock()
	// Allowed for the rest of the conversation already: it goes ahead
	// without asking.
	if kind == "tool" && r.m.allowedHere(r.threadID, req.ToolName, req.Input) {
		if r.respond(msg.RequestID, true, "") == nil {
			return
		}
	}
	p := model.AgentPending{
		RequestID: msg.RequestID,
		Kind:      kind,
		Tool:      req.ToolName,
		Summary:   toolSummary(req.ToolName, req.Input),
		Input:     clipJSON(req.Input, maxInputLen),
		At:        time.Now().UTC(),
	}
	if rule != nil {
		p.Always = rule.Label
	}
	_, _ = r.m.apply(r.threadID, func(t *model.AgentThread) []model.AgentEvent {
		t.Pending = append(t.Pending, p)
		t.Status = StatusWaiting
		return []model.AgentEvent{ev(model.AgentEvApproval, p.RequestID, p)}
	})
}

// toolSummary is the one line that says what a tool call does.
// thinkingData is a thinking event's data: its text, or hidden when the
// model withheld the text and sent only its signature.
func thinkingData(text string) map[string]any {
	if strings.TrimSpace(text) == "" {
		return map[string]any{"hidden": true}
	}
	return map[string]any{"text": truncate(text, maxOutputLen)}
}

func toolSummary(tool string, input json.RawMessage) string {
	var in map[string]any
	_ = json.Unmarshal(input, &in)
	str := func(k string) string {
		s, _ := in[k].(string)
		return s
	}
	switch tool {
	case "Bash":
		return truncate(str("command"), 300)
	case "Read", "Write", "Edit", "MultiEdit", "NotebookEdit":
		return str("file_path") + str("notebook_path")
	case "Glob", "Grep":
		return str("pattern")
	case "WebFetch":
		return str("url")
	case "WebSearch":
		return str("query")
	case "Task", "Agent":
		return truncate(str("description"), 120)
	case "TodoWrite":
		todos, _ := in["todos"].([]any)
		done, now := 0, ""
		for _, t := range todos {
			m, _ := t.(map[string]any)
			switch m["status"] {
			case "completed":
				done++
			case "in_progress":
				if now == "" {
					now, _ = m["activeForm"].(string)
					if now == "" {
						now, _ = m["content"].(string)
					}
				}
			}
		}
		s := fmt.Sprintf("%d/%d 已完成", done, len(todos))
		if now != "" {
			s += " · " + truncate(now, 80)
		}
		return s
	case "AskUserQuestion":
		if qs, ok := in["questions"].([]any); ok && len(qs) > 0 {
			if q, ok := qs[0].(map[string]any); ok {
				s, _ := q["question"].(string)
				return truncate(s, 300)
			}
		}
	}
	return ""
}

// resultText flattens a tool_result's content: a string, or text blocks.
func resultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []cliBlock
	if json.Unmarshal(raw, &blocks) == nil {
		var b strings.Builder
		for _, bl := range blocks {
			if bl.Type == "text" {
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString(bl.Text)
			}
		}
		return b.String()
	}
	return string(raw)
}

// clipJSON keeps input whole when it is small, or replaces it with a note.
func clipJSON(raw json.RawMessage, n int) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	if len(raw) <= n {
		return raw
	}
	b, _ := json.Marshal(map[string]any{"_truncated": true, "_size": len(raw)})
	return b
}

// tailBuffer keeps the last n bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	n   int
	buf []byte
}

func newTailBuffer(n int) *tailBuffer { return &tailBuffer{n: n} }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.n {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-t.n:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
