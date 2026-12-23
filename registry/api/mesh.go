package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lee7282007/rwc/registry/database"
)

// MeshHandler is the control plane of 主机互联, the private network that
// every rwc host of one account joins. It hands out addresses, tells
// each host about the others (the network map), and relays packets
// between hosts that cannot reach each other directly.
//
// It never sees traffic in the clear: what it relays is WireGuard
// ciphertext and sealed discovery messages, addressed by public key.
type MeshHandler struct {
	db        *database.DB
	jwtSecret string

	// RelayBytesPerSec caps what one host may push through the relay.
	RelayBytesPerSec int

	mu    sync.Mutex
	users map[string]*meshUser
	joins map[string]*meshJoin // code -> pending join
}

type meshUser struct {
	version int64
	changed chan struct{}
	relays  map[string]*relayClient // node_id -> live relay connection
}

type relayClient struct {
	nodeID string
	key    [32]byte
	send   chan []byte
	bucket tokenBucket
}

// Relay frame: one type byte, the 32-byte WireGuard public key of the
// other end (destination going up, source coming down), then the payload.
const (
	RelayFramePacket = 1 // WireGuard packet
	RelayFrameDisco  = 2 // sealed path-discovery message
	relayHeader      = 33
	relayMaxPayload  = 64 << 10
)

func NewMeshHandler(db *database.DB, jwtSecret string) *MeshHandler {
	return &MeshHandler{
		db:               db,
		jwtSecret:        jwtSecret,
		RelayBytesPerSec: 4 << 20,
		users:            map[string]*meshUser{},
		joins:            map[string]*meshJoin{},
	}
}

func (m *MeshHandler) userLocked(userID string) *meshUser {
	u := m.users[userID]
	if u == nil {
		// Seeded from the clock so versions keep rising across restarts and
		// a host polling with a version from before one gets a fresh map.
		u = &meshUser{version: time.Now().UnixMilli(), changed: make(chan struct{}), relays: map[string]*relayClient{}}
		m.users[userID] = u
	}
	return u
}

// bump tells every host of the account that its map changed.
func (m *MeshHandler) bump(userID string) {
	m.mu.Lock()
	u := m.userLocked(userID)
	u.version++
	close(u.changed)
	u.changed = make(chan struct{})
	m.mu.Unlock()
}

// ownNode checks that the node exists and belongs to the caller.
func (m *MeshHandler) ownNode(c *gin.Context, nodeID string) (*database.Node, bool) {
	userID := c.GetString("user_id")
	if nodeID == "" || userID == "" || userID == "rwc" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "node_id required"})
		return nil, false
	}
	node, err := m.db.GetNode(nodeID)
	if err != nil || node == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "unknown node"})
		return nil, false
	}
	if node.UserID != userID {
		c.JSON(http.StatusForbidden, gin.H{"error": "node not paired with user"})
		return nil, false
	}
	return node, true
}

func decodeKey(s string) ([32]byte, bool) {
	var k [32]byte
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != 32 {
		return k, false
	}
	copy(k[:], b)
	return k, true
}

