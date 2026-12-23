// Package meshhosts is the account's computers as 主机互联 sees them, and
// how to reach each one's rwc with the account login. It is part of
// the core: 调度助手, 远程桌面, project sync and the 项目 page all use it
// (rwc 核心与插件分层, step 3, 2026-11-18; it was in package dispatch).
package meshhosts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/mesh"
)

// DefaultServicePort is rwc's API port on a computer.
const DefaultServicePort = 18081

// Host is one computer or server of the account.
type Host struct {
	NodeID string `json:"node_id"`
	Name   string `json:"name"` // xxx.pb
	OS     string `json:"os"`
	Role   string `json:"role"` // primary or secondary
	Online bool   `json:"online"`
	Self   bool   `json:"self"`
	// Port is its rwc API, 0 when it runs none (a server with only
	// `mesh run`): nothing can be dispatched there yet.
	Port int `json:"port"`
}

// Hosts lists the account's hosts.
type Hosts interface {
	List() []Host
}

// Mesh reads them from 主机互联.
type Mesh struct{ SelfPort int }

func (h Mesh) List() []Host {
	g := mesh.Global()
	if g == nil {
		return nil
	}
	m := g.Mesh()
	if m == nil {
		return nil
	}
	st := m.Status()
	out := []Host{}
	if st.Name != "" {
		out = append(out, Host{NodeID: st.NodeID, Name: st.Name, OS: runtime.GOOS, Role: st.Role, Online: true, Self: true, Port: h.SelfPort})
	}
	ports := map[string][]int{}
	for _, p := range m.Peers() {
		ports[p.NodeID] = p.Ports
	}
	for _, p := range st.Peers {
		out = append(out, Host{NodeID: p.NodeID, Name: p.Name, OS: p.OS, Role: p.Role, Online: p.Online, Port: servicePort(ports[p.NodeID])})
	}
	return out
}

func servicePort(ports []int) int {
	for _, p := range ports {
		if p == DefaultServicePort {
			return p
		}
	}
	if len(ports) > 0 {
		return ports[0]
	}
	return 0
}

// ByNode is the host with that node id.
func ByNode(hosts []Host, nodeID string) (Host, bool) {
	for _, h := range hosts {
		if h.NodeID == nodeID {
			return h, true
		}
	}
	return Host{}, false
}

// FindHost matches what the model or the owner called a host: its full
// name, its name without .pb, or a part of it that only one host has.
func FindHost(hosts []Host, name string) (Host, error) {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.TrimSuffix(n, mesh.Suffix)
	if n == "" {
		return Host{}, errors.New("没说是哪台主机")
	}
	var partial []Host
	for _, h := range hosts {
		hn := strings.TrimSuffix(strings.ToLower(h.Name), mesh.Suffix)
		if hn == n || h.NodeID == name {
			return h, nil
		}
		if strings.Contains(hn, n) {
			partial = append(partial, h)
		}
	}
	if len(partial) == 1 {
		return partial[0], nil
	}
	names := make([]string, 0, len(hosts))
	for _, h := range hosts {
		names = append(names, h.Name)
	}
	if len(partial) > 1 {
		return Host{}, fmt.Errorf("「%s」能对上好几台主机，说清楚是哪台：%s", name, strings.Join(names, "、"))
	}
	return Host{}, fmt.Errorf("没有叫「%s」的主机，现在有：%s", name, strings.Join(names, "、"))
}

// Dial reaches a host of 主机互联.
func Dial(ctx context.Context, host string, port int) (net.Conn, error) {
	g := mesh.Global()
	if g == nil {
		return nil, mesh.ErrOff
	}
	return g.Dial(ctx, host, port)
}

// Transport dials "host:port" URLs through dial (Dial in the node, a test
// listener in tests).
func Transport(dial func(ctx context.Context, host string, port int) (net.Conn, error)) http.RoundTripper {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			host, ps, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			port, _ := strconv.Atoi(ps)
			return dial(ctx, host, port)
		},
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
	}
}

// BaseURL is h's rwc API.
func BaseURL(h Host) string {
	return "http://" + net.JoinHostPort(h.Name, strconv.Itoa(h.Port))
}

// Proxy forwards a request to path on h, so a host's own screens open
// through this node. The caller's credentials stay here; the host sees the
// account login (token), and its own phone-control switch applies.
func Proxy(h Host, path string, rt http.RoundTripper, token func() string) http.Handler {
	target, _ := url.Parse(BaseURL(h))
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.URL.Path = path
			r.Out.URL.RawPath = ""
			r.Out.Host = target.Host
			for _, k := range []string{"Authorization", "X-Local-Token", "X-Device-Token", "X-Device-ID", "Cookie"} {
				r.Out.Header.Del(k)
			}
			if t := token(); t != "" {
				r.Out.Header.Set("Authorization", "Bearer "+t)
			}
		},
		Transport:     rt,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "连不上 " + h.Name + "：" + err.Error(), "code": "offline"})
		},
	}
}
