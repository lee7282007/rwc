package mesh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// Control talks to the registry's /api/mesh endpoints.
type Control struct {
	BaseURL string        // e.g. https://registry.example.com
	AppKey  string        // X-App-Key
	Token   func() string // the account's access token
	HTTP    *http.Client
}

// ErrUnauthorized: the registry did not accept the account's login.
var ErrUnauthorized = errors.New("registry refused the account login")

// RegisterRequest is what a host tells the registry about itself.
type RegisterRequest struct {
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

// Self is this host's place in the network.
type Self struct {
	NodeID  string `json:"node_id"`
	Name    string `json:"name"`
	IP4     string `json:"ip4"`
	IP6     string `json:"ip6"`
	Prefix4 string `json:"prefix4"`
	Prefix6 string `json:"prefix6"`
}

// Peer is another host of the account, as the network map describes it.
type Peer struct {
	NodeID     string   `json:"node_id"`
	Name       string   `json:"name"`
	IP4        string   `json:"ip4"`
	IP6        string   `json:"ip6"`
	WGKey      string   `json:"wg_key"`
	DiscoKey   string   `json:"disco_key"`
	OS         string   `json:"os"`
	Endpoints  []string `json:"endpoints"`
	SSHHostKey string   `json:"ssh_host_key"`
	SSH        bool     `json:"ssh"`
	Ports      []int    `json:"ports"`
	Online     bool     `json:"online"`
	Role       string   `json:"role"` // primary (主节点) or secondary (子节点)
}

// NetMap is the account's network as the registry last described it.
type NetMap struct {
	Version string `json:"version"`
	Self    *Peer  `json:"self"`
	Peers   []Peer `json:"peers"`
	Prefix4 string `json:"prefix4"`
	Prefix6 string `json:"prefix6"`
}

func (c *Control) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Control) do(ctx context.Context, method, path string, body any, out any) (int, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, rd)
	if err != nil {
		return 0, err
	}
	c.headers(req.Header)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return resp.StatusCode, ErrUnauthorized
	case resp.StatusCode == http.StatusNoContent:
		return resp.StatusCode, nil
	case resp.StatusCode >= 300:
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = strings.TrimSpace(string(data))
		}
		return resp.StatusCode, fmt.Errorf("registry %s %s: %d %s", method, path, resp.StatusCode, e.Error)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("registry %s %s: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

func (c *Control) headers(h http.Header) {
	h.Set("X-App-Key", c.AppKey)
	if c.Token != nil {
		if t := c.Token(); t != "" {
			h.Set("Authorization", "Bearer "+t)
		}
	}
}

// Register switches this host on in the network (or refreshes it).
func (c *Control) Register(ctx context.Context, req RegisterRequest) (*Self, error) {
	var self Self
	if _, err := c.do(ctx, "POST", "/api/mesh/register", req, &self); err != nil {
		return nil, err
	}
	return &self, nil
}

// Leave switches this host off; it keeps its address.
func (c *Control) Leave(ctx context.Context, nodeID string) error {
	_, err := c.do(ctx, "POST", "/api/mesh/leave", map[string]string{"node_id": nodeID}, nil)
	return err
}

// Map fetches the network map. With since set it waits for a change and
// returns nil, nil when none came.
func (c *Control) Map(ctx context.Context, nodeID, since string, wait time.Duration) (*NetMap, error) {
	q := url.Values{"node_id": {nodeID}}
	if since != "" {
		q.Set("since", since)
		q.Set("wait_ms", strconv.Itoa(int(wait/time.Millisecond)))
	}
	var nm NetMap
	code, err := c.do(ctx, "GET", "/api/mesh/map?"+q.Encode(), nil, &nm)
	if err != nil || code == http.StatusNoContent {
		return nil, err
	}
	return &nm, nil
}

// DialRelay opens the relay connection.
func (c *Control) DialRelay(ctx context.Context, nodeID string) (*websocket.Conn, error) {
	u := strings.TrimRight(c.BaseURL, "/") + "/api/mesh/relay?node_id=" + url.QueryEscape(nodeID)
	h := http.Header{}
	c.headers(h)
	conn, resp, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: h, HTTPClient: c.HTTP})
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return nil, ErrUnauthorized
		}
		return nil, err
	}
	conn.SetReadLimit(relayHeader + relayMaxPayload)
	return conn, nil
}

// JoinTicket is what a server with no desktop gets when it asks to join:
// the code its owner types into the phone, and its own secret to wait with.
type JoinTicket struct {
	Code      string `json:"code"`
	Poll      string `json:"poll"`
	ExpiresIn int    `json:"expires_in"`
}

// JoinLogin is the account login a server receives once approved.
type JoinLogin struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	User         struct {
		ID string `json:"id"`
	} `json:"user"`
}

// ErrJoinGone: the code expired or the owner declined.
var ErrJoinGone = errors.New("加入请求已过期或被拒绝")

// Join asks to join an account's network (no login needed).
func (c *Control) Join(ctx context.Context, hostname, osName string) (*JoinTicket, error) {
	var t JoinTicket
	if _, err := c.do(ctx, "POST", "/api/mesh/join", map[string]string{"hostname": hostname, "os": osName}, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// WaitJoin waits (up to wait) for the owner to approve; nil, nil means
// not yet.
func (c *Control) WaitJoin(ctx context.Context, poll string, wait time.Duration) (*JoinLogin, error) {
	q := url.Values{"poll": {poll}, "wait_ms": {strconv.Itoa(int(wait / time.Millisecond))}}
	var l JoinLogin
	code, err := c.do(ctx, "GET", "/api/mesh/join/poll?"+q.Encode(), nil, &l)
	if code == http.StatusGone {
		return nil, ErrJoinGone
	}
	if err != nil || code == http.StatusNoContent {
		return nil, err
	}
	return &l, nil
}

// SetPrimary makes a host of the account its 主节点.
func (c *Control) SetPrimary(ctx context.Context, nodeID string) error {
	_, err := c.do(ctx, "POST", "/api/mesh/primary", map[string]string{"node_id": nodeID}, nil)
	return err
}

// JoinRequest is a server waiting to join, as the owner sees it before
// approving.
type JoinRequest struct {
	Code     string `json:"code"`
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
	IP       string `json:"ip"`
}

// ErrNoSuchJoin: the code is wrong or expired.
var ErrNoSuchJoin = errors.New("没有这个代码，或者已经过期（代码 10 分钟内有效）")

// LookupJoin shows which machine is asking with this code (account login).
func (c *Control) LookupJoin(ctx context.Context, code string) (*JoinRequest, error) {
	var j JoinRequest
	status, err := c.do(ctx, "GET", "/api/mesh/join/lookup?"+url.Values{"code": {code}}.Encode(), nil, &j)
	if status == http.StatusNotFound {
		return nil, ErrNoSuchJoin
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

// AnswerJoin approves or declines it; approving gives the server a login
// of this account.
func (c *Control) AnswerJoin(ctx context.Context, code string, approve bool) error {
	status, err := c.do(ctx, "POST", "/api/mesh/join/approve", map[string]any{"code": code, "approve": approve}, nil)
	if status == http.StatusNotFound {
		return ErrNoSuchJoin
	}
	return err
}

// STUNHost is the registry's host name; its STUN server answers on 3478.
func (c *Control) STUNHost() string {
	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}
