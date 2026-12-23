package main

import (
	"context"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/personal"
)

// GET /people/{key} and GET /people carry the WeChat suggestions to the
// desktop (contract §9.1): the fixture's WeChat friend has the remark 王秀兰.
func TestPeopleRoutesCarryWechatSuggestions(t *testing.T) {
	p := newPeopleHTTP(t)
	const pid = "6e2a8c4f-1b3d-4f5a-8c7e-9d1b3f5a7c90"
	if _, err := p.users.ApplyPeopleChange("u1", peopleNow, personal.PeopleChange{Kind: "name", Summary: "起名：王秀兰",
		Upsert: []personal.Person{{ID: pid, Name: "王秀兰", Aliases: []string{}}}}); err != nil {
		t.Fatal(err)
	}
	rec, got := p.do(t, peopleReq(http.MethodGet, "/people/p-"+pid, ""))
	want := []any{map[string]any{"kind": "wechat", "ref": p.momWxID, "name": "王秀兰", "name_kind": "remark",
		"subtitle": "昵称：兰兰", "reasons": []any{`备注"王秀兰"和名字"王秀兰"相同`}}}
	if rec.Code != http.StatusOK || !reflect.DeepEqual(got["wechat_suggestions"], want) ||
		got["wechat_suggestions_partial"] != true || got["wechat_same_name_more"] != float64(0) {
		t.Fatalf("GET /people/{key} = %d %s", rec.Code, rec.Body)
	}
	rec, got = p.do(t, peopleReq(http.MethodGet, "/people", ""))
	if rec.Code != http.StatusOK || got["wechat_suggestion_people"] != float64(1) || got["wechat_suggestion_first"] != "p-"+pid {
		t.Fatalf("GET /people = %d %s", rec.Code, rec.Body)
	}
}

// startTimeline hands the faces service the timeline (contract §6.8, Task
// 11): the 人物 page's WeChat suggestions use only names before it and all
// three cues once its first build is ready.
func TestStartTimelineHandsTheFacesServiceItsFacts(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	users, err := openPersonal(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	faceRT := startFaces(context.Background(), cfg, db, store, users, nil, nil)
	if faceRT == nil {
		t.Fatal("startFaces returned no runtime")
	}
	t.Cleanup(faceRT.Stop)
	const pid = "5c1d9e7a-2b4f-4e8c-9a3d-7f6b1e2c8d40"
	if _, err := users.ApplyPeopleChange(cfg.UserID, time.Now(), personal.PeopleChange{Kind: "name", Summary: "起名：测试妈妈",
		Upsert: []personal.Person{{ID: pid, Name: "测试妈妈", Aliases: []string{}}}}); err != nil {
		t.Fatal(err)
	}
	partial := func() bool {
		t.Helper()
		d, err := faceRT.service().Detail(cfg.UserID, "p-"+pid)
		if err != nil {
			t.Fatal(err)
		}
		return d.WechatSuggestionsPartial
	}
	if !partial() {
		t.Fatal("before the timeline started: want partial suggestions")
	}
	rt := startTimeline(context.Background(), cfg, db, users, nil, faceRT, nil)
	if rt == nil {
		t.Fatal("startTimeline returned no runtime")
	}
	t.Cleanup(rt.Stop)
	waitForFaces(t, "the timeline's first build", func() bool { return rt.service().Ready() })
	if partial() {
		t.Fatal("the timeline is ready: want every cue (partial false)")
	}
}
