package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// 远程桌面 is for what only a screen can do: a system permission prompt, a
// keychain password box, a QR code to scan. rwc carries no picture of
// its own. A host that allows it opens RustDesk's direct access port to the
// account's other hosts; the viewing host offers the far side on a
// 127.0.0.1 port, and RustDesk there connects to it.
//
// RustDesk itself is the 远程桌面与终端 plugin's (server/plugins/remote).
// The network only carries the port, and only while that plugin runs
// (SetDesktopAvailable). The system's own screen sharing (VNC, RDP) is no
// longer offered: since 2026-11-18 RustDesk is the one way in.

// RustDesk's direct access port; the plugin sets RustDesk up on it.
const rustdeskPort = 21118

// desktopPortsFor lists the ports a computer's screen may be on. A
// variable so tests can stand in ports of their own.
var desktopPortsFor = func(os string) []int { return []int{rustdeskPort} }

// desktopAvailable: the 远程桌面 plugin is running, so a host that allows
// it opens its screen's port. Off, no port is opened or offered.
var desktopAvailable atomic.Bool

// SetDesktopAvailable is the 远程桌面 plugin starting (true) or stopping.
// The ports this host opens follow at once.
func SetDesktopAvailable(on bool) {
	if desktopAvailable.Swap(on) == on {
		return
	}
	if g := Global(); g != nil {
		g.mu.Lock()
		m, s := g.mesh, g.settings
		g.mu.Unlock()
		if m != nil && s.Desktop {
			m.UpdateSettings(s)
		}
	}
}

// DesktopAvailable reports whether the 远程桌面 plugin is running.
func DesktopAvailable() bool { return desktopAvailable.Load() }

// ErrDesktopUnavailable: the 远程桌面 plugin is off on this computer.
var ErrDesktopUnavailable = errors.New("这台电脑上的「远程桌面与终端」插件没有打开：到 设置 › 插件 里打开")

// desktopIdle is how long a forward nobody is connected to stays open.
var desktopIdle = 10 * time.Minute

// desktopProbeWait is how long a screen sharing service gets to speak
// first. VNC does at once; RDP waits for the viewer, so silence is fine.
var desktopProbeWait = 1500 * time.Millisecond

func desktopKind(int) string { return "rustdesk" }

var (
	ErrDesktopSelf       = errors.New("这就是本机")
	ErrDesktopNotAllowed = errors.New("那台电脑没有允许远程桌面：到它的 rwc「主机互联」里打开")
	ErrDesktopOff        = errors.New("那台电脑上的 RustDesk 没有在运行：到它的 rwc「主机互联」里重新安装远程桌面组件")
	ErrDesktopOffline    = errors.New("那台电脑不在线")
)

// DesktopInfo is this computer's side: may the other hosts see its
// screen, and is RustDesk there for them to reach.
type DesktopInfo struct {
	Allowed   bool   `json:"allowed"`
	Kind      string `json:"kind"` // rustdesk
	Port      int    `json:"port"`
	Listening bool   `json:"listening"` // RustDesk answers
	Hint      string `json:"hint"`      // what to do when it does not
}

// LocalDesktop looks at RustDesk on this computer.
func LocalDesktop(os string, allowed bool) DesktopInfo {
	ports := desktopPortsFor(os)
	info := DesktopInfo{Allowed: allowed, Port: ports[0], Hint: "在「主机互联」里安装远程桌面组件 RustDesk"}
	for _, p := range ports {
		c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)), 500*time.Millisecond)
		if err == nil {
			c.Close()
			info.Port, info.Listening = p, true
			break
		}
	}
	info.Kind = desktopKind(info.Port)
	return info
}

// desktopPorts are the ports this host opens for its screen.
func (m *Mesh) desktopPorts(s Settings) []int {
	if !s.Desktop || !desktopAvailable.Load() {
		return nil
	}
	return desktopPortsFor(m.opts.OS)
}

// offeredDesktopPorts are the screen sharing ports a peer has opened.
func offeredDesktopPorts(p *Peer) []int {
	var out []int
	for _, want := range desktopPortsFor(p.OS) {
		for _, have := range p.Ports {
			if have == want {
				out = append(out, want)
				break
			}
		}
	}
	return out
}

