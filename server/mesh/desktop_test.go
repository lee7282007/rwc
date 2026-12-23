package mesh

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func withDesktop(_ *Options, s *Settings) { s.Desktop = true }

// standInDesktop makes ports stand in for RustDesk's.
// Call it before starting hosts, so they are closed before it is undone.
func standInDesktop(t *testing.T, ports ...int) {
	t.Helper()
	oldPorts, oldWait, oldIdle := desktopPortsFor, desktopProbeWait, desktopIdle
	desktopPortsFor = func(string) []int { return ports }
	desktopProbeWait = 2 * time.Second // the race detector makes a far close take half a second
	desktopAvailable.Store(true)       // the plugin is running
	t.Cleanup(func() {
		desktopPortsFor, desktopProbeWait, desktopIdle = oldPorts, oldWait, oldIdle
		desktopAvailable.Store(false)
	})
}

// closedPort is a port nothing listens on.
func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func openDesktopEventually(t *testing.T, m *Mesh, host string) *DesktopSession {
	t.Helper()
	var s *DesktopSession
	waitFor(t, host+"'s screen", 20*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var err error
		s, err = m.OpenDesktop(ctx, host)
		return err == nil
	})
	return s
}

func TestAnotherHostsScreenIsOfferedOnALocalPort(t *testing.T) {
	f := newFakeRegistry(t)
	echo := echoServer(t)
	standInDesktop(t, closedPort(t), echo) // the first port closed: the next is tried
	a := startHost(t, f, "alpha")
	b := startHost(t, f, "beta", withDesktop)
	waitFor(t, "both hosts in each other's map", 10*time.Second, func() bool {
		return peerStatus(a, "beta").Online && peerStatus(b, "alpha").Online
	})
	if got := peerStatus(a, "beta").Desktop; got != "rustdesk" {
		t.Fatalf("beta offers its screen, alpha sees %q", got)
	}
	if got := peerStatus(b, "alpha").Desktop; got != "" {
		t.Fatalf("alpha does not offer its screen, beta sees %q", got)
	}

	s := openDesktopEventually(t, a, "beta")
	if s.Host != "beta.pb" || s.Kind != "rustdesk" || s.URL != "" {
		t.Fatalf("session: %+v", s)
	}
	c, err := net.Dial("tcp", s.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got := roundTrip(t, c, "a click"); got != "echo: a click" {
		t.Fatalf("got %q", got)
	}

	// Asking again gives the same port, not one more.
	if again := openDesktopEventually(t, a, "beta.pb"); again.Address != s.Address {
		t.Fatalf("second time %s, first time %s", again.Address, s.Address)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := b.OpenDesktop(ctx, "alpha"); !errors.Is(err, ErrDesktopNotAllowed) {
		t.Fatalf("a host that did not allow it: %v", err)
	}
	if _, err := a.OpenDesktop(ctx, "alpha"); !errors.Is(err, ErrDesktopSelf) {
		t.Fatalf("this host itself: %v", err)
	}
	if _, err := a.OpenDesktop(ctx, "gamma"); !errors.Is(err, ErrNoSuchHost) {
		t.Fatalf("unknown host: %v", err)
	}

	if info := LocalDesktop("test", true); !info.Listening || info.Port != echo || !info.Allowed {
		t.Fatalf("this computer's side: %+v", info)
	}
}

func TestRustDeskNotRunningThereIsSaidSo(t *testing.T) {
	f := newFakeRegistry(t)
	standInDesktop(t, closedPort(t))
	a := startHost(t, f, "alpha")
	startHost(t, f, "beta", withDesktop)
	waitFor(t, "beta in alpha's map", 10*time.Second, func() bool { return peerStatus(a, "beta").Online })
	var err error
	waitFor(t, "an answer from beta", 20*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err = a.OpenDesktop(ctx, "beta")
		return errors.Is(err, ErrDesktopOff)
	})
	if info := LocalDesktop("test", true); info.Listening || info.Hint == "" || info.Kind != "rustdesk" {
		t.Fatalf("this computer's side: %+v", info)
	}
}

func TestAScreenNobodyLooksAtIsClosedAgain(t *testing.T) {
	f := newFakeRegistry(t)
	echo := echoServer(t)
	standInDesktop(t, echo)
	desktopIdle = 400 * time.Millisecond
	a := startHost(t, f, "alpha")
	startHost(t, f, "beta", withDesktop)
	waitFor(t, "beta in alpha's map", 10*time.Second, func() bool { return peerStatus(a, "beta").Online })
	s := openDesktopEventually(t, a, "beta")

	// While someone is connected it stays, however long.
	c, err := net.Dial("tcp", s.Address)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * desktopIdle)
	if got := roundTrip(t, c, "still here"); got != "echo: still here" {
		t.Fatalf("got %q", got)
	}
	c.Close()

	waitFor(t, "the forward to go", 10*time.Second, func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return len(a.forwards) == 0
	})
	if c, err := net.DialTimeout("tcp", s.Address, time.Second); err == nil {
		c.Close()
		t.Fatal("the port is still open")
	}
}

