package mesh

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/stun/v3"
	"golang.zx2c4.com/wireguard/conn"
)

// Relay frame, as the registry carries it: type(1) | peer WireGuard
// public key(32) | payload. Going up the key names the destination;
// coming down it names the source.
const (
	relayFramePacket = 1
	relayFrameDisco  = 2
	relayHeader      = 33
	relayMaxPayload  = 64 << 10
)

const (
	// A direct path is used while its last pong is this fresh.
	pathTrust = 8 * time.Second
	// How often a working direct path is re-confirmed.
	pathHeartbeat = 3 * time.Second
	// How often a host with no direct path is probed again, at first and
	// after repeated failure.
	probeEvery     = 5 * time.Second
	probeEveryIdle = 30 * time.Second
	// DefaultUDPPort is tried first so a host keeps the same port across
	// restarts; another is picked when it is taken. (Tailscale uses 41641.)
	DefaultUDPPort = 41677
)

// Addresses that are never offered to peers: loopback and link-local, the
// mesh's own ranges, and Tailscale's, so the two never carry each other.
var excludedEndpointPrefixes = []netip.Prefix{
	netip.MustParsePrefix("10.77.0.0/16"),
	netip.MustParsePrefix("fd70:6278:6d00::/48"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}

// debugf traces packet paths; tests switch it on with setDebug.
var debugLog atomic.Pointer[func(string, ...any)]

func debugf(f string, a ...any) {
	if fn := debugLog.Load(); fn != nil {
		(*fn)(f, a...)
	}
}

// peerEndpoint is how WireGuard addresses a peer: by key, not by address.
// Which path a packet takes is decided per send, below WireGuard.
type peerEndpoint struct{ key Key }

func (e *peerEndpoint) ClearSrc()           {}
func (e *peerEndpoint) SrcToString() string { return "" }
func (e *peerEndpoint) DstToString() string { return e.key.String() }
func (e *peerEndpoint) DstToBytes() []byte  { return e.key[:] }
func (e *peerEndpoint) DstIP() netip.Addr   { return netip.Addr{} }
func (e *peerEndpoint) SrcIP() netip.Addr   { return netip.Addr{} }

type pathPeer struct {
	ep    *peerEndpoint
	wg    Key
	disco Key
	name  string

	online       bool
	mapEPs       []netip.AddrPort // what the peer published
	callMeEPs    []netip.AddrPort // what it last asked us to try
	learned      map[netip.AddrPort]time.Time
	best         netip.AddrPort
	bestAt       time.Time
	latency      time.Duration
	lastBestPing time.Time
	lastProbe    time.Time
	probes       int
	held         []queuedFrame // sent while it was offline
}

const (
	heldMax = 16
	heldAge = 5 * time.Second // WireGuard has given up on a handshake by then
)

func (p *pathPeer) directOK(now time.Time) bool {
	return p.best.IsValid() && now.Sub(p.bestAt) < pathTrust
}

type pendingPing struct {
	peer *pathPeer
	to   netip.AddrPort
	sent time.Time
}

type inPacket struct {
	b  []byte
	ep *peerEndpoint
}

// Conn carries this host's WireGuard packets. It owns one UDP socket and
// the relay connection, finds direct paths with disco messages, and
// implements WireGuard's conn.Bind on top of them.
type Conn struct {
	keys     *Keys
	discoPub Key
	myWG     Key
	control  *Control
	nodeID   string
	logf     func(string, ...any)
	udp      *net.UDPConn
	port     uint16

	extraEndpoints   []netip.AddrPort // tests: offered in addition
	noLocalEndpoints bool             // tests: offer only extraEndpoints

	mu         sync.Mutex
	peers      map[Key]*pathPeer // by WireGuard key
	byDisco    map[Key]*pathPeer
	byAddr     map[netip.AddrPort]*pathPeer
	pings      map[txID]pendingPing
	reflexive  netip.AddrPort
	stunTx     [stun.TransactionIDSize]byte
	endpoints  []netip.AddrPort
	relay      *websocket.Conn
	relayErr   string
	relayQueue []queuedFrame

	onEndpoints func([]netip.AddrPort)

	in       chan inPacket
	bindMu   sync.Mutex
	bindDone chan struct{}

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newConn(keys *Keys, control *Control, nodeID string, port int, logf func(string, ...any)) (*Conn, error) {
	udp, err := listenUDP(port)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Conn{
		keys: keys, discoPub: keys.Disco.Public(), myWG: keys.WG.Public(), control: control, nodeID: nodeID, logf: logf,
		udp: udp, port: uint16(udp.LocalAddr().(*net.UDPAddr).Port),
		peers: map[Key]*pathPeer{}, byDisco: map[Key]*pathPeer{}, byAddr: map[netip.AddrPort]*pathPeer{},
		pings: map[txID]pendingPing{}, in: make(chan inPacket, 1024), bindDone: make(chan struct{}),
		ctx: ctx, cancel: cancel,
	}
	close(c.bindDone) // not open until WireGuard opens it
	return c, nil
}

func listenUDP(port int) (*net.UDPConn, error) {
	if port == 0 {
		if c, err := net.ListenUDP("udp", &net.UDPAddr{Port: DefaultUDPPort}); err == nil {
			return c, nil
		}
	}
	return net.ListenUDP("udp", &net.UDPAddr{Port: port})
}

// start runs the socket reader, the relay, STUN and path probing.
func (c *Conn) start() {
	c.wg.Add(4)
	go func() { defer c.wg.Done(); c.readUDP() }()
	go func() { defer c.wg.Done(); c.runRelay() }()
	go func() { defer c.wg.Done(); c.runSTUN() }()
	go func() { defer c.wg.Done(); c.runProbes() }()
}

func (c *Conn) close() {
	c.cancel()
	c.udp.Close()
	c.mu.Lock()
	if c.relay != nil {
		c.relay.CloseNow()
	}
	c.mu.Unlock()
	c.wg.Wait()
}

// ── conn.Bind for WireGuard ──

func (c *Conn) Open(uint16) ([]conn.ReceiveFunc, uint16, error) {
	c.bindMu.Lock()
	defer c.bindMu.Unlock()
	done := make(chan struct{})
	c.bindDone = done
	recv := func(packets [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
		select {
		case p := <-c.in:
			sizes[0] = copy(packets[0], p.b)
			eps[0] = p.ep
			return 1, nil
		case <-done:
			return 0, net.ErrClosed
		}
	}
	return []conn.ReceiveFunc{recv}, c.port, nil
}

func (c *Conn) Close() error {
	c.bindMu.Lock()
	defer c.bindMu.Unlock()
	select {
	case <-c.bindDone:
	default:
		close(c.bindDone)
	}
	return nil
}

// isHandshakeInitiation: WireGuard message type 1 (type byte, 3 zero bytes).
func isHandshakeInitiation(b []byte) bool {
	return len(b) >= 4 && b[0] == 1 && b[1] == 0 && b[2] == 0 && b[3] == 0
}

func (c *Conn) SetMark(uint32) error { return nil }
func (c *Conn) BatchSize() int       { return 1 }

func (c *Conn) ParseEndpoint(s string) (conn.Endpoint, error) {
	k, err := ParseKey(s)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if p := c.peers[k]; p != nil {
		return p.ep, nil
	}
	return &peerEndpoint{key: k}, nil
}

// Send takes the direct path while it is confirmed, the relay otherwise.
func (c *Conn) Send(bufs [][]byte, ep conn.Endpoint) error {
	pe, ok := ep.(*peerEndpoint)
	if !ok {
		return nil
	}
	// Of each pair only the host with the lower key starts handshakes (it
	// keeps the session up with a keepalive). When both start one at the
	// same moment, each answer arrives after its asker has switched to
	// answering the other, both are thrown away, and WireGuard waits 5 s
	// to try again. So the higher host's own handshake starts go nowhere;
	// the lower host's handshake reaches it soon after either comes online.
	if bytes.Compare(c.myWG[:], pe.key[:]) > 0 {
		kept := bufs[:0:0]
		for _, b := range bufs {
			if !isHandshakeInitiation(b) {
				kept = append(kept, b)
			}
		}
		if len(kept) == 0 {
			return nil
		}
		bufs = kept
	}
	now := time.Now()
	c.mu.Lock()
	p := c.peers[pe.key]
	direct := p != nil && p.directOK(now)
	var to netip.AddrPort
	if direct {
		to = p.best
	}
	if p != nil && !direct && !p.online {
		// The registry would drop these: hold them until the peer shows up
		// in the map, so a handshake sent just before is not lost.
		for _, b := range bufs {
			if len(p.held) >= heldMax {
				p.held = p.held[1:]
			}
			p.held = append(p.held, queuedFrame{b: append([]byte(nil), b...), at: now})
		}
		c.mu.Unlock()
		return nil
	}
	name := ""
	if p != nil {
		name = p.name // setPeers may rename it once the lock is gone
	}
	c.mu.Unlock()
	if p == nil {
		return nil
	}
	for _, b := range bufs {
		debugf("%s send %d bytes (type %d) to %s direct=%v", c.nodeID, len(b), b[0], name, direct)
		if direct {
			_, _ = c.udp.WriteToUDPAddrPort(b, to)
		} else {
			c.sendRelay(relayFramePacket, pe.key, b)
		}
	}
	return nil
}

// ── the UDP socket ──

func (c *Conn) readUDP() {
	buf := make([]byte, 65535)
	for {
		n, src, err := c.udp.ReadFromUDPAddrPort(buf)
		if err != nil {
			if c.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		src = netip.AddrPortFrom(src.Addr().Unmap(), src.Port())
		b := buf[:n]
		switch {
		case isDisco(b):
			c.handleDisco(b, src, false)
		case stun.IsMessage(b):
			c.handleSTUN(b)
		default:
			c.mu.Lock()
			p := c.byAddr[src]
			c.mu.Unlock()
			if p == nil {
				continue // not from a path we confirmed
			}
			c.deliver(b, p.ep)
		}
	}
}

func (c *Conn) deliver(b []byte, ep *peerEndpoint) {
	pkt := make([]byte, len(b))
	copy(pkt, b)
	select {
	case c.in <- inPacket{b: pkt, ep: ep}:
	default: // WireGuard is behind: drop, as a network would
	}
}

// ── disco ──

func (c *Conn) knownDisco(k Key) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.byDisco[k] != nil
}

func (c *Conn) handleDisco(b []byte, src netip.AddrPort, viaRelay bool) {
	sender, msg, err := openDisco(b, c.keys.Disco, c.knownDisco)
	if err != nil {
		return
	}
	now := time.Now()
	c.mu.Lock()
	p := c.byDisco[sender]
	if p == nil {
		c.mu.Unlock()
		return
	}
	switch msg.kind {
	case discoPing:
		if viaRelay {
			c.mu.Unlock()
			return
		}
		// The peer reached us from src: answer there, and accept its
		// WireGuard packets from there.
		p.learned[src] = now
		c.byAddr[src] = p
		disco := p.disco
		c.mu.Unlock()
		pong := sealDisco(&discoMsg{kind: discoPong, tx: msg.tx, observed: src}, c.keys.Disco, c.discoPub, disco)
		_, _ = c.udp.WriteToUDPAddrPort(pong, src)
	case discoPong:
		pend, ok := c.pings[msg.tx]
		if !ok || pend.peer != p || viaRelay {
			c.mu.Unlock()
			return
		}
		delete(c.pings, msg.tx)
		lat := now.Sub(pend.sent)
		if !p.directOK(now) || pend.to == p.best || lat*5 < p.latency*4 {
			if p.best != pend.to {
				c.logf("mesh: direct path to %s via %s (%v)", p.name, pend.to, lat.Round(time.Millisecond))
			}
			p.best, p.latency = pend.to, lat
		}
		p.bestAt = now
		p.probes = 0
		c.byAddr[pend.to] = p
		c.mu.Unlock()
	case discoCallMeMaybe:
		p.callMeEPs = msg.endpoints
		c.mu.Unlock()
		c.probe(p)
	default:
		c.mu.Unlock()
	}
}

// candidates are every address the peer might be reachable at.
func (p *pathPeer) candidates(now time.Time) []netip.AddrPort {
	seen := map[netip.AddrPort]bool{}
	var out []netip.AddrPort
	add := func(ap netip.AddrPort) {
		if ap.IsValid() && !seen[ap] && len(out) < 24 {
			seen[ap] = true
			out = append(out, ap)
		}
	}
	add(p.best)
	for _, ap := range p.mapEPs {
		add(ap)
	}
	for _, ap := range p.callMeEPs {
		add(ap)
	}
	for ap, at := range p.learned {
		if now.Sub(at) < time.Minute {
			add(ap)
		}
	}
	return out
}

func (c *Conn) ping(p *pathPeer, to netip.AddrPort) {
	tx := newTxID()
	c.mu.Lock()
	c.pings[tx] = pendingPing{peer: p, to: to, sent: time.Now()}
	disco := p.disco
	c.mu.Unlock()
	msg := sealDisco(&discoMsg{kind: discoPing, tx: tx}, c.keys.Disco, c.discoPub, disco)
	_, _ = c.udp.WriteToUDPAddrPort(msg, to)
}

// probe pings every candidate of a peer.
func (c *Conn) probe(p *pathPeer) {
	c.mu.Lock()
	cands := p.candidates(time.Now())
	c.mu.Unlock()
	for _, ap := range cands {
		c.ping(p, ap)
	}
}

// runProbes keeps direct paths alive and keeps trying to find them where
// there are none. Both ends of a missing path are woken through the relay
// (call-me-maybe) so their NATs open toward each other at the same time.
func (c *Conn) runProbes() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
		}
		now := time.Now()
		var keep []*pathPeer
		var punch []*pathPeer
		c.mu.Lock()
		for tx, pend := range c.pings {
			if now.Sub(pend.sent) > 5*time.Second {
				delete(c.pings, tx)
			}
		}
		for _, p := range c.peers {
			// A working direct path is kept up even if the registry thinks
			// the peer is offline (the registry may be the one that is down).
			if p.directOK(now) {
				if now.Sub(p.lastBestPing) >= pathHeartbeat {
					p.lastBestPing = now
					keep = append(keep, p)
				}
				continue
			}
			if !p.online {
				continue
			}
			every := probeEvery
			if p.probes >= 6 {
				every = probeEveryIdle
			}
			if now.Sub(p.lastProbe) >= every {
				p.lastProbe = now
				p.probes++
				punch = append(punch, p)
			}
		}
		mine := append([]netip.AddrPort(nil), c.endpoints...)
		c.mu.Unlock()

		for _, p := range keep {
			c.ping(p, p.best)
		}
		for _, p := range punch {
			c.probe(p)
			if len(mine) > 0 {
				msg := sealDisco(&discoMsg{kind: discoCallMeMaybe, endpoints: mine}, c.keys.Disco, c.discoPub, p.disco)
				c.sendRelay(relayFrameDisco, p.wg, msg)
			}
		}
	}
}

