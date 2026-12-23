package api

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/plugin"
)

func TestMCPRelayedHeaderMatchesMCP(t *testing.T) {
	if MCPRelayedHeader != mcp.RelayedHeader {
		t.Fatalf("api %q != mcp %q", MCPRelayedHeader, mcp.RelayedHeader)
	}
}

func TestGrantedMCPPerms(t *testing.T) {
	got := grantedMCPPerms(" wechat.read,admin.all,memo.write,wechat.read")
	if strings.Join(got, ",") != "wechat.read,memo.write" {
		t.Fatalf("got %v", got)
	}
	if len(grantedMCPPerms("")) != 0 {
		t.Fatal("empty header must grant nothing")
	}
}

func hostsOf(hs ...meshhosts.Host) func() []meshhosts.Host {
	return func() []meshhosts.Host { return hs }
}

func TestMCPForwarderAnswersHereWithoutOtherPrimary(t *testing.T) {
	for name, hosts := range map[string]func() []meshhosts.Host{
		"no mesh":         hostsOf(),
		"no primary":      hostsOf(meshhosts.Host{Name: "a.pb", Role: "secondary", Online: true, Port: 1}),
		"self is primary": hostsOf(meshhosts.Host{Name: "me.pb", Role: "primary", Self: true, Online: true, Port: 1}),
	} {
		fw := mcpForwarder(hosts, http.DefaultClient, func() string { return "t" })
		_, handled, err := fw(context.Background(), []byte(`{}`), []string{"wechat.read"})
		if handled || err != nil {
			t.Errorf("%s: handled %v err %v", name, handled, err)
		}
	}
}

func TestMCPForwarderPrimaryOffline(t *testing.T) {
	fw := mcpForwarder(hostsOf(meshhosts.Host{Name: "mac.pb", Role: "primary", Online: false, Port: 18081}),
		http.DefaultClient, func() string { return "t" })
	_, handled, err := fw(context.Background(), []byte(`{}`), nil)
	if !handled || !errors.Is(err, ErrMCPPrimaryOffline) {
		t.Fatalf("handled %v err %v", handled, err)
	}
}

func TestMCPForwarderSendsToPrimary(t *testing.T) {
	var gotAuth, gotPerms, gotBody, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPerms, gotPath = r.Header.Get("Authorization"), r.Header.Get(mcpPermsHeader), r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":7,"result":{}}`))
	}))
	defer srv.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	p, _ := strconv.Atoi(port)
	fw := mcpForwarder(hostsOf(meshhosts.Host{Name: host, Role: "primary", Online: true, Port: p}),
		srv.Client(), func() string { return "owner-token" })
	out, handled, err := fw(context.Background(), []byte(`{"id":7}`), []string{"memo.read", "wechat.read"})
	if err != nil || !handled {
		t.Fatalf("handled %v err %v", handled, err)
	}
	if string(out) != `{"jsonrpc":"2.0","id":7,"result":{}}` || gotBody != `{"id":7}` {
		t.Fatalf("out %s body %s", out, gotBody)
	}
	if gotPath != "/api/agents/mcp" || gotAuth != "Bearer owner-token" || gotPerms != "memo.read,wechat.read" {
		t.Fatalf("path %q auth %q perms %q", gotPath, gotAuth, gotPerms)
	}
}

func TestMCPForwarderRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"需要先登录"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	p, _ := strconv.Atoi(port)
	fw := mcpForwarder(hostsOf(meshhosts.Host{Name: host, Role: "primary", Online: true, Port: p}),
		srv.Client(), func() string { return "" })
	_, handled, err := fw(context.Background(), []byte(`{}`), nil)
	if !handled || err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("handled %v err %v", handled, err)
	}
}

func TestMCPRelayRunsOnOwnMCPWithAskedPerms(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{PairingSecret: "pair", UserID: "owner-1"}
	var claims plugin.TokenClaims
	var relayed, body string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		c, err := plugin.Verify(tok, "pair:plugin")
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		claims, relayed = *c, r.Header.Get(MCPRelayedHeader)
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
	}))
	defer fake.Close()
	old := mcpLocalURL
	mcpLocalURL = func() string { return fake.URL + "/mcp" }
	defer func() { mcpLocalURL = old }()

	h := &AgentsHandler{cfg: cfg}
	r := gin.New()
	r.POST("/mcp", h.MCPRelay)
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set(mcpPermsHeader, "wechat.read,root.everything")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("code %d body %s", rec.Code, rec.Body.String())
	}
	if claims.UserID != "owner-1" || claims.PluginID != "wechat.mcp" || strings.Join(claims.Permissions, ",") != "wechat.read" {
		t.Fatalf("token claims %+v", claims)
	}
	if relayed != "1" || !strings.Contains(body, "tools/list") {
		t.Fatalf("relayed %q body %q", relayed, body)
	}

	// No permission asked for: nothing is run.
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("no perms: code %d", rec.Code)
	}
}
