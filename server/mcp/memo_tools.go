package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

// The 备忘录 for AI tools on the owner's computers: Claude Code or Codex can
// see what the owner wants done, take an item, note progress and say what
// was done; the owner sees it all on the phone. memo.read lists and reads,
// memo.write adds, takes, notes and completes.
const (
	memoReadPermission  = "memo.read"
	memoWritePermission = "memo.write"
)

const agentArg = "agent 必填：你是谁，写成「主机 · 工具」，例如「Mac mini · Claude Code」「Windows · Codex」，备忘录里会显示是谁做的。"

const agentSeenArg = "agent 可选：写成「主机 · 工具」，写了就记下你此刻在线（list_workers 里看得到）。"

func memoReadToolDefs() []toolDef {
	return []toolDef{
		{
			Name:        "list_memos",
			Description: "列出用户备忘录里的待办，等用户决定的在前，然后是进行中、待办。可选 status（open：等用户决定、进行中和待办，默认；done：已完成；all：全部）、assignee（只看指派给这个名字的和没指派给任何人的，例如「Mac mini」）、limit（默认 30，最多 200）。每条给出 #编号、状态、内容、指派给谁、谁在做、记录条数；标了「用户有新回复」的，是你问过用户、用户已经回了，用 get_memo 看回复再接着做。" + agentSeenArg,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"status":{"type":"string","enum":["open","done","all"]},"assignee":{"type":"string"},"limit":{"type":"integer"},"agent":{"type":"string"}}}`),
		},
		{
			Name:        "get_memo",
			Description: "看一条备忘录的全部内容和所有记录（谁在什么时候做了什么、用户回了什么）。id 必填（#编号里的数字）。" + agentSeenArg,
			InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"integer"},"agent":{"type":"string"}}}`),
		},
		{
			Name:        "list_workers",
			Description: "列出用过备忘录的 AI 工具（各台电脑上的 Claude Code、Codex）和它们最后一次出现的时间，最近的在前。派活前用它看哪台电脑还在线。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		},
	}
}

func memoWriteToolDefs() []toolDef {
	return []toolDef{
		{
			Name:        "add_memo",
			Description: "往用户的备忘录里加一条待办。text 必填；assignee 可选，指派给谁（例如「Mac mini · Claude Code」，不填就是谁都可以做，包括用户自己）。" + agentArg,
			InputSchema: json.RawMessage(`{"type":"object","required":["text","agent"],"properties":{"text":{"type":"string"},"assignee":{"type":"string"},"agent":{"type":"string"}}}`),
		},
		{
			Name:        "claim_memo",
			Description: "领一条待办，开始做：状态变成「进行中」，用户在手机上能看到是你在做。id 必填。别人正在做的不能领；已完成的不能领；同时有几个工具来领，只有一个能领到。" + agentArg,
			InputSchema: json.RawMessage(`{"type":"object","required":["id","agent"],"properties":{"id":{"type":"integer"},"agent":{"type":"string"}}}`),
		},
		{
			Name:        "ask_owner",
			Description: "做到一半要用户拿主意时用：把问题记在这条下面，状态变成「等用户决定」，用户在手机上能看到并回复。id、question 必填；options 可选，几个备选答案。只能问你自己领着的条目。问完就停下这条，去做别的；用户回复后，list_memos 里这条会标「用户有新回复」，状态回到进行中。能撤回的小选择自己定，在 add_memo_log 里写明选了什么；删数据、推送、付钱、对外发消息这类才问。" + agentArg,
			InputSchema: json.RawMessage(`{"type":"object","required":["id","question","agent"],"properties":{"id":{"type":"integer"},"question":{"type":"string"},"options":{"type":"array","items":{"type":"string"}},"agent":{"type":"string"}}}`),
		},
		{
			Name:        "assign_memo",
			Description: "改一条待办指派给谁（例如「Windows · Claude Code」；assignee 不填或为空就是不指派，谁都可以做）。只能改还没人领的待办。id 必填。" + agentArg,
			InputSchema: json.RawMessage(`{"type":"object","required":["id","agent"],"properties":{"id":{"type":"integer"},"assignee":{"type":"string"},"agent":{"type":"string"}}}`),
		},
		{
			Name:        "add_memo_log",
			Description: "给一条备忘录记一笔进展或结果（做了什么、改了哪些文件、卡在哪里），不改变状态。id、text 必填。" + agentArg,
			InputSchema: json.RawMessage(`{"type":"object","required":["id","text","agent"],"properties":{"id":{"type":"integer"},"text":{"type":"string"},"agent":{"type":"string"}}}`),
		},
		{
			Name:        "complete_memo",
			Description: "做完一条备忘录：状态变成「已完成」，并把 summary（做了什么、结果在哪里，几句话）记下来给用户看。id、summary 必填。在用户的主机上完成了备忘录里的事，或者完成了用户交代、值得记下的工作，都用它（没有对应的条目时先 add_memo 再 complete_memo）。" + agentArg,
			InputSchema: json.RawMessage(`{"type":"object","required":["id","summary","agent"],"properties":{"id":{"type":"integer"},"summary":{"type":"string"},"agent":{"type":"string"}}}`),
		},
	}
}

