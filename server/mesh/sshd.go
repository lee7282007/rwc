package mesh

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// The built-in SSH server listens on the mesh addresses only. A
// connection there can only come from one of the account's hosts
// (WireGuard drops packets from anyone else), so who is connecting is
// already known: no password or key is asked for, as with Tailscale SSH.
// The session runs as the user running rwc. On a Mac that is the
// logged-in user inside the GUI session, so `claude` started from it finds
// its login in the keychain.
type sshServer struct {
	signer ssh.Signer
	logf   func(string, ...any)
}

func newSSHServer(keys *Keys, logf func(string, ...any)) (*sshServer, error) {
	s, err := keys.SSHSigner()
	if err != nil {
		return nil, err
	}
	return &sshServer{signer: s, logf: logf}, nil
}

func (s *sshServer) serve(c net.Conn, peer *Peer) {
	defer c.Close()
	cfg := &ssh.ServerConfig{
		NoClientAuth:  true,
		ServerVersion: "SSH-2.0-rwc",
	}
	cfg.AddHostKey(s.signer)
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	conn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	_ = c.SetDeadline(time.Time{})
	defer conn.Close()
	s.logf("mesh ssh: %s (%s) logged in as %s", peer.Name+Suffix, peer.IP4, conn.User())
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		switch nc.ChannelType() {
		case "session":
			ch, creqs, err := nc.Accept()
			if err != nil {
				continue
			}
			go s.session(ch, creqs, peer)
		case "direct-tcpip":
			go s.directTCPIP(nc)
		default:
			_ = nc.Reject(ssh.UnknownChannelType, "not supported")
		}
	}
	s.logf("mesh ssh: %s logged out", peer.Name+Suffix)
}

// directTCPIP is `ssh -L`: forwarding to this computer's own ports only
// (127.0.0.1 / localhost / ::1), which is what VS Code Remote and port
// forwards need.
func (s *sshServer) directTCPIP(nc ssh.NewChannel) {
	var req struct {
		Host     string
		Port     uint32
		OrigHost string
		OrigPort uint32
	}
	if err := ssh.Unmarshal(nc.ExtraData(), &req); err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, "bad request")
		return
	}
	switch strings.ToLower(req.Host) {
	case "localhost", "127.0.0.1", "::1":
	default:
		_ = nc.Reject(ssh.Prohibited, "only this computer's own ports can be forwarded")
		return
	}
	local, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(req.Port))), 10*time.Second)
	if err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		local.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	go func() {
		_, _ = io.Copy(ch, local)
		_ = ch.CloseWrite()
	}()
	_, _ = io.Copy(local, ch)
	if tc, ok := local.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	time.Sleep(50 * time.Millisecond)
	local.Close()
	ch.Close()
}

type ptyRequest struct {
	term       string
	cols, rows uint32
}

