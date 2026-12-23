package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/mesh"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/plugins/remote"
	"github.com/lee7282007/rwc/server/plugins/remote/rustdesk"
	"github.com/lee7282007/rwc/server/registry"
	"golang.org/x/term"
)

// `rwc-server mesh …` runs 主机互联 on a computer with no desktop
// app, such as a Linux server:
//
//	mesh up [--ssh] [--no-service] [--phone N | --email E | --code]
//	                                sign in to the owner's account (or get a
//	                                code to approve on a signed-in computer),
//	                                join its network, start it as a service
//	mesh run                        the network itself (what the service runs)
//	mesh status                     this host's name, address and peers
//	mesh down                       leave the network and stop the service
//	mesh ssh-config [--remove]      let `ssh xxx.pb` work from this host
//	mesh desktop [on|off|HOST]      远程桌面: this host's side, or see HOST's screen
//	mesh desktop setup              install RustDesk for 远程桌面 and allow it
//
// As with ToDesk, signing in is all it takes: the server then shows up on
// every computer of the account. The registry is built in; nobody is
// asked where it is.
const meshUsage = `用法:
  rwc-server mesh up [--ssh] [--no-service]   登录 rwc 账号，加入主机互联
        --phone 手机号 / --email 邮箱                直接用这个账号登录
        --code                                      不在服务器上登录，显示代码，到已登录的电脑上批准
  rwc-server mesh run                         运行主机互联（服务用这个）
  rwc-server mesh ai on|off                   允许或不允许其他主机在这台服务器上开 AI 对话
  rwc-server mesh status                      查看本机和其他主机
  rwc-server mesh down                        退出主机互联并停止服务
  rwc-server mesh ssh-config [--remove]       写入 ~/.ssh/config，在这台主机上直接 ssh xxx.pb
  rwc-server mesh desktop                     查看这台主机的远程桌面状态
  rwc-server mesh desktop on|off              允许或不允许其他主机远程桌面到这台主机
  rwc-server mesh desktop 主机名              把那台主机的屏幕接到本机的 127.0.0.1 端口
  rwc-server mesh desktop setup               安装并设置远程桌面组件 RustDesk，再允许远程桌面（要 root）
`

const meshUnit = "rwc-mesh.service"

func runMeshCommand(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, meshUsage)
		return 2
	}
	switch args[0] {
	case "up":
		return meshUp(args[1:])
	case "run":
		return meshRun()
	case "status":
		return meshStatus()
	case "down":
		return meshDown()
	case "ssh-config":
		return meshSSHConfig(args[1:])
	case "ai":
		return meshAI(args[1:])
	case "desktop":
		return meshDesktop(args[1:])
	}
	fmt.Fprint(os.Stderr, meshUsage)
	return 2
}

func headlessOptions(cfg *config.Config) mesh.Options {
	o := meshOptions(cfg, "") // no SOCKS proxy on a server
	o.ServicePort = 0         // and no rwc API to offer
	return o
}

