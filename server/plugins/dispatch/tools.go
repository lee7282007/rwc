package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/model"
)

func tool(name, desc, params string) Tool {
	return Tool{Type: "function", Function: FunctionDef{Name: name, Description: desc, Parameters: json.RawMessage(params)}}
}

func toolDefs() []Tool {
	return []Tool{
		tool("list_hosts", "列出用户的主机：在不在线、主节点还是子节点、装没装 Claude Code、允不允许被派任务。",
			`{"type":"object","properties":{}}`),
		tool("list_projects", "列出一台主机上最近用过的项目目录（绝对路径），用来确定任务在哪个目录里做。",
			`{"type":"object","properties":{"host":{"type":"string","description":"主机名，例如 home-mac-mini.pb"}},"required":["host"]}`),
		tool("start_task", "在一台主机上开一个 Claude Code 对话去做一件事。做完、出错或要用户批准时，你会收到【系统通知】。",
			`{"type":"object","properties":{
				"host":{"type":"string","description":"主机名"},
				"cwd":{"type":"string","description":"项目目录，绝对路径"},
				"prompt":{"type":"string","description":"交给 Claude Code 的完整任务说明"},
				"title":{"type":"string","description":"给用户看的简短标题，十个字左右"}
			},"required":["host","cwd","prompt"]}`),
		tool("send_to_task", "给一个任务的 Claude Code 对话接着说一句话（补充要求、回答它的问题、让它继续）。",
			`{"type":"object","properties":{"task_id":{"type":"integer"},"text":{"type":"string"}},"required":["task_id","text"]}`),
		tool("get_task", "查看一个任务现在的状态、最后的回复和在等什么。",
			`{"type":"object","properties":{"task_id":{"type":"integer"}},"required":["task_id"]}`),
		tool("list_tasks", "列出最近派出去的任务。", `{"type":"object","properties":{}}`),
		tool("answer_request", "把用户的决定传给主机上的 AI：允许或不允许它请求的操作，或者回答它的提问（message）。只有用户在你告诉他之后明确表态了才能调用。",
			`{"type":"object","properties":{
				"task_id":{"type":"integer"},
				"request_id":{"type":"string"},
				"allow":{"type":"boolean"},
				"message":{"type":"string","description":"不允许时的理由，或对提问的回答"}
			},"required":["task_id","request_id","allow"]}`),
		tool("stop_task", "中断一个任务正在做的事。", `{"type":"object","properties":{"task_id":{"type":"integer"}},"required":["task_id"]}`),
		tool("find_conversations", "在用户的各台主机上找以前的 Claude Code 对话：rwc 里的，以及 Claude 桌面端、终端里的。按关键词（项目名、话题）找，新的在前。用户说「接着做那个……」「上次让它弄的……」时用。",
			`{"type":"object","properties":{
				"query":{"type":"string","description":"关键词，多个用空格隔开，例如「rwc 插件」；不填就列最近的"},
				"host":{"type":"string","description":"只找这台主机，可不填"}
			}}`),
		tool("continue_conversation", "在 find_conversations 找到的对话里接着说一句话，让那个 Claude Code 接着做，之后像任务一样跟进，做完、出错或要批准时你会收到【系统通知】。",
			`{"type":"object","properties":{
				"host":{"type":"string","description":"主机名，照 find_conversations 的 host="},
				"thread_id":{"type":"string","description":"rwc 里的对话，照 thread_id="},
				"session_id":{"type":"string","description":"桌面端或终端里的对话，照 session_id="},
				"text":{"type":"string","description":"对它说的话：要它接着做什么"},
				"force":{"type":"boolean","description":"对话可能还开着时，用户确认后才设 true"}
			},"required":["host","text"]}`),
		tool("remember", "记下用户要你以后一直照做的规则（用户说「记住」「记下来」时用）。记下的每条都会出现在你的说明里。",
			`{"type":"object","properties":{"text":{"type":"string","description":"规则，一句话写清楚"}},"required":["text"]}`),
		tool("forget", "删掉一条记下的规则（用户说那条不用了时用）。",
			`{"type":"object","properties":{"note_id":{"type":"integer","description":"规则前面的 # 号"}},"required":["note_id"]}`),
	}
}