// ── the network map ──

// setPeers replaces the peer table with the hosts in the network map.
func (c *Conn) setPeers(peers []Peer) {
	type release struct {
		to     Key
		frames []queuedFrame
	}
	var releases []release
	defer func() {
		for _, r := range releases {
			for _, f := range r.frames {
				if time.Since(f.at) < heldAge {
					c.sendRelay(relayFramePacket, r.to, f.b)
				}
			}
		}
	}()
	c.mu.Lock()
	defer c.mu.Unlock()
	keep := map[Key]bool{}
	for _, mp := range peers {
		wg, err1 := ParseKey(mp.WGKey)
		disco, err2 := ParseKey(mp.DiscoKey)
		if err1 != nil || err2 != nil {
			continue
		}
		keep[wg] = true
		p := c.peers[wg]
		if p == nil {
			p = &pathPeer{ep: &peerEndpoint{key: wg}, wg: wg, learned: map[netip.AddrPort]time.Time{}}
			c.peers[wg] = p
		}
		if p.disco != disco {
			delete(c.byDisco, p.disco)
			p.disco = disco
		}
		c.byDisco[disco] = p
		p.name = mp.Name
		var eps []netip.AddrPort
		for _, s := range mp.Endpoints {
			if ap, err := netip.ParseAddrPort(s); err == nil {
				eps = append(eps, netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()))
			}
		}
		if !sameAddrPorts(eps, p.mapEPs) || (mp.Online && !p.online) {
			p.probes, p.lastProbe = 0, time.Time{} // something changed: try again now
		}
		p.mapEPs = eps
		if mp.Online && !p.online && len(p.held) > 0 {
			releases = append(releases, release{to: wg, frames: p.held})
			p.held = nil
		}
		p.online = mp.Online
	}
	for k, p := range c.peers {
		if keep[k] {
			continue
		}
		delete(c.peers, k)
		if c.byDisco[p.disco] == p {
			delete(c.byDisco, p.disco)
		}
		for ap, q := range c.byAddr {
			if q == p {
				delete(c.byAddr, ap)
			}
		}
	}
}

