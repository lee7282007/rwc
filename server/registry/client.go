package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const appKey = "change-me-app-key"

// AppKey is the X-App-Key every client sends; 主机互联 talks to the
// registry with its own client and needs it too.
func AppKey() string { return appKey }

type Client struct {
	baseURL     string
	http        *http.Client
	accessToken string
}

type DiscoverNode struct {
	NodeID      string `json:"node_id"`
	InstanceID  string `json:"instance_id"`
	NodeType    string `json:"node_type"`
	NodeName    string `json:"node_name"`
	Platform    string `json:"platform"`
	NodeAddress string `json:"node_address"`
	ServicePort int    `json:"service_port,omitempty"`
}

type AuthResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	User         struct {
		ID          string `json:"id"`
		Email       string `json:"email"`
		Phone       string `json:"phone"`
		Nickname    string `json:"nickname"`
		NetworkUser string `json:"network_user"`
	} `json:"user"`
}

type MeResponse struct {
	ID          string `json:"id"`
	NetworkUser string `json:"network_user"`
	Email       string `json:"email"`
	Phone       string `json:"phone"`
}

func NewClient(baseURL string) *Client {
	return &Client{
		baseURL: baseURL,
		http:    &http.Client{Timeout: 15 * time.Second},
	}
}

// NewClientWithProxy creates a registry client that routes HTTP through
// the given proxy URL (e.g. "http://127.0.0.1:7892"). If proxyURL is
// empty, behaves the same as NewClient (direct connection).
func NewClientWithProxy(baseURL, proxyURL string) *Client {
	if proxyURL == "" {
		return NewClient(baseURL)
	}
	pu, err := url.Parse(proxyURL)
	if err != nil {
		return NewClient(baseURL)
	}
	return &Client{
		baseURL: baseURL,
		http: &http.Client{
			Timeout:   15 * time.Second,
			Transport: &http.Transport{Proxy: http.ProxyURL(pu)},
		},
	}
}

// SetAccessToken sets the JWT access token for authenticated requests.
func (c *Client) SetAccessToken(token string) {
	c.accessToken = token
}

// Login authenticates with email+password and returns tokens.
func (c *Client) Login(email, password string) (*AuthResponse, error) {
	body := map[string]string{
		"email":    email,
		"password": password,
	}
	resp, err := c.postPublic("/api/auth/login", body)
	if err != nil {
		return nil, err
	}
	var result AuthResponse
	if err := json.Unmarshal(resp, &result); err != nil {
		return nil, fmt.Errorf("parse login response: %w", err)
	}
	return &result, nil
}

// SendCode asks the registry to text a login code to phone.
func (c *Client) SendCode(phone string) error {
	_, err := c.postPublic("/api/auth/send-code", map[string]string{"phone": phone})
	return err
}

// LoginPhone signs in with a phone number and the texted code. device
// names the login in the account's list of signed-in devices.
func (c *Client) LoginPhone(phone, code, device string) (*AuthResponse, error) {
	resp, err := c.postPublic("/api/auth/login", map[string]string{"phone": phone, "code": code, "device": device})
	if err != nil {
		return nil, err
	}
	var result AuthResponse
	if err := json.Unmarshal(resp, &result); err != nil {
		return nil, fmt.Errorf("parse login response: %w", err)
	}
	return &result, nil
}

// RefreshTokens exchanges a refresh token for new access + refresh tokens.
func (c *Client) RefreshTokens(refreshToken string) (*AuthResponse, error) {
	body := map[string]string{
		"refresh_token": refreshToken,
	}
	resp, err := c.postPublic("/api/auth/refresh", body)
	if err != nil {
		return nil, err
	}
	var result AuthResponse
	if err := json.Unmarshal(resp, &result); err != nil {
		return nil, fmt.Errorf("parse refresh response: %w", err)
	}
	return &result, nil
}