type toolArgs struct {
	Host      string `json:"host"`
	Cwd       string `json:"cwd"`
	Prompt    string `json:"prompt"`
	Title     string `json:"title"`
	TaskID    int64  `json:"task_id"`
	Text      string `json:"text"`
	RequestID string `json:"request_id"`
	Allow     bool   `json:"allow"`
	Message   string `json:"message"`
	Query     string `json:"query"`
	ThreadID  string `json:"thread_id"`
	SessionID string `json:"session_id"`
	Force     bool   `json:"force"`
	NoteID    int64  `json:"note_id"`
}

// callTool runs one call; whatever happens becomes the text the model reads.
func (d *Dispatcher) callTool(ctx context.Context, j job, c ToolCall) string {
	var a toolArgs
	if s := strings.TrimSpace(c.Function.Arguments); s != "" && s != "null" {
		if err := json.Unmarshal([]byte(s), &a); err != nil {
			return "参数格式不对：" + err.Error()
		}
	}
	out, err := d.runTool(ctx, j, c.Function.Name, a)
	if err != nil {
		return "出错：" + err.Error()
	}
	return out
}

func (d *Dispatcher) runTool(ctx context.Context, j job, name string, a toolArgs) (string, error) {
	switch name {
	case "list_hosts":
		return d.toolListHosts(ctx), nil
	case "list_projects":
		h, err := meshhosts.FindHost(d.opts.Hosts.List(), a.Host)
		if err != nil {
			return "", err
		}
		ps, err := d.opts.Agents.Projects(ctx, h)
		if err != nil {
			return "", err
		}
		if len(ps) == 0 {
			return h.Name + " 上还没有用过的项目目录，问用户要绝对路径。", nil
		}
		var b strings.Builder
		if r := d.rosterText(); r != "" {
			b.WriteString("项目名册（项目文件在哪以这里为准）：\n" + r + "\n")
		}
		fmt.Fprintf(&b, "%s 上最近打开过的文件夹（只是打开记录，不一定有项目文件）：\n", h.Name)
		for i, p := range ps {
			if i == 20 {
				break
			}
			fmt.Fprintf(&b, "- %s", p.Path)
			if !p.LastUsed.IsZero() {
				fmt.Fprintf(&b, "（%s）", p.LastUsed.Local().Format("01-02 15:04"))
			}
			b.WriteString("\n")
		}
		return b.String(), nil
	case "start_task":
		return d.toolStart(ctx, a)
	case "send_to_task":
		t, h, err := d.taskAndHost(a.TaskID)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(a.Text) == "" {
			return "", errors.New("text 是空的")
		}
		th, err := d.opts.Agents.Send(ctx, h, t.ThreadID, "dispatch-"+newID(), a.Text)
		if err != nil {
			return "", err
		}
		d.update(t, th)
		d.watch(t.ID)
		return fmt.Sprintf("已经发给任务 #%d。", t.ID), nil
	case "get_task":
		return d.toolGet(ctx, a.TaskID)
	case "list_tasks":
		tasks, err := d.store.Tasks(15)
		if err != nil {
			return "", err
		}
		if len(tasks) == 0 {
			return "还没有派过任务。", nil
		}
		var b strings.Builder
		for _, t := range tasks {
			b.WriteString(taskLine(t) + "\n")
		}
		return b.String(), nil
	case "answer_request":
		return d.toolAnswer(ctx, j, a)
	case "stop_task":
		t, h, err := d.taskAndHost(a.TaskID)
		if err != nil {
			return "", err
		}
		th, err := d.opts.Agents.Interrupt(ctx, h, t.ThreadID)
		if err != nil {
			return "", err
		}
		d.update(t, th)
		return fmt.Sprintf("任务 #%d 已经中断。", t.ID), nil
	case "remember":
		return d.toolRemember(ctx, a)
	case "forget":
		return d.toolForget(ctx, a)
	case "find_conversations":
		return d.toolFind(ctx, a)
	case "continue_conversation":
		return d.toolContinue(ctx, a)
	}
	return "", fmt.Errorf("没有 %s 这个工具", name)
}