func sameAddrPorts(a, b []netip.AddrPort) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// PathInfo is how traffic to a peer travels right now.
type PathInfo struct {
	Direct  bool
	Addr    string
	Latency time.Duration
}

func (c *Conn) path(wg Key) PathInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.peers[wg]
	if p == nil || !p.directOK(time.Now()) {
		return PathInfo{}
	}
	return PathInfo{Direct: true, Addr: p.best.String(), Latency: p.latency}
}

// ── the relay ──

func (c *Conn) relayUp() (bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.relay != nil, c.relayErr
}

// While the relay is (re)connecting, a few frames wait for it rather than
// being dropped: WireGuard waits 5 s before retrying a lost handshake, so
// losing the first one makes every new connection slow.
const (
	relayQueueMax = 128
	relayQueueAge = 10 * time.Second
)

type queuedFrame struct {
	b  []byte
	at time.Time
}

func (c *Conn) sendRelay(kind byte, dst Key, payload []byte) {
	if len(payload) > relayMaxPayload {
		return
	}
	frame := make([]byte, relayHeader+len(payload))
	frame[0] = kind
	copy(frame[1:relayHeader], dst[:])
	copy(frame[relayHeader:], payload)
	c.mu.Lock()
	ws := c.relay
	if ws == nil {
		debugf("%s relay down: queued frame type %d", c.nodeID, kind)
		if len(c.relayQueue) >= relayQueueMax {
			c.relayQueue = c.relayQueue[1:]
		}
		c.relayQueue = append(c.relayQueue, queuedFrame{b: frame, at: time.Now()})
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	_ = ws.Write(ctx, websocket.MessageBinary, frame)
	cancel()
}

func (c *Conn) flushRelayQueue(ws *websocket.Conn) {
	c.mu.Lock()
	q := c.relayQueue
	c.relayQueue = nil
	c.mu.Unlock()
	for _, f := range q {
		if time.Since(f.at) > relayQueueAge {
			continue
		}
		ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
		err := ws.Write(ctx, websocket.MessageBinary, f.b)
		cancel()
		if err != nil {
			return
		}
	}
}

func (c *Conn) runRelay() {
	backoff := time.Second
	for c.ctx.Err() == nil {
		dctx, cancel := context.WithTimeout(c.ctx, 20*time.Second)
		ws, err := c.control.DialRelay(dctx, c.nodeID)
		cancel()
		if err != nil {
			c.mu.Lock()
			c.relayErr = err.Error()
			c.mu.Unlock()
			select {
			case <-c.ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		c.mu.Lock()
		c.relay, c.relayErr = ws, ""
		c.mu.Unlock()
		c.flushRelayQueue(ws)
		for {
			typ, msg, err := ws.Read(c.ctx)
			if err != nil {
				break
			}
			if typ != websocket.MessageBinary || len(msg) < relayHeader {
				continue
			}
			var src Key
			copy(src[:], msg[1:relayHeader])
			payload := msg[relayHeader:]
			switch msg[0] {
			case relayFramePacket:
				c.mu.Lock()
				p := c.peers[src]
				c.mu.Unlock()
				debugf("%s relay in %d bytes (type %d) known=%v", c.nodeID, len(payload), payload[0], p != nil)
				if p != nil {
					c.deliver(payload, p.ep)
				}
			case relayFrameDisco:
				c.handleDisco(payload, netip.AddrPort{}, true)
			}
		}
		c.mu.Lock()
		if c.relay == ws {
			c.relay = nil
			c.relayErr = "relay connection lost"
		}
		c.mu.Unlock()
		ws.CloseNow()
	}
}

// ── our own reachable addresses ──

func (c *Conn) runSTUN() {
	host := c.control.STUNHost()
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	refresh := time.NewTicker(30 * time.Second)
	defer refresh.Stop()
	c.sendSTUN(host)
	c.updateEndpoints()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-tick.C:
			c.sendSTUN(host)
		case <-refresh.C:
			c.updateEndpoints()
		}
	}
}

func (c *Conn) sendSTUN(host string) {
	if host == "" || c.noLocalEndpoints {
		return
	}
	addr, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(host, "3478"))
	if err != nil {
		return
	}
	msg, err := stun.Build(stun.TransactionID, stun.BindingRequest)
	if err != nil {
		return
	}
	c.mu.Lock()
	c.stunTx = msg.TransactionID
	c.mu.Unlock()
	_, _ = c.udp.WriteToUDP(msg.Raw, addr)
}

