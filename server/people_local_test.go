package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/vision"
	"github.com/lee7282007/rwc/server/wechat"
)

// peopleNow is when the fixture's faces were detected.
var peopleNow = time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)

// peopleHTTP is the loopback server over a real people service: seven
// photos in the main database, person A's face in the four oldest (two of
// them taken at the same time) and person B's in the three newest, grouped
// once; phone contact 王秀兰; WeChat on with friend 王秀兰; and a preview for
// A's oldest photo.
type peopleHTTP struct {
	h        http.Handler
	users    *personal.Store
	dataDir  string
	keyA     string   // A's identity key after the grouping
	keyB     string   // B's
	photos   []string // the photo ids, oldest first: A's are 0..3
	momID    string   // phone contact 王秀兰's ct id as decimal text
	momWxID  string
	preview  string // the photo with a preview
	noFaceID string // a photo without one
}

// peopleVec is a unit vector with weight √w on each basis vector i of w.
func peopleVec(w map[int]float64) []float32 {
	v := make([]float32, faces.EmbeddingDim)
	for i, x := range w {
		v[i] = float32(math.Sqrt(x))
	}
	return v
}

func newPeopleHTTP(t *testing.T) *peopleHTTP {
	t.Helper()
	t.Setenv("RWC_STATE_DIR", t.TempDir()) // contract §0: a real faces runtime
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
	p := &peopleHTTP{users: users, dataDir: t.TempDir(), momWxID: "wxid_8k2m4n6p8q1r21"}
	store, err := storage.New(p.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := faces.OpenIndex(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	for i := 0; i < 7; i++ {
		id := fmt.Sprintf("5f0c8e2a-7b1d-4c39-9e64-%012d", i)
		p.photos = append(p.photos, id)
		day := 1 + i
		if i == 2 {
			day = 2 // photos 1 and 2 share a time: a page cursor inside the tie needs before_id
		}
		taken := time.Date(2026, 9, day, 10, 0, 0, 0, time.UTC)
		if err := db.CreatePhoto(&model.Photo{ID: id, Filename: fmt.Sprintf("IMG_%04d.HEIC", 5200+i), MimeType: "image/heic",
			Size: 2_048_000, Checksum: id, DeviceID: "dev-iphone-15", TakenAt: &taken}); err != nil {
			t.Fatal(err)
		}
		person := 0
		if i >= 4 {
			person = 1
		}
		r := faces.ImageFaces{OK: true, Width: 810, Height: 1080, Faces: []faces.Detected{{
			Box: grouping.Box{X: 0.3, Y: 0.25, W: 0.2, H: 0.15}, Confidence: 0.99, Quality: 0.82, Norm: 21.5,
			Embedding: peopleVec(map[int]float64{person: 0.8, 100 + i: 0.2}),
		}}}
		if _, err := idx.SaveFaces(id, faces.DefaultInfo.Pipeline(), faces.ModelAuraFaceV1, r, peopleNow); err != nil {
			t.Fatal(err)
		}
	}
	p.preview, p.noFaceID = p.photos[0], p.photos[6]
	img := image.NewNRGBA(image.Rect(0, 0, 810, 1080)) // a 1080 preview of a 3:4 photo
	for y := 0; y < 1080; y++ {
		for x := 0; x < 810; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x / 4), G: uint8(y / 5), B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.ThumbnailPath(p.preview, "preview"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	g := faces.NewGrouper(faces.GrouperConfig{Index: idx, Library: db, Pins: faces.UsersPins{Users: users}, Owner: "u1",
		Params: grouping.ParamsAuraFaceV1, Space: faces.ModelAuraFaceV1, Home: cfg.HomeLocation, Workers: 1})
	if _, err := g.Recluster(context.Background()); err != nil {
		t.Fatalf("Recluster: %v", err)
	}
	p.keyA, _, _ = g.ScoreVec(peopleVec(map[int]float64{0: 1}))
	p.keyB, _, _ = g.ScoreVec(peopleVec(map[int]float64{1: 1}))
	if p.keyA == "" || p.keyB == "" || p.keyA == p.keyB {
		t.Fatalf("identity keys %q and %q, want two groups", p.keyA, p.keyB)
	}
	contact := personal.ContactItem{Key: "410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson",
		FP: "9f2c4a6e8b0d1f3a5c7e9b1d3f5a7c9e1b3d5f7a9c1e3b5d7f9a1c3e5b7d9f1a", DisplayName: "王秀兰",
		Name: personal.Name{Given: "秀兰", Family: "王"}, Phones: []personal.LabeledValue{{Value: "+86 138 0013 8000", Label: "mobile"}},
		Emails: []personal.LabeledValue{}, Addresses: []personal.Address{}, Organizations: []personal.Organization{},
		Dates: []personal.ContactDate{}, Websites: []personal.LabeledValue{}, Social: []personal.LabeledValue{},
		Relations: []personal.LabeledValue{}, Groups: []string{}}
	if n, _, err := users.SaveContacts("u1", "6F1C2A4B-8D3E-4F5A-9B7C-1D2E3F4A5B6C", []personal.ContactItem{contact}, peopleNow); err != nil || n != 1 {
		t.Fatalf("SaveContacts = %d, %v", n, err)
	}
	found, _, err := users.SearchContacts(personal.ContactFilter{Owner: "u1", Query: "王秀兰"})
	if err != nil || len(found) != 1 {
		t.Fatalf("contact 王秀兰: %v, %v", found, err)
	}
	p.momID = strconv.FormatInt(found[0].ID, 10)
	ws, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	if err := ws.UpsertContacts([]wechat.Contact{
		{WxID: p.momWxID, Remark: "王秀兰", Nick: "兰兰"},
		{WxID: "25984984325@chatroom", Nick: "王家亲戚群", IsGroup: true},
	}); err != nil {
		t.Fatal(err)
	}
	svc := faces.NewService(faces.ServiceConfig{Index: idx, Library: db, Files: store, Owner: "u1", Home: cfg.HomeLocation,
		Info: faces.DefaultInfo, Enabled: true, StateDir: stateDir, Grouper: g, Users: users,
		Wechat: func() *wechat.Store { return ws }})
	p.h = newLocalServer(cfg, mcp.Media{}, nil, nil, &facesRuntime{svc: svc}).Handler
	return p
}

// peopleReq is loopbackReq with a body: the desktop's request to the
// loopback port.
func peopleReq(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:5000"
	req.Host = fmt.Sprintf("127.0.0.1:%d", wechat.LocalPort)
	req.Header.Set("Content-Type", "application/json")
	return req
}

// do serves req and decodes a JSON reply (nil for any other reply).
func (p *peopleHTTP) do(t *testing.T, req *http.Request) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	p.h.ServeHTTP(rec, req)
	var got map[string]any
	if strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s %s: reply is not JSON: %v", req.Method, req.URL, err)
		}
	}
	return rec, got
}

