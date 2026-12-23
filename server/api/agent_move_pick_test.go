package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/meshhosts"
)

func TestAMoveByHandGoesToThatHostOnly(t *testing.T) {
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	root := t.TempDir()
	here := filepath.Join(root, "zhongcan")
	if err := os.Mkdir(here, 0o755); err != nil {
		t.Fatal(err)
	}
	var low, high agents.TakeoverRequest
	lowHost := fakeHost(t, 0.2, "/l/zhongcan", &low)
	highHost := fakeHost(t, 0.7, "/h/zhongcan", &high)
	highHost.Name = "localhost" // the same server name as lowHost otherwise
	hosts := []meshhosts.Host{{Name: "mac.pb", Self: true}, lowHost, highHost}
	mv := &hostMover{
		h:      &AgentsHandler{cfg: &config.Config{ProjectsDir: root}},
		client: http.DefaultClient,
		token:  func() string { return "owner-token" },
		hosts:  func() []meshhosts.Host { return hosts },
	}
	host, _, err := mv.Move(context.Background(), agents.MoveRequest{
		Thread: "t1", Cwd: here, Session: "s-1", Transcript: []byte("{}\n"), Host: lowHost.Name,
	})
	if err != nil || host != lowHost.Name || low.Cwd != "/l/zhongcan" || high.Session != "" {
		t.Fatalf("moved to %q (%v): low %+v high %+v", host, err, low, high)
	}
	_, _, err = mv.Move(context.Background(), agents.MoveRequest{
		Thread: "t2", Cwd: here, Session: "s-2", Host: "nowhere.pb",
	})
	if err == nil || !strings.Contains(err.Error(), "主机互联里没有 nowhere.pb") {
		t.Fatalf("err %v", err)
	}
}
