package remote

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/meshhosts"
)

// fakePeers answers for every host from one test server and records who
// was asked for what.
func fakePeers(t *testing.T, hosts []meshhosts.Host, handler http.HandlerFunc) (RustDeskPeers, *[]string) {
	t.Helper()
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, `{"error":"no token"}`, http.StatusUnauthorized)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return RustDeskPeers{
		Dial: func(ctx context.Context, host string, port int) (net.Conn, error) {
			asked = append(asked, host)
			return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(srv.URL, "http://"))
		},
		Hosts: func() []meshhosts.Host { return hosts },
		Token: func() string { return "tok" },
	}, &asked
}

func TestRustDeskPasswordComesFromThatHost(t *testing.T) {
	hosts := []meshhosts.Host{
		{Name: "mac.pb", Online: true, Self: true, Port: 18081},
		{Name: "win.pb", Online: true, Port: 18081},
	}
	peers, asked := fakePeers(t, hosts, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/mesh/rustdesk/password" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"password":"s3cret"}`)
	})
	pw, err := peers.password(context.Background(), "win")
	if err != nil || pw != "s3cret" {
		t.Fatalf("got %q %v", pw, err)
	}
	if len(*asked) != 1 || (*asked)[0] != "win.pb" {
		t.Fatalf("asked %v", *asked)
	}
}

func TestRustDeskPasswordSaysWhyNot(t *testing.T) {
	hosts := []meshhosts.Host{{Name: "win.pb", Online: true, Port: 18081}}
	peers, _ := fakePeers(t, hosts, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":"那台电脑没有允许远程桌面"}`)
	})
	if _, err := peers.password(context.Background(), "win.pb"); err == nil || !strings.Contains(err.Error(), "没有允许") {
		t.Fatalf("got %v", err)
	}
}

func TestRustDeskPackageFromThePrimaryFirst(t *testing.T) {
	hosts := []meshhosts.Host{
		{Name: "me.pb", Online: true, Self: true},
		{Name: "off.pb", Online: false, Role: "primary"},
		{Name: "nas.pb", Online: true, Role: "secondary"},
		{Name: "mac.pb", Online: true, Role: "primary"},
	}
	peers, asked := fakePeers(t, hosts, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/mesh/rustdesk/package/rustdesk-1.5.3-x86_64.exe" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, "installer bytes")
	})
	r, err := peers.fetch(context.Background(), "rustdesk-1.5.3-x86_64.exe")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	if string(b) != "installer bytes" {
		t.Fatalf("got %q", b)
	}
	if len(*asked) != 1 || (*asked)[0] != "mac.pb" {
		t.Fatalf("asked %v, want the online 主节点 first", *asked)
	}
}
