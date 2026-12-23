package mesh

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Programs on this computer reach the network in two ways:
//
//   - the local socket, which `rwc-server nc HOST PORT` (ssh's
//     ProxyCommand) uses: it sends "DIAL host port\n", gets "OK\n" or
//     "ERR reason\n", then the connection is raw bytes both ways.
//     `rwc-server mesh status` and `mesh desktop` ask on it too;
//   - a SOCKS5 proxy on 127.0.0.1 (desktop only), for browsers and curl.
//
// Both only reach hosts of the network, never the internet. The socket
// lives in the state directory, which only this user can open.

type localServer struct {
	listeners []net.Listener

	mu  sync.Mutex
	own net.Listener // this user's socket; watchOwnSocket may replace it
}

func (l *localServer) close() {
	for _, ln := range l.listeners {
		ln.Close()
	}
	l.mu.Lock()
	own := l.own
	l.own = nil
	l.mu.Unlock()
	if own != nil {
		own.Close()
	}
}

// ownSocketCheckEvery is how often the node looks whether its socket file
// is still there.
var ownSocketCheckEvery = 30 * time.Second

func (m *Mesh) startLocal() {
	ls := &localServer{}
	if m.opts.StateDir != "" {
		path, err := m.listenOwnSocket(ls)
		if err != nil {
			m.opts.Logf("mesh: local socket: %v", err)
		}
		m.wg.Add(1)
		go func() { defer m.wg.Done(); m.watchOwnSocket(ls, path) }()
	}
	if s := m.opts.Share; s != nil {
		if ln, err := listenShared(s); err != nil {
			m.opts.Logf("mesh: socket for uid %d: %v", s.Uid, err)
		} else {
			ls.listeners = append(ls.listeners, ln)
			go m.acceptLoop(ln, m.serveDial)
		}
	}
	if m.opts.SOCKSAddr != "" {
		if ln, err := net.Listen("tcp", m.opts.SOCKSAddr); err != nil {
			m.opts.Logf("mesh: SOCKS5 on %s: %v", m.opts.SOCKSAddr, err)
		} else {
			ls.listeners = append(ls.listeners, ln)
			go m.acceptLoop(ln, m.serveSOCKS)
		}
	}
	m.mu.Lock()
	m.local = ls
	m.mu.Unlock()
}

// listenOwnSocket binds this user's socket and serves it, replacing (and
// closing) the one bound before. A node that was killed can leave its
// socket file behind, and on Windows that file sometimes cannot be deleted
// at all. Then the next name along is used; clients try them in the same
// order.
func (m *Mesh) listenOwnSocket(ls *localServer) (string, error) {
	ls.mu.Lock()
	old := ls.own
	ls.own = nil
	ls.mu.Unlock()
	if old != nil {
		old.Close()
	}
	var lastErr error
	for _, path := range socketCandidates(m.SocketPath()) {
		_ = os.MkdirAll(filepath.Dir(path), 0o700)
		removeStaleSocket(path)
		ln, err := net.Listen("unix", path)
		if err != nil {
			lastErr = err
			continue
		}
		_ = os.Chmod(path, 0o600)
		ls.mu.Lock()
		ls.own = ln
		ls.mu.Unlock()
		go m.acceptLoop(ln, m.serveDial)
		return path, nil
	}
	return "", lastErr
}

// watchOwnSocket binds the socket again when its file is gone. On Windows
// it lives in the temp folder, and Storage Sense's "delete temporary files
// that apps aren't using" deletes it while the node runs: the listener is
// still open but nobody can reach it, and ssh says the network is not
// running on this computer. A socket that could not be bound at all is
// tried again too.
func (m *Mesh) watchOwnSocket(ls *localServer, path string) {
	t := time.NewTicker(ownSocketCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-t.C:
		}
		if path != "" {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				continue
			}
			m.opts.Logf("mesh: local socket %s was deleted; binding it again", path)
		}
		p, err := m.listenOwnSocket(ls)
		if err != nil {
			if path != "" {
				m.opts.Logf("mesh: local socket: %v", err)
			}
			path = ""
			continue
		}
		if path == "" {
			m.opts.Logf("mesh: local socket bound at %s", p)
		}
		path = p
	}
}

func (m *Mesh) acceptLoop(ln net.Listener, serve func(net.Conn)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go serve(c)
	}
}

func (m *Mesh) serveDial(c net.Conn) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		return
	}
	f := strings.Fields(line)
	if len(f) == 1 && f[0] == "STATUS" { // `rwc-server mesh status`
		_ = json.NewEncoder(c).Encode(m.Status())
		return
	}
	if len(f) >= 1 && f[0] == "DESKTOP" { // `rwc-server mesh desktop`
		m.serveDesktopRequest(c, f[1:])
		return
	}
	if len(f) != 3 || f[0] != "DIAL" {
		fmt.Fprintf(c, "ERR bad request\n")
		return
	}
	port, err := strconv.Atoi(f[2])
	if err != nil {
		fmt.Fprintf(c, "ERR bad port\n")
		return
	}
	ctx, cancel := context.WithTimeout(m.ctx, 15*time.Second)
	remote, err := m.Dial(ctx, f[1], port)
	cancel()
	if err != nil {
		fmt.Fprintf(c, "ERR %s\n", oneLine(err.Error()))
		return
	}
	defer remote.Close()
	_ = c.SetReadDeadline(time.Time{})
	if _, err := io.WriteString(c, "OK\n"); err != nil {
		return
	}
	// Anything the client sent after its request line is already buffered.
	if n := br.Buffered(); n > 0 {
		buf, _ := br.Peek(n)
		if _, err := remote.Write(buf); err != nil {
			return
		}
	}
	pipe(c, remote)
}