// ok serves req, wants 200 and returns the JSON reply.
func (p *peopleHTTP) ok(t *testing.T, req *http.Request) map[string]any {
	t.Helper()
	rec, got := p.do(t, req)
	if rec.Code != http.StatusOK || got == nil {
		t.Fatalf("%s %s = %d %s, want 200 JSON", req.Method, req.URL, rec.Code, rec.Body)
	}
	return got
}

// peopleKeys is a JSON object's keys, sorted.
func peopleKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// peopleFaceRefs is the "faces" list of a reply, as the desktop sends it back.
func peopleFaceRefs(t *testing.T, reply map[string]any) []map[string]any {
	t.Helper()
	list, ok := reply["faces"].([]any)
	if !ok {
		t.Fatalf("faces = %#v, want a list", reply["faces"])
	}
	out := []map[string]any{}
	for _, f := range list {
		out = append(out, f.(map[string]any))
	}
	return out
}

func TestPeopleRouteServesTheOverview(t *testing.T) {
	p := newPeopleHTTP(t)
	got := p.ok(t, loopbackReq(http.MethodGet, "/people"))
	want := []string{"enabled", "hidden", "me_prompt", "others", "others_total", "people", "progress", "ready", "undo", "unnamed_frequent",
		"wechat_suggestion_first", "wechat_suggestion_people"}
	if keys := peopleKeys(got); !slices.Equal(keys, want) {
		t.Fatalf("overview keys = %v, want %v", keys, want)
	}
	if got["enabled"] != true || got["ready"] != true || got["me_prompt"] != nil || got["undo"] != nil {
		t.Fatalf("overview = %v, want enabled, ready, no me prompt, no undo", got)
	}
	if progress, _ := got["progress"].(map[string]any); progress["done"] != float64(7) || progress["total"] != float64(7) {
		t.Fatalf("progress = %v, want 7 of 7", got["progress"])
	}
	for _, k := range []string{"others", "hidden"} {
		if list, ok := got[k].([]any); !ok || len(list) != 0 {
			t.Fatalf("%s = %#v, want [] (never null)", k, got[k])
		}
	}
	people, _ := got["people"].([]any)
	if len(people) != 2 {
		t.Fatalf("people = %v, want A and B", got["people"])
	}
	a := people[0].(map[string]any)
	cardKeys := []string{"aliases", "co_me", "cover", "face_count", "hidden", "is_me", "key", "last_at", "name", "named", "photo_count"}
	if keys := peopleKeys(a); !slices.Equal(keys, cardKeys) {
		t.Fatalf("card keys = %v, want %v", keys, cardKeys)
	}
	if a["key"] != p.keyA || a["photo_count"] != float64(4) || a["named"] != false || a["last_at"] != "2026-09-04T10:00:00Z" || a["cover"] == nil {
		t.Fatalf("first card = %v, want A (4 photos, unnamed, last 2026-09-04, with a cover)", a)
	}
	if people[1].(map[string]any)["key"] != p.keyB {
		t.Fatalf("second card = %v, want B", people[1])
	}
}