// peerDesktop is "" when a peer does not offer its screen, else the kind
// its system usually shares with. What is really there is only known
// once it is opened.
func peerDesktop(p *Peer) string {
	if ports := offeredDesktopPorts(p); len(ports) > 0 {
		return desktopKind(ports[0])
	}
	return ""
}

// DesktopSession is another host's screen, offered on this computer.
type DesktopSession struct {
	Host    string `json:"host"`    // mac-mini.pb
	Kind    string `json:"kind"`    // rustdesk, vnc or rdp
	Address string `json:"address"` // 127.0.0.1:53211
	URL     string `json:"url"`     // always "" now; was the system viewer's address
	// For rustdesk: the far side's password, and RustDesk here to open
	// it with. Filled in by the caller, which can ask the far side.
	Password string `json:"password,omitempty"`
	Viewer   string `json:"viewer,omitempty"`
}

type desktopForward struct {
	ln   net.Listener
	host string
	port int

	mu        sync.Mutex
	active    int
	idleSince time.Time
}

func (f *desktopForward) session() *DesktopSession {
	return &DesktopSession{Host: f.host, Kind: desktopKind(f.port), Address: f.ln.Addr().String()}
}

// OpenDesktop offers another host's screen on a 127.0.0.1 port of this
// computer. The port stays until nobody has used it for a while.
func (m *Mesh) OpenDesktop(ctx context.Context, host string) (*DesktopSession, error) {
	if !desktopAvailable.Load() {
		return nil, ErrDesktopUnavailable
	}
	_, peer, self, err := m.Resolve(host)
	if err != nil {
		return nil, err
	}
	if self {
		return nil, ErrDesktopSelf
	}
	ports := offeredDesktopPorts(peer)
	if len(ports) == 0 {
		return nil, ErrDesktopNotAllowed
	}
	if !peer.Online {
		return nil, ErrDesktopOffline
	}
	name := peer.Name + Suffix
	port, err := m.probeDesktop(ctx, name, ports)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if f := m.forwards[peer.NodeID]; f != nil && f.port == port {
		m.mu.Unlock()
		return f.session(), nil
	}
	m.mu.Unlock()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	f := &desktopForward{ln: ln, host: name, port: port, idleSince: time.Now()}
	m.mu.Lock()
	if m.net == nil {
		m.mu.Unlock()
		ln.Close()
		return nil, errors.New("主机互联还没连上")
	}
	old := m.forwards[peer.NodeID]
	m.forwards[peer.NodeID] = f
	m.mu.Unlock()
	if old != nil {
		old.ln.Close()
	}
	go m.serveDesktop(peer.NodeID, f)
	return f.session(), nil
}

// probeDesktop finds which of a host's screen ports has a service behind
// it. The far side closes at once when it has not; RustDesk waits for the
// viewer to speak first.
func (m *Mesh) probeDesktop(ctx context.Context, host string, ports []int) (int, error) {
	fail := ErrDesktopOff
	for _, port := range ports {
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		c, err := m.Dial(dctx, host, port)
		cancel()
		if err != nil {
			fail = fmt.Errorf("连不上 %s：%w", host, err)
			continue
		}
		_ = c.SetReadDeadline(time.Now().Add(desktopProbeWait))
		_, err = c.Read(make([]byte, 1))
		c.Close()
		var ne net.Error
		if err == nil || (errors.As(err, &ne) && ne.Timeout()) {
			return port, nil
		}
		fail = ErrDesktopOff
	}
	return 0, fail
}

