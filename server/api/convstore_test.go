package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/model"
)

func storeEv(seq int64, text string) model.AgentEvent {
	d, _ := json.Marshal(map[string]string{"text": text})
	return model.AgentEvent{Seq: seq, Kind: "user", Data: d, At: time.Now()}
}

func TestTheConversationStoreKeepsEachEntryOnce(t *testing.T) {
	s := &convStore{dir: t.TempDir()}
	th := model.AgentThread{ID: "t_abc123", Title: "改菜单", Cwd: "/p/zc", LastSeq: 2, UpdatedAt: time.Now()}
	sess := "{\"type\":\"user\"}\n"
	ack, err := s.put(storePush{Host: "linux-desktop.pb", Project: "zhongcan", Thread: th,
		Events: []model.AgentEvent{storeEv(2, "二"), storeEv(1, "一")}, Session: &sess, SessionMtime: 42})
	if err != nil || ack.Seq != 2 || ack.SessionMtime != 42 {
		t.Fatalf("put: %+v %v", ack, err)
	}
	// The same entries again, and one new: only the new one is added.
	th.LastSeq, th.Title = 3, "改菜单和首页"
	if _, err := s.put(storePush{Host: "linux-desktop.pb", Thread: th,
		Events: []model.AgentEvent{storeEv(1, "一"), storeEv(2, "二"), storeEv(3, "三")}}); err != nil {
		t.Fatal(err)
	}
	v, meta, err := s.view("linux-desktop.pb", "t_abc123", 0)
	if err != nil || len(v.Events) != 3 || v.Events[2].Seq != 3 {
		t.Fatalf("view: %v %+v", err, v)
	}
	if meta.Project != "zhongcan" || v.Thread.Title != "改菜单和首页" {
		t.Fatalf("meta %+v", meta)
	}
	if v2, _, _ := s.view("linux-desktop.pb", "t_abc123", 2); len(v2.Events) != 1 {
		t.Fatalf("after 2: %d entries", len(v2.Events))
	}
	if got, _ := s.session("linux-desktop.pb", "t_abc123"); string(got) != sess {
		t.Fatalf("session %q", got)
	}

	acks, err := s.acks("linux-desktop.pb")
	if err != nil || acks["t_abc123"].Seq != 3 {
		t.Fatalf("acks %+v %v", acks, err)
	}
	if err := s.markMoved("linux-desktop.pb", "t_abc123", "mac.pb/t_new"); err != nil {
		t.Fatal(err)
	}
	acks, _ = s.acks("linux-desktop.pb")
	if acks["t_abc123"].MovedTo != "mac.pb/t_new" {
		t.Fatalf("moved %+v", acks)
	}
	all, _ := s.list()
	if len(all) != 1 || !all[0].Thread.Archived || all[0].Host != "linux-desktop.pb" {
		t.Fatalf("list %+v", all)
	}
	// Names that would walk out of the store are refused.
	if _, err := s.put(storePush{Host: "../x", Thread: th}); err == nil {
		t.Fatal("a host name with .. was taken")
	}
	if _, _, err := s.view("linux-desktop.pb", "../t_abc123", 0); err == nil {
		t.Fatal("an id with .. was read")
	}
}

func TestAHostPushesItsConversationsToThePrimary(t *testing.T) {
	_, m := newAgentsNode(t, "owner-1")
	h := &AgentsHandler{m: m, cfg: &config.Config{UserID: "owner-1", DataDir: t.TempDir()}}
	old := storeTarget
	storeTarget = func(*AgentsHandler) (string, bool, string, bool) { return "", true, "mac.pb", true }
	t.Cleanup(func() { storeTarget = old })

	th, err := m.Create(agents.CreateRequest{CommandID: "c1", Cwd: t.TempDir(), Text: "把菜单改好"})
	if err != nil {
		t.Fatal(err)
	}
	p := &storePusher{h: h, m: m, sent: map[string]string{}}
	ctx := context.Background()
	if err := p.pushAll(ctx); err != nil {
		t.Fatal(err)
	}
	st := h.conversationStore()
	v, _, err := st.view("mac.pb", th.ID, 0)
	if err != nil || len(v.Events) == 0 || v.Events[0].Kind != "user" {
		t.Fatalf("stored %v %+v", err, v)
	}
	first := len(v.Events)

	// Nothing new: nothing is sent again, nothing is doubled.
	if err := p.pushAll(ctx); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := st.view("mac.pb", th.ID, 0); len(v.Events) != first {
		t.Fatalf("entries doubled: %d → %d", first, len(v.Events))
	}

	// A rename changes no entry and still goes.
	if _, err := m.Rename(th.ID, "改菜单"); err != nil {
		t.Fatal(err)
	}
	if err := p.pushAll(ctx); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := st.view("mac.pb", th.ID, 0); v.Thread.Title != "改菜单" {
		t.Fatalf("title %q", v.Thread.Title)
	}

	// It went on elsewhere from the 主节点's copy while this host was away:
	// this host files its own copy away when it is back.
	if err := st.markMoved("mac.pb", th.ID, "win.pb/t_there"); err != nil {
		t.Fatal(err)
	}
	p.acked = nil
	if err := p.pushAll(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := m.Thread(th.ID)
	if err != nil || !got.Archived {
		t.Fatalf("the copy left behind is not archived: %+v %v", got, err)
	}
}