func TestPeopleRoutesServeADetailAndPageItsFacesAndPhotos(t *testing.T) {
	p := newPeopleHTTP(t)
	d := p.ok(t, loopbackReq(http.MethodGet, "/people/"+p.keyA))
	detailKeys := []string{"aliases", "co_me", "cover", "face_count", "face_total", "faces", "first_at", "hidden", "is_me", "key",
		"last_at", "links", "merged_from", "name", "named", "photo_count", "suggestions", "wechat_same_name_more", "wechat_suggestions",
		"wechat_suggestions_partial", "years"}
	if keys := peopleKeys(d); !slices.Equal(keys, detailKeys) {
		t.Fatalf("detail keys = %v, want %v (the card's, then faces, face_total, first_at, years, links, suggestions, merged_from, the WeChat suggestions; no similar)", keys, detailKeys)
	}
	if d["key"] != p.keyA || d["face_total"] != float64(4) || d["first_at"] != "2026-09-01T10:00:00Z" {
		t.Fatalf("detail = key %v, %v faces, first %v; want A, 4, 2026-09-01", d["key"], d["face_total"], d["first_at"])
	}
	for _, k := range []string{"links", "suggestions", "merged_from"} {
		if list, ok := d[k].([]any); !ok || len(list) != 0 {
			t.Fatalf("%s = %#v, want []", k, d[k])
		}
	}
	all := peopleFaceRefs(t, d)
	if len(all) != 4 {
		t.Fatalf("detail faces = %v, want 4", all)
	}
	page := p.ok(t, loopbackReq(http.MethodGet, "/people/"+p.keyA+"/faces?offset=1&limit=2"))
	got := peopleFaceRefs(t, page)
	if page["total"] != float64(4) || len(got) != 2 || got[0]["face_id"] != all[1]["face_id"] || got[1]["face_id"] != all[2]["face_id"] {
		t.Fatalf("faces?offset=1&limit=2 = %v, want detail faces 1 and 2 of 4", page)
	}
	if past := p.ok(t, loopbackReq(http.MethodGet, "/people/"+p.keyA+"/faces?offset=10")); len(peopleFaceRefs(t, past)) != 0 || past["total"] != float64(4) {
		t.Fatalf("faces?offset=10 = %v, want [] of 4", past)
	}

	// Newest first, then the larger id: photos 2 and 1 share 2026-09-02 10:00,
	// so the first page ends inside the tie, on photo 2.
	first := p.ok(t, loopbackReq(http.MethodGet, "/people/"+p.keyA+"/photos?limit=2"))
	photos, _ := first["photos"].([]any)
	if first["total"] != float64(4) || len(photos) != 2 {
		t.Fatalf("photos?limit=2 = %v, want 2 of 4", first)
	}
	newest, second := photos[0].(map[string]any), photos[1].(map[string]any)
	if newest["id"] != p.photos[3] || second["id"] != p.photos[2] || second["taken_at"] != "2026-09-02T10:00:00Z" {
		t.Fatalf("first page = %v, %v (%v); want A's photos 3 and 2, the second taken 2026-09-02T10:00:00Z", newest["id"], second["id"], second["taken_at"])
	}
	// The cursor is photo 2's time and id: photo 1, taken at the same time,
	// is on the next page only because before_id reaches the service.
	next := p.ok(t, loopbackReq(http.MethodGet, "/people/"+p.keyA+"/photos?limit=2&before="+
		url.QueryEscape(second["taken_at"].(string))+"&before_id="+second["id"].(string)))
	photos, _ = next["photos"].([]any)
	if len(photos) != 2 || photos[0].(map[string]any)["id"] != p.photos[1] || photos[1].(map[string]any)["id"] != p.photos[0] {
		t.Fatalf("second page = %v, want A's photos 1 and 0", next["photos"])
	}
}

func TestPeopleWriteLandsUnderTheServiceOwnerAndUndoes(t *testing.T) {
	p := newPeopleHTTP(t)
	res := p.ok(t, peopleReq(http.MethodPut, "/people/"+p.keyA, `{"name":"王秀兰","aliases":["妈妈"]}`))
	key, _ := res["key"].(string)
	summary, _ := res["summary"].(string)
	if keys := peopleKeys(res); !slices.Equal(keys, []string{"key", "summary"}) || !strings.HasPrefix(key, "p-") ||
		!strings.HasPrefix(summary, "起名：王秀兰") {
		t.Fatalf("PUT reply = %v, want {key: p-…, summary: 起名：王秀兰…}", res)
	}
	mine, err := p.users.People("u1")
	if err != nil || len(mine) != 1 || "p-"+mine[0].ID != key || mine[0].Name != "王秀兰" || !slices.Equal(mine[0].Aliases, []string{"妈妈"}) {
		t.Fatalf("u1's people = %+v, %v; want 王秀兰 (妈妈) under %s", mine, err, key)
	}
	if other, err := p.users.People("u2"); err != nil || len(other) != 0 {
		t.Fatalf("u2's people = %+v, %v; want none", other, err)
	}
	ov := p.ok(t, loopbackReq(http.MethodGet, "/people"))
	if undo, _ := ov["undo"].(map[string]any); undo["summary"] != summary {
		t.Fatalf("overview undo = %v, want %q", ov["undo"], summary)
	}
	if first := ov["people"].([]any)[0].(map[string]any); first["key"] != key || first["name"] != "王秀兰" {
		t.Fatalf("first card = %v, want the named person", first)
	}
	undone := p.ok(t, peopleReq(http.MethodPost, "/people/undo", `{}`))
	if undone["ok"] != true || undone["summary"] != "已撤销："+summary {
		t.Fatalf("undo = %v, want ok and 已撤销：%s", undone, summary)
	}
	if mine, _ := p.users.People("u1"); len(mine) != 0 {
		t.Fatalf("u1's people after undo = %+v, want none", mine)
	}
}