func (m *Mesh) serveDesktop(id string, f *desktopForward) {
	go func() {
		t := time.NewTicker(desktopIdle/4 + time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-m.ctx.Done():
			case <-t.C:
				f.mu.Lock()
				busy := f.active > 0 || time.Since(f.idleSince) < desktopIdle
				f.mu.Unlock()
				if busy {
					continue
				}
			}
			m.mu.Lock()
			if m.forwards[id] == f {
				delete(m.forwards, id)
			}
			m.mu.Unlock()
			f.ln.Close()
			return
		}
	}()
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.active++
		f.mu.Unlock()
		go func() {
			defer func() {
				c.Close()
				f.mu.Lock()
				f.active--
				f.idleSince = time.Now()
				f.mu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(m.ctx, 15*time.Second)
			remote, err := m.Dial(ctx, f.host, f.port)
			cancel()
			if err != nil {
				m.opts.Logf("mesh desktop: %s: %v", f.host, err)
				return
			}
			defer remote.Close()
			pipe(c, remote)
		}()
	}
}

func (m *Mesh) closeForwardsLocked() {
	for id, f := range m.forwards {
		f.ln.Close()
		delete(m.forwards, id)
	}
}

// ── on the Manager, for the desktop app ──

// Desktop reports this computer's side of 远程桌面.
func (g *Manager) Desktop() DesktopInfo {
	return LocalDesktop(g.opts.OS, g.Settings().Desktop)
}

// SetDesktop lets, or stops letting, the account's other hosts reach
// this computer's screen sharing.
func (g *Manager) SetDesktop(on bool) error {
	s := g.Settings()
	s.Desktop = on
	return g.Update(s)
}

// OpenDesktop offers another host's screen on this computer.
func (g *Manager) OpenDesktop(ctx context.Context, host string) (*DesktopSession, error) {
	m := g.Mesh()
	if m == nil {
		return nil, ErrOff
	}
	return m.OpenDesktop(ctx, host)
}

// ── over the local socket, for `rwc-server mesh desktop` ──

// DesktopReply answers a DESKTOP request on the local socket.
type DesktopReply struct {
	Error   string          `json:"error,omitempty"`
	Info    *DesktopInfo    `json:"info,omitempty"`
	Session *DesktopSession `json:"session,omitempty"`
}

// serveDesktopRequest handles "DESKTOP", "DESKTOP ALLOW on|off" and
// "DESKTOP OPEN host".
func (m *Mesh) serveDesktopRequest(c net.Conn, args []string) {
	_ = c.SetDeadline(time.Now().Add(60 * time.Second))
	var r DesktopReply
	m.mu.Lock()
	allow, allowed := m.setDesktop, m.settings.Desktop
	m.mu.Unlock()
	switch {
	case !desktopAvailable.Load() && len(args) > 0:
		r.Error = ErrDesktopUnavailable.Error()
	case len(args) == 2 && args[0] == "ALLOW" && (args[1] == "on" || args[1] == "off"):
		if allow == nil {
			r.Error = "这里改不了"
			break
		}
		if err := allow(args[1] == "on"); err != nil {
			r.Error = err.Error()
			break
		}
		allowed = args[1] == "on"
		fallthrough
	case len(args) == 0:
		info := LocalDesktop(m.opts.OS, allowed)
		r.Info = &info
	case len(args) == 2 && args[0] == "OPEN":
		ctx, cancel := context.WithTimeout(m.ctx, 45*time.Second)
		s, err := m.OpenDesktop(ctx, args[1])
		cancel()
		if err != nil {
			r.Error = err.Error()
		}
		r.Session = s
	default:
		r.Error = "bad request"
	}
	_ = json.NewEncoder(c).Encode(r)
}

// QueryDesktop sends a DESKTOP request to the network running on this
// computer: no args for this computer's side, "ALLOW", "on"|"off" to
// change it, "OPEN", host for another host's screen.
func QueryDesktop(sock string, args ...string) (*DesktopReply, error) {
	c, err := dialLocal(sock)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(60 * time.Second))
	line := "DESKTOP"
	for _, a := range args {
		line += " " + a
	}
	if _, err := io.WriteString(c, line+"\n"); err != nil {
		return nil, err
	}
	var r DesktopReply
	if err := json.NewDecoder(c).Decode(&r); err != nil {
		// A node from before 远程桌面 answers "ERR bad request".
		return nil, errors.New("这台电脑上运行的 rwc 还不支持远程桌面，请先更新")
	}
	if r.Error != "" {
		return nil, errors.New(r.Error)
	}
	return &r, nil
}
