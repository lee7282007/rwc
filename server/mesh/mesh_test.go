package mesh

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// fakeRegistry is the registry's mesh API, small enough for tests: it
// gives addresses in order, serves the map with long-polling, and relays
// frames between connected hosts.
type fakeRegistry struct {
	t   *testing.T
	srv *httptest.Server

	mu      sync.Mutex
	peers   map[string]*Peer // node_id
	order   []string
	version int
	changed chan struct{}
	relays  map[string]*websocket.Conn // node_id
	noRelay bool
}

func newFakeRegistry(t *testing.T) *fakeRegistry {
	f := &fakeRegistry{t: t, peers: map[string]*Peer{}, changed: make(chan struct{}), relays: map[string]*websocket.Conn{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/mesh/register", f.register)
	mux.HandleFunc("/api/mesh/leave", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) })
	mux.HandleFunc("/api/mesh/map", f.netmap)
	mux.HandleFunc("/api/mesh/relay", f.relay)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRegistry) bumpLocked() {
	f.version++
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *fakeRegistry) register(w http.ResponseWriter, r *http.Request) {
	var req RegisterRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	p := f.peers[req.NodeID]
	if p == nil {
		n := len(f.order) + 1
		p = &Peer{NodeID: req.NodeID, Name: strings.ToLower(req.Hostname),
			IP4: fmt.Sprintf("10.77.0.%d", n), IP6: fmt.Sprintf("fd70:6278:6d00::%x", n)}
		f.peers[req.NodeID] = p
		f.order = append(f.order, req.NodeID)
	}
	p.WGKey, p.DiscoKey, p.Endpoints, p.SSH, p.SSHHostKey, p.Ports, p.OS =
		req.WGKey, req.DiscoKey, req.Endpoints, req.SSH, req.SSHHostKey, req.Ports, req.OS
	f.bumpLocked()
	out := Self{NodeID: p.NodeID, Name: p.Name, IP4: p.IP4, IP6: p.IP6}
	f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeRegistry) netmap(w http.ResponseWriter, r *http.Request) {
	node := r.URL.Query().Get("node_id")
	since := r.URL.Query().Get("since")
	f.mu.Lock()
	ch, v := f.changed, f.version
	f.mu.Unlock()
	if since == fmt.Sprint(v) {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			w.WriteHeader(http.StatusNoContent)
			return
		case <-r.Context().Done():
			return
		}
	}
	f.mu.Lock()
	nm := NetMap{Version: fmt.Sprint(f.version), Peers: []Peer{}}
	for _, id := range f.order {
		p := *f.peers[id]
		_, p.Online = f.relays[id]
		if id == node {
			nm.Self = &p
		} else {
			nm.Peers = append(nm.Peers, p)
		}
	}
	f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(nm)
}

func (f *fakeRegistry) relay(w http.ResponseWriter, r *http.Request) {
	node := r.URL.Query().Get("node_id")
	f.mu.Lock()
	refuse := f.noRelay
	p := f.peers[node]
	f.mu.Unlock()
	if refuse || p == nil {
		http.Error(w, "no relay", http.StatusServiceUnavailable)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(relayHeader + relayMaxPayload)
	me, _ := ParseKey(p.WGKey)
	f.mu.Lock()
	f.relays[node] = c
	f.bumpLocked()
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		if f.relays[node] == c {
			delete(f.relays, node)
		}
		f.bumpLocked()
		f.mu.Unlock()
		c.CloseNow()
	}()
	for {
		_, msg, err := c.Read(r.Context())
		if err != nil {
			return
		}
		var dst Key
		copy(dst[:], msg[1:relayHeader])
		f.mu.Lock()
		var to *websocket.Conn
		for id, rc := range f.relays {
			if k, _ := ParseKey(f.peers[id].WGKey); k == dst {
				to = rc
			}
		}
		f.mu.Unlock()
		if to != nil {
			out := append([]byte{msg[0]}, me[:]...)
			out = append(out, msg[relayHeader:]...)
			_ = to.Write(r.Context(), websocket.MessageBinary, out)
		}
	}
}