func (d *Dispatcher) taskAndHost(id int64) (*Task, Host, error) {
	t, err := d.store.Task(id)
	if err != nil {
		return nil, Host{}, fmt.Errorf("没有任务 #%d", id)
	}
	return t, d.hostFor(t), nil
}

func (d *Dispatcher) toolListHosts(ctx context.Context) string {
	hosts := d.opts.Hosts.List()
	if len(hosts) == 0 {
		return "主节点没有打开主机互联，看不到其他主机。"
	}
	infos := make([]string, len(hosts))
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i, h := range hosts {
		if !h.Online || h.Port == 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			info, err := d.opts.Agents.Info(ctx, h)
			if err != nil {
				infos[i] = "  （查不到它的 AI：" + err.Error() + "）"
				return
			}
			var parts []string
			for _, p := range info.Providers {
				if p.Available {
					parts = append(parts, p.Name+" 可用")
				} else if p.Problem != "" {
					parts = append(parts, p.Name+" 不可用（"+p.Problem+"）")
				}
			}
			if !info.OperateEnabled {
				parts = append(parts, "没有打开「允许手机控制 AI」，不能派任务，要用户到那台电脑的 rwc 里打开")
			}
			if q := quotaText(info.Quota, info.QuotaProblem, time.Now()); q != "" {
				parts = append(parts, q)
			}
			infos[i] = "  " + strings.Join(parts, "，")
		}()
	}
	wg.Wait()
	var b strings.Builder
	for i, h := range hosts {
		fmt.Fprintf(&b, "- %s  %s  %s  %s", h.Name, roleText(h.Role), osText(h.OS), onlineText(h.Online))
		if h.Port == 0 {
			b.WriteString("  没有运行 rwc 桌面端，还不能派任务")
		}
		b.WriteString(infos[i] + "\n")
	}
	return b.String()
}

func (d *Dispatcher) toolStart(ctx context.Context, a toolArgs) (string, error) {
	h, err := meshhosts.FindHost(d.opts.Hosts.List(), a.Host)
	if err != nil {
		return "", err
	}
	if !h.Online {
		return "", fmt.Errorf("%s 现在不在线", h.Name)
	}
	cwd := strings.TrimSpace(a.Cwd)
	if !isAbs(cwd) {
		return "", fmt.Errorf("项目目录要是绝对路径，现在是「%s」；先用 list_projects 查", cwd)
	}
	if strings.TrimSpace(a.Prompt) == "" {
		return "", errors.New("prompt 是空的")
	}
	tasks, _ := d.store.Tasks(50)
	for _, t := range tasks {
		if t.NodeID == h.NodeID && samePath(t.Cwd, cwd) && t.Active() {
			return "", fmt.Errorf("任务 #%d 还在 %s 的这个项目上做，等它做完，或者用 send_to_task 接着说", t.ID, h.Name)
		}
	}
	th, err := d.opts.Agents.Create(ctx, h, agents.CreateRequest{
		CommandID: "dispatch-" + newID(),
		Provider:  agents.ProviderClaude,
		Cwd:       cwd,
		Text:      strings.TrimSpace(a.Prompt) + taskSuffix,
		Mode:      d.opts.Settings().taskMode(),
	})
	if err != nil {
		return "", err
	}
	title := strings.TrimSpace(a.Title)
	if title == "" {
		title = truncate(strings.TrimSpace(a.Prompt), 20)
	}
	t := &Task{NodeID: h.NodeID, Host: h.Name, ThreadID: th.ID, Agent: agents.ProviderClaude, Cwd: cwd, Title: title,
		Status: th.Status, LastText: th.LastText, Pending: th.Pending, Announced: map[string]int64{}}
	if t.Pending == nil {
		t.Pending = []model.AgentPending{}
	}
	if err := d.store.AddTask(t); err != nil {
		return "", err
	}
	d.add(Msg{Role: RoleCard, Text: title, TaskID: t.ID})
	d.watch(t.ID)
	return fmt.Sprintf("任务 #%d 已经交给 %s 上的 Claude Code，在 %s 里做。做完、出错或要批准时会收到系统通知。", t.ID, h.Name, cwd), nil
}

