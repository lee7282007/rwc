package dispatch

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/model"
)

// The owner's earlier conversations, wherever they were started: in
// rwc (on the phone or the desktop app), or in Claude Code's own
// desktop app or a terminal. The assistant finds the one meant and carries
// it on, so "接着做昨天那个" needs no host, folder or id from the owner.

// found is one conversation on one host.
type found struct {
	host    Host
	thread  *model.AgentThread  // a rwc conversation
	session *agents.DiskSession // or one on the host's disk
}

func (f found) when() time.Time {
	if f.thread != nil {
		return f.thread.UpdatedAt
	}
	return f.session.UpdatedAt
}

func (f found) text() string {
	if f.thread != nil {
		return f.thread.Title + " " + f.thread.Cwd + " " + f.thread.LastText
	}
	return f.session.Title + " " + f.session.Cwd + " " + f.session.LastText
}

const maxFound = 12

// conversations gathers every reachable host's conversations, newest first.
// Hosts that cannot be reached are named in skipped.
func (d *Dispatcher) conversations(ctx context.Context, only string) (all []found, skipped []string, err error) {
	hosts := d.opts.Hosts.List()
	if only != "" {
		h, err := meshhosts.FindHost(hosts, only)
		if err != nil {
			return nil, nil, err
		}
		hosts = []Host{h}
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, h := range hosts {
		if !h.Online || h.Port == 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			threads, err := d.opts.Agents.Threads(ctx, h)
			if err != nil {
				mu.Lock()
				skipped = append(skipped, h.Name+"（"+err.Error()+"）")
				mu.Unlock()
				return
			}
			// A host too old to list its disk still has its threads.
			sessions, _ := d.opts.Agents.Sessions(ctx, h)
			carried := map[string]bool{}
			var mine []found
			for i := range threads {
				if s := threads[i].ProviderSession; s != "" {
					carried[s] = true
				}
				mine = append(mine, found{host: h, thread: &threads[i]})
			}
			for i := range sessions {
				if !carried[sessions[i].ID] {
					mine = append(mine, found{host: h, session: &sessions[i]})
				}
			}
			mu.Lock()
			all = append(all, mine...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	sort.SliceStable(all, func(i, j int) bool { return all[i].when().After(all[j].when()) })
	return all, skipped, nil
}

// match keeps the conversations with the most of the query's words, best
// first, newest first among equals. No query keeps them all.
func match(all []found, query string) []found {
	terms := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return r == ' ' || r == '\t' || r == ',' || r == '，' || r == '、' || r == '/' || r == '　'
	})
	if len(terms) == 0 {
		return all
	}
	type scored struct {
		f found
		n int
	}
	var hits []scored
	for _, f := range all {
		hay := strings.ToLower(f.text())
		n := 0
		for _, t := range terms {
			if strings.Contains(hay, t) {
				n++
			}
		}
		if n > 0 {
			hits = append(hits, scored{f, n})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].n > hits[j].n })
	out := make([]found, len(hits))
	for i, h := range hits {
		out[i] = h.f
	}
	return out
}