// dropRelays cuts every relay connection and refuses new ones.
func (f *fakeRegistry) dropRelays() {
	f.mu.Lock()
	f.noRelay = true
	for _, c := range f.relays {
		c.CloseNow()
	}
	f.mu.Unlock()
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	// Unix socket paths are limited to ~104 bytes; t.TempDir can be longer.
	dir, err := os.MkdirTemp("", "pbm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

type hostOpt func(*Options, *Settings)

func withDirect(port int) hostOpt {
	return func(o *Options, _ *Settings) {
		o.udpPort = port
		o.extraEndpoints = []netip.AddrPort{netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port))}
	}
}

func withSSH(o *Options, s *Settings) { s.SSH = true }

func withPorts(ports ...int) hostOpt {
	return func(_ *Options, s *Settings) { s.Ports = ports }
}

func startHost(t *testing.T, f *fakeRegistry, name string, opts ...hostOpt) *Mesh {
	t.Helper()
	return startHostIn(t, f, name, shortTempDir(t), opts...)
}

func startHostIn(t *testing.T, f *fakeRegistry, name, stateDir string, opts ...hostOpt) *Mesh {
	t.Helper()
	o := Options{
		NodeID: "node-" + name, Hostname: name, OS: "test", StateDir: stateDir,
		Control:          &Control{BaseURL: f.srv.URL, AppKey: "k", Token: func() string { return "t" }},
		Logf:             t.Logf,
		noLocalEndpoints: true,
		udpPort:          freeUDPPort(t),
	}
	if os.Getenv("PBMESH_DEBUG") != "" {
		start := time.Now()
		fn := func(f string, a ...any) { t.Logf("%6.3fs "+f, append([]any{time.Since(start).Seconds()}, a...)...) }
		debugLog.Store(&fn)
		o.Logf = fn
		t.Cleanup(func() { debugLog.Store(nil) })
	}
	s := Settings{Enabled: true}
	for _, opt := range opts {
		opt(&o, &s)
	}
	m, err := Start(o, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func waitFor(t *testing.T, what string, timeout time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func peerStatus(m *Mesh, name string) PeerStatus {
	for _, p := range m.Status().Peers {
		if p.Name == name+Suffix {
			return p
		}
	}
	return PeerStatus{}
}

// echoServer answers each line with "echo: line".
func echoServer(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					fmt.Fprintf(c, "echo: %s\n", sc.Text())
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func roundTrip(t *testing.T, c net.Conn, line string) string {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := fmt.Fprintf(c, "%s\n", line); err != nil {
		t.Fatal(err)
	}
	got, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(got)
}

func dialEventually(t *testing.T, m *Mesh, host string, port int) net.Conn {
	t.Helper()
	var c net.Conn
	waitFor(t, "a connection to "+host, 15*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var err error
		c, err = m.Dial(ctx, host, port)
		return err == nil
	})
	t.Cleanup(func() { c.Close() })
	return c
}

func TestHostsReachEachOtherThroughTheRelay(t *testing.T) {
	f := newFakeRegistry(t)
	echo := echoServer(t)
	a := startHost(t, f, "alpha")
	b := startHost(t, f, "beta", withPorts(echo))

	waitFor(t, "both hosts in each other's map", 10*time.Second, func() bool {
		return peerStatus(a, "beta").Online && peerStatus(b, "alpha").Online
	})
	if st := a.Status(); st.Name != "alpha.pb" || st.IP4 != "10.77.0.1" || st.State != "running" {
		t.Fatalf("status: %+v", st)
	}

	c := dialEventually(t, a, "beta.pb", echo)
	if got := roundTrip(t, c, "hello over the relay"); got != "echo: hello over the relay" {
		t.Fatalf("got %q", got)
	}
	if p := peerStatus(a, "beta"); p.Path != "relay" || p.LastHandshake.IsZero() {
		t.Fatalf("path: %+v", p)
	}

	// A port beta did not open is not reachable.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if c, err := a.Dial(ctx, "beta", 9); err == nil {
		c.Close()
		t.Fatal("reached a port that was not opened")
	}
	if _, err := a.Dial(ctx, "gamma.pb", echo); err != ErrNoSuchHost {
		t.Fatalf("unknown host: %v", err)
	}
}

func TestHostsFindADirectPathAndKeepItWithoutTheRelay(t *testing.T) {
	f := newFakeRegistry(t)
	echo := echoServer(t)
	a := startHost(t, f, "alpha", withDirect(freeUDPPort(t)))
	b := startHost(t, f, "beta", withDirect(freeUDPPort(t)), withPorts(echo))
	_ = b

	waitFor(t, "a direct path", 20*time.Second, func() bool { return peerStatus(a, "beta").Path == "direct" })
	c := dialEventually(t, a, "10.77.0.2", echo)
	if got := roundTrip(t, c, "direct"); got != "echo: direct" {
		t.Fatalf("got %q", got)
	}

	// With the relay gone the direct path carries on.
	f.dropRelays()
	time.Sleep(500 * time.Millisecond)
	if got := roundTrip(t, c, "still here"); got != "echo: still here" {
		t.Fatalf("after relay loss: %q", got)
	}
	if p := peerStatus(a, "beta"); p.Path != "direct" || p.LatencyMs <= 0 {
		t.Fatalf("path: %+v", p)
	}
}

func TestSSHLogsInWithoutAPasswordAndHidesRWCSecrets(t *testing.T) {
	t.Setenv("RWC_LOCAL_TOKEN", "secret-should-not-leak")
	f := newFakeRegistry(t)
	a := startHost(t, f, "alpha")
	b := startHost(t, f, "beta", withSSH)
	waitFor(t, "beta in alpha's map", 10*time.Second, func() bool { return peerStatus(a, "beta").Online })

	raw := dialEventually(t, a, "beta.pb", 22)
	hostKey, _ := b.keys.SSHSigner()
	conn, chans, reqs, err := ssh.NewClientConn(raw, "beta.pb:22", &ssh.ClientConfig{
		User:            "whoever",
		HostKeyCallback: ssh.FixedHostKey(hostKey.PublicKey()),
		Timeout:         10 * time.Second,
	})
	if err != nil {
		t.Fatalf("ssh handshake: %v", err)
	}
	client := ssh.NewClient(conn, chans, reqs)
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	out, err := sess.CombinedOutput("echo hello from $RWC_MESH_PEER; env")
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if !strings.HasPrefix(string(out), "hello from alpha.pb\n") {
		t.Fatalf("output: %s", out)
	}
	if strings.Contains(string(out), "secret-should-not-leak") {
		t.Fatal("the session saw rwc's local token")
	}

	sess, _ = client.NewSession()
	err = sess.Run("exit 3")
	if ee, ok := err.(*ssh.ExitError); !ok || ee.ExitStatus() != 3 {
		t.Fatalf("exit status: %v", err)
	}

	// A copy (scp and sftp both use the sftp subsystem) ends with exit
	// status 0; without it scripts read a finished copy as a failure.
	ch, chReqs, err := client.OpenChannel("session", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Value string }{"sftp"})); !ok || err != nil {
		t.Fatalf("sftp subsystem: %v %v", ok, err)
	}
	sc, err := sftp.NewClientPipe(ch, halfCloser{ch})
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "copied")
	cf, err := sc.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = cf.Write([]byte("hi"))
	_ = cf.Close()
	_ = sc.Close() // like scp: done sending, then wait for the status
	status := -1
	for req := range chReqs {
		var st struct{ Status uint32 }
		if req.Type == "exit-status" && ssh.Unmarshal(req.Payload, &st) == nil {
			status = int(st.Status)
		}
	}
	if status != 0 {
		t.Fatalf("sftp exit status %d, want 0", status)
	}
	if got, _ := os.ReadFile(dst); string(got) != "hi" {
		t.Fatalf("copied: %q", got)
	}

	// The host key alpha wrote for ssh matches beta's.
	kh, _ := os.ReadFile(a.KnownHostsPath())
	if !strings.Contains(string(kh), "beta.pb,beta,10.77.0.2,") || !strings.Contains(string(kh), b.keys.SSHHostLine()) {
		t.Fatalf("known_hosts:\n%s", kh)
	}
}