func (d *Dispatcher) toolGet(ctx context.Context, id int64) (string, error) {
	t, h, err := d.taskAndHost(id)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(taskLine(t) + "\n")
	// A fresh look, without moving what the follower has read.
	from := t.SeenSeq - 20
	if from < 0 {
		from = 0
	}
	v, err := d.opts.Agents.View(ctx, h, t.ThreadID, from, -1, 0)
	if err != nil {
		fmt.Fprintf(&b, "（现在连不上 %s：%s；下面是上次看到的）\n", h.Name, err)
		if t.LastText != "" {
			b.WriteString("最后的回复：" + truncate(t.LastText, 2000) + "\n")
		}
		return b.String(), nil
	}
	if th := v.Thread; th != nil {
		fmt.Fprintf(&b, "现在：%s\n", statusText(th.Status))
		if th.Error != "" {
			b.WriteString("错误：" + th.Error + "\n")
		}
	}
	for _, e := range v.Events {
		var data struct {
			Text    string `json:"text"`
			Summary string `json:"summary"`
			Tool    string `json:"tool"`
		}
		_ = json.Unmarshal(e.Data, &data)
		switch e.Kind {
		case model.AgentEvToolCall:
			fmt.Fprintf(&b, "· 用了 %s：%s\n", data.Tool, truncate(data.Summary, 150))
		case model.AgentEvAssistant:
			fmt.Fprintf(&b, "· 说：%s\n", truncate(data.Text, 600))
		}
	}
	if v.Partial.Text != "" {
		b.WriteString("· 正在写：" + truncate(v.Partial.Text, 300) + "\n")
	}
	return b.String(), nil
}

// toolAnswer passes on the owner's decision. Only in a turn the owner
// started, and only for a request the owner was told about before saying
// what they said: the model cannot approve anything by itself.
func (d *Dispatcher) toolAnswer(ctx context.Context, j job, a toolArgs) (string, error) {
	t, h, err := d.taskAndHost(a.TaskID)
	if err != nil {
		return "", err
	}
	if !j.user {
		return "", errors.New("不能替用户决定：先把这个请求告诉用户，等用户回答")
	}
	told, ok := t.Announced[a.RequestID]
	if !ok || told >= j.seq {
		return "", errors.New("用户还没听到这个请求：先告诉用户它要做什么，等用户回答后再传")
	}
	th, err := d.opts.Agents.Respond(ctx, h, t.ThreadID, a.RequestID, agents.Decision{Allow: a.Allow, Message: a.Message})
	if err != nil {
		return "", err
	}
	d.update(t, th)
	d.watch(t.ID)
	if a.Allow {
		return fmt.Sprintf("已经告诉任务 #%d：允许。", t.ID), nil
	}
	return fmt.Sprintf("已经告诉任务 #%d：不允许。", t.ID), nil
}

func isAbs(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	// C:\ or C:/ on Windows hosts.
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func samePath(a, b string) bool {
	norm := func(s string) string {
		s = strings.ReplaceAll(s, "\\", "/")
		return strings.ToLower(path.Clean(s))
	}
	return norm(a) == norm(b)
}