func isMemoReadTool(name string) bool {
	return name == "list_memos" || name == "get_memo" || name == "list_workers"
}

func isMemoWriteTool(name string) bool {
	switch name {
	case "add_memo", "claim_memo", "ask_owner", "assign_memo", "add_memo_log", "complete_memo":
		return true
	}
	return false
}

// maxMemoToolText caps what a tool may write in one item or note.
const maxMemoToolText = 4000

func memoArgText(args map[string]any, key string) (string, string) {
	t := strings.TrimSpace(argStr(args, key))
	if t == "" {
		return "", key + " 必填"
	}
	if r := []rune(t); len(r) > maxMemoToolText {
		return "", fmt.Sprintf("%s 太长（最多 %d 字）", key, maxMemoToolText)
	}
	return t, ""
}

// callMemoTool runs a memo tool on owner's items ("" for all of them, as a
// token issued without an account sees the node owner's).
func callMemoTool(db *database.DB, owner string, loc *time.Location, name string, args map[string]any) (string, bool, error) {
	// Whoever says who it is counts as online, for whoever hands out work.
	if seen, msg := memoArgText(args, "agent"); msg == "" {
		_ = db.TouchMemoWorker(owner, seen) // bookkeeping; never fails the tool
	}
	switch name {
	case "list_memos":
		return toolListMemos(db, owner, loc, args)
	case "list_workers":
		return toolListWorkers(db, owner, loc)
	}
	id := int64(argInt(args, "id", 0))
	if name != "add_memo" && id <= 0 {
		return "id 必填（#编号里的数字）", true, nil
	}
	if name == "get_memo" {
		m, err := db.GetMemo(id, owner)
		if errors.Is(err, database.ErrMemoNotFound) {
			return fmt.Sprintf("没有 #%d 这条备忘录", id), true, nil
		}
		if err != nil {
			return "", false, err
		}
		return memoDetail(m, loc), false, nil
	}

	agent, msg := memoArgText(args, "agent")
	if msg != "" {
		return msg + "：写成「主机 · 工具」，例如「Mac mini · Claude Code」", true, nil
	}
	switch name {
	case "add_memo":
		text, msg := memoArgText(args, "text")
		if msg != "" {
			return msg, true, nil
		}
		m := &model.Memo{Text: text, Assignee: strings.TrimSpace(argStr(args, "assignee")),
			CreatedBy: agent, OwnerUserID: owner}
		if err := db.CreateMemo(m); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("已加入备忘录：#%d %s", m.ID, m.Text), false, nil

	case "claim_memo":
		m, err := db.ClaimMemo(id, owner, agent)
		switch {
		case errors.Is(err, database.ErrMemoNotFound):
			return fmt.Sprintf("没有 #%d 这条备忘录", id), true, nil
		case errors.Is(err, database.ErrMemoDone):
			return fmt.Sprintf("#%d 已经完成了", id), true, nil
		case errors.Is(err, database.ErrMemoTaken):
			return fmt.Sprintf("#%d 正由「%s」在做，不能重复领", id, m.ClaimedBy), true, nil
		case err != nil:
			return "", false, err
		}
		reply := ""
		if m.Replied {
			reply = "用户有新回复，先用 get_memo 看一下。\n"
		}
		return fmt.Sprintf("已领取 #%d，状态：进行中。做完用 complete_memo 交差。\n%s%s", m.ID, reply, m.Text), false, nil

	case "ask_owner":
		question, msg := memoArgText(args, "question")
		if msg != "" {
			return msg, true, nil
		}
		if options := argStrings(args, "options"); len(options) > 0 {
			question += "\n可选：" + strings.Join(options, " / ")
		}
		if r := []rune(question); len(r) > maxMemoToolText {
			return fmt.Sprintf("question 和 options 加起来太长（最多 %d 字）", maxMemoToolText), true, nil
		}
		m, err := db.AskMemoOwner(id, owner, agent, question)
		switch {
		case errors.Is(err, database.ErrMemoNotFound):
			return fmt.Sprintf("没有 #%d 这条备忘录", id), true, nil
		case errors.Is(err, database.ErrMemoDone):
			return fmt.Sprintf("#%d 已经完成了", id), true, nil
		case errors.Is(err, database.ErrMemoNotYours):
			if m.ClaimedBy != "" {
				return fmt.Sprintf("#%d 是「%s」在做，只能问你自己领着的条目", id, m.ClaimedBy), true, nil
			}
			return fmt.Sprintf("#%d 还没人领，先 claim_memo 领下来再问", id), true, nil
		case err != nil:
			return "", false, err
		}
		return fmt.Sprintf("已把问题记在 #%d 下面，状态：等用户决定。先停下这条；用户回复后，list_memos 里它会标「用户有新回复」，用 get_memo 看回复再接着做。", m.ID), false, nil

	case "assign_memo":
		assignee := strings.TrimSpace(argStr(args, "assignee"))
		cur, err := db.GetMemo(id, owner)
		if errors.Is(err, database.ErrMemoNotFound) {
			return fmt.Sprintf("没有 #%d 这条备忘录", id), true, nil
		}
		if err != nil {
			return "", false, err
		}
		switch cur.Status {
		case model.MemoDone:
			return fmt.Sprintf("#%d 已经完成了", id), true, nil
		case model.MemoDoing, model.MemoWaiting:
			return fmt.Sprintf("#%d 正由「%s」在做，不能改指派", id, cur.ClaimedBy), true, nil
		}
		if _, err := db.UpdateMemo(id, owner, database.MemoChange{Assignee: &assignee}); err != nil {
			return "", false, err
		}
		note, done := "改成不指派，谁都可以做", fmt.Sprintf("#%d 改成不指派，谁都可以做", id)
		if assignee != "" {
			note, done = "改指派给 "+assignee, fmt.Sprintf("已把 #%d 指派给「%s」", id, assignee)
		}
		if _, err := db.AddMemoLog(id, owner, agent, note); err != nil {
			return "", false, err
		}
		return done, false, nil

	case "add_memo_log":
		text, msg := memoArgText(args, "text")
		if msg != "" {
			return msg, true, nil
		}
		if _, err := db.AddMemoLog(id, owner, agent, text); errors.Is(err, database.ErrMemoNotFound) {
			return fmt.Sprintf("没有 #%d 这条备忘录", id), true, nil
		} else if err != nil {
			return "", false, err
		}
		return fmt.Sprintf("已记在 #%d 下面", id), false, nil

	default: // complete_memo
		summary, msg := memoArgText(args, "summary")
		if msg != "" {
			return msg, true, nil
		}
		cur, err := db.GetMemo(id, owner)
		if errors.Is(err, database.ErrMemoNotFound) {
			return fmt.Sprintf("没有 #%d 这条备忘录", id), true, nil
		}
		if err != nil {
			return "", false, err
		}
		if _, err := db.AddMemoLog(id, owner, agent, summary); err != nil {
			return "", false, err
		}
		done := model.MemoDone
		change := database.MemoChange{Status: &done}
		if cur.ClaimedBy == "" {
			change.ClaimedBy = &agent
		}
		if _, err := db.UpdateMemo(id, owner, change); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("#%d 已完成，记录已写进备忘录，用户在手机上能看到。", id), false, nil
	}
}