func meshUp(args []string) int {
	fs := flag.NewFlagSet("mesh up", flag.ContinueOnError)
	allowSSH := fs.Bool("ssh", false, "允许本账号的其他主机 SSH 登录这台服务器")
	noService := fs.Bool("no-service", false, "不安装开机启动的服务")
	phone := fs.String("phone", "", "用这个手机号登录（会收到验证码）")
	email := fs.String("email", "", "用这个邮箱登录（会问密码）")
	byCode := fs.Bool("code", false, "不在这里登录：显示代码，到已登录的电脑上批准")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ensureHTTPProxy()
	cfg := config.Load()
	ctx := context.Background()
	control := &mesh.Control{BaseURL: cfg.RegistryURL, AppKey: registry.AppKey(), Token: func() string { return cfg.AccessToken }}
	hostname, _ := os.Hostname()

	if cfg.AccessToken == "" {
		var err error
		if *byCode {
			err = meshJoin(ctx, cfg, control, hostname)
		} else {
			err = meshLogin(ctx, cfg, control, hostname, *phone, *email)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "没能加入：%v\n", err)
			return 1
		}
	}

	rc := registry.NewClient(cfg.RegistryURL)
	rc.SetAccessToken(cfg.AccessToken)
	if err := rc.Enroll(cfg.NodeID, cfg.NodeID, "host", hostname, runtime.GOOS, "", 0, false); err != nil {
		fmt.Fprintf(os.Stderr, "登记这台主机失败：%v\n", err)
		return 1
	}
	s := mesh.LoadSettings(meshStateDir(cfg))
	s.Enabled = true
	writeSSHConfig := false
	if *allowSSH {
		s.SSH = true
	} else if !s.SSHAsked && term.IsTerminal(int(os.Stdin.Fd())) {
		// Asked once, here, so nobody has to find the settings later:
		// the same two questions the desktop asks on first run.
		in := bufio.NewReader(os.Stdin)
		yes := func() bool {
			line, _ := in.ReadString('\n')
			a := strings.ToLower(strings.TrimSpace(line))
			return a == "" || a == "y" || a == "yes" || a == "是"
		}
		who := "当前用户"
		if os.Geteuid() == 0 {
			who = "root"
		}
		fmt.Printf("允许你账号下的其他电脑和服务器 SSH 登录这台服务器吗？不用密码，登录后是 %s。[Y/n] ", who)
		s.SSH = yes()
		fmt.Print("在这台服务器上也能直接 ssh 其他主机吗（写入 ~/.ssh/config，例如 ssh xxx.pb）？[Y/n] ")
		writeSSHConfig = yes()
	}
	s.SSHAsked = true
	if err := mesh.SaveSettings(meshStateDir(cfg), s); err != nil {
		fmt.Fprintf(os.Stderr, "保存设置失败：%v\n", err)
		return 1
	}
	if writeSSHConfig {
		if err := installMeshSSHConfig(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "写入 ~/.ssh/config 失败：%v（以后可以运行 rwc-server mesh ssh-config）\n", err)
		}
	}

	if *noService || !canInstallService() {
		fmt.Println("已加入。现在运行下面的命令启动主机互联（或者把它设成开机启动）：")
		exe, _ := os.Executable()
		fmt.Printf("\n    %s mesh run\n\n", exe)
		return 0
	}
	if err := installService(); err != nil {
		fmt.Fprintf(os.Stderr, "安装服务失败：%v\n", err)
		return 1
	}
	fmt.Println("已安装并启动服务 " + meshUnit + "，正在连接…")
	sock := mesh.SocketPathFor(meshStateDir(cfg))
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := mesh.QueryStatus(sock); err == nil && st.State == "running" && st.IP4 != "" {
			printStatus(st)
			return 0
		}
		time.Sleep(time.Second)
	}
	fmt.Println("服务已启动，但还没连上。稍后用 `rwc-server mesh status` 查看。")
	return 0
}

// meshLogin signs this server in to the owner's account: by phone and a
// texted code, or by email and password. Asked for on the terminal when
// not given as flags. An empty answer falls back to the code flow.
func meshLogin(ctx context.Context, cfg *config.Config, control *mesh.Control, hostname, phone, email string) error {
	in := bufio.NewReader(os.Stdin)
	ask := func(prompt string) string {
		fmt.Print(prompt)
		line, _ := in.ReadString('\n')
		return strings.TrimSpace(line)
	}
	if phone == "" && email == "" {
		fmt.Println("登录你的 rwc 账号，这台服务器就会出现在账号下所有电脑的主机列表里。")
		who := ask("手机号或邮箱（直接回车：改用代码，到已登录的电脑上批准）：")
		switch {
		case who == "":
			return meshJoin(ctx, cfg, control, hostname)
		case strings.Contains(who, "@"):
			email = who
		default:
			phone = who
		}
	}
	rc := registry.NewClient(cfg.RegistryURL)
	var resp *registry.AuthResponse
	var err error
	if phone != "" {
		if err := rc.SendCode(phone); err != nil {
			return fmt.Errorf("发验证码失败：%w", err)
		}
		code := ask("验证码已发到 " + phone + "，请输入：")
		resp, err = rc.LoginPhone(phone, code, "mesh:"+hostname)
	} else {
		fmt.Print("密码：")
		pw, perr := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		if perr != nil { // not a terminal: read the line as it is
			line, _ := in.ReadString('\n')
			pw = []byte(strings.TrimSpace(line))
		}
		resp, err = rc.Login(email, string(pw))
	}
	if err != nil {
		return fmt.Errorf("登录失败：%w", err)
	}
	if err := saveLogin(cfg, resp.AccessToken, resp.RefreshToken, resp.User.ID); err != nil {
		return err
	}
	fmt.Println("已登录。")
	return nil
}

// saveLogin keeps the account's login in the config, readable by this
// user only.
func saveLogin(cfg *config.Config, access, refresh, userID string) error {
	cfg.AccessToken, cfg.RefreshToken, cfg.UserID = access, refresh, userID
	if err := cfg.Save(); err != nil {
		return fmt.Errorf("保存登录失败：%w", err)
	}
	if p := configFilePath(cfg); p != "" {
		_ = os.Chmod(p, 0o600)
	}
	return nil
}