// A settings change keeps what is still offered: SSH and a forwarded
// port answer new connections after it, while one opened before goes on
// (2026-11-19: switching 远程桌面 on over SSH left SSH shut).
func TestASettingsChangeKeepsWhatIsStillOffered(t *testing.T) {
	f := newFakeRegistry(t)
	echo := echoServer(t)
	a := startHost(t, f, "alpha")
	b := startHost(t, f, "beta", withSSH, withPorts(echo))
	waitFor(t, "beta in alpha's map", 10*time.Second, func() bool { return peerStatus(a, "beta").Online })

	sshBefore := dialEventually(t, a, "beta.pb", 22)
	defer sshBefore.Close()
	echoBefore := dialEventually(t, a, "beta.pb", echo)
	defer echoBefore.Close()
	if got := roundTrip(t, echoBefore, "before"); got != "echo: before" {
		t.Fatalf("echo before: %q", got)
	}

	s := Settings{Enabled: true, SSH: true, Ports: []int{echo, closedPort(t)}}
	b.UpdateSettings(s)

	if got := roundTrip(t, echoBefore, "during"); got != "echo: during" {
		t.Fatalf("the open connection broke: %q", got)
	}
	c := dialEventually(t, a, "beta.pb", 22)
	c.Close()
	e := dialEventually(t, a, "beta.pb", echo)
	defer e.Close()
	if got := roundTrip(t, e, "after"); got != "echo: after" {
		t.Fatalf("echo after: %q", got)
	}

	// Switched off, SSH is shut.
	s.SSH = false
	b.UpdateSettings(s)
	waitFor(t, "ssh shut", 10*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		c, err := a.Dial(ctx, "beta.pb", 22)
		if err == nil {
			c.Close()
		}
		return err != nil
	})
}