func oneLine(s string) string { return strings.ReplaceAll(s, "\n", " ") }

// serveSOCKS speaks just enough SOCKS5: no authentication, CONNECT only.
func (m *Mesh) serveSOCKS(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(c, hdr); err != nil || hdr[0] != 5 {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return
	}
	req := make([]byte, 4)
	if _, err := io.ReadFull(c, req); err != nil || req[0] != 5 {
		return
	}
	reply := func(code byte) { _, _ = c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0}) }
	if req[1] != 1 { // CONNECT
		reply(7)
		return
	}
	var host string
	switch req[3] {
	case 1:
		b := make([]byte, 4)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = net.IP(b).String()
	case 3:
		n := make([]byte, 1)
		if _, err := io.ReadFull(c, n); err != nil {
			return
		}
		b := make([]byte, n[0])
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = string(b)
	case 4:
		b := make([]byte, 16)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = net.IP(b).String()
	default:
		reply(8)
		return
	}
	pb := make([]byte, 2)
	if _, err := io.ReadFull(c, pb); err != nil {
		return
	}
	port := int(binary.BigEndian.Uint16(pb))
	ctx, cancel := context.WithTimeout(m.ctx, 15*time.Second)
	remote, err := m.Dial(ctx, host, port)
	cancel()
	if err != nil {
		if errors.Is(err, ErrNoSuchHost) {
			reply(2) // not allowed: only the network's hosts
		} else {
			reply(5)
		}
		return
	}
	defer remote.Close()
	reply(0)
	_ = c.SetDeadline(time.Time{})
	pipe(c, remote)
}

// QueryStatus asks the running network on this computer for its status.
func QueryStatus(sock string) (*Status, error) {
	c, err := dialLocal(sock)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, "STATUS\n"); err != nil {
		return nil, err
	}
	var st Status
	if err := json.NewDecoder(c).Decode(&st); err != nil {
		return nil, err
	}
	return &st, nil
}

// listenShared opens the socket s offers the network on, owned by its
// account and by no one else.
func listenShared(s *Share) (net.Listener, error) {
	if err := s.mkdir(); err != nil {
		return nil, err
	}
	path := s.SocketPath()
	removeStaleSocket(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := chownTo(path, s.Uid, s.Gid); err != nil {
		ln.Close()
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	return ln, nil
}

// RunNC is `rwc-server nc [--sock PATH] HOST PORT`: ssh's
// ProxyCommand. It joins stdin/stdout to HOST:PORT in the network.
func RunNC(args []string, defaultSock string) int {
	sock := defaultSock
	var rest []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--sock" && i+1 < len(args) {
			sock = args[i+1]
			i++
			continue
		}
		rest = append(rest, args[i])
	}
	if len(rest) != 2 {
		fmt.Fprintln(os.Stderr, "usage: rwc-server nc [--sock PATH] HOST PORT")
		return 2
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rwc: 主机互联没有在这台电脑上运行 (%v)\n", err)
		return 1
	}
	defer c.Close()
	if _, err := fmt.Fprintf(c, "DIAL %s %s\n", rest[0], rest[1]); err != nil {
		fmt.Fprintf(os.Stderr, "rwc: %v\n", err)
		return 1
	}
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		fmt.Fprintf(os.Stderr, "rwc: %v\n", err)
		return 1
	}
	if line != "OK\n" {
		fmt.Fprintf(os.Stderr, "rwc: 连不上 %s:%s: %s\n", rest[0], rest[1], strings.TrimSpace(strings.TrimPrefix(line, "ERR")))
		return 1
	}
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(c, os.Stdin)
		if uc, ok := c.(*net.UnixConn); ok {
			_ = uc.CloseWrite()
		}
	}()
	go func() {
		_, _ = io.Copy(os.Stdout, br)
		close(done)
	}()
	<-done
	return 0
}

// DialThrough reaches host:port in the network running on this computer,
// for a program other than the node itself (`mesh desktop setup`).
func DialThrough(ctx context.Context, sock, host string, port int) (net.Conn, error) {
	c, err := dialLocal(sock)
	if err != nil {
		return nil, err
	}
	if d, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(d)
	} else {
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	}
	if _, err := fmt.Fprintf(c, "DIAL %s %d\n", host, port); err != nil {
		c.Close()
		return nil, err
	}
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		c.Close()
		return nil, err
	}
	if line != "OK\n" {
		c.Close()
		return nil, fmt.Errorf("连不上 %s:%d: %s", host, port, strings.TrimSpace(strings.TrimPrefix(line, "ERR")))
	}
	_ = c.SetDeadline(time.Time{})
	return &bufferedConn{Conn: c, r: br}, nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// socketCandidates are the paths the local socket may be at: the usual
// one first, then mesh-2.sock … mesh-9.sock beside it.
func socketCandidates(primary string) []string {
	dir, base := filepath.Dir(primary), filepath.Base(primary)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	out := []string{primary}
	for i := 2; i <= 9; i++ {
		out = append(out, filepath.Join(dir, stem+"-"+strconv.Itoa(i)+ext))
	}
	return out
}

// dialLocal connects to the running node's socket, wherever it ended up.
func dialLocal(primary string) (net.Conn, error) {
	var firstErr error
	for _, p := range socketCandidates(primary) {
		c, err := net.DialTimeout("unix", p, 3*time.Second)
		if err == nil {
			return c, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, firstErr
}
