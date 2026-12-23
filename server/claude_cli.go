package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/agents"
)

const claudeUsage = `用法（在运行 rwc-server mesh run 的服务器上，用跑 Claude Code 的那个账号）：
  rwc-server claude login     给 rwc 在这台电脑上开的 AI 对话登录 Claude 账号
  rwc-server claude status    看现在用的是哪个账号
  rwc-server claude logout    退出，改回 Claude Code 自己的登录
`

// localAccess is how a terminal on a server reaches its node's AI routes as
// the desktop app would: the node writes it for the account Claude Code runs
// as, readable by that account only.
type localAccess struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

func localAccessPath(home string) string {
	return filepath.Join(home, ".config", "rwc", "agents-local.json")
}

// writeLocalAccess leaves the node's address and a fresh local token in
// home for u (nil: the node's own account).
func writeLocalAccess(home string, u *agents.User, a localAccess) error {
	p := localAccessPath(home)
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(a)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if u != nil {
		for _, f := range []string{filepath.Dir(dir), dir, tmp} {
			if err := os.Lchown(f, int(u.Uid), int(u.Gid)); err != nil {
				return err
			}
		}
	}
	return os.Rename(tmp, p)
}

type agentsClient struct {
	base, token string
	http        *http.Client
}

func newLocalAgentsClient() (*agentsClient, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(localAccessPath(home))
	if err != nil {
		return nil, errors.New("这台电脑的 rwc 没有在跑 AI 对话：要在运行 rwc-server mesh run 的服务器上，用跑 Claude Code 的那个账号运行")
	}
	var a localAccess
	if err := json.Unmarshal(b, &a); err != nil || a.Port == 0 || a.Token == "" {
		return nil, errors.New("读不懂 " + localAccessPath(home) + "：重启一次 rwc 服务再试")
	}
	return &agentsClient{
		base:  "http://127.0.0.1:" + strconv.Itoa(a.Port) + "/api/agents",
		token: a.Token,
		// Logging in waits on Claude Code for up to 35 s.
		http: &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{Proxy: nil}},
	}, nil
}

