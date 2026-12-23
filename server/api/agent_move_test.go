package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/meshhosts"
)

// fakeHost answers as another host's rwc would.
func fakeHost(t *testing.T, left float64, folder string, took *agents.TakeoverRequest) meshhosts.Host {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer owner-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/agents":
			json.NewEncoder(w).Encode(map[string]any{"host": agents.HostInfo{
				OperateEnabled: true, ProjectSync: true,
				Providers: []agents.ProviderInfo{{ID: agents.ProviderClaude, Available: true}},
				Quota:     &agents.Quota{Status: "allowed", Left: left},
			}})
		case "/api/agents/project-folders":
			json.NewEncoder(w).Encode(map[string]any{"folders": map[string]string{"zhongcan": folder}})
		case "/api/agents/takeover":
			json.NewDecoder(r.Body).Decode(took)
			json.NewEncoder(w).Encode(map[string]any{"id": "t_there"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	return meshhosts.Host{Name: u.Hostname(), Online: true, Port: port}
}

func TestAConversationMovesToTheHostWithTheMostQuotaLeft(t *testing.T) {
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	root := t.TempDir()
	here := filepath.Join(root, "zhongcan")
	if err := os.Mkdir(here, 0o755); err != nil {
		t.Fatal(err)
	}
	var spent, low, high agents.TakeoverRequest
	hosts := []meshhosts.Host{
		{Name: "mac.pb", Self: true},
		{Name: "away.pb", Online: false},
	}
	hosts = append(hosts, fakeHost(t, 0, "/s/zhongcan", &spent))
	hosts = append(hosts, fakeHost(t, 0.2, "/l/zhongcan", &low))
	hosts = append(hosts, fakeHost(t, 0.7, "/h/zhongcan", &high))
	mv := &hostMover{
		h:      &AgentsHandler{cfg: &config.Config{ProjectsDir: root}},
		client: http.DefaultClient,
		token:  func() string { return "owner-token" },
		hosts:  func() []meshhosts.Host { return hosts },
	}
	_, thread, err := mv.Move(context.Background(), agents.MoveRequest{
		Thread: "t1", Cwd: here, Session: "s-1", Transcript: []byte("{}\n"), Mode: "auto", Title: "改菜单",
	})
	if err != nil || thread != "t_there" {
		t.Fatalf("move: %v %q", err, thread)
	}
	if spent.Session != "" || low.Session != "" {
		t.Fatal("went to a host with less quota left")
	}
	if high.Cwd != "/h/zhongcan" || high.FromCwd != here || high.From != "mac.pb" || high.CommandID != "move:t1:s-1" || high.Transcript != "{}\n" {
		t.Fatalf("takeover %+v", high)
	}

	// Moving before the quota runs out skips hosts with too little left.
	var high2 agents.TakeoverRequest
	hosts2 := []meshhosts.Host{{Name: "mac.pb", Self: true},
		fakeHost(t, 0.2, "/l/zhongcan", &low), fakeHost(t, 0.7, "/h/zhongcan", &high2)}
	mv.hosts = func() []meshhosts.Host { return hosts2 }
	_, _, err = mv.Move(context.Background(), agents.MoveRequest{
		Thread: "t4", Cwd: here, Session: "s-4", Transcript: []byte("{}\n"), MinLeft: 0.25, Used: 92})
	if err != nil || high2.Used != 92 {
		t.Fatalf("low move: %v %+v", err, high2)
	}
	mv.hosts = func() []meshhosts.Host { return hosts2[:2] }
	_, _, err = mv.Move(context.Background(), agents.MoveRequest{
		Thread: "t5", Cwd: here, Session: "s-5", MinLeft: 0.25, Used: 92})
	if err == nil || !strings.Contains(err.Error(), "限额只剩 20%") {
		t.Fatalf("err %v", err)
	}
	mv.hosts = func() []meshhosts.Host { return hosts }

	// A folder that is no project's cannot move: no host has its files.
	_, _, err = mv.Move(context.Background(), agents.MoveRequest{Thread: "t2", Cwd: t.TempDir(), Session: "s-2"})
	if err == nil || !strings.Contains(err.Error(), "不在项目文件夹里") {
		t.Fatalf("err %v", err)
	}
	// With every host spent or away, it says why.
	mv.hosts = func() []meshhosts.Host { return hosts[:3] }
	_, _, err = mv.Move(context.Background(), agents.MoveRequest{Thread: "t3", Cwd: here, Session: "s-3"})
	if err == nil || !strings.Contains(err.Error(), "away.pb 不在线") || !strings.Contains(err.Error(), "限额也用完了") {
		t.Fatalf("err %v", err)
	}
}