func (s *sshServer) session(ch ssh.Channel, reqs <-chan *ssh.Request, peer *Peer) {
	defer ch.Close()
	var pty *ptyRequest
	env := map[string]string{}
	var resize = make(chan [2]uint32, 4)
	var started bool
	for req := range reqs {
		switch req.Type {
		case "pty-req":
			var p struct {
				Term             string
				Cols, Rows, W, H uint32
				Modes            string
			}
			if err := ssh.Unmarshal(req.Payload, &p); err == nil {
				pty = &ptyRequest{term: p.Term, cols: p.Cols, rows: p.Rows}
			}
			_ = req.Reply(true, nil)
		case "env":
			var e struct{ Name, Value string }
			if err := ssh.Unmarshal(req.Payload, &e); err == nil && safeEnvName(e.Name) {
				env[e.Name] = e.Value
			}
			_ = req.Reply(true, nil)
		case "window-change":
			var w struct{ Cols, Rows, W, H uint32 }
			if err := ssh.Unmarshal(req.Payload, &w); err == nil {
				select {
				case resize <- [2]uint32{w.Cols, w.Rows}:
				default:
				}
			}
		case "shell", "exec", "subsystem":
			if started {
				_ = req.Reply(false, nil)
				continue
			}
			started = true
			var command string
			if req.Type == "exec" || req.Type == "subsystem" {
				var p struct{ Value string }
				_ = ssh.Unmarshal(req.Payload, &p)
				command = p.Value
			}
			if req.Type == "subsystem" {
				if command != "sftp" {
					_ = req.Reply(false, nil)
					return
				}
				_ = req.Reply(true, nil)
				s.sftp(ch)
				return
			}
			_ = req.Reply(true, nil)
			go func() {
				// Keep answering while the command runs: resizes go to the
				// terminal, anything else is refused so the client never waits.
				for r := range reqs {
					if r.Type == "window-change" {
						var w struct{ Cols, Rows, W, H uint32 }
						if ssh.Unmarshal(r.Payload, &w) == nil {
							select {
							case resize <- [2]uint32{w.Cols, w.Rows}:
							default:
							}
						}
						continue
					}
					if r.WantReply {
						_ = r.Reply(false, nil)
					}
				}
			}()
			code := s.run(ch, command, pty, env, resize, peer)
			sendExit(ch, code)
			return
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func (s *sshServer) sftp(ch ssh.Channel) {
	home, _ := os.UserHomeDir()
	srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(home))
	if err != nil {
		sendExit(ch, 1)
		return
	}
	// scp and sftp exit with this: without it a finished copy reads as
	// a failure to scripts.
	code := 0
	if err := srv.Serve(); err != nil && err != io.EOF {
		code = 1
	}
	sendExit(ch, code)
	_ = srv.Close()
}

func sendExit(ch ssh.Channel, code int) {
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
}

// safeEnvName keeps clients from setting what changes how programs load.
func safeEnvName(n string) bool {
	switch {
	case n == "LANG", n == "TERM", n == "COLORTERM", strings.HasPrefix(n, "LC_"):
		return true
	}
	return false
}

// sessionEnv is the node's environment without rwc's own secrets,
// plus what an SSH login sets.
func sessionEnv(pty *ptyRequest, extra map[string]string, peer *Peer) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "RWC_") || name == "TERM" {
			continue
		}
		env = append(env, kv)
	}
	if u, err := user.Current(); err == nil {
		name := u.Username
		if i := strings.LastIndexByte(name, '\\'); i >= 0 {
			name = name[i+1:]
		}
		env = append(env, "USER="+name, "LOGNAME="+name, "HOME="+u.HomeDir)
	}
	term := "xterm-256color"
	if pty != nil && pty.term != "" {
		term = pty.term
	}
	env = append(env, "TERM="+term, "SSH_CONNECTION="+peer.IP4+" 0 0 0", "RWC_MESH_PEER="+peer.Name+Suffix)
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

// shellCommand builds the command for a login shell or one command line.
func shellCommand(command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		if command == "" {
			return exec.Command("powershell.exe", "-NoLogo")
		}
		return exec.Command("cmd.exe", "/c", command)
	}
	sh := os.Getenv("SHELL")
	if sh == "" {
		sh = loginShell()
	}
	if command == "" {
		return exec.Command(sh, "-l")
	}
	// A login shell, so PATH is the user's own (a GUI-started node's PATH
	// lacks Homebrew, ~/.local/bin and the rest).
	return exec.Command(sh, "-l", "-c", command)
}

func loginShell() string {
	if u, err := user.Current(); err == nil {
		if data, err := os.ReadFile("/etc/passwd"); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				f := strings.Split(line, ":")
				if len(f) >= 7 && f[0] == u.Username && f[6] != "" {
					return f[6]
				}
			}
		}
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/sh"
}

func (s *sshServer) run(ch ssh.Channel, command string, pty *ptyRequest, env map[string]string, resize <-chan [2]uint32, peer *Peer) int {
	cmd := shellCommand(command)
	cmd.Env = sessionEnv(pty, env, peer)
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	if pty != nil {
		code, err := runWithPTY(cmd, ch, pty.cols, pty.rows, resize, nil)
		if err != nil {
			fmt.Fprintf(ch.Stderr(), "rwc: %v\r\n", err)
			return 1
		}
		return code
	}
	cmd.Stdout = ch
	cmd.Stderr = ch.Stderr()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return 1
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(ch.Stderr(), "rwc: %v\n", err)
		return 127
	}
	var once sync.Once
	go func() {
		_, _ = io.Copy(stdin, ch)
		once.Do(func() { stdin.Close() })
	}()
	err = cmd.Wait()
	once.Do(func() { stdin.Close() })
	return exitCode(err)
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		if c := ee.ExitCode(); c >= 0 {
			return c
		}
		return 255
	}
	return 1
}

// winsize packs a terminal size for the pty helpers.
func winsize(cols, rows uint32) (uint16, uint16) {
	clamp := func(v uint32) uint16 {
		if v == 0 {
			return 0
		}
		if v > 1000 {
			return 1000
		}
		return uint16(v)
	}
	return clamp(cols), clamp(rows)
}