func TestPeopleRoutesRemoveSplitMergeAndLink(t *testing.T) {
	p := newPeopleHTTP(t)
	all := peopleFaceRefs(t, p.ok(t, loopbackReq(http.MethodGet, "/people/"+p.keyA+"/faces")))
	body := func(fs ...map[string]any) string {
		b, _ := json.Marshal(map[string]any{"faces": fs})
		return string(b)
	}
	removed := p.ok(t, peopleReq(http.MethodPost, "/people/"+p.keyA+"/remove", body(all[0])))
	x, _ := removed["key"].(string)
	if !strings.HasPrefix(x, "p-") || !strings.HasPrefix(removed["summary"].(string), "移出 1 张脸：") {
		t.Fatalf("remove = %v, want A as a person and 移出 1 张脸", removed)
	}
	if left := p.ok(t, loopbackReq(http.MethodGet, "/people/"+x+"/faces")); left["total"] != float64(3) {
		t.Fatalf("A's faces after remove = %v, want 3", left["total"])
	}
	split := p.ok(t, peopleReq(http.MethodPost, "/people/"+x+"/split", body(all[1])))
	n, _ := split["key"].(string)
	if !strings.HasPrefix(n, "p-") || n == x || split["summary"] != "移到新人物：1 张脸" {
		t.Fatalf("split = %v, want a new person and 移到新人物：1 张脸", split)
	}
	if moved := p.ok(t, loopbackReq(http.MethodGet, "/people/"+n+"/faces")); moved["total"] != float64(1) {
		t.Fatalf("new person's faces = %v, want 1", moved["total"])
	}

	merged := p.ok(t, peopleReq(http.MethodPost, "/people/"+p.keyB+"/merge", `{"into":"`+x+`"}`))
	if merged["key"] != x || !strings.HasPrefix(merged["summary"].(string), "合并：") {
		t.Fatalf("merge = %v, want A's key and 合并：…", merged)
	}
	from, _ := p.ok(t, loopbackReq(http.MethodGet, "/people/"+x))["merged_from"].([]any)
	if len(from) != 1 {
		t.Fatalf("merged_from = %v, want B", from)
	}
	b := from[0].(map[string]any)["key"].(string)
	if un := p.ok(t, peopleReq(http.MethodPost, "/people/"+x+"/unmerge", `{"from":"`+b+`"}`)); un["key"] != b {
		t.Fatalf("unmerge = %v, want B's key %s", un, b)
	}
	rec, got := p.do(t, peopleReq(http.MethodPost, "/people/"+x+"/unmerge", `{"from":"`+b+`"}`))
	if rec.Code != http.StatusConflict || got["error"] != "conflict" || got["message"] != "这两个人物没有合并过" {
		t.Fatalf("unmerge again = %d %s, want 409 conflict", rec.Code, rec.Body)
	}

	linked := p.ok(t, peopleReq(http.MethodPost, "/people/"+x+"/link", `{"kind":"phone_contact","ref":"`+p.momID+`"}`))
	if linked["key"] != x || !strings.HasPrefix(linked["summary"].(string), "对上联系人：") {
		t.Fatalf("link = %v, want A's key and 对上联系人：…", linked)
	}
	links, _ := p.ok(t, loopbackReq(http.MethodGet, "/people/"+x))["links"].([]any)
	if len(links) != 1 {
		t.Fatalf("links = %v, want 王秀兰", links)
	}
	if l := links[0].(map[string]any); l["kind"] != "phone_contact" || l["ref"] != p.momID || l["name"] != "王秀兰" {
		t.Fatalf("link = %v, want phone_contact %s 王秀兰", l, p.momID)
	}
	if un := p.ok(t, peopleReq(http.MethodPost, "/people/"+x+"/unlink", `{"kind":"phone_contact","ref":"`+p.momID+`"}`)); !strings.HasPrefix(un["summary"].(string), "取消对上：") {
		t.Fatalf("unlink = %v, want 取消对上：…", un)
	}
	if links, _ := p.ok(t, loopbackReq(http.MethodGet, "/people/"+x))["links"].([]any); len(links) != 0 {
		t.Fatalf("links after unlink = %v, want []", links)
	}
	if wx := p.ok(t, peopleReq(http.MethodPost, "/people/"+x+"/link", `{"kind":"wechat","ref":"`+p.momWxID+`"}`)); wx["key"] != x {
		t.Fatalf("WeChat link = %v, want A's key", wx)
	}
}