func TestSSHIsClosedUnlessAllowed(t *testing.T) {
	f := newFakeRegistry(t)
	a := startHost(t, f, "alpha")
	b := startHost(t, f, "beta") // SSH off
	echo := echoServer(t)
	waitFor(t, "beta in alpha's map", 10*time.Second, func() bool { return peerStatus(a, "beta").Online })
	b.UpdateSettings(Settings{Enabled: true, Ports: []int{echo}})
	dialEventually(t, a, "beta", echo) // the tunnel works…
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if c, err := a.Dial(ctx, "beta", 22); err == nil { // …but 22 is shut
		c.Close()
		t.Fatal("ssh port open with SSH off")
	}
}

func TestLocalSocketIsWhatSSHProxyCommandUses(t *testing.T) {
	f := newFakeRegistry(t)
	echo := echoServer(t)
	a := startHost(t, f, "alpha")
	startHost(t, f, "beta", withPorts(echo))
	waitFor(t, "beta in alpha's map", 10*time.Second, func() bool { return peerStatus(a, "beta").Online })
	dialEventually(t, a, "beta", echo).Close()

	c, err := net.Dial("unix", a.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "DIAL beta.pb %d\nfirst\n", echo)
	br := bufio.NewReader(c)
	if line, _ := br.ReadString('\n'); line != "OK\n" {
		t.Fatalf("reply %q", line)
	}
	if line, _ := br.ReadString('\n'); line != "echo: first\n" {
		t.Fatalf("echo %q", line)
	}

	c2, _ := net.Dial("unix", a.SocketPath())
	defer c2.Close()
	fmt.Fprintf(c2, "DIAL example.com 443\n")
	if line, _ := bufio.NewReader(c2).ReadString('\n'); !strings.HasPrefix(line, "ERR") {
		t.Fatalf("the internet should be out of reach: %q", line)
	}
}

func TestDiscoMessagesOnlyOpenForTheirPeer(t *testing.T) {
	a, _ := newPrivateKey()
	b, _ := newPrivateKey()
	x, _ := newPrivateKey()
	msg := &discoMsg{kind: discoCallMeMaybe, endpoints: []netip.AddrPort{netip.MustParseAddrPort("203.0.113.5:41677"), netip.MustParseAddrPort("[2001:db8::1]:9")}}
	sealed := sealDisco(msg, a, a.Public(), b.Public())
	known := func(k Key) bool { return k == a.Public() }
	from, got, err := openDisco(sealed, b, known)
	if err != nil || from != a.Public() || len(got.endpoints) != 2 || got.endpoints[1].Port() != 9 {
		t.Fatalf("open: %v %+v", err, got)
	}
	if _, _, err := openDisco(sealed, x, known); err == nil {
		t.Fatal("opened by the wrong key")
	}
	sealed[len(sealed)-1] ^= 1
	if _, _, err := openDisco(sealed, b, known); err == nil {
		t.Fatal("opened after tampering")
	}
	if _, _, err := openDisco(sealDisco(msg, x, x.Public(), b.Public()), b, known); err == nil {
		t.Fatal("accepted a sender not in the map")
	}
}