func TestDesktopOverTheLocalSocket(t *testing.T) {
	f := newFakeRegistry(t)
	echo := echoServer(t)
	standInDesktop(t, echo)
	a := startHost(t, f, "alpha")
	startHost(t, f, "beta", withDesktop)
	waitFor(t, "beta in alpha's map", 10*time.Second, func() bool { return peerStatus(a, "beta").Online })
	openDesktopEventually(t, a, "beta")

	r, err := QueryDesktop(a.SocketPath())
	if err != nil || r.Info == nil || r.Info.Allowed || !r.Info.Listening {
		t.Fatalf("this host's side: %+v, %v", r, err)
	}
	r, err = QueryDesktop(a.SocketPath(), "OPEN", "beta")
	if err != nil || r.Session == nil || r.Session.Host != "beta.pb" {
		t.Fatalf("open: %+v, %v", r, err)
	}
	if _, err := QueryDesktop(a.SocketPath(), "OPEN", "gamma"); err == nil || err.Error() != ErrNoSuchHost.Error() {
		t.Fatalf("unknown host: %v", err)
	}

	// The switch is the Manager's; without one it cannot be changed.
	if _, err := QueryDesktop(a.SocketPath(), "ALLOW", "on"); err == nil {
		t.Fatal("changed a setting with nobody to keep it")
	}
	var asked []bool
	a.mu.Lock()
	a.setDesktop = func(on bool) error { asked = append(asked, on); return nil }
	a.mu.Unlock()
	r, err = QueryDesktop(a.SocketPath(), "ALLOW", "on")
	if err != nil || len(asked) != 1 || !asked[0] || r.Info == nil || !r.Info.Allowed {
		t.Fatalf("allow: %+v, %v, asked %v", r, err, asked)
	}
}

func TestAllowingTheScreenIsKeptAndAppliedWithoutLeaving(t *testing.T) {
	f := newFakeRegistry(t)
	echo := echoServer(t)
	standInDesktop(t, echo)
	a := startHost(t, f, "alpha")
	dir := shortTempDir(t)
	g := NewManager(Options{
		NodeID: "node-beta", Hostname: "beta", OS: "test", StateDir: dir,
		Control:          &Control{BaseURL: f.srv.URL, AppKey: "k", Token: func() string { return "t" }},
		Logf:             t.Logf,
		noLocalEndpoints: true,
		udpPort:          freeUDPPort(t),
	})
	g.Start()
	t.Cleanup(g.Stop)
	waitFor(t, "beta in alpha's map", 10*time.Second, func() bool { return peerStatus(a, "beta").Online })
	if got := peerStatus(a, "beta").Desktop; got != "" {
		t.Fatalf("not allowed yet, alpha sees %q", got)
	}

	if _, err := QueryDesktop(g.SocketPath(), "ALLOW", "on"); err != nil {
		t.Fatal(err)
	}
	if !LoadSettings(dir).Desktop || !g.Desktop().Allowed {
		t.Fatal("the choice was not kept")
	}
	waitFor(t, "alpha to see beta's screen offered", 10*time.Second, func() bool {
		return peerStatus(a, "beta").Desktop == "rustdesk"
	})
	s := openDesktopEventually(t, a, "beta")
	c, err := net.Dial("tcp", s.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got := roundTrip(t, c, "hello"); got != "echo: hello" {
		t.Fatalf("got %q", got)
	}

	if err := g.SetDesktop(false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "alpha to see it withdrawn", 10*time.Second, func() bool {
		return peerStatus(a, "beta").Desktop == ""
	})
}

// TestWithThePluginOffNoScreenIsOffered: switching the 远程桌面 plugin off
// withdraws the port from the other hosts at once, and this host opens
// nobody's screen, though the owner's 允许 choice is kept.
func TestWithThePluginOffNoScreenIsOffered(t *testing.T) {
	f := newFakeRegistry(t)
	echo := echoServer(t)
	standInDesktop(t, echo)
	a := startHost(t, f, "alpha")
	dir := shortTempDir(t)
	g := NewManager(Options{
		NodeID: "node-beta", Hostname: "beta", OS: "test", StateDir: dir,
		Control:          &Control{BaseURL: f.srv.URL, AppKey: "k", Token: func() string { return "t" }},
		Logf:             t.Logf,
		noLocalEndpoints: true,
		udpPort:          freeUDPPort(t),
	})
	SetGlobal(g)
	t.Cleanup(func() { SetGlobal(nil) })
	g.Start()
	t.Cleanup(g.Stop)
	if err := g.SetDesktop(true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "alpha to see beta's screen offered", 10*time.Second, func() bool {
		return peerStatus(a, "beta").Desktop == "rustdesk"
	})

	SetDesktopAvailable(false)
	waitFor(t, "alpha to see it withdrawn", 10*time.Second, func() bool {
		return peerStatus(a, "beta").Desktop == ""
	})
	if !g.Settings().Desktop {
		t.Fatal("the owner's choice was dropped")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := a.OpenDesktop(ctx, "beta"); !errors.Is(err, ErrDesktopUnavailable) {
		t.Fatalf("opened a screen with the plugin off: %v", err)
	}
	if _, err := QueryDesktop(g.SocketPath(), "ALLOW", "on"); err == nil {
		t.Fatal("allowed over the socket with the plugin off")
	}

	SetDesktopAvailable(true)
	waitFor(t, "alpha to see it offered again", 10*time.Second, func() bool {
		return peerStatus(a, "beta").Desktop == "rustdesk"
	})
}