func TestPeoplePutHidesAndSetsMe(t *testing.T) {
	p := newPeopleHTTP(t)
	hid := p.ok(t, peopleReq(http.MethodPut, "/people/"+p.keyA, `{"hidden":true}`))
	a, _ := hid["key"].(string)
	if summary, _ := hid["summary"].(string); !strings.HasPrefix(a, "p-") || !strings.HasPrefix(summary, "隐藏：") {
		t.Fatalf("PUT {hidden: true} = %v, want {key: p-…, summary: 隐藏：…}", hid)
	}
	me := p.ok(t, peopleReq(http.MethodPut, "/people/"+p.keyB, `{"is_me":true}`))
	b, _ := me["key"].(string)
	if summary, _ := me["summary"].(string); !strings.HasPrefix(b, "p-") || b == a || !strings.HasPrefix(summary, "设为我：") {
		t.Fatalf("PUT {is_me: true} = %v, want {key: p-… (B), summary: 设为我：…}", me)
	}
	mine, err := p.users.People("u1")
	if err != nil || len(mine) != 2 {
		t.Fatalf("u1's people = %+v, %v; want A and B", mine, err)
	}
	for _, person := range mine {
		switch "p-" + person.ID {
		case a:
			if !person.Hidden || person.IsMe {
				t.Errorf("A = %+v, want hidden and not me", person)
			}
		case b:
			if !person.IsMe || person.Hidden {
				t.Errorf("B = %+v, want me and not hidden", person)
			}
		default:
			t.Errorf("unexpected person %+v", person)
		}
	}
}

func TestPeopleMePromptRouteRecordsTheAnswer(t *testing.T) {
	p := newPeopleHTTP(t)
	if got := p.ok(t, peopleReq(http.MethodPost, "/people/me-prompt", `{"key":"`+p.keyA+`","answer":"no"}`)); got["ok"] != true || len(got) != 1 {
		t.Fatalf("me-prompt no = %v, want {ok: true}", got)
	}
	if prefs, err := p.users.PeoplePrefs("u1"); err != nil || prefs["me_prompt"] != "declined" {
		t.Fatalf("prefs after no = %v, %v; want me_prompt declined", prefs, err)
	}
	if mine, err := p.users.People("u1"); err != nil || len(mine) != 0 {
		t.Fatalf("u1's people after no = %+v, %v; want none: no makes nobody me", mine, err)
	}
	// "yes", on a fixture of its own: A becomes me.
	p = newPeopleHTTP(t)
	if got := p.ok(t, peopleReq(http.MethodPost, "/people/me-prompt", `{"key":"`+p.keyA+`","answer":"yes"}`)); got["ok"] != true || len(got) != 1 {
		t.Fatalf("me-prompt yes = %v, want {ok: true}", got)
	}
	if prefs, err := p.users.PeoplePrefs("u1"); err != nil || prefs["me_prompt"] != "answered" {
		t.Fatalf("prefs after yes = %v, %v; want me_prompt answered", prefs, err)
	}
	mine, err := p.users.People("u1")
	if err != nil || len(mine) != 1 || !mine[0].IsMe {
		t.Fatalf("u1's people after yes = %+v, %v; want A as me", mine, err)
	}
	if d := p.ok(t, loopbackReq(http.MethodGet, "/people/p-"+mine[0].ID)); d["is_me"] != true {
		t.Fatalf("A's detail after yes: is_me = %v, want true", d["is_me"])
	}
}