func TestSSHConfigBlockGoesOnTopAndComesOutCleanly(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(home+"/.ssh", 0o700)
	orig := "Host work\n    HostName 192.0.2.1\n"
	os.WriteFile(home+"/.ssh/config", []byte(orig), 0o600)

	block := SSHConfigBlock("/Applications/photo box.app/x", "/tmp/m.sock", "/tmp/kh")
	if err := InstallSSHConfig(home, block); err != nil {
		t.Fatal(err)
	}
	if err := InstallSSHConfig(home, block); err != nil { // idempotent
		t.Fatal(err)
	}
	got, _ := os.ReadFile(home + "/.ssh/config")
	if !strings.HasPrefix(string(got), sshConfigBegin) || strings.Count(string(got), sshConfigBegin) != 1 || !strings.HasSuffix(string(got), orig) {
		t.Fatalf("config:\n%s", got)
	}
	if !strings.Contains(string(got), `ProxyCommand "/Applications/photo box.app/x" nc --sock "/tmp/m.sock" %h %p`) {
		t.Fatalf("proxy line:\n%s", got)
	}
	if !SSHConfigInstalled(home) {
		t.Fatal("not detected")
	}
	if err := RemoveSSHConfig(home); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(home + "/.ssh/config")
	if string(got) != orig {
		t.Fatalf("after removal:\n%q", got)
	}
}