func (c *Conn) handleSTUN(b []byte) {
	m := &stun.Message{Raw: append([]byte(nil), b...)}
	if err := m.Decode(); err != nil || m.Type != stun.BindingSuccess {
		return
	}
	c.mu.Lock()
	ours := m.TransactionID == c.stunTx
	c.mu.Unlock()
	if !ours {
		return
	}
	var xor stun.XORMappedAddress
	if err := xor.GetFrom(m); err != nil {
		return
	}
	ip, ok := netip.AddrFromSlice(xor.IP)
	if !ok {
		return
	}
	ap := netip.AddrPortFrom(ip.Unmap(), uint16(xor.Port))
	c.mu.Lock()
	changed := ap != c.reflexive
	c.reflexive = ap
	c.mu.Unlock()
	if changed {
		c.updateEndpoints()
	}
}

func (c *Conn) updateEndpoints() {
	var eps []netip.AddrPort
	if !c.noLocalEndpoints {
		eps = localEndpoints(c.port)
	}
	c.mu.Lock()
	// The STUN answer goes through the same filter: reached over Tailscale,
	// it would be a Tailscale address.
	if c.reflexive.IsValid() && usableEndpoint(c.reflexive.Addr()) {
		eps = append([]netip.AddrPort{c.reflexive}, eps...)
	}
	eps = append(eps, c.extraEndpoints...)
	if len(eps) > 12 {
		eps = eps[:12]
	}
	changed := !sameAddrPorts(eps, c.endpoints)
	c.endpoints = eps
	cb := c.onEndpoints
	c.mu.Unlock()
	if changed && cb != nil {
		cb(eps)
	}
}

// Endpoints returns the addresses this host currently offers its peers.
func (c *Conn) Endpoints() []netip.AddrPort {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]netip.AddrPort(nil), c.endpoints...)
}

func localEndpoints(port uint16) []netip.AddrPort {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var v4, v6 []netip.AddrPort
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(ipn.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		if !usableEndpoint(ip) {
			continue
		}
		ap := netip.AddrPortFrom(ip, port)
		if ip.Is4() {
			v4 = append(v4, ap)
		} else {
			v6 = append(v6, ap)
		}
	}
	sort.Slice(v4, func(i, j int) bool { return v4[i].Addr().Less(v4[j].Addr()) })
	sort.Slice(v6, func(i, j int) bool { return v6[i].Addr().Less(v6[j].Addr()) })
	return append(v4, v6...)
}

func usableEndpoint(ip netip.Addr) bool {
	if !ip.IsValid() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, p := range excludedEndpointPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