func (c *Client) Enroll(nodeID, instanceID, nodeType, nodeName, platform, pairingSecret string, servicePort int, backupEnabled bool) error {
	body := map[string]interface{}{
		"node_id":        nodeID,
		"instance_id":    instanceID,
		"node_type":      nodeType,
		"node_name":      nodeName,
		"platform":       platform,
		"pairing_secret": pairingSecret,
		"service_port":   servicePort,
		"backup_enabled": backupEnabled,
	}

	_, err := c.post("/api/enroll", body)
	return err
}

// EnrollLegacy uses the legacy endpoint (no JWT required).
func (c *Client) EnrollLegacy(nodeID, instanceID, nodeType, nodeName, platform, pairingSecret string, servicePort int, backupEnabled bool) error {
	body := map[string]interface{}{
		"node_id":        nodeID,
		"instance_id":    instanceID,
		"node_type":      nodeType,
		"node_name":      nodeName,
		"platform":       platform,
		"pairing_secret": pairingSecret,
		"service_port":   servicePort,
		"backup_enabled": backupEnabled,
	}

	_, err := c.postPublic("/api/v0/enroll", body)
	return err
}

func (c *Client) ReportBackupEnabled(nodeID string, enabled bool) error {
	path := "/api/report-backup-enabled"
	if c.accessToken == "" {
		path = "/api/v0/report-backup-enabled"
	}
	_, err := c.postAuto(path, map[string]interface{}{
		"node_id": nodeID,
		"enabled": enabled,
	})
	return err
}

func (c *Client) ReportAddress(nodeID, nodeAddress string) error {
	path := "/api/report-ip"
	if c.accessToken == "" {
		path = "/api/v0/report-ip"
	}
	_, err := c.postAuto(path, map[string]string{
		"node_id":      nodeID,
		"node_address": nodeAddress,
	})
	return err
}

func (c *Client) Heartbeat(nodeID string) error {
	path := "/api/heartbeat"
	if c.accessToken == "" {
		path = "/api/v0/heartbeat"
	}
	_, err := c.postAuto(path, map[string]string{
		"node_id": nodeID,
	})
	return err
}

func (c *Client) Discover(instanceID, nodeID string) ([]DiscoverNode, error) {
	path := "/api/discover"
	if c.accessToken == "" {
		path = "/api/v0/discover"
	}
	req, err := http.NewRequest("GET", fmt.Sprintf("%s%s?instance_id=%s&node_id=%s", c.baseURL, path, instanceID, nodeID), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-App-Key", appKey)
	if c.accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.accessToken)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("registry unreachable: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry error %d: %s", resp.StatusCode, string(respBody))
	}

	var result struct {
		Nodes []DiscoverNode `json:"nodes"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, err
	}
	return result.Nodes, nil
}

// post sends an authenticated request (with JWT if available).
func (c *Client) post(path string, body interface{}) ([]byte, error) {
	data, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", c.baseURL+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-App-Key", appKey)
	if c.accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.accessToken)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("registry unreachable: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry error %d: %s", resp.StatusCode, string(respBody))
	}
	return respBody, nil
}

// postPublic sends a request without JWT (for auth endpoints).
func (c *Client) postPublic(path string, body interface{}) ([]byte, error) {
	data, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", c.baseURL+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-App-Key", appKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("registry unreachable: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry error %d: %s", resp.StatusCode, string(respBody))
	}
	return respBody, nil
}

// postAuto uses JWT-authenticated path if token is set, otherwise public path.
func (c *Client) postAuto(path string, body interface{}) ([]byte, error) {
	if c.accessToken != "" {
		return c.post(path, body)
	}
	return c.postPublic(path, body)
}

// GetMe calls /api/auth/me with the given Bearer token and returns the user identity.
// ErrUnauthorized means the registry positively rejected the credential, as
// distinct from the registry being unreachable. Only the latter may fall back
// to a cached verification.
var ErrUnauthorized = errors.New("unauthorized")

func (c *Client) GetMe(token string) (*MeResponse, error) {
	req, err := http.NewRequest("GET", c.baseURL+"/api/auth/me", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-App-Key", appKey)
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("registry unreachable: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		// A definite "no" from the registry, as opposed to not being able to
		// ask. Callers must never fall back to a cached answer for this.
		return nil, fmt.Errorf("%w: %s", ErrUnauthorized, string(respBody))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry error %d: %s", resp.StatusCode, string(respBody))
	}

	var result MeResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("parse me response: %w", err)
	}
	return &result, nil
}

// PollP2POffer long-polls the registry for a pending WebRTC offer
// addressed to this node. ok=false with nil error means "nothing yet".
func (c *Client) PollP2POffer(nodeID string) (sessionID, payload string, ok bool, err error) {
	reqURL := fmt.Sprintf("%s/api/p2p/node/poll?node_id=%s&wait_ms=10000",
		c.baseURL, url.QueryEscape(nodeID))
	req, err := http.NewRequest("GET", reqURL, nil)
	if err != nil {
		return "", "", false, err
	}
	req.Header.Set("X-App-Key", appKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return "", "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return "", "", false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", false, fmt.Errorf("p2p poll status %d", resp.StatusCode)
	}
	var out struct {
		SessionID string `json:"session_id"`
		Payload   string `json:"payload"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", "", false, err
	}
	return out.SessionID, out.Payload, true, nil
}