// Register handles POST /api/mesh/register: a host switches 主机互联 on or
// refreshes its keys and reachable addresses. Idempotent.
func (m *MeshHandler) Register(c *gin.Context) {
	var req struct {
		NodeID     string   `json:"node_id"`
		WGKey      string   `json:"wg_key"`
		DiscoKey   string   `json:"disco_key"`
		Hostname   string   `json:"hostname"`
		OS         string   `json:"os"`
		Endpoints  []string `json:"endpoints"`
		SSHHostKey string   `json:"ssh_host_key"`
		SSH        bool     `json:"ssh"`
		Ports      []int    `json:"ports"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	node, ok := m.ownNode(c, req.NodeID)
	if !ok {
		return
	}
	if _, ok := decodeKey(req.WGKey); !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "wg_key must be a base64 32-byte key"})
		return
	}
	if _, ok := decodeKey(req.DiscoKey); !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "disco_key must be a base64 32-byte key"})
		return
	}
	endpoints := []string{}
	for _, e := range req.Endpoints {
		if ap, err := netip.ParseAddrPort(e); err == nil && len(endpoints) < 16 {
			endpoints = append(endpoints, ap.String())
		}
	}
	ports := []int{}
	for _, p := range req.Ports {
		if p > 0 && p < 65536 && len(ports) < 32 {
			ports = append(ports, p)
		}
	}
	if len(req.SSHHostKey) > 512 || (req.SSHHostKey != "" && !strings.HasPrefix(req.SSHHostKey, "ssh-")) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ssh_host_key must be an authorized_keys line"})
		return
	}
	hostname := req.Hostname
	if hostname == "" {
		hostname = node.NodeName
	}
	peer, err := m.db.UpsertMeshPeer(&database.MeshPeer{
		NodeID: req.NodeID, UserID: node.UserID, Name: hostname,
		WGKey: req.WGKey, DiscoKey: req.DiscoKey, OS: limit(req.OS, 32),
		Endpoints: endpoints, SSHHostKey: req.SSHHostKey, SSH: req.SSH, Ports: ports,
	})
	if errors.Is(err, database.ErrMeshKeyInUse) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		log.Printf("mesh register %s: %v", req.NodeID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "save failed"})
		return
	}
	m.bump(node.UserID)
	c.JSON(http.StatusOK, gin.H{
		"node_id": peer.NodeID, "name": peer.Name, "ip4": peer.IP4, "ip6": peer.IP6,
		"prefix4": database.MeshPrefix4.String(), "prefix6": database.MeshPrefix6.String(),
	})
}

// Leave handles POST /api/mesh/leave: the host switched 主机互联 off. It
// keeps its address for when it comes back.
func (m *MeshHandler) Leave(c *gin.Context) {
	var req struct {
		NodeID string `json:"node_id"`
	}
	_ = c.ShouldBindJSON(&req)
	node, ok := m.ownNode(c, req.NodeID)
	if !ok {
		return
	}
	if err := m.db.DisableMeshPeer(req.NodeID, node.UserID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "save failed"})
		return
	}
	m.bump(node.UserID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type meshMapPeer struct {
	*database.MeshPeer
	Online bool `json:"online"`
}

func (m *MeshHandler) peersFor(userID string) ([]meshMapPeer, int64, error) {
	peers, err := m.db.ListMeshPeers(userID)
	if err != nil {
		return nil, 0, err
	}
	primary, err := m.db.MeshPrimary(userID)
	if err != nil {
		return nil, 0, err
	}
	for _, p := range peers {
		p.Role = database.MeshRoleSecondary
		if p.NodeID == primary {
			p.Role = database.MeshRolePrimary
		}
	}
	m.mu.Lock()
	u := m.userLocked(userID)
	version := u.version
	out := make([]meshMapPeer, 0, len(peers))
	for _, p := range peers {
		_, online := u.relays[p.NodeID]
		out = append(out, meshMapPeer{MeshPeer: p, Online: online})
	}
	m.mu.Unlock()
	return out, version, nil
}

// Map handles GET /api/mesh/map?node_id=&since=&wait_ms=: the account's
// network map. With since equal to the current version it waits (up to
// 25 s) for a change and answers 204 if none came.
func (m *MeshHandler) Map(c *gin.Context) {
	node, ok := m.ownNode(c, c.Query("node_id"))
	if !ok {
		return
	}
	since := c.Query("since")
	m.mu.Lock()
	u := m.userLocked(node.UserID)
	current, changed := u.version, u.changed
	m.mu.Unlock()
	if since != "" && since == itoa64(current) {
		t := time.NewTimer(waitDuration(c, 25*time.Second))
		defer t.Stop()
		select {
		case <-changed:
		case <-t.C:
			c.Status(http.StatusNoContent)
			return
		case <-c.Request.Context().Done():
			c.Status(http.StatusNoContent)
			return
		}
	}
	peers, version, err := m.peersFor(node.UserID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "query failed"})
		return
	}
	var self *meshMapPeer
	others := []meshMapPeer{}
	for i := range peers {
		if peers[i].NodeID == node.NodeID {
			self = &peers[i]
		} else {
			others = append(others, peers[i])
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"version": itoa64(version), "self": self, "peers": others,
		"prefix4": database.MeshPrefix4.String(), "prefix6": database.MeshPrefix6.String(),
	})
}

// Hosts handles GET /api/mesh/hosts: the account's hosts for the phone.
func (m *MeshHandler) Hosts(c *gin.Context) {
	userID := c.GetString("user_id")
	peers, _, err := m.peersFor(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "query failed"})
		return
	}
	hosts := make([]gin.H, 0, len(peers))
	for _, p := range peers {
		hosts = append(hosts, gin.H{
			"node_id": p.NodeID, "name": p.Name, "ip4": p.IP4, "ip6": p.IP6,
			"os": p.OS, "ssh": p.SSH, "online": p.Online, "role": p.Role, "updated_at": p.UpdatedAt,
		})
	}
	c.JSON(http.StatusOK, gin.H{"hosts": hosts})
}

// SetPrimary handles POST /api/mesh/primary {node_id}: make one of the
// account's hosts its 主节点 (main backup, databases and analysis). The
// others, the previous one included, are 子节点.
func (m *MeshHandler) SetPrimary(c *gin.Context) {
	var req struct {
		NodeID string `json:"node_id"`
	}
	_ = c.ShouldBindJSON(&req)
	userID := c.GetString("user_id")
	if userID == "" || req.NodeID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "node_id required"})
		return
	}
	peers, err := m.db.ListMeshPeers(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "query failed"})
		return
	}
	found := false
	for _, p := range peers {
		if p.NodeID == req.NodeID {
			found = true
		}
	}
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "这台主机不在你的主机互联里"})
		return
	}
	if err := m.db.SetMeshPrimary(userID, req.NodeID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "save failed"})
		return
	}
	m.bump(userID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "primary": req.NodeID})
}

// Relay handles GET /api/mesh/relay?node_id= (WebSocket). Every switched-on
// host keeps one open: it carries packets for peers it has no direct path
// to, and the discovery messages that find direct paths. A host is
// "online" in the map while this connection is up.
func (m *MeshHandler) Relay(c *gin.Context) {
	node, ok := m.ownNode(c, c.Query("node_id"))
	if !ok {
		return
	}
	peer, err := m.db.GetMeshPeer(node.NodeID)
	if err != nil || peer == nil || peer.UserID != node.UserID {
		c.JSON(http.StatusConflict, gin.H{"error": "register first"})
		return
	}
	key, ok := decodeKey(peer.WGKey)
	if !ok {
		c.JSON(http.StatusConflict, gin.H{"error": "register first"})
		return
	}
	conn, err := websocket.Accept(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(relayHeader + relayMaxPayload)
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()

	rc := &relayClient{nodeID: node.NodeID, key: key, send: make(chan []byte, 512),
		bucket: newTokenBucket(m.RelayBytesPerSec)}
	m.mu.Lock()
	u := m.userLocked(node.UserID)
	if old := u.relays[node.NodeID]; old != nil {
		close(old.send) // the newer connection wins
	}
	u.relays[node.NodeID] = rc
	m.mu.Unlock()
	m.bump(node.UserID)
	defer func() {
		m.mu.Lock()
		if u.relays[node.NodeID] == rc {
			delete(u.relays, node.NodeID)
			close(rc.send)
		}
		m.mu.Unlock()
		m.bump(node.UserID)
		_ = m.db.UpdateLastSeen(node.NodeID)
		conn.CloseNow()
	}()

	go func() { // writer
		ping := time.NewTicker(25 * time.Second)
		defer ping.Stop()
		for {
			select {
			case msg, ok := <-rc.send:
				if !ok {
					cancel()
					return
				}
				wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Write(wctx, websocket.MessageBinary, msg)
				wcancel()
				if err != nil {
					cancel()
					return
				}
			case <-ping.C:
				pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Ping(pctx)
				pcancel()
				if err != nil {
					cancel()
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()

	for {
		typ, msg, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageBinary || len(msg) < relayHeader || (msg[0] != RelayFramePacket && msg[0] != RelayFrameDisco) {
			continue
		}
		if !rc.bucket.take(len(msg)) {
			continue // over its share: dropped like any lost UDP packet
		}
		var dst [32]byte
		copy(dst[:], msg[1:relayHeader])
		out := make([]byte, len(msg))
		out[0] = msg[0]
		copy(out[1:relayHeader], rc.key[:])
		copy(out[relayHeader:], msg[relayHeader:])

		m.mu.Lock()
		var target *relayClient
		for _, other := range u.relays { // only this account's hosts
			if other.key == dst && other != rc {
				target = other
				break
			}
		}
		if target != nil {
			select {
			case target.send <- out:
			default: // its queue is full: drop
			}
		}
		m.mu.Unlock()
	}
}

// ── Joining a server that has no desktop ──
//
// `rwc-server mesh up` on the server asks for a code, prints it, and
// waits. The owner types the code into the phone, sees which machine is
// asking, and approves; the server then receives a login of its own.

type meshJoin struct {
	code     string
	poll     string
	hostname string
	os       string
	ip       string
	created  time.Time
	result   map[string]any // set once approved
	denied   bool
}

const meshJoinTTL = 10 * time.Minute

// codeAlphabet leaves out 0/O and 1/I/L, which are easy to misread.
const codeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func newJoinCode() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	out := make([]byte, 0, 9)
	for i, v := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, codeAlphabet[int(v)%len(codeAlphabet)])
	}
	return string(out)
}

func normalizeCode(s string) string {
	s = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
	s = strings.ReplaceAll(s, "-", "")
	if len(s) != 8 {
		return ""
	}
	return s[:4] + "-" + s[4:]
}

func (m *MeshHandler) gcJoinsLocked() {
	for code, j := range m.joins {
		if time.Since(j.created) > meshJoinTTL {
			delete(m.joins, code)
		}
	}
}

// JoinStart handles POST /api/mesh/join (app key only).
func (m *MeshHandler) JoinStart(c *gin.Context) {
	var req struct {
		Hostname string `json:"hostname"`
		OS       string `json:"os"`
	}
	_ = c.ShouldBindJSON(&req)
	pollBytes := make([]byte, 32)
	_, _ = rand.Read(pollBytes)
	j := &meshJoin{poll: hex.EncodeToString(pollBytes), hostname: limit(req.Hostname, 64),
		os: limit(req.OS, 32), ip: c.ClientIP(), created: time.Now()}

	m.mu.Lock()
	m.gcJoinsLocked()
	pending := 0
	for _, other := range m.joins {
		if other.ip == j.ip {
			pending++
		}
	}
	if pending >= 5 {
		m.mu.Unlock()
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many pending joins from this address"})
		return
	}
	for {
		j.code = newJoinCode()
		if m.joins[j.code] == nil {
			break
		}
	}
	m.joins[j.code] = j
	m.mu.Unlock()
	c.JSON(http.StatusOK, gin.H{"code": j.code, "poll": j.poll, "expires_in": int(meshJoinTTL.Seconds())})
}

// JoinPoll handles GET /api/mesh/join/poll?poll=&wait_ms= (app key only):
// 204 while waiting, 200 with the login once approved (handed out once),
// 410 when denied or expired.
func (m *MeshHandler) JoinPoll(c *gin.Context) {
	poll := c.Query("poll")
	deadline := time.Now().Add(waitDuration(c, 25*time.Second))
	for {
		m.mu.Lock()
		m.gcJoinsLocked()
		var j *meshJoin
		for _, cand := range m.joins {
			if poll != "" && cand.poll == poll {
				j = cand
				break
			}
		}
		switch {
		case j == nil || j.denied:
			if j != nil {
				delete(m.joins, j.code)
			}
			m.mu.Unlock()
			c.JSON(http.StatusGone, gin.H{"error": "join expired or was declined"})
			return
		case j.result != nil:
			delete(m.joins, j.code)
			m.mu.Unlock()
			c.JSON(http.StatusOK, j.result)
			return
		}
		m.mu.Unlock()
		if time.Now().After(deadline) {
			c.Status(http.StatusNoContent)
			return
		}
		select {
		case <-c.Request.Context().Done():
			c.Status(http.StatusNoContent)
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// JoinLookup handles GET /api/mesh/join/lookup?code= (JWT): what is asking.
func (m *MeshHandler) JoinLookup(c *gin.Context) {
	code := normalizeCode(c.Query("code"))
	m.mu.Lock()
	m.gcJoinsLocked()
	j := m.joins[code]
	var out gin.H
	if j != nil && j.result == nil && !j.denied {
		out = gin.H{"code": j.code, "hostname": j.hostname, "os": j.os, "ip": j.ip, "created_at": j.created}
	}
	m.mu.Unlock()
	if out == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such code, or it expired"})
		return
	}
	c.JSON(http.StatusOK, out)
}

// JoinApprove handles POST /api/mesh/join/approve {code, approve} (JWT).
// Approving gives the server a login of the caller's account.
func (m *MeshHandler) JoinApprove(c *gin.Context) {
	var req struct {
		Code    string `json:"code"`
		Approve bool   `json:"approve"`
	}
	_ = c.ShouldBindJSON(&req)
	code := normalizeCode(req.Code)
	userID := c.GetString("user_id")
	user, err := m.db.GetUserByID(userID)
	if err != nil || user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user not found"})
		return
	}

	m.mu.Lock()
	m.gcJoinsLocked()
	j := m.joins[code]
	if j == nil || j.result != nil || j.denied {
		m.mu.Unlock()
		c.JSON(http.StatusNotFound, gin.H{"error": "no such code, or it expired"})
		return
	}
	if !req.Approve {
		j.denied = true
		m.mu.Unlock()
		c.JSON(http.StatusOK, gin.H{"ok": true})
		return
	}
	m.mu.Unlock()

	result, err := m.mintLogin(user, "mesh:"+j.hostname)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "issue login failed"})
		return
	}
	m.mu.Lock()
	if m.joins[code] == j {
		j.result = result
	}
	m.mu.Unlock()
	c.JSON(http.StatusOK, gin.H{"ok": true, "hostname": j.hostname})
}

// mintLogin issues an access and refresh token pair, as logging in would.
func (m *MeshHandler) mintLogin(user *database.User, device string) (map[string]any, error) {
	access, err := GenerateAccessToken(m.jwtSecret, user.ID, user.NetworkUser)
	if err != nil {
		return nil, err
	}
	refresh := GenerateRefreshToken()
	if err := m.db.CreateRefreshToken(&database.RefreshToken{
		ID: uuid.New().String(), UserID: user.ID, TokenHash: database.HashToken(refresh),
		Device: limit(device, 80), ExpiresAt: time.Now().Add(30 * 24 * time.Hour),
	}); err != nil {
		return nil, err
	}
	return map[string]any{
		"access_token": access, "refresh_token": refresh,
		"user": map[string]any{"id": user.ID, "nickname": user.Nickname, "network_user": user.NetworkUser},
	}, nil
}

// ── helpers ──

type tokenBucket struct {
	rate   float64
	tokens float64
	last   time.Time
}

func newTokenBucket(bytesPerSec int) tokenBucket {
	return tokenBucket{rate: float64(bytesPerSec), tokens: float64(bytesPerSec), last: time.Now()}
}

func (b *tokenBucket) take(n int) bool {
	if b.rate <= 0 {
		return true
	}
	now := time.Now()
	b.tokens += now.Sub(b.last).Seconds() * b.rate
	if b.tokens > b.rate {
		b.tokens = b.rate
	}
	b.last = now
	if b.tokens < float64(n) {
		return false
	}
	b.tokens -= float64(n)
	return true
}

// limit trims s to at most n bytes without splitting a character.
func limit(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	cut := 0
	for i := range s {
		if i > n {
			break
		}
		cut = i
	}
	return s[:cut]
}

func itoa64(v int64) string { return strconv.FormatInt(v, 10) }