// meshJoin asks the registry for a code, shows it, and waits for the
// owner to approve it on a signed-in computer. The login it gets is saved.
func meshJoin(ctx context.Context, cfg *config.Config, control *mesh.Control, hostname string) error {
	t, err := control.Join(ctx, hostname, runtime.GOOS)
	if err != nil {
		return err
	}
	fmt.Printf("\n在任意一台已登录的电脑上打开 rwc →「设置」→「主机互联」→「添加服务器」，输入下面的代码：\n\n    %s\n\n", t.Code)
	fmt.Printf("（%d 分钟内有效；电脑上会显示这台机器的名字 %q 让你确认）\n\n等待批准…\n", t.ExpiresIn/60, hostname)
	for {
		wctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		login, err := control.WaitJoin(wctx, t.Poll, 25*time.Second)
		cancel()
		if errors.Is(err, mesh.ErrJoinGone) {
			return err
		}
		if err != nil {
			time.Sleep(3 * time.Second) // the network hiccupped; keep waiting
			continue
		}
		if login == nil {
			continue
		}
		if err := saveLogin(cfg, login.AccessToken, login.RefreshToken, login.User.ID); err != nil {
			return err
		}
		fmt.Println("已批准。")
		return nil
	}
}

func configFilePath(cfg *config.Config) string {
	p := filepath.Join(cfg.StateDir(), "rwc-config.json")
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

func meshRun() int {
	ensureHTTPProxy()
	cfg := config.Load()
	if cfg.AccessToken == "" {
		fmt.Fprintln(os.Stderr, "还没加入：先运行 rwc-server mesh up")
		return 1
	}
	opts := headlessOptions(cfg)
	opts.ServicePort = startHeadlessAgents(cfg)
	opts.Share = shareWithAgents()
	g := mesh.NewManager(opts)
	if !g.Settings().Enabled {
		fmt.Fprintln(os.Stderr, "主机互联是关闭的：运行 rwc-server mesh up 打开")
		return 1
	}
	mesh.SetGlobal(g)
	g.Start()
	if headlessPlugins != nil {
		headlessPlugins.StartAll()
		defer headlessPlugins.StopAll()
	}
	startClaudeSync(cfg, true)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	g.Stop()
	return 0
}

// shareWithAgents offers 主机互联 to the account Claude Code runs as, when
// the node runs as root for it: the AI on this server fetches a project's
// files from the 主节点 over ssh (2026-11-18), and the node's own socket and
// known_hosts are root's alone. It also writes that account's ~/.ssh/config
// block, as the desktop does when the owner allows it. Nil when the AI runs
// as the node's own account.
func shareWithAgents() *mesh.Share {
	if os.Getenv("RWC_AGENTS") == "0" {
		return nil
	}
	u, err := agentsUser()
	if err != nil || u == nil {
		return nil
	}
	s := &mesh.Share{Dir: filepath.Join(u.Home, ".config", "rwc", "mesh"), Uid: int(u.Uid), Gid: int(u.Gid)}
	exe, err := os.Executable()
	if err != nil {
		log.Printf("mesh: ssh config for %s: %v", u.Name, err)
		return s
	}
	if err := installSSHConfigFor(u.Home, s.Uid, s.Gid, mesh.SSHConfigBlock(exe, s.SocketPath(), s.KnownHostsPath())); err != nil {
		log.Printf("mesh: ssh config for %s: %v", u.Name, err)
	}
	return s
}

// installSSHConfigFor writes block into home's ~/.ssh/config and gives what
// it wrote to uid:gid: ssh refuses a config another account owns.
func installSSHConfigFor(home string, uid, gid int, block string) error {
	if err := mesh.InstallSSHConfig(home, block); err != nil {
		return err
	}
	dir := filepath.Join(home, ".ssh")
	for _, p := range []string{dir, filepath.Join(dir, "config"), filepath.Join(dir, "config.rwc-backup")} {
		if err := os.Chown(p, uid, gid); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func meshStatus() int {
	cfg := &config.Config{}
	st, err := mesh.QueryStatus(mesh.SocketPathFor(meshStateDir(cfg)))
	if err != nil {
		fmt.Fprintln(os.Stderr, "主机互联没有在这台电脑上运行")
		return 1
	}
	printStatus(st)
	return 0
}

func printStatus(st *mesh.Status) {
	fmt.Printf("本机  %s  %s  %s  %s\n", st.Name, st.IP4, roleLabel(st.Role), st.State)
	if st.Error != "" {
		fmt.Printf("      %s\n", st.Error)
	}
	if !st.Relay {
		fmt.Printf("      中转未连接 %s\n", st.RelayErr)
	}
	for _, p := range st.Peers {
		state := "离线"
		switch {
		case p.Path == "direct":
			state = fmt.Sprintf("直连 %s %.0fms", p.Addr, p.LatencyMs)
		case p.Path == "relay":
			state = "中转"
		case p.Online:
			state = "在线"
		}
		ssh := ""
		if p.SSH {
			ssh = "  ssh"
		}
		fmt.Printf("      %-28s %-15s %-6s %s%s\n", p.Name, p.IP4, roleLabel(p.Role), state, ssh)
	}
}

func meshDown() int {
	ensureHTTPProxy()
	cfg := config.Load()
	s := mesh.LoadSettings(meshStateDir(cfg))
	s.Enabled = false
	if err := mesh.SaveSettings(meshStateDir(cfg), s); err != nil {
		fmt.Fprintf(os.Stderr, "保存设置失败：%v\n", err)
		return 1
	}
	if mode := serviceMode(); mode != "" {
		_ = systemctl(mode, "disable", "--now", meshUnit).Run()
	}
	control := &mesh.Control{BaseURL: cfg.RegistryURL, AppKey: registry.AppKey(), Token: func() string { return cfg.AccessToken }}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := control.Leave(ctx, cfg.NodeID); err != nil {
		fmt.Fprintf(os.Stderr, "已停止，但没能通知中继服务器：%v\n", err)
		return 1
	}
	fmt.Println("已退出主机互联（地址保留，下次 mesh up 还是这个）。")
	return 0
}

// meshSSHConfig writes, or with --remove takes out, the ~/.ssh/config
// block that sends `ssh xxx.pb` through this host's rwc. The
// desktop app does the same from its 主机互联 card.
func meshSSHConfig(args []string) int {
	fs := flag.NewFlagSet("mesh ssh-config", flag.ContinueOnError)
	remove := fs.Bool("remove", false, "从 ~/.ssh/config 移除")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *remove {
		home, err := os.UserHomeDir()
		if err == nil {
			err = mesh.RemoveSSHConfig(home)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "移除失败：%v\n", err)
			return 1
		}
		fmt.Println("已从 ~/.ssh/config 移除。")
		return 0
	}
	if err := installMeshSSHConfig(&config.Config{}); err != nil {
		fmt.Fprintf(os.Stderr, "写入 ~/.ssh/config 失败：%v\n", err)
		return 1
	}
	fmt.Println("已写入 ~/.ssh/config：现在可以直接 ssh 其他主机，例如 ssh xxx.pb")
	return 0
}

func installMeshSSHConfig(cfg *config.Config) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := meshStateDir(cfg)
	return mesh.InstallSSHConfig(home, mesh.SSHConfigBlock(exe, mesh.SocketPathFor(dir), filepath.Join(dir, "known_hosts")))
}

// canInstallService: a Linux machine with systemd, run as root.
// serviceMode is how `mesh up` keeps the network running: "system" as
// root (a unit in /etc/systemd/system), "user" for an account with no root
// (a systemd --user unit, kept running after logout by lingering), "" when
// there is no systemd to ask.
func serviceMode() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return ""
	}
	if os.Geteuid() == 0 {
		return "system"
	}
	if exec.Command("systemctl", "--user", "show-environment").Run() == nil {
		return "user"
	}
	return ""
}