func toolListMemos(db *database.DB, owner string, loc *time.Location, args map[string]any) (string, bool, error) {
	f := database.MemoFilter{Owner: owner, Assignee: strings.TrimSpace(argStr(args, "assignee")),
		Limit: argInt(args, "limit", 30)}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 200
	}
	switch argStr(args, "status") {
	case "", "open":
		f.Statuses = []string{model.MemoTodo, model.MemoDoing, model.MemoWaiting}
	case "done":
		f.Statuses = []string{model.MemoDone}
	case "all":
	default:
		return "status 只能是 open、done 或 all", true, nil
	}
	memos, err := db.ListMemos(f)
	if err != nil {
		return "", false, err
	}
	if len(memos) == 0 {
		return "备忘录里没有符合条件的条目。", false, nil
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(loc))
	for _, m := range memos {
		b.WriteString(memoLine(m, loc) + "\n")
	}
	return b.String(), false, nil
}

func toolListWorkers(db *database.DB, owner string, loc *time.Location) (string, bool, error) {
	ws, err := db.ListMemoWorkers(owner)
	if err != nil {
		return "", false, err
	}
	if len(ws) == 0 {
		return "还没有电脑上的 AI 工具用过备忘录。", false, nil
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(loc))
	now := time.Now()
	for _, w := range ws {
		fmt.Fprintf(&b, "- %s · 最后出现 %s（%s）\n", w.Name, w.LastSeen.In(loc).Format("01-02 15:04"), memoAgo(now.Sub(w.LastSeen)))
	}
	return b.String(), false, nil
}

