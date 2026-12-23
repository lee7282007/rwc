package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/registry/database"
)

func newMeshRouter(t *testing.T) (*gin.Engine, *database.DB, *MeshHandler) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	m := NewMeshHandler(db, "test-secret")
	r := gin.New()
	// The test stands in for JWTAuth: X-User names the account.
	authed := r.Group("/api", func(c *gin.Context) {
		if u := c.GetHeader("X-User"); u != "" {
			c.Set("user_id", u)
		}
		c.Next()
	})
	authed.POST("/mesh/register", m.Register)
	authed.POST("/mesh/leave", m.Leave)
	authed.GET("/mesh/map", m.Map)
	authed.GET("/mesh/hosts", m.Hosts)
	authed.POST("/mesh/primary", m.SetPrimary)
	authed.GET("/mesh/relay", m.Relay)
	authed.GET("/mesh/join/lookup", m.JoinLookup)
	authed.POST("/mesh/join/approve", m.JoinApprove)
	r.POST("/api/mesh/join", m.JoinStart)
	r.GET("/api/mesh/join/poll", m.JoinPoll)
	return r, db, m
}

func meshNode(t *testing.T, db *database.DB, nodeID, userID, name string) {
	t.Helper()
	if err := db.UpsertNode(&database.Node{NodeID: nodeID, InstanceID: nodeID, NodeType: "server",
		NodeName: name, Platform: "darwin", UserID: userID}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
}

func randKey(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

func meshDo(r http.Handler, method, path, user string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if user != "" {
		req.Header.Set("X-User", user)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func register(t *testing.T, r http.Handler, user, nodeID, hostname, key string) map[string]string {
	t.Helper()
	w := meshDo(r, "POST", "/api/mesh/register", user, map[string]any{
		"node_id": nodeID, "wg_key": key, "disco_key": randKey(t), "hostname": hostname, "os": "darwin",
		"endpoints":    []string{"192.168.1.20:41641", "not-an-address", "203.0.113.9:41641"},
		"ssh_host_key": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIDummy", "ssh": true, "ports": []int{22, 18081, 0, 70000},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("register %s: %d %s", nodeID, w.Code, w.Body.String())
	}
	var out map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func TestMeshRegisterGivesEachHostAStableAddressAndName(t *testing.T) {
	r, db, _ := newMeshRouter(t)
	meshNode(t, db, "n1", "u1", "x")
	meshNode(t, db, "n2", "u1", "x")
	meshNode(t, db, "n3", "u2", "x")

	key1 := randKey(t)
	a := register(t, r, "u1", "n1", "AliceMac-mini.local", key1)
	b := register(t, r, "u1", "n2", "alicemac-mini", randKey(t))
	c := register(t, r, "u2", "n3", "Alice的电脑", randKey(t))

	if a["ip4"] != "10.77.0.1" || a["name"] != "alicemac-mini" || a["ip6"] != "fd70:6278:6d00::1" {
		t.Fatalf("first host: %v", a)
	}
	if b["ip4"] != "10.77.0.2" || b["name"] != "alicemac-mini-2" {
		t.Fatalf("second host of the same account: %v", b)
	}
	if c["ip4"] != "10.77.0.1" || c["name"] != "alice" {
		t.Fatalf("another account starts its own network: %v", c)
	}

	// Registering again (new endpoints, even a new key) keeps both.
	again := register(t, r, "u1", "n1", "renamed", randKey(t))
	if again["ip4"] != "10.77.0.1" || again["name"] != "alicemac-mini" {
		t.Fatalf("re-register moved the host: %v", again)
	}

	// Switching off and on keeps the address too.
	if w := meshDo(r, "POST", "/api/mesh/leave", "u1", map[string]string{"node_id": "n1"}); w.Code != 200 {
		t.Fatalf("leave: %d", w.Code)
	}
	back := register(t, r, "u1", "n1", "x", randKey(t))
	if back["ip4"] != "10.77.0.1" {
		t.Fatalf("came back elsewhere: %v", back)
	}
}

func TestMeshRegisterRefusesOtherAccountsAndBadInput(t *testing.T) {
	r, db, _ := newMeshRouter(t)
	meshNode(t, db, "n1", "u1", "x")
	meshNode(t, db, "n2", "u1", "x")

	cases := []struct {
		user string
		body map[string]any
		want int
	}{
		{"u2", map[string]any{"node_id": "n1", "wg_key": randKey(t), "disco_key": randKey(t)}, 403},
		{"u1", map[string]any{"node_id": "nope", "wg_key": randKey(t), "disco_key": randKey(t)}, 404},
		{"u1", map[string]any{"node_id": "n1", "wg_key": "short", "disco_key": randKey(t)}, 400},
		{"u1", map[string]any{"node_id": "n1", "wg_key": randKey(t), "disco_key": randKey(t), "ssh_host_key": "rm -rf /"}, 400},
		{"", map[string]any{"node_id": "n1", "wg_key": randKey(t), "disco_key": randKey(t)}, 400},
	}
	for i, tc := range cases {
		if w := meshDo(r, "POST", "/api/mesh/register", tc.user, tc.body); w.Code != tc.want {
			t.Errorf("case %d: got %d want %d (%s)", i, w.Code, tc.want, w.Body.String())
		}
	}

	key := randKey(t)
	register(t, r, "u1", "n1", "a", key)
	w := meshDo(r, "POST", "/api/mesh/register", "u1", map[string]any{"node_id": "n2", "wg_key": key, "disco_key": randKey(t)})
	if w.Code != http.StatusConflict {
		t.Fatalf("a second host with the same key: %d", w.Code)
	}
}

func TestMeshMapListsOnlyTheAccountAndWaitsForChanges(t *testing.T) {
	r, db, _ := newMeshRouter(t)
	meshNode(t, db, "n1", "u1", "x")
	meshNode(t, db, "n2", "u1", "x")
	meshNode(t, db, "n3", "u2", "x")
	register(t, r, "u1", "n1", "mac", randKey(t))
	register(t, r, "u2", "n3", "theirs", randKey(t))

	var mp struct {
		Version string `json:"version"`
		Self    struct {
			Name      string   `json:"name"`
			Endpoints []string `json:"endpoints"`
			Ports     []int    `json:"ports"`
		} `json:"self"`
		Peers []struct {
			Name   string `json:"name"`
			Online bool   `json:"online"`
		} `json:"peers"`
	}
	w := meshDo(r, "GET", "/api/mesh/map?node_id=n1", "u1", nil)
	_ = json.Unmarshal(w.Body.Bytes(), &mp)
	if mp.Self.Name != "mac" || len(mp.Peers) != 0 {
		t.Fatalf("map: %s", w.Body.String())
	}
	if strings.Join(mp.Self.Endpoints, ",") != "192.168.1.20:41641,203.0.113.9:41641" || len(mp.Self.Ports) != 2 {
		t.Fatalf("bad endpoints or ports kept: %+v", mp.Self)
	}
	if w := meshDo(r, "GET", "/api/mesh/map?node_id=n3", "u1", nil); w.Code != http.StatusForbidden {
		t.Fatalf("another account's node: %d", w.Code)
	}

	// Nothing changes: the poll times out with 204.
	if w := meshDo(r, "GET", "/api/mesh/map?node_id=n1&wait_ms=50&since="+mp.Version, "u1", nil); w.Code != http.StatusNoContent {
		t.Fatalf("idle poll: %d", w.Code)
	}

	// A second host joining wakes the poll.
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- meshDo(r, "GET", "/api/mesh/map?node_id=n1&wait_ms=5000&since="+mp.Version, "u1", nil) }()
	time.Sleep(50 * time.Millisecond)
	register(t, r, "u1", "n2", "win", randKey(t))
	select {
	case w := <-done:
		_ = json.Unmarshal(w.Body.Bytes(), &mp)
		if w.Code != 200 || len(mp.Peers) != 1 || mp.Peers[0].Name != "win" {
			t.Fatalf("woken map: %d %s", w.Code, w.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("poll was not woken by the change")
	}

	// A deleted node drops out even though its mesh row stays.
	if err := db.DeleteNode("n2"); err != nil {
		t.Fatal(err)
	}
	w = meshDo(r, "GET", "/api/mesh/hosts", "u1", nil)
	if strings.Contains(w.Body.String(), `"win"`) || !strings.Contains(w.Body.String(), `"mac"`) {
		t.Fatalf("hosts after delete: %s", w.Body.String())
	}
}

func TestMeshRelayCarriesFramesBetweenHostsOfOneAccountOnly(t *testing.T) {
	r, db, _ := newMeshRouter(t)
	srv := httptest.NewServer(r)
	defer srv.Close()
	meshNode(t, db, "n1", "u1", "x")
	meshNode(t, db, "n2", "u1", "x")
	meshNode(t, db, "n3", "u2", "x")
	k1, k2, k3 := randKey(t), randKey(t), randKey(t)
	register(t, r, "u1", "n1", "a", k1)
	register(t, r, "u1", "n2", "b", k2)
	// The other account registers u1's key 2 as its own: it must not
	// receive what is meant for u1's host.
	register(t, r, "u2", "n3", "c", k2)
	_ = k3

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dial := func(user, node string) *websocket.Conn {
		h := http.Header{}
		h.Set("X-User", user)
		c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/mesh/relay?node_id="+node,
			&websocket.DialOptions{HTTPHeader: h})
		if err != nil {
			t.Fatalf("dial %s: %v", node, err)
		}
		return c
	}
	c1, c2, c3 := dial("u1", "n1"), dial("u1", "n2"), dial("u2", "n3")
	defer c1.CloseNow()
	defer c2.CloseNow()
	defer c3.CloseNow()

	// Both of u1's hosts show as online.
	w := meshDo(r, "GET", "/api/mesh/hosts", "u1", nil)
	if strings.Count(w.Body.String(), `"online":true`) != 2 {
		t.Fatalf("online: %s", w.Body.String())
	}

	key := func(s string) []byte { b, _ := base64.StdEncoding.DecodeString(s); return b }
	frame := append(append([]byte{RelayFramePacket}, key(k2)...), []byte("ciphertext")...)
	if err := c1.Write(ctx, websocket.MessageBinary, frame); err != nil {
		t.Fatal(err)
	}
	_, got, err := c2.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != RelayFramePacket || !bytes.Equal(got[1:33], key(k1)) || string(got[33:]) != "ciphertext" {
		t.Fatalf("delivered frame: %q", got)
	}

	rctx, rcancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer rcancel()
	if _, msg, err := c3.Read(rctx); err == nil {
		t.Fatalf("another account received %q", msg)
	}
}

func TestMeshJoinHandsALoginToAnApprovedServerOnce(t *testing.T) {
	r, db, _ := newMeshRouter(t)
	if err := db.CreateUser(&database.User{ID: "u1", Phone: "13800000000", NetworkUser: "pb_u1"}); err != nil {
		t.Fatal(err)
	}

	start := func() (code, poll string) {
		w := meshDo(r, "POST", "/api/mesh/join", "", map[string]string{"hostname": "aixinjiao", "os": "linux"})
		var out struct{ Code, Poll string }
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != 200 || len(out.Code) != 9 || len(out.Poll) != 64 {
			t.Fatalf("join: %d %s", w.Code, w.Body.String())
		}
		return out.Code, out.Poll
	}
	code, poll := start()

	if w := meshDo(r, "GET", "/api/mesh/join/poll?wait_ms=10&poll="+poll, "", nil); w.Code != http.StatusNoContent {
		t.Fatalf("pending poll: %d", w.Code)
	}
	// The phone may type it lower-case and without the dash.
	w := meshDo(r, "GET", "/api/mesh/join/lookup?code="+strings.ToLower(strings.ReplaceAll(code, "-", "")), "u1", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "aixinjiao") {
		t.Fatalf("lookup: %d %s", w.Code, w.Body.String())
	}
	if w := meshDo(r, "POST", "/api/mesh/join/approve", "u1", map[string]any{"code": code, "approve": true}); w.Code != 200 {
		t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	w = meshDo(r, "GET", "/api/mesh/join/poll?poll="+poll, "", nil)
	var login struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &login)
	if w.Code != 200 || login.AccessToken == "" || login.RefreshToken == "" {
		t.Fatalf("approved poll: %d %s", w.Code, w.Body.String())
	}
	claims, err := ValidateAccessToken("test-secret", login.AccessToken)
	if err != nil || claims.UserID != "u1" {
		t.Fatalf("token: %v %+v", err, claims)
	}
	if w := meshDo(r, "GET", "/api/mesh/join/poll?wait_ms=10&poll="+poll, "", nil); w.Code != http.StatusGone {
		t.Fatalf("second collection: %d", w.Code)
	}

	// A declined join ends with 410, and an unknown code is not found.
	code2, poll2 := start()
	meshDo(r, "POST", "/api/mesh/join/approve", "u1", map[string]any{"code": code2, "approve": false})
	if w := meshDo(r, "GET", "/api/mesh/join/poll?wait_ms=10&poll="+poll2, "", nil); w.Code != http.StatusGone {
		t.Fatalf("declined poll: %d", w.Code)
	}
	if w := meshDo(r, "POST", "/api/mesh/join/approve", "u1", map[string]any{"code": "AAAA-AAAA", "approve": true}); w.Code != 404 {
		t.Fatalf("unknown code: %d", w.Code)
	}
}

func TestMeshOnePrimaryPerAccount(t *testing.T) {
	r, db, _ := newMeshRouter(t)
	meshNode(t, db, "mac", "u1", "x")
	meshNode(t, db, "win", "u1", "x")
	meshNode(t, db, "other", "u2", "x")
	register(t, r, "u1", "mac", "mac", randKey(t))
	register(t, r, "u1", "win", "win", randKey(t))
	register(t, r, "u2", "other", "other", randKey(t))

	roles := func() map[string]string {
		w := meshDo(r, "GET", "/api/mesh/hosts", "u1", nil)
		var out struct {
			Hosts []struct{ Name, Role string } `json:"hosts"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		m := map[string]string{}
		for _, h := range out.Hosts {
			m[h.Name] = h.Role
		}
		return m
	}
	if got := roles(); got["mac"] != "secondary" || got["win"] != "secondary" {
		t.Fatalf("before any choice: %v", got)
	}
	if w := meshDo(r, "POST", "/api/mesh/primary", "u1", map[string]string{"node_id": "mac"}); w.Code != 200 {
		t.Fatalf("set: %d %s", w.Code, w.Body.String())
	}
	if got := roles(); got["mac"] != "primary" || got["win"] != "secondary" {
		t.Fatalf("mac primary: %v", got)
	}
	meshDo(r, "POST", "/api/mesh/primary", "u1", map[string]string{"node_id": "win"})
	if got := roles(); got["mac"] != "secondary" || got["win"] != "primary" {
		t.Fatalf("moved to win: %v", got)
	}
	// Another account's host cannot be made this account's primary.
	if w := meshDo(r, "POST", "/api/mesh/primary", "u1", map[string]string{"node_id": "other"}); w.Code != http.StatusNotFound {
		t.Fatalf("foreign host: %d", w.Code)
	}
	// The map tells each host its own role too.
	w := meshDo(r, "GET", "/api/mesh/map?node_id=mac", "u1", nil)
	if !strings.Contains(w.Body.String(), `"role":"secondary"`) || !strings.Contains(w.Body.String(), `"role":"primary"`) {
		t.Fatalf("map: %s", w.Body.String())
	}
}