func canInstallService() bool { return serviceMode() != "" }

func systemctl(mode string, args ...string) *exec.Cmd {
	if mode == "user" {
		args = append([]string{"--user"}, args...)
	}
	return exec.Command("systemctl", args...)
}

// serviceEnv is what `mesh run` is told by the service: HOME, and the
// switches for the AI here when `mesh up` was given them (the account
// Claude Code runs as, on a server several people log in to).
func serviceEnv(home string) []string {
	env := []string{"Environment=HOME=" + home}
	for _, k := range []string{"RWC_AGENTS", "RWC_AGENTS_USER"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, fmt.Sprintf("Environment=%s=%s", k, v))
		}
	}
	return env
}

func installService() error {
	mode := serviceMode()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	dir, wanted := "/etc/systemd/system", "multi-user.target"
	unit := []string{"[Unit]", "Description=rwc 主机互联"}
	if mode == "user" {
		// A user's own systemd has no network-online.target.
		dir, wanted = filepath.Join(home, ".config", "systemd", "user"), "default.target"
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	} else {
		unit = append(unit, "After=network-online.target", "Wants=network-online.target")
	}
	unit = append(unit, "", "[Service]",
		fmt.Sprintf("ExecStart=%q mesh run", exe),
		"Restart=always",
		"RestartSec=5")
	unit = append(unit, serviceEnv(home)...)
	unit = append(unit, "", "[Install]", "WantedBy="+wanted, "")
	if err := os.WriteFile(filepath.Join(dir, meshUnit), []byte(strings.Join(unit, "\n")), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", meshUnit}, {"restart", meshUnit}} {
		if out, err := systemctl(mode, args...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %v %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
	}
	if mode == "user" {
		// Without lingering, the account's services stop at logout and
		// do not start at boot.
		if out, err := exec.Command("loginctl", "enable-linger").CombinedOutput(); err != nil {
			u := os.Getenv("USER")
			fmt.Fprintf(os.Stderr, "提醒：没能让服务在退出登录后继续运行（%v %s）。请有 sudo 的人运行：sudo loginctl enable-linger %s\n", err, strings.TrimSpace(string(out)), u)
		}
	}
	return nil
}

func roleLabel(role string) string {
	if role == "primary" {
		return "主节点"
	}
	return "子节点"
}

// meshDesktop is `mesh desktop [on|off|HOST]`: 远程桌面 on a computer
// with no desktop app. It asks the running network over its local socket.
func meshDesktop(args []string) int {
	sock := mesh.SocketPathFor(meshStateDir(&config.Config{}))
	if len(args) > 1 {
		fmt.Fprint(os.Stderr, meshUsage)
		return 2
	}
	if len(args) == 1 && args[0] == "setup" {
		return meshDesktopSetup(sock)
	}
	var req []string
	switch {
	case len(args) == 0:
	case args[0] == "on" || args[0] == "off":
		req = []string{"ALLOW", args[0]}
	default:
		req = []string{"OPEN", args[0]}
	}
	r, err := mesh.QueryDesktop(sock, req...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	if s := r.Session; s != nil && s.Kind == "rustdesk" {
		fmt.Printf("%s 的屏幕在 %s（RustDesk）\n", s.Host, s.Address)
		fmt.Printf("用 RustDesk 连这个地址，例如 rustdesk --connect %s\n", s.Address)
		fmt.Println("密码在那台电脑的 rwc 里；10 分钟没人连，这个端口自动关闭。")
		return 0
	}
	if i := r.Info; i != nil {
		if i.Allowed {
			fmt.Println("已允许：账号下的其他主机可以远程桌面到这台主机。")
		} else {
			fmt.Println("未允许：其他主机不能远程桌面到这台主机（rwc-server mesh desktop on 打开）。")
		}
		if i.Listening {
			fmt.Printf("远程桌面组件 RustDesk 在运行（端口 %d）。\n", i.Port)
		} else {
			fmt.Println("远程桌面组件 RustDesk 没有在运行：rwc-server mesh desktop setup 安装并设置它。")
		}
	}
	return 0
}

// meshDesktopSetup is `mesh desktop setup`: installs RustDesk and sets it
// up for the account's other hosts, then allows 远程桌面 here. It runs
// in this process, as root on a server; release files come from the
// other hosts through the running network when they have them.
func meshDesktopSetup(sock string) int {
	cfg := config.Load()
	peers := remote.RustDeskPeers{
		Dial: func(ctx context.Context, host string, port int) (net.Conn, error) {
			return mesh.DialThrough(ctx, sock, host, port)
		},
		Hosts: func() []meshhosts.Host {
			st, err := mesh.QueryStatus(sock)
			if err != nil {
				return nil
			}
			var out []meshhosts.Host
			for _, p := range st.Peers {
				out = append(out, meshhosts.Host{NodeID: p.NodeID, Name: p.Name, OS: p.OS, Role: p.Role, Online: p.Online, Port: meshhosts.DefaultServicePort})
			}
			return out
		},
		Token: func() string { return cfg.AccessToken },
	}
	in := remote.Installer(cfg.StateDir(), peers)
	fmt.Printf("正在安装并设置远程桌面组件 RustDesk %s……\n", rustdesk.Version)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	if err := in.Setup(ctx, true); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	if _, err := mesh.QueryDesktop(sock, "ALLOW", "on"); err != nil {
		fmt.Fprintf(os.Stderr, "RustDesk 已设置好，但没能打开远程桌面：%v\n", err)
		return 1
	}
	fmt.Println("好了：账号下的其他电脑可以经主机互联远程桌面到这台主机。")
	return 0
}
