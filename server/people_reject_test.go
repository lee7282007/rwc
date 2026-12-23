package main

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

func TestPeopleRejectLinkRouteRecordsNot(t *testing.T) {
	p := newPeopleHTTP(t)
	named := p.ok(t, peopleReq(http.MethodPut, "/people/"+p.keyA, `{"name":"测试妈妈"}`))
	mom, _ := named["key"].(string)
	got := p.ok(t, peopleReq(http.MethodPost, "/people/"+mom+"/reject-link", `{"kind":"wechat","ref":" `+p.momWxID+` "}`))
	if want := map[string]any{"key": mom, "summary": "不是：测试妈妈 ↔ 王秀兰（微信）"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("reject-link = %v, want %v", got, want)
	}
	rejects, err := p.users.PeopleLinkRejects("u1")
	if err != nil || len(rejects) != 1 || "p-"+rejects[0].PersonID != mom || rejects[0].Kind != "wechat" || rejects[0].Ref != p.momWxID {
		t.Fatalf("rejects = %+v, %v; want 测试妈妈 ↔ %s", rejects, err, p.momWxID)
	}
	if undo := p.ok(t, peopleReq(http.MethodPost, "/people/undo", `{}`)); undo["summary"] != "已撤销：不是：测试妈妈 ↔ 王秀兰（微信）" {
		t.Fatalf("undo = %v", undo)
	}
	if rejects, _ := p.users.PeopleLinkRejects("u1"); len(rejects) != 0 {
		t.Fatalf("rejects after undo = %+v, want none", rejects)
	}

	for _, c := range []struct {
		body          string
		status        int
		code, message string
	}{
		{`{"kind":"wechat","ref":`, 400, "bad_request", "请求格式不对"},
		{`{"kind":"phone_contact","ref":"` + p.momID + `"}`, 400, "bad_request", "联系人类型只能是通讯录或微信"},
		{`{"kind":"wechat","ref":"wxid_test_nobody"}`, 404, "contact_not_found", "找不到这个联系人"},
	} {
		rec, got := p.do(t, peopleReq(http.MethodPost, "/people/"+mom+"/reject-link", c.body))
		if rec.Code != c.status || got["error"] != c.code || got["message"] != c.message || len(got) != 2 {
			t.Errorf("reject-link %s = %d %s, want %d {error: %s, message: %s}", c.body, rec.Code, rec.Body, c.status, c.code, c.message)
		}
	}
	if rec, _ := p.do(t, peopleReq(http.MethodGet, "/people/"+mom+"/reject-link", "")); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET reject-link = %d, want 405", rec.Code)
	}
}

func TestPeopleLinkRouteRefusesAContactLinkedElsewhere(t *testing.T) {
	p := newPeopleHTTP(t)
	named := p.ok(t, peopleReq(http.MethodPut, "/people/"+p.keyA, `{"name":"测试妈妈"}`))
	mom, _ := named["key"].(string)
	p.ok(t, peopleReq(http.MethodPost, "/people/"+mom+"/link", `{"kind":"wechat","ref":"`+p.momWxID+`"}`))
	rec, got := p.do(t, peopleReq(http.MethodPost, "/people/"+p.keyB+"/link", `{"kind":"wechat","ref":"`+p.momWxID+`"}`))
	want := map[string]any{"error": "linked_elsewhere",
		"message": "这个微信联系人已经对上了“测试妈妈”，一个微信联系人只能对上一个人；要改，先在测试妈妈那里取消对应"}
	if rec.Code != http.StatusConflict || !reflect.DeepEqual(got, want) {
		t.Fatalf("link to B = %d %s, want 409 %v", rec.Code, rec.Body, want)
	}
	if links, _ := p.users.PeopleLinks("u1"); len(links) != 1 || "p-"+links[0].PersonID != mom {
		t.Fatalf("links = %+v, want only 测试妈妈's", links)
	}
}

// selfAccountHTTP is the loopback server over a people service with one
// named person, 测试爸爸 (its key is returned), and WeChat on with the node's
// own account known: wxid_test_self.
func selfAccountHTTP(t *testing.T) (*peopleHTTP, string) {
	t.Helper()
	t.Setenv("RWC_STATE_DIR", t.TempDir()) // contract §0
	stateDir := t.TempDir()
	db, err := database.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	users, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	idx, err := faces.OpenIndex(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	ws, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	if _, err := ws.InsertMessages([]wechat.Message{{ChatID: "wxid_test_mom", LocalID: 1, Sender: "wxid_test_self", Kind: "text",
		Text: "测试消息", SentAt: peopleNow}}); err != nil {
		t.Fatal(err)
	}
	if err := ws.SetSelf("wxid_test_self_9f3a"); err != nil {
		t.Fatal(err)
	}
	const dad = "0b6f3c1e-8d2a-4f5b-9c7e-3a1d2e4f5a6b"
	if _, err := users.ApplyPeopleChange("u1", peopleNow, personal.PeopleChange{Kind: "name", Summary: "起名：测试爸爸",
		Upsert: []personal.Person{{ID: dad, Name: "测试爸爸"}}}); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	svc := faces.NewService(faces.ServiceConfig{Index: idx, Library: db, Owner: "u1", Home: cfg.HomeLocation,
		Info: faces.DefaultInfo, Enabled: true, StateDir: stateDir, Users: users,
		Wechat: func() *wechat.Store { return ws }})
	return &peopleHTTP{h: newLocalServer(cfg, mcp.Media{}, nil, nil, &facesRuntime{svc: svc}).Handler, users: users}, "p-" + dad
}

func TestPeopleRoutesRefuseTheSelfAccount(t *testing.T) {
	p, dad := selfAccountHTTP(t)
	for _, path := range []string{"/link", "/unlink", "/reject-link"} {
		rec, got := p.do(t, peopleReq(http.MethodPost, "/people/"+dad+path, `{"kind":"wechat","ref":"wxid_test_self"}`))
		if want := map[string]any{"error": "self_account", "message": "这是本人的微信号，已经自动对上“我”"}; rec.Code != http.StatusConflict || !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %d %s, want 409 %v", path, rec.Code, rec.Body, want)
		}
	}
	links, _ := p.users.PeopleLinks("u1")
	rejects, _ := p.users.PeopleLinkRejects("u1")
	if len(links) != 0 || len(rejects) != 0 {
		t.Fatalf("refused writes left links %+v, rejects %+v", links, rejects)
	}

	// Made "me", 测试爸爸's page lists the account as an automatic link.
	p.ok(t, peopleReq(http.MethodPut, "/people/"+dad, `{"is_me":true}`))
	rec, _ := p.do(t, loopbackReq(http.MethodGet, "/people/"+dad))
	if !strings.Contains(rec.Body.String(), `"links":[{"kind":"wechat","ref":"wxid_test_self","name":"本人账号","subtitle":"","auto":true}]`) {
		t.Fatalf("me's detail = %s, want the automatic link", rec.Body)
	}
}