func TestPeopleRoutesMapRefusalsToCodes(t *testing.T) {
	p := newPeopleHTTP(t)
	box := "&box=0.3000,0.2500,0.2000,0.1500"
	for _, c := range []struct {
		method, path, body string
		status             int
		code, message      string
	}{
		{"POST", "/people/undo", `{}`, 409, "conflict", "没有可以撤销的操作"},
		{"GET", "/people/g-999", "", 404, "not_found", "找不到这个人物"},
		{"PUT", "/people/" + p.keyA, `{"name":"   "}`, 400, "bad_request", "名字不能为空，最多 40 个字"},
		{"PUT", "/people/" + p.keyA, `{"aliases":["1","2","3","4","5","6","7","8","9"]}`, 400, "bad_request", "称呼最多 8 个，每个最多 20 个字"},
		{"PUT", "/people/" + p.keyA, `{"name":`, 400, "bad_request", "请求格式不对"},
		{"PUT", "/people/" + p.keyA, `{}`, 400, "bad_request", "请求格式不对"},
		// Over the 1 MiB body cap: unread, not a 1 MiB name refused by Update.
		{"PUT", "/people/" + p.keyA, `{"name":"` + strings.Repeat("a", 1<<20) + `"}`, 400, "bad_request", "请求格式不对"},
		{"POST", "/people/" + p.keyA + "/merge", `{"into":"` + p.keyA + `"}`, 400, "bad_request", "不能合并到自己"},
		{"POST", "/people/" + p.keyA + "/merge", `{}`, 400, "bad_request", "请求格式不对"},
		{"POST", "/people/" + p.keyA + "/remove", `{"faces":[]}`, 400, "bad_request", "没有选中属于这个人物的脸"},
		{"POST", "/people/" + p.keyA + "/link", `{"kind":"email","ref":"wang@example.com"}`, 400, "bad_request", "联系人类型只能是通讯录或微信"},
		{"POST", "/people/" + p.keyA + "/link", `{"kind":"phone_contact","ref":"999999"}`, 404, "contact_not_found", "找不到这个联系人"},
		{"POST", "/people/me-prompt", `{"key":"` + p.keyA + `","answer":"maybe"}`, 400, "bad_request", "请求格式不对"},
		{"GET", "/people/" + p.keyA + "/faces?offset=ten", "", 400, "bad_request", "请求格式不对"},
		{"GET", "/people/" + p.keyA + "/photos?before=yesterday", "", 400, "bad_request", "请求格式不对"},
		{"GET", "/people/crop?photo=" + p.preview + "&box=0.5,0.5,0.6,0.1", "", 400, "bad_request", "脸的位置不对"},
		{"GET", "/people/crop?photo=" + p.preview + "&box=0.3,0.25", "", 400, "bad_request", "脸的位置不对"},
		{"GET", "/people/crop?photo=" + p.preview + box + "&size=big", "", 400, "bad_request", "请求格式不对"},
		{"GET", "/people/crop?photo=" + p.noFaceID + box, "", 404, "no_preview", "这张照片还没有预览图"},
		{"GET", "/people/crop?photo=..%2F..%2Frwc.db" + box, "", 404, "no_preview", "这张照片还没有预览图"},
	} {
		rec, got := p.do(t, peopleReq(c.method, c.path, c.body))
		if rec.Code != c.status || got["error"] != c.code || got["message"] != c.message || len(got) != 2 {
			t.Errorf("%s %s = %d %s, want %d {error: %s, message: %s}", c.method, c.path, rec.Code, rec.Body, c.status, c.code, c.message)
		}
	}
	// A method the contract does not give a path never reaches a handler.
	for _, c := range [][2]string{{"POST", "/people"}, {"GET", "/people/" + p.keyA + "/merge"}, {"DELETE", "/people/" + p.keyA}} {
		if rec, _ := p.do(t, peopleReq(c[0], c[1], "")); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s = %d, want 405", c[0], c[1], rec.Code)
		}
	}
	if mine, _ := p.users.People("u1"); len(mine) != 0 {
		t.Fatalf("refused requests wrote people: %+v", mine)
	}
}

func TestPeopleCropRouteServesAJPEGFromMemory(t *testing.T) {
	p := newPeopleHTTP(t)
	crop := func(size string) *httptest.ResponseRecorder {
		rec, _ := p.do(t, loopbackReq(http.MethodGet, "/people/crop?photo="+p.preview+"&box=0.3000,0.2500,0.2000,0.1500"+size))
		return rec
	}
	for _, c := range []struct {
		query string
		side  int
	}{{"&size=100", 100}, {"", 160}, {"&size=5000", 320}, {"&size=12", 48}} {
		rec := crop(c.query)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" ||
			rec.Header().Get("Cache-Control") != "private, max-age=3600" {
			t.Fatalf("crop%s = %d %v, want 200 image/jpeg, private, max-age=3600", c.query, rec.Code, rec.Header())
		}
		img, format, err := image.Decode(bytes.NewReader(rec.Body.Bytes()))
		if err != nil || format != "jpeg" || img.Bounds().Dx() != c.side || img.Bounds().Dy() != c.side {
			t.Fatalf("crop%s: %v %q, want a %d px square JPEG", c.query, err, format, c.side)
		}
	}
	// Unplug the drive: a crop already made is still served from memory; a
	// new one waits for the drive.
	if err := os.RemoveAll(p.dataDir); err != nil {
		t.Fatal(err)
	}
	if rec := crop("&size=100"); rec.Code != http.StatusOK {
		t.Fatalf("cached crop with the drive gone = %d, want 200", rec.Code)
	}
	rec, got := p.do(t, loopbackReq(http.MethodGet, "/people/crop?photo="+p.preview+"&box=0.3000,0.2500,0.2000,0.1500&size=101"))
	if rec.Code != http.StatusServiceUnavailable || got["error"] != "unavailable" || got["message"] != "移动硬盘未连接" {
		t.Fatalf("new crop with the drive gone = %d %s, want 503 unavailable", rec.Code, rec.Body)
	}
}