// memoAgo is "刚刚", "12 分钟前", "3 小时前" or "5 天前".
func memoAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d/time.Hour))
	}
	return fmt.Sprintf("%d 天前", int(d/(24*time.Hour)))
}

var memoStatusLabels = map[string]string{
	model.MemoTodo: "待办", model.MemoDoing: "进行中", model.MemoWaiting: "等用户决定", model.MemoDone: "已完成",
}

// memoLine is "#12 [进行中] text · 指派给 X · Y 在做 · 用户有新回复 · 3 条记录 · 10-29 15:40".
func memoLine(m *model.Memo, loc *time.Location) string {
	parts := []string{fmt.Sprintf("#%d [%s] %s", m.ID, memoStatusLabels[m.Status], preview(m.Text, 120))}
	if m.Assignee != "" {
		parts = append(parts, "指派给 "+m.Assignee)
	}
	if (m.Status == model.MemoDoing || m.Status == model.MemoWaiting) && m.ClaimedBy != "" {
		parts = append(parts, m.ClaimedBy+" 在做")
	}
	if m.Replied {
		parts = append(parts, "用户有新回复")
	}
	if m.Status == model.MemoDone && m.DoneAt != nil {
		parts = append(parts, "完成于 "+m.DoneAt.In(loc).Format("01-02 15:04"))
	} else {
		parts = append(parts, m.CreatedBy+" 记于 "+m.CreatedAt.In(loc).Format("01-02 15:04"))
	}
	if m.LogCount > 0 {
		parts = append(parts, fmt.Sprintf("%d 条记录", m.LogCount))
	}
	return strings.Join(parts, " · ")
}

func memoDetail(m *model.Memo, loc *time.Location) string {
	var b strings.Builder
	b.WriteString(homeZoneLine(loc))
	b.WriteString(memoLine(m, loc) + "\n")
	if r := []rune(m.Text); len(r) > 120 {
		b.WriteString("\n" + m.Text + "\n")
	}
	if len(m.Logs) == 0 {
		b.WriteString("还没有记录。\n")
		return b.String()
	}
	b.WriteString("记录：\n")
	for _, l := range m.Logs {
		fmt.Fprintf(&b, "- %s %s：%s\n", l.CreatedAt.In(loc).Format("01-02 15:04"), l.Author, l.Text)
	}
	return b.String()
}