func (d *Dispatcher) foundLine(f found, tasks []*Task) string {
	var b strings.Builder
	if th := f.thread; th != nil {
		fmt.Fprintf(&b, "- host=%s thread_id=%s 「%s」 rwc 里的对话 · %s · %s · %s", f.host.Name, th.ID, th.Title, th.Cwd,
			statusText(th.Status), th.UpdatedAt.Local().Format("01-02 15:04"))
		for _, t := range tasks {
			if t.NodeID == f.host.NodeID && t.ThreadID == th.ID {
				fmt.Fprintf(&b, " · 就是任务 #%d", t.ID)
				break
			}
		}
		if th.LastText != "" {
			b.WriteString(" · 最后说：" + oneLine(truncate(th.LastText, 80)))
		}
		return b.String()
	}
	s := f.session
	fmt.Fprintf(&b, "- host=%s session_id=%s 「%s」 在%s里 · %s · %s", f.host.Name, s.ID, s.Title, agents.SourceLabel(s.Source), s.Cwd,
		s.UpdatedAt.Local().Format("01-02 15:04"))
	if s.Active {
		b.WriteString(" · 刚刚还在写，可能还开着")
	}
	if s.LastText != "" {
		b.WriteString(" · 最后说：" + oneLine(truncate(s.LastText, 80)))
	}
	return b.String()
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func (d *Dispatcher) toolFind(ctx context.Context, a toolArgs) (string, error) {
	all, skipped, err := d.conversations(ctx, a.Host)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	hits := match(all, a.Query)
	if strings.TrimSpace(a.Query) != "" && len(hits) == 0 {
		fmt.Fprintf(&b, "没有找到和「%s」有关的对话。最近的对话是：\n", a.Query)
		hits = all
	}
	if len(hits) == 0 {
		b.WriteString("这些主机上还没有对话。\n")
	}
	tasks, _ := d.store.Tasks(50)
	for i, f := range hits {
		if i == maxFound {
			fmt.Fprintf(&b, "（还有 %d 个，换个词再找）\n", len(hits)-maxFound)
			break
		}
		b.WriteString(d.foundLine(f, tasks) + "\n")
	}
	if len(skipped) > 0 {
		b.WriteString("没查到的主机：" + strings.Join(skipped, "；") + "\n")
	}
	return b.String(), nil
}

// toolContinue says text in a conversation found by toolFind and follows
// it as a task, as if the assistant had started it.
func (d *Dispatcher) toolContinue(ctx context.Context, a toolArgs) (string, error) {
	h, err := meshhosts.FindHost(d.opts.Hosts.List(), a.Host)
	if err != nil {
		return "", err
	}
	if !h.Online {
		return "", fmt.Errorf("%s 现在不在线", h.Name)
	}
	text := strings.TrimSpace(a.Text)
	if text == "" {
		return "", errors.New("text 是空的：要对它说什么")
	}
	var th *model.AgentThread
	switch {
	case a.SessionID != "":
		th, err = d.opts.Agents.Continue(ctx, h, a.SessionID, a.Force)
		var he *HostError
		if errors.As(err, &he) && he.Code == "active_elsewhere" {
			return "这个对话刚刚还在别处写，可能还开着，两边同时继续会互相打乱。先问用户确定要在这里接着做吗；用户确定后再用 force=true 调用。", nil
		}
		if err != nil {
			return "", err
		}
	case a.ThreadID != "":
		threads, err := d.opts.Agents.Threads(ctx, h)
		if err != nil {
			return "", err
		}
		for i := range threads {
			if threads[i].ID == a.ThreadID {
				th = &threads[i]
			}
		}
		if th == nil {
			return "", fmt.Errorf("%s 上没有对话 %s；先用 find_conversations 找", h.Name, a.ThreadID)
		}
	default:
		return "", errors.New("要给 thread_id 或 session_id；先用 find_conversations 找")
	}

	tasks, _ := d.store.Tasks(50)
	var t *Task
	for _, x := range tasks {
		if x.NodeID == h.NodeID && x.ThreadID == th.ID {
			t = x
			break
		}
	}
	if t == nil {
		for _, x := range tasks {
			if x.NodeID == h.NodeID && samePath(x.Cwd, th.Cwd) && x.Active() {
				return "", fmt.Errorf("任务 #%d 还在 %s 的这个项目上做，等它做完，或者用 send_to_task 接着说", x.ID, h.Name)
			}
		}
		title := th.Title
		if title == "" {
			title = truncate(text, 20)
		}
		agent := th.Provider
		if agent == "" {
			agent = agents.ProviderClaude
		}
		// Only what happens from now on is news: the history is old.
		t = &Task{NodeID: h.NodeID, Host: h.Name, ThreadID: th.ID, Agent: agent, Cwd: th.Cwd, Title: title,
			Status: th.Status, LastText: th.LastText, Pending: th.Pending, SeenSeq: th.LastSeq, Announced: map[string]int64{}}
		if t.Pending == nil {
			t.Pending = []model.AgentPending{}
		}
		if err := d.store.AddTask(t); err != nil {
			return "", err
		}
		d.add(Msg{Role: RoleCard, Text: title, TaskID: t.ID})
	}
	sent, err := d.opts.Agents.Send(ctx, h, th.ID, "dispatch-"+newID(), text+taskSuffix)
	if err != nil {
		return "", err
	}
	d.update(t, sent)
	d.watch(t.ID)
	return fmt.Sprintf("已经在 %s 的对话「%s」里接着说了，记作任务 #%d（%s）。做完、出错或要批准时会收到系统通知。", h.Name, t.Title, t.ID, t.Cwd), nil
}