// SendP2PAnswer posts this node's answer for a signaling session.
func (c *Client) SendP2PAnswer(sessionID, payload string) error {
	data, _ := json.Marshal(map[string]string{
		"session_id": sessionID,
		"payload":    payload,
	})
	req, err := http.NewRequest("POST", c.baseURL+"/api/p2p/node/answer", bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-App-Key", appKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("p2p answer status %d", resp.StatusCode)
	}
	return nil
}

// RosterMember is one account of a node, as the registry has it. Phone is
// masked (138****1234).
type RosterMember struct {
	UserID   string `json:"user_id"`
	Role     string `json:"role"`
	Nickname string `json:"nickname"`
	Phone    string `json:"phone"`
}

// NodeRoster returns a node's users. Only the node's owner may ask. The
// registry serves it on its console routes, which take the access token as
// the pb_session cookie.
func (c *Client) NodeRoster(token, nodeID string) ([]RosterMember, error) {
	req, err := http.NewRequest("GET",
		c.baseURL+"/console/api/nodes/"+url.PathEscape(nodeID)+"/members", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-App-Key", appKey)
	req.AddCookie(&http.Cookie{Name: "pb_session", Value: token})

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("registry unreachable: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("registry unreachable: %w", err)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("%w: %s", ErrUnauthorized, string(body))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry error %d", resp.StatusCode)
	}
	var out struct {
		Members []RosterMember `json:"members"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("parse roster: %w", err)
	}
	return out.Members, nil
}

// UserNodeIDs returns the storage nodes a user's token grants access to.
//
// This is the same list the phone app sees, and the registry builds it from
// node_members — so it is the one place that knows whether an account is a
// member of a node, whether as its owner or because the owner shared it.
//
// Errors are worth distinguishing: ErrUnauthorized is the registry saying no,
// anything else is not being able to ask. Callers must not grant access on
// either, but only the second is worth retrying.
func (c *Client) UserNodeIDs(token string) (map[string]bool, error) {
	req, err := http.NewRequest("GET", c.baseURL+"/api/servers", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-App-Key", appKey)
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("registry unreachable: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("%w: %s", ErrUnauthorized, string(body))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry error %d: %s", resp.StatusCode, string(body))
	}

	var result struct {
		Servers []struct {
			NodeID string `json:"node_id"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse servers response: %w", err)
	}
	ids := make(map[string]bool, len(result.Servers))
	for _, s := range result.Servers {
		if s.NodeID != "" {
			ids[s.NodeID] = true
		}
	}
	return ids, nil
}