func TestJoinWaitsUntilTheOwnerApproves(t *testing.T) {
	var mu sync.Mutex
	approved, polls := false, 0
	mux := http.NewServeMux()
	mux.HandleFunc("/api/mesh/join", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-App-Key") != "k" || r.Header.Get("Authorization") != "" {
			http.Error(w, "bad headers", 400)
			return
		}
		w.Write([]byte(`{"code":"ABCD-EFGH","poll":"p1","expires_in":600}`))
	})
	mux.HandleFunc("/api/mesh/join/poll", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		polls++
		switch {
		case r.URL.Query().Get("poll") != "p1":
			w.WriteHeader(http.StatusGone)
		case approved:
			w.Write([]byte(`{"access_token":"at","refresh_token":"rt","user":{"id":"u1"}}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &Control{BaseURL: srv.URL, AppKey: "k"}
	ctx := context.Background()

	tk, err := c.Join(ctx, "aixinjiao", "linux")
	if err != nil || tk.Code != "ABCD-EFGH" {
		t.Fatalf("join: %v %+v", err, tk)
	}
	if l, err := c.WaitJoin(ctx, tk.Poll, time.Millisecond); l != nil || err != nil {
		t.Fatalf("before approval: %+v %v", l, err)
	}
	mu.Lock()
	approved = true
	mu.Unlock()
	l, err := c.WaitJoin(ctx, tk.Poll, time.Millisecond)
	if err != nil || l == nil || l.AccessToken != "at" || l.User.ID != "u1" {
		t.Fatalf("after approval: %+v %v", l, err)
	}
	if _, err := c.WaitJoin(ctx, "other", time.Millisecond); err != ErrJoinGone {
		t.Fatalf("unknown poll: %v", err)
	}
}

var _ = io.EOF

func TestOnByDefaultUntilSwitchedOff(t *testing.T) {
	dir := t.TempDir()
	if s := LoadSettings(dir); !s.Enabled || s.SSH {
		t.Fatalf("fresh host: %+v, want on with SSH off", s)
	}
	if err := SaveSettings(dir, Settings{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if s := LoadSettings(dir); s.Enabled {
		t.Fatal("a host switched off came back on")
	}
}

func TestApprovingAServerFromAComputer(t *testing.T) {
	var answered map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/api/mesh/join/lookup", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t" {
			http.Error(w, "no login", 401)
			return
		}
		if r.URL.Query().Get("code") != "ABCD-EFGH" {
			http.Error(w, `{"error":"no such code"}`, 404)
			return
		}
		w.Write([]byte(`{"code":"ABCD-EFGH","hostname":"aixinjiao","os":"linux","ip":"203.0.113.7"}`))
	})
	mux.HandleFunc("/api/mesh/join/approve", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&answered)
		w.Write([]byte(`{"ok":true}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	g := NewManager(Options{StateDir: t.TempDir(), Control: &Control{BaseURL: srv.URL, AppKey: "k", Token: func() string { return "t" }}})
	ctx := context.Background()
	j, err := g.LookupJoin(ctx, "ABCD-EFGH")
	if err != nil || j.Hostname != "aixinjiao" || j.IP != "203.0.113.7" {
		t.Fatalf("lookup: %+v %v", j, err)
	}
	if _, err := g.LookupJoin(ctx, "WRONG"); err != ErrNoSuchJoin {
		t.Fatalf("wrong code: %v", err)
	}
	if err := g.AnswerJoin(ctx, "ABCD-EFGH", true); err != nil || answered["approve"] != true || answered["code"] != "ABCD-EFGH" {
		t.Fatalf("approve: %v %v", err, answered)
	}
}

func TestLocalSocketMovesAsideWhenItsPathIsTaken(t *testing.T) {
	f := newFakeRegistry(t)
	a := startHost(t, f, "alpha")
	waitFor(t, "alpha running", 10*time.Second, func() bool { return a.Status().State == "running" })
	if _, err := QueryStatus(a.SocketPath()); err != nil {
		t.Fatalf("status over the socket: %v", err)
	}
	// Something that is not a socket sits at the usual path and cannot be
	// listened on: a second host on the same state dir uses the next name.
	dir := shortTempDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "mesh.sock"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mesh.sock", "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := startHostIn(t, f, "beta", dir)
	waitFor(t, "beta running", 10*time.Second, func() bool { return b.Status().State == "running" })
	waitFor(t, "beta's socket", 5*time.Second, func() bool { _, err := QueryStatus(b.SocketPath()); return err == nil })
	if _, err := os.Stat(filepath.Join(dir, "mesh-2.sock")); err != nil {
		t.Fatalf("expected mesh-2.sock: %v", err)
	}
}

func TestSSHIsAskedAboutOnce(t *testing.T) {
	g := NewManager(Options{StateDir: t.TempDir(), Control: &Control{}, Logf: t.Logf})
	if g.Settings().SSHAsked {
		t.Fatal("a fresh host has not been asked yet")
	}
	// The owner said no: asked, SSH off.
	if err := g.Update(Settings{Enabled: false, SSH: false, SSHAsked: true}); err != nil {
		t.Fatal(err)
	}
	// A later change that does not carry the flag keeps it.
	if err := g.Update(Settings{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if s := LoadSettings(g.opts.StateDir); !s.SSHAsked || s.SSH {
		t.Fatalf("saved: %+v", s)
	}
}

// halfCloser closes only our sending side, so the reply still comes back.
type halfCloser struct{ ssh.Channel }

func (h halfCloser) Close() error { return h.CloseWrite() }

func TestADeletedLocalSocketIsBoundAgain(t *testing.T) {
	old := ownSocketCheckEvery
	ownSocketCheckEvery = 50 * time.Millisecond
	t.Cleanup(func() { ownSocketCheckEvery = old })
	f := newFakeRegistry(t)
	a := startHost(t, f, "alpha")
	reachable := func() bool {
		c, err := net.Dial("unix", a.SocketPath())
		if err != nil {
			return false
		}
		defer c.Close()
		fmt.Fprintf(c, "STATUS\n")
		line, _ := bufio.NewReader(c).ReadString('\n')
		return strings.HasPrefix(line, "{")
	}
	waitFor(t, "the local socket", 10*time.Second, reachable)

	// What Storage Sense does to it in the Windows temp folder.
	if err := os.Remove(a.SocketPath()); err != nil {
		t.Fatal(err)
	}
	if reachable() {
		t.Fatal("still reachable with the file gone")
	}
	waitFor(t, "the local socket bound again", 10*time.Second, reachable)
}