func TestPeopleContactsRouteSearchesPhoneAndWechat(t *testing.T) {
	p := newPeopleHTTP(t)
	rec, _ := p.do(t, loopbackReq(http.MethodGet, "/people/contacts?q="+url.QueryEscape("王")))
	want := `{"phone":{"available":true,"results":[{"kind":"phone_contact","ref":"` + p.momID +
		`","name":"王秀兰","subtitle":"+86 138 0013 8000"}]},"wechat":{"available":true,"results":[{"kind":"wechat","ref":"` +
		p.momWxID + `","name":"王秀兰","subtitle":"兰兰"}]}}` + "\n"
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Fatalf("contacts = %d %s, want %s", rec.Code, rec.Body, want)
	}
	rec, _ = p.do(t, loopbackReq(http.MethodGet, "/people/contacts?q="+url.QueryEscape("李")))
	if want := `{"phone":{"available":true,"results":[]},"wechat":{"available":true,"results":[]}}` + "\n"; rec.Body.String() != want {
		t.Fatalf("contacts for nobody = %s, want %s", rec.Body, want)
	}
}

func TestPeopleRoutesAreLoopbackOnly(t *testing.T) {
	p := newPeopleHTTP(t)
	a := "/people/" + p.keyA
	// A's face in photo 0 (face 1: the fixture saves it first), as the
	// desktop sends a face back, and the phone contact 王秀兰.
	faceBody := `{"faces":[{"face_id":1,"photo_id":"` + p.photos[0] + `","box":[0.3,0.25,0.2,0.15]}]}`
	linkBody := `{"kind":"phone_contact","ref":"` + p.momID + `"}`
	for _, c := range []struct {
		name  string
		setup func(r *http.Request)
	}{
		{"remote caller", func(r *http.Request) { r.RemoteAddr = "192.168.1.20:5000" }},
		{"wrong host", func(r *http.Request) { r.Host = "evil.example:18083" }},
		{"browser origin", func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") }},
	} {
		// All fifteen §9.3 people patterns, each with its method and a body
		// its handler reads.
		for _, req := range []*http.Request{
			loopbackReq(http.MethodGet, "/people"),
			loopbackReq(http.MethodGet, "/people/contacts?q="+url.QueryEscape("王")),
			loopbackReq(http.MethodGet, "/people/crop?photo="+p.preview+"&box=0.3,0.25,0.2,0.15"),
			peopleReq(http.MethodPost, "/people/undo", `{}`),
			peopleReq(http.MethodPost, "/people/me-prompt", `{"key":"`+p.keyA+`","answer":"yes"}`),
			loopbackReq(http.MethodGet, a),
			loopbackReq(http.MethodGet, a+"/faces?offset=0&limit=2"),
			loopbackReq(http.MethodGet, a+"/photos?limit=2"),
			peopleReq(http.MethodPut, a, `{"name":"王秀兰"}`),
			peopleReq(http.MethodPost, a+"/merge", `{"into":"`+p.keyB+`"}`),
			peopleReq(http.MethodPost, a+"/unmerge", `{"from":"`+p.keyB+`"}`),
			peopleReq(http.MethodPost, a+"/remove", faceBody),
			peopleReq(http.MethodPost, a+"/split", faceBody),
			peopleReq(http.MethodPost, a+"/link", linkBody),
			peopleReq(http.MethodPost, a+"/unlink", linkBody),
		} {
			c.setup(req)
			if rec, _ := p.do(t, req); rec.Code != http.StatusForbidden {
				t.Errorf("%s: %s %s = %d, want 403", c.name, req.Method, req.URL, rec.Code)
			}
		}
	}
	if mine, _ := p.users.People("u1"); len(mine) != 0 {
		t.Fatalf("refused writes wrote people: %+v", mine)
	}
	if prefs, _ := p.users.PeoplePrefs("u1"); prefs["me_prompt"] != "" {
		t.Fatalf("a refused me-prompt answer was recorded: me_prompt = %q", prefs["me_prompt"])
	}
}

// peopleAvatarNode is a node with face recognition on (the default) before
// startFaces: its config, main database, storage and personal store, which
// holds one phone contact, 王建国, with an avatar.
func peopleAvatarNode(t *testing.T) (*config.Config, *database.DB, *storage.Storage, *personal.Store) {
	t.Helper()
	t.Setenv("RWC_STATE_DIR", t.TempDir()) // contract §0: a real faces runtime
	cfg := &config.Config{DataDir: t.TempDir(), UserID: "u1"}
	db, err := database.Open(cfg.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	users, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewGray(image.Rect(0, 0, 132, 132)) // a contact thumbnail as iOS sends it
	for i := range img.Pix {
		img.Pix[i] = 128
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	contact := personal.ContactItem{Key: "7B2D9E4F-1A3C-4E5B-8D6F-2C4A6E8B0D1F:ABPerson",
		FP: "3c1e5a7b9d2f4a6c8e0b1d3f5a7c9e2b4d6f8a0c1e3b5d7f9a2c4e6b8d0f1a3c", DisplayName: "王建国",
		Name: personal.Name{Given: "建国", Family: "王"}, Phones: []personal.LabeledValue{{Value: "+86 139 0013 9000", Label: "mobile"}},
		Emails: []personal.LabeledValue{}, Addresses: []personal.Address{}, Organizations: []personal.Organization{},
		Dates: []personal.ContactDate{}, Websites: []personal.LabeledValue{}, Social: []personal.LabeledValue{},
		Relations: []personal.LabeledValue{}, Groups: []string{}, Avatar: base64.StdEncoding.EncodeToString(buf.Bytes())}
	if n, _, err := users.SaveContacts("u1", "6F1C2A4B-8D3E-4F5A-9B7C-1D2E3F4A5B6C", []personal.ContactItem{contact}, peopleNow); err != nil || n != 1 {
		t.Fatalf("SaveContacts = %d, %v", n, err)
	}
	return cfg, db, store, users
}

// installBlockingAvatarHelper is installFakeFaceHelper's helper, made to hold
// an avatar run: when one of its arguments is a <state>/faces-tmp/ct<id> file
// it creates <mark>.started, waits until <mark>.go exists, and only then runs
// Task 3's script, which answers as before. The self-test and photo runs pass
// straight through. Commands are run by absolute path, because PATH holds
// only the helper's dir.
func installBlockingAvatarHelper(t *testing.T, mark string) {
	t.Helper()
	installFakeFaceHelper(t, facePatternEmbedding(t), peopleVec(map[int]float64{3: 1}), true)
	dir := os.Getenv("PATH") // installFakeFaceHelper's dir, alone on PATH
	helper := filepath.Join(dir, "rwc-vision")
	answer := filepath.Join(dir, "rwc-vision-answer")
	if err := os.Rename(helper, answer); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
for p in "$@"; do
  case "$p" in
  */faces-tmp/ct*)
    : > '` + mark + `.started'
    while [ ! -e '` + mark + `.go' ]; do /bin/sleep 0.05; done
    ;;
  esac
done
exec '` + answer + `' "$@"
`
	if err := os.WriteFile(helper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// startFaces runs the contact-avatar worker once the recognizer has passed
// its self-test: a phone contact's avatar goes through the helper into the
// face index. The library is empty, so no photo backlog holds the worker back.
func TestStartFacesEmbedsContactAvatars(t *testing.T) {
	cfg, db, store, users := peopleAvatarNode(t)
	installFakeFaceHelper(t, facePatternEmbedding(t), peopleVec(map[int]float64{3: 1}), true)
	// macOS scans a new executable on its first run (Task 3 measured 0.35 to
	// 5 s for a fresh script, 0.01 s for later runs). Run the helper once
	// here, so the self-test and the avatar run fit in waitForFaces's 5 s.
	if out, err := exec.Command(vision.Find(), "faces-selftest").CombinedOutput(); err != nil {
		t.Fatalf("fake helper: %v: %s", err, out)
	}

	rt := startFaces(context.Background(), cfg, db, store, users, nil, nil)
	if rt == nil {
		t.Fatal("startFaces returned no runtime")
	}
	defer rt.Stop()
	index := filepath.Join(cfg.StateDir(), faces.IndexFile)
	waitForFaces(t, "the contact's avatar in the face index", func() bool {
		return faceIndexCount(t, index, `SELECT count(*) FROM avatar_faces WHERE status = 'face'`) == 1
	})
}

// The service startFaces builds stops the avatar worker in DeleteIndex,
// before the wipe (D13 step 1): a run held in the helper is cancelled, and
// what the helper would have found never lands in the wiped index.
func TestStartFacesHandsTheAvatarWorkerToDeleteIndex(t *testing.T) {
	cfg, db, store, users := peopleAvatarNode(t)
	mark := filepath.Join(t.TempDir(), "avatar")
	installBlockingAvatarHelper(t, mark)
	// The first run of both new scripts, the wrapper and the answer it execs
	// (see TestStartFacesEmbedsContactAvatars). A self-test passes straight
	// through the wrapper.
	if out, err := exec.Command(vision.Find(), "faces-selftest").CombinedOutput(); err != nil {
		t.Fatalf("fake helper: %v: %s", err, out)
	}

	rt := startFaces(context.Background(), cfg, db, store, users, nil, nil)
	if rt == nil {
		t.Fatal("startFaces returned no runtime")
	}
	defer rt.Stop()
	waitForFaces(t, "the avatar run to reach the helper", func() bool {
		_, err := os.Stat(mark + ".started")
		return err == nil
	})
	if _, err := rt.service().DeleteIndex(context.Background()); err != nil {
		t.Fatalf("DeleteIndex: %v", err)
	}
	// Release the helper. An avatar worker DeleteIndex did not stop gets the
	// answer now and stores the avatar in the wiped index within milliseconds.
	if err := os.WriteFile(mark+".go", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(cfg.StateDir(), faces.IndexFile)
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if n := faceIndexCount(t, index, `SELECT count(*) FROM avatar_faces`); n != 0 {
			t.Fatalf("avatar rows after DeleteIndex = %d, want 0: the avatar worker ran on through the delete", n)
		}
	}
}