// call sends body as JSON and decodes the answer into out; a refusal comes
// back as the node's own words.
func (c *agentsClient) call(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-Local-Token", c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("连不上这台电脑的 rwc：%w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func runClaudeCommand(args []string) int {
	if len(args) != 1 {
		fmt.Fprint(os.Stderr, claudeUsage)
		return 2
	}
	if args[0] == "hook" {
		return claudeHook(os.Stdin)
	}
	c, err := newLocalAgentsClient()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	switch args[0] {
	case "login":
		return claudeLogin(c, os.Stdin, os.Stdout, openBrowser)
	case "status":
		var info agents.LoginInfo
		if err := c.call(http.MethodGet, "/claude-login", nil, &info); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println(describeClaudeLogin(info))
		return 0
	case "logout":
		var info agents.LoginInfo
		if err := c.call(http.MethodDelete, "/claude-login", nil, &info); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println("已退出：" + describeClaudeLogin(info))
		return 0
	}
	fmt.Fprint(os.Stderr, claudeUsage)
	return 2
}

// claudeHook is Claude Code's SessionStart and Stop hook on this computer
// (agents.InstallMemoryHooks): it hands the session's folder to the node,
// which brings or pushes back the project's memory. It never stands in
// Claude Code's way: whatever happens it exits 0 and prints nothing, and
// what went wrong goes to memory-hook.log beside agents-local.json.
func claudeHook(in io.Reader) int {
	var ev struct {
		Cwd   string `json:"cwd"`
		Event string `json:"hook_event_name"`
	}
	if err := json.NewDecoder(io.LimitReader(in, 1<<20)).Decode(&ev); err != nil || ev.Cwd == "" {
		return 0
	}
	event := "stop"
	if ev.Event == "SessionStart" {
		event = "start"
	}
	c, err := newLocalAgentsClient()
	if err != nil {
		return 0 // rwc is not running here
	}
	c.http.Timeout = time.Duration(agents.MemoryHookTimeout-10) * time.Second
	var out struct {
		Note string `json:"note"`
	}
	err = c.call(http.MethodPost, "/memory-sync", map[string]string{"cwd": ev.Cwd, "event": event}, &out)
	if err != nil || out.Note != "" {
		msg := out.Note
		if err != nil {
			msg = err.Error()
		}
		logMemoryHook(fmt.Sprintf("%s %s %s: %s", time.Now().Format("2006-01-02 15:04:05"), event, ev.Cwd, msg))
	}
	return 0
}

func logMemoryHook(line string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	p := filepath.Join(filepath.Dir(localAccessPath(home)), "memory-hook.log")
	if info, err := os.Stat(p); err == nil && info.Size() > 1<<20 {
		_ = os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

// setUpDirectSessionSync lets Claude Code opened on this computer outside
// rwc keep its project memory in step with every host: it leaves the
// node's address and local token where rwc-server claude hook finds
// them, and puts that hook into Claude Code's settings (again whenever this
// binary moved). Only a desktop node, whose app hands it the local token.
func setUpDirectSessionSync(port int) {
	tok := os.Getenv("RWC_LOCAL_TOKEN")
	if tok == "" || port == 0 {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Printf("agents: no home folder, Claude Code opened directly will not sync its memory: %v", err)
		return
	}
	if err := writeLocalAccess(home, nil, localAccess{Port: port, Token: tok}); err != nil {
		log.Printf("agents: %v; Claude Code opened directly will not sync its memory", err)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		log.Printf("agents: %v; Claude Code opened directly will not sync its memory", err)
		return
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	settings := filepath.Join(home, ".claude", "settings.json")
	changed, err := agents.InstallMemoryHooks(settings, agents.MemoryHookCommand(exe))
	switch {
	case err != nil:
		log.Printf("agents: Claude Code hooks: %v", err)
	case changed:
		log.Printf("agents: Claude Code opened directly now syncs its project memory (hooks in %s)", settings)
	}
}

// claudeLogin walks the owner through it in the terminal: the link to sign
// in at, then the code the page shows.
func claudeLogin(c *agentsClient, in io.Reader, out io.Writer, open func(string)) int {
	var p agents.LoginPending
	if err := c.call(http.MethodPost, "/claude-login/start", nil, &p); err != nil {
		fmt.Fprintln(out, "没能开始登录："+err.Error())
		return 1
	}
	fmt.Fprintf(out, "在浏览器里打开下面的链接，用要给这台电脑用的 Claude 账号登录：\n\n  %s\n\n", p.URL)
	open(p.URL)
	r := bufio.NewReader(in)
	fmt.Fprint(out, "登录后页面上会显示一串授权码，复制下来贴到这里，按回车：")
	code := readLine(r)
	if code == "" {
		_ = c.call(http.MethodPost, "/claude-login/cancel", map[string]string{"id": p.ID}, nil)
		fmt.Fprintln(out, "没有授权码，已取消。")
		return 1
	}
	fmt.Fprint(out, "这是哪个账号（可不填，直接回车）：")
	label := readLine(r)
	fmt.Fprintln(out, "登录中…")
	var info agents.LoginInfo
	if err := c.call(http.MethodPost, "/claude-login/finish", map[string]string{"id": p.ID, "code": code, "label": label}, &info); err != nil {
		fmt.Fprintln(out, "登录失败："+err.Error())
		return 1
	}
	fmt.Fprintln(out, "已登录。"+describeClaudeLogin(info))
	return 0
}

func readLine(r *bufio.Reader) string {
	line, _ := r.ReadString('\n')
	return strings.TrimSpace(line)
}

func describeClaudeLogin(l agents.LoginInfo) string {
	if !l.HasToken {
		return "rwc 在这台电脑上的 AI 对话用的是 Claude Code 自己的登录。"
	}
	who := ""
	if l.Label != "" {
		who = "：" + l.Label
	}
	until := ""
	if l.ExpiresAt != nil {
		t := l.ExpiresAt.Local()
		until = fmt.Sprintf("，%d年%d月%d日到期", t.Year(), t.Month(), t.Day())
	}
	return "rwc 在这台电脑上的 AI 对话用 rwc 登录的账号" + who + until + "。"
}
