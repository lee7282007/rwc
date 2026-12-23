package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/personal"
)

// fakePeople stands in for *faces.Service: it answers from fixed data, acts
// only for the node's account "u1" (any other gets faces.ErrOtherAccount, as
// the service does), and records every call so a test can check what the
// tools asked and what they never asked.
type fakePeople struct {
	named    []faces.PersonSummary       // ListPeople
	unnamed  []faces.PersonSummary       // ListPeople with includeUnnamed, after named
	cards    map[string]faces.PersonCard // PersonCard by key; absent → faces.ErrNotFound
	resolve  map[string]faces.Resolution // Resolve by query; absent → faces.ErrNotFound
	with     map[string]map[string]bool  // PhotosWith by keys joined with ","
	names    map[string][]string         // NamesIn by photo id
	status   faces.Status                // Progress
	thumbs   string                      // the data dir's thumbnails/preview folder (peopleMCP makes it)
	writeErr error                       // Rename, SetAliases, Link and Unlink fail with it
	summary  string                      // Link and Unlink summary (contract §9.4)
	contact  string                      // Link and Unlink Label: the contact's name ("" = none given)
	fault    error                       // ListPeople, Resolve and NamesIn fail with it
	cardErr  error                       // PersonCard fails with it
	withErr  error                       // PhotosWith fails with it
	calls    []string
}

const peopleOwner = "u1"

func (f *fakePeople) record(format string, args ...any) {
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
}

// preview is where the node keeps a photo's 1080 preview:
// <data dir>/thumbnails/preview/<id>.jpg.
func (f *fakePeople) preview(id string) string {
	return filepath.Join(f.thumbs, id+".jpg")
}

// withPreview fills in a photo's preview path, as the service does for every
// photo it describes.
func (f *fakePeople) withPreview(r faces.PhotoRef) faces.PhotoRef {
	if r.ID != "" {
		r.Preview = f.preview(r.ID)
	}
	return r
}

func (f *fakePeople) withPreviews(s faces.PersonSummary) faces.PersonSummary {
	s.First, s.Last, s.Cover = f.withPreview(s.First), f.withPreview(s.Last), f.withPreview(s.Cover)
	return s
}

func (f *fakePeople) ListPeople(owner string, includeUnnamed bool) ([]faces.PersonSummary, error) {
	f.record("ListPeople %v", includeUnnamed)
	if owner != peopleOwner {
		return nil, faces.ErrOtherAccount
	}
	if f.fault != nil {
		return nil, f.fault
	}
	list := f.named
	if includeUnnamed {
		list = append(append([]faces.PersonSummary{}, f.named...), f.unnamed...)
	}
	out := []faces.PersonSummary{}
	for _, s := range list {
		out = append(out, f.withPreviews(s))
	}
	return out, nil
}

func (f *fakePeople) PersonCard(owner, key string, recent int) (faces.PersonCard, error) {
	f.record("PersonCard %s %d", key, recent)
	if owner != peopleOwner {
		return faces.PersonCard{}, faces.ErrOtherAccount
	}
	if f.cardErr != nil {
		return faces.PersonCard{}, f.cardErr
	}
	c, ok := f.cards[key]
	if !ok {
		return faces.PersonCard{}, faces.ErrNotFound
	}
	c.PersonSummary = f.withPreviews(c.PersonSummary)
	if c.LastWithMe != nil {
		w := f.withPreview(*c.LastWithMe)
		c.LastWithMe = &w
	}
	photos := make([]faces.PhotoRef, 0, len(c.Recent))
	for _, r := range c.Recent {
		photos = append(photos, f.withPreview(r))
	}
	c.Recent = photos
	return c, nil
}

func (f *fakePeople) Resolve(owner, query string) (faces.Resolution, error) {
	f.record("Resolve %s", query)
	if owner != peopleOwner {
		return faces.Resolution{}, faces.ErrOtherAccount
	}
	if f.fault != nil {
		return faces.Resolution{}, f.fault
	}
	r, ok := f.resolve[query]
	if !ok {
		return faces.Resolution{}, faces.ErrNotFound
	}
	return r, nil
}

func (f *fakePeople) PhotosWith(owner string, keys []string) (map[string]bool, error) {
	f.record("PhotosWith %s", strings.Join(keys, ","))
	if owner != peopleOwner {
		return nil, faces.ErrOtherAccount
	}
	if f.withErr != nil {
		return nil, f.withErr
	}
	return f.with[strings.Join(keys, ",")], nil
}

func (f *fakePeople) NamesIn(owner string, photoIDs []string) (map[string][]string, error) {
	f.record("NamesIn %s", strings.Join(photoIDs, ","))
	if owner != peopleOwner {
		return nil, faces.ErrOtherAccount
	}
	if f.fault != nil {
		return nil, f.fault
	}
	out := map[string][]string{}
	for _, id := range photoIDs {
		if n, ok := f.names[id]; ok {
			out[id] = n
		}
	}
	return out, nil
}

func (f *fakePeople) Rename(owner, key, name string) (faces.WriteResult, error) {
	f.record("Rename %s %s", key, name)
	if owner != peopleOwner {
		return faces.WriteResult{}, faces.ErrOtherAccount
	}
	if f.writeErr != nil {
		return faces.WriteResult{}, f.writeErr
	}
	return faces.WriteResult{Key: key, Label: name}, nil
}

func (f *fakePeople) SetAliases(owner, key string, aliases []string) (faces.WriteResult, error) {
	f.record("SetAliases %s [%s]", key, strings.Join(aliases, "|"))
	if owner != peopleOwner {
		return faces.WriteResult{}, faces.ErrOtherAccount
	}
	if f.writeErr != nil {
		return faces.WriteResult{}, f.writeErr
	}
	return faces.WriteResult{Key: key}, nil
}

func (f *fakePeople) Link(owner, key string, l faces.LinkRef) (faces.WriteResult, error) {
	f.record("Link %s %s %s", key, l.Kind, l.Ref)
	if owner != peopleOwner {
		return faces.WriteResult{}, faces.ErrOtherAccount
	}
	if f.writeErr != nil {
		return faces.WriteResult{}, f.writeErr
	}
	return faces.WriteResult{Key: key, Summary: f.summary, Label: f.contact}, nil
}

func (f *fakePeople) Unlink(owner, key string, l faces.LinkRef) (faces.WriteResult, error) {
	f.record("Unlink %s %s %s", key, l.Kind, l.Ref)
	if owner != peopleOwner {
		return faces.WriteResult{}, faces.ErrOtherAccount
	}
	if f.writeErr != nil {
		return faces.WriteResult{}, f.writeErr
	}
	return faces.WriteResult{Key: key, Summary: f.summary, Label: f.contact}, nil
}

func (f *fakePeople) Progress() faces.Status { return f.status }

// Keys as the service gives them: p-<uuid> for persons, g-<n> for groups.
const (
	keyMe    = "p-2f0c8e4a-7b1d-4c39-9a5e-61d0b3c7e2f4"
	keyMom   = "p-8a3d5f17-c2e4-4b6a-9d81-0e7f5c3b2a69"
	keyZhang = "p-5c9b1e2d-3f4a-4e8c-b7d6-a1f2e3d4c5b6"
	keyWang  = "p-0d4e6f81-9a2b-4c3d-8e5f-7a6b5c4d3e2f"
	keyG7    = "g-7"
)

// Every moment is chosen so the home-zone day differs from New York's (the
// tests run the Mac on New York time): a date or time formatted outside the
// home zone shows. The fake fills in their preview paths.
var (
	// 04:15 on 2 June 2019 in Beijing; 16:15 on 1 June in New York.
	meFirst = faces.PhotoRef{ID: "e1a7c3f9-2b4d-4e6a-8c0f-1d3b5a7c9e2f", At: time.Date(2019, 6, 1, 20, 15, 0, 0, time.UTC),
		Kind: "photo", Spot: "中国·浙江省·杭州市·西湖区·灵隐寺", City: "中国·浙江省·杭州市", SameDay: 14}
	// 09:05 on 28 September 2026 in Beijing; 21:05 on the 27th in New York.
	meLast = faces.PhotoRef{ID: "4c8e2a6f-0b9d-4f1e-a3c5-7e9b1d3f5a8c", At: time.Date(2026, 9, 28, 1, 5, 0, 0, time.UTC),
		Kind: "photo", SameDay: 3}
	// 01:30 on 16 February 2018 in Beijing; 12:30 on the 15th in New York.
	momFirst = faces.PhotoRef{ID: "9d2f4b6a-8c1e-4a3d-b5f7-0e2c4a6b8d1f", At: time.Date(2018, 2, 15, 17, 30, 0, 0, time.UTC),
		Kind: "photo", Spot: "中国·浙江省·杭州市·上城区", City: "中国·浙江省·杭州市", SameDay: 6}
	// 10:40 on 13 September 2026 in Beijing; 22:40 on the 12th in New York.
	momLast = faces.PhotoRef{ID: "b8e2d4f6-1a3c-4e5b-9d7f-2c4e6a8b0d1e", At: time.Date(2026, 9, 13, 2, 40, 0, 0, time.UTC),
		Kind: "photo", Spot: "中国·浙江省·杭州市·西湖区·断桥", City: "中国·浙江省·杭州市", SameDay: 8}
	// 妈妈's last photo with me, not her last photo: another day, place and
	// count. 11:20 on 2 August 2026 in Beijing; 23:20 on the 1st in New York.
	momWithMe = faces.PhotoRef{ID: "40c67a4b-79be-44d8-8fe5-032665657b33", At: time.Date(2026, 8, 2, 3, 20, 0, 0, time.UTC),
		Kind: "photo", Spot: "中国·浙江省·杭州市·西湖区·灵隐寺", City: "中国·浙江省·杭州市", SameDay: 4}
	// 07:20 on 13 September 2026 in Beijing; 19:20 on the 12th in New York.
	momVideo = faces.PhotoRef{ID: "c4d1e3f5-7a9b-4c2d-8e6f-0a1b3c5d7e9f", At: time.Date(2026, 9, 12, 23, 20, 0, 0, time.UTC),
		Kind: "video"}
	// 10:10 on 20 July 2024 in Beijing; 22:10 on the 19th in New York.
	g7First = faces.PhotoRef{ID: "5e7a9c1b-3d5f-4b7a-9c1e-3f5b7d9a1c3e", At: time.Date(2024, 7, 20, 2, 10, 0, 0, time.UTC),
		Kind: "photo", City: "中国·江苏省·苏州市", SameDay: 2}
	// 07:50 on 31 August 2026 in Beijing; 19:50 on the 30th in New York.
	g7Last = faces.PhotoRef{ID: "f2b4d6e8-0a1c-4e3f-a5b7-c9d1e3f5a7b9", At: time.Date(2026, 8, 30, 23, 50, 0, 0, time.UTC),
		Kind: "photo", Spot: "中国·上海·徐汇区·武康路", City: "中国·上海", SameDay: 5}
	// #7's representative photo, neither its first nor its last: 09:00 on
	// 4 May 2025 in Beijing; 21:00 on the 3rd in New York.
	g7Cover = faces.PhotoRef{ID: "f950fa03-a27e-45fb-aa72-e9dca908f057", At: time.Date(2025, 5, 4, 1, 0, 0, 0, time.UTC),
		Kind: "photo", City: "中国·上海", SameDay: 3}
)

// Named people have a cover too, as the service gives every identity with
// faces one; list_people shows it only for the unnamed.
var (
	sumMe = faces.PersonSummary{Key: keyMe, Name: "王芳", IsMe: true, Photos: 1240, First: meFirst, Last: meLast, Cover: meLast,
		Links: []faces.LinkInfo{{Kind: personal.LinkWechat, Ref: "wxid_wf2019", Name: "王芳"}}}
	sumMom = faces.PersonSummary{Key: keyMom, Name: "李秀英", Aliases: []string{"妈妈", "老妈"}, Photos: 386, First: momFirst, Last: momLast,
		Cover: momLast, Links: []faces.LinkInfo{
			{Kind: personal.LinkPhoneContact, Ref: "12", Name: "李秀英"},
			{Kind: personal.LinkWechat, Ref: "wxid_lxy1960"},
		}}
	sumZhang = faces.PersonSummary{Key: keyZhang, Name: "张伟"}
	sumG7    = faces.PersonSummary{Key: keyG7, Group: 7, Photos: 52, First: g7First, Last: g7Last, Cover: g7Cover}
)

// peopleFixture is the node's people as the service would list them: me,
// 妈妈 (two 称呼, a phone contact and a WeChat contact), 张伟 (named, photos
// since deleted) and the unnamed group #7.
func peopleFixture() *fakePeople {
	return &fakePeople{
		named:   []faces.PersonSummary{sumMe, sumMom, sumZhang},
		unnamed: []faces.PersonSummary{sumG7},
		cards: map[string]faces.PersonCard{
			keyMom: {PersonSummary: sumMom,
				Years:      []faces.YearCount{{Year: 2018, Count: 26}, {Year: 2025, Count: 140}, {Year: 2026, Count: 220}},
				HasMe:      true,
				LastWithMe: &momWithMe,
				Places:     []faces.PlaceCount{{Label: "中国·浙江省·杭州市", Count: 301}, {Label: "中国·上海", Count: 40}},
				Together:   []faces.Companion{{Label: "我", Count: 212}, {Label: "张伟", Count: 15}},
				Recent:     []faces.PhotoRef{momLast, momVideo}},
			keyMe: {PersonSummary: sumMe,
				Years:    []faces.YearCount{{Year: 2019, Count: 240}, {Year: 2026, Count: 1000}},
				HasMe:    true,
				Together: []faces.Companion{{Label: "李秀英", Count: 212}},
				Recent:   []faces.PhotoRef{meLast}},
			keyZhang: {PersonSummary: sumZhang, HasMe: true},
			keyG7: {PersonSummary: sumG7,
				Years:  []faces.YearCount{{Year: 2024, Count: 20}, {Year: 2026, Count: 32}},
				HasMe:  true,
				Recent: []faces.PhotoRef{g7Last}},
		},
		resolve: map[string]faces.Resolution{
			"我":      {Key: keyMe, Label: "王芳"},
			"妈妈":     {Key: keyMom, Label: "李秀英"},
			"李秀英":    {Key: keyMom, Label: "李秀英"},
			"张伟":     {Key: keyZhang, Label: "张伟"},
			"#7":     {Key: keyG7, Label: "未命名 #7"},
			"未命名 #7": {Key: keyG7, Label: "未命名 #7"},
		},
		status: faces.Status{Enabled: true, Clustered: true, Done: 19237, Total: 19237},
	}
}

// peopleMCP serves the people tools from p, with the Mac on New York time
// and the owner's home zone Asia/Shanghai. p's previews are in a fresh data
// dir whose thumbnails/preview folder exists, as on a plugged-in drive.
func peopleMCP(t *testing.T, p *fakePeople) http.Handler {
	t.Helper()
	macZoneNewYork(t)
	p.thumbs = filepath.Join(t.TempDir(), "thumbnails", "preview")
	if err := os.MkdirAll(p.thumbs, 0o755); err != nil {
		t.Fatal(err)
	}
	return NewHandler(Deps{Media: Media{People: p}, Secret: testSecret, Home: homeShanghai(t)})
}

func TestPeopleToolsFollowPermissions(t *testing.T) {
	h := peopleMCP(t, peopleFixture())
	read := []string{`"list_people"`, `"get_person"`}
	write := []string{`"rename_person"`, `"set_person_aliases"`, `"link_person"`}
	for _, tc := range []struct {
		perms       []string
		read, write bool
	}{
		{[]string{peopleReadPermission}, true, false},
		{[]string{peopleWritePermission}, false, true},
		{[]string{peopleReadPermission, peopleWritePermission}, true, true},
		{[]string{mediaPermission}, false, false},
	} {
		// A token carrying only people permissions is let in.
		rec := do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, tc.perms...)))
		if rec.Code != http.StatusOK {
			t.Fatalf("%v: tools/list code = %d, want 200", tc.perms, rec.Code)
		}
		body := rec.Body.String()
		for _, name := range read {
			if strings.Contains(body, name) != tc.read {
				t.Errorf("%v: listed %s = %v, want %v", tc.perms, name, !tc.read, tc.read)
			}
		}
		for _, name := range write {
			if strings.Contains(body, name) != tc.write {
				t.Errorf("%v: listed %s = %v, want %v", tc.perms, name, !tc.write, tc.write)
			}
		}
	}

	if text, isErr := callText(t, h, "get_person", map[string]any{"person": "妈妈"}, peopleWritePermission); !isErr || text != "令牌缺少 people.read，请在桌面端重新复制 MCP 配置" {
		t.Fatalf("get_person without people.read = %q, %v", text, isErr)
	}
	if text, isErr := callText(t, h, "rename_person", map[string]any{"person": "妈妈", "name": "李秀英"}, peopleReadPermission); !isErr || text != "令牌缺少 people.write，请在桌面端重新复制 MCP 配置" {
		t.Fatalf("rename_person without people.write = %q, %v", text, isErr)
	}
}

func TestPeopleToolsWithoutTheService(t *testing.T) {
	h := NewHandler(Deps{Media: Media{}, Secret: testSecret})
	rec := do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, peopleReadPermission, peopleWritePermission)))
	if body := rec.Body.String(); rec.Code != http.StatusOK || strings.Contains(body, "list_people") || strings.Contains(body, "rename_person") {
		t.Fatalf("tools/list without the people service: %d %s", rec.Code, body)
	}
	for _, tool := range []string{"list_people", "get_person", "rename_person", "set_person_aliases", "link_person"} {
		text, isErr := callText(t, h, tool, map[string]any{"person": "妈妈"}, peopleReadPermission, peopleWritePermission)
		if !isErr || text != "本节点没有开启人物识别" {
			t.Errorf("%s without the people service = %q, %v", tool, text, isErr)
		}
	}
	// The service is checked before the permission (contract §6.12): a token
	// without the tool's permission hears the same.
	for tool, perm := range map[string]string{"list_people": mediaPermission, "rename_person": peopleReadPermission} {
		text, isErr := callText(t, h, tool, map[string]any{"person": "妈妈", "name": "李秀英"}, perm)
		if !isErr || text != "本节点没有开启人物识别" {
			t.Errorf("%s with only %s and without the people service = %q, %v", tool, perm, text, isErr)
		}
	}
}

func TestListPeople(t *testing.T) {
	p := peopleFixture()
	h := peopleMCP(t, p)

	text, isErr := callText(t, h, "list_people", map[string]any{}, peopleReadPermission, contactsPermission, permission)
	want := homeZoneLineShanghai +
		"王芳（我）  照片 1240 张\n" +
		"    第一次：2019-06-02 中国·浙江省·杭州市   最近：2026-09-28\n" +
		"    微信：王芳（wxid_wf2019）\n" +
		"李秀英（称呼：妈妈、老妈）  照片 386 张\n" +
		"    第一次：2018-02-16 中国·浙江省·杭州市   最近：2026-09-13 中国·浙江省·杭州市\n" +
		"    通讯录：李秀英（ct12）   微信：（名字未知）（wxid_lxy1960）\n" +
		"张伟  照片 0 张\n" +
		"    还没有照片\n"
	if isErr || text != want {
		t.Fatalf("list_people:\n%s\nwant:\n%s", text, want)
	}

	// Without contacts.read / wechat.read the links are only marked; with
	// include_unnamed the frequent unnamed group follows, with its cover.
	text, _ = callText(t, h, "list_people", map[string]any{"include_unnamed": true}, peopleReadPermission)
	want = homeZoneLineShanghai +
		"王芳（我）  照片 1240 张\n" +
		"    第一次：2019-06-02 中国·浙江省·杭州市   最近：2026-09-28\n" +
		"    微信：已对上（查看需要 wechat.read）\n" +
		"李秀英（称呼：妈妈、老妈）  照片 386 张\n" +
		"    第一次：2018-02-16 中国·浙江省·杭州市   最近：2026-09-13 中国·浙江省·杭州市\n" +
		"    通讯录：已对上（查看需要 contacts.read）   微信：已对上（查看需要 wechat.read）\n" +
		"张伟  照片 0 张\n" +
		"    还没有照片\n" +
		"未命名 #7  照片 52 张\n" +
		"    第一次：2024-07-20 中国·江苏省·苏州市   最近：2026-08-31 中国·上海\n" +
		"    代表照片：" + p.preview(g7Cover.ID) + "\n"
	if text != want {
		t.Fatalf("list_people include_unnamed:\n%s\nwant:\n%s", text, want)
	}

	text, _ = callText(t, h, "list_people", map[string]any{"include_unnamed": true, "limit": 2}, peopleReadPermission)
	if !strings.HasSuffix(text, "    通讯录：已对上（查看需要 contacts.read）   微信：已对上（查看需要 wechat.read）\n（还有 2 个，提高 limit 查看，最多 200）\n") || strings.Contains(text, "张伟") {
		t.Fatalf("list_people limit 2:\n%s", text)
	}

	// The service says the drive is unplugged: the cover cannot be opened now.
	p.status.Waiting = []string{"移动硬盘未连接"}
	if text, _ := callText(t, h, "list_people", map[string]any{"include_unnamed": true}, peopleReadPermission); !strings.HasSuffix(text, "    代表照片：文件暂时不可用（移动硬盘未连接）\n") {
		t.Fatalf("list_people with the drive unplugged:\n%s", text)
	}

	// With the switch off the service says nothing about the drive (Waiting
	// is nil) while reads keep working: the cover shows while its folder is
	// there, and not once the folder is gone with the drive.
	p.status = faces.Status{}
	if text, _ := callText(t, h, "list_people", map[string]any{"include_unnamed": true}, peopleReadPermission); !strings.HasSuffix(text, "    代表照片："+p.preview(g7Cover.ID)+"\n") {
		t.Fatalf("list_people with the switch off:\n%s", text)
	}
	if err := os.RemoveAll(filepath.Dir(p.thumbs)); err != nil {
		t.Fatal(err)
	}
	if text, _ := callText(t, h, "list_people", map[string]any{"include_unnamed": true}, peopleReadPermission); !strings.HasSuffix(text, "    代表照片：文件暂时不可用（移动硬盘未连接）\n") {
		t.Fatalf("list_people with the switch off and the drive unplugged:\n%s", text)
	}

	if strings.Join(p.calls, "; ") != "ListPeople false; ListPeople true; ListPeople true; ListPeople true; ListPeople true; ListPeople true" {
		t.Fatalf("calls = %v", p.calls)
	}
}

func TestListPeopleLimits(t *testing.T) {
	p := &fakePeople{status: faces.Status{Enabled: true, Clustered: true}}
	for i := 1; i <= 205; i++ {
		p.named = append(p.named, faces.PersonSummary{Key: fmt.Sprintf("p-00000000-0000-4000-8000-%012d", i), Name: fmt.Sprintf("人物%d", i),
			Photos: 3, First: momFirst, Last: momLast})
	}
	h := peopleMCP(t, p)
	for _, tc := range []struct {
		args  map[string]any
		shown int
		more  string
	}{
		{map[string]any{}, 50, "（还有 155 个，提高 limit 查看，最多 200）\n"},
		{map[string]any{"limit": -3}, 50, "（还有 155 个，提高 limit 查看，最多 200）\n"},
		{map[string]any{"limit": 120}, 120, "（还有 85 个，提高 limit 查看，最多 200）\n"},
		{map[string]any{"limit": 500}, 200, "（还有 5 个，提高 limit 查看，最多 200）\n"},
	} {
		text, _ := callText(t, h, "list_people", tc.args, peopleReadPermission)
		if n := strings.Count(text, "  照片 3 张\n"); n != tc.shown || !strings.HasSuffix(text, tc.more) {
			t.Errorf("limit %v: %d shown, ends %q", tc.args["limit"], n, text[strings.LastIndex(text[:len(text)-1], "\n")+1:])
		}
	}
}

func TestListPeopleWhenThereIsNoOne(t *testing.T) {
	p := &fakePeople{}
	h := peopleMCP(t, p)
	call := func(args map[string]any) string {
		t.Helper()
		text, isErr := callText(t, h, "list_people", args, peopleReadPermission)
		if isErr {
			t.Fatalf("list_people %v is an error: %q", args, text)
		}
		return text
	}

	if text := call(map[string]any{}); text != homeZoneLineShanghai+"人物识别已关闭（桌面端 设置 → AI 助手 → 人物识别）。" {
		t.Errorf("switch off: %q", text)
	}
	p.status = faces.Status{Enabled: true, Done: 1200, Total: 19237}
	if text := call(map[string]any{}); text != homeZoneLineShanghai+"人物识别正在进行（已处理 1200/19237 张），还没有归类出人物，请稍后再试。" {
		t.Errorf("not grouped yet: %q", text)
	}
	p.status.Clustered = true
	if text := call(map[string]any{}); text != homeZoneLineShanghai+"还没有起名的人物。在桌面端“人物”页面给常出现的人起名后就能查到；include_unnamed 为 true 时可以先看看常出现但还没起名的人。" {
		t.Errorf("nobody named: %q", text)
	}
	if text := call(map[string]any{"include_unnamed": true}); text != homeZoneLineShanghai+"还没有起名的人物，也还没有常出现的人。" {
		t.Errorf("nobody at all: %q", text)
	}
	// With the switch off, names already given are still listed.
	p.status = faces.Status{}
	p.named = []faces.PersonSummary{sumZhang}
	if text := call(map[string]any{}); text != homeZoneLineShanghai+"张伟  照片 0 张\n    还没有照片\n" {
		t.Errorf("switch off with a named person: %q", text)
	}
}

func TestGetPerson(t *testing.T) {
	p := peopleFixture()
	h := peopleMCP(t, p)

	text, isErr := callText(t, h, "get_person", map[string]any{"person": "妈妈", "recent": 2}, peopleReadPermission, contactsPermission)
	want := homeZoneLineShanghai +
		"李秀英（称呼：妈妈、老妈）\n" +
		"照片：386 张（2018 年 26 张、2025 年 140 张、2026 年 220 张）\n" +
		"第一次出现：2018-02-16 01:30 中国·浙江省·杭州市·上城区（当天 6 张）\n" +
		"最近一次出现：2026-09-13 10:40 中国·浙江省·杭州市·西湖区·断桥（当天 8 张）\n" +
		"最近一次与我的合照：2026-08-02 11:20 中国·浙江省·杭州市·西湖区·灵隐寺（当天 4 张）\n" +
		"常出现的地点：中国·浙江省·杭州市（301 张）、中国·上海（40 张）\n" +
		"常一起出现：我（212 张）、张伟（15 张）\n" +
		"通讯录：李秀英（ct12）\n" +
		"微信：已对上（查看需要 wechat.read）\n" +
		"最近的照片：\n" +
		"    [2026-09-13 10:40] 照片 b8e2d4f6-1a3c-4e5b-9d7f-2c4e6a8b0d1e  中国·浙江省·杭州市·西湖区·断桥\n" +
		"        预览：" + p.preview(momLast.ID) + "\n" +
		"    [2026-09-13 07:20] 视频 c4d1e3f5-7a9b-4c2d-8e6f-0a1b3c5d7e9f\n" +
		"        预览：" + p.preview(momVideo.ID) + "\n"
	if isErr || text != want {
		t.Fatalf("get_person 妈妈:\n%s\nwant:\n%s", text, want)
	}

	// "Me" has no "with me" line.
	text, _ = callText(t, h, "get_person", map[string]any{"person": "我"}, peopleReadPermission, permission)
	want = homeZoneLineShanghai +
		"王芳（我）\n" +
		"照片：1240 张（2019 年 240 张、2026 年 1000 张）\n" +
		"第一次出现：2019-06-02 04:15 中国·浙江省·杭州市·西湖区·灵隐寺（当天 14 张）\n" +
		"最近一次出现：2026-09-28 09:05（当天 3 张）\n" +
		"常一起出现：李秀英（212 张）\n" +
		"微信：王芳（wxid_wf2019）\n" +
		"最近的照片：\n" +
		"    [2026-09-28 09:05] 照片 4c8e2a6f-0b9d-4f1e-a3c5-7e9b1d3f5a8c\n" +
		"        预览：" + p.preview(meLast.ID) + "\n"
	if text != want {
		t.Fatalf("get_person 我:\n%s\nwant:\n%s", text, want)
	}

	// An unnamed group, never with me, while the drive is unplugged.
	p.status.Waiting = []string{"移动硬盘未连接"}
	text, _ = callText(t, h, "get_person", map[string]any{"person": "#7"}, peopleReadPermission)
	want = homeZoneLineShanghai +
		"未命名 #7（还没起名）\n" +
		"照片：52 张（2024 年 20 张、2026 年 32 张）\n" +
		"第一次出现：2024-07-20 10:10（当天 2 张）\n" +
		"最近一次出现：2026-08-31 07:50 中国·上海·徐汇区·武康路（当天 5 张）\n" +
		"最近一次与我的合照：没有\n" +
		"最近的照片：\n" +
		"    [2026-08-31 07:50] 照片 f2b4d6e8-0a1c-4e3f-a5b7-c9d1e3f5a7b9  中国·上海·徐汇区·武康路\n" +
		"        预览：文件暂时不可用（移动硬盘未连接）\n"
	if text != want {
		t.Fatalf("get_person #7:\n%s\nwant:\n%s", text, want)
	}

	// A named person whose photos were all deleted.
	text, _ = callText(t, h, "get_person", map[string]any{"person": "张伟"}, peopleReadPermission)
	if want := homeZoneLineShanghai + "张伟\n照片：0 张（照片已删除）\n最近一次与我的合照：没有\n"; text != want {
		t.Fatalf("get_person 张伟:\n%s\nwant:\n%s", text, want)
	}

	// recent: default 5, at most 20; the card is asked for the resolved key.
	callText(t, h, "get_person", map[string]any{"person": "妈妈", "recent": 50}, peopleReadPermission)
	callText(t, h, "get_person", map[string]any{"person": "妈妈", "recent": 0}, peopleReadPermission)
	if got := strings.Join(p.calls, "; "); got != "Resolve 妈妈; PersonCard "+keyMom+" 2; Resolve 我; PersonCard "+keyMe+" 5; "+
		"Resolve #7; PersonCard g-7 5; Resolve 张伟; PersonCard "+keyZhang+" 5; "+
		"Resolve 妈妈; PersonCard "+keyMom+" 20; Resolve 妈妈; PersonCard "+keyMom+" 5" {
		t.Fatalf("calls = %s", got)
	}

	// Before anyone is set as me (nobody answered 这是你吗？ yet) there is no
	// "with me" line at all.
	zhang := p.cards[keyZhang]
	zhang.HasMe = false
	p.cards[keyZhang] = zhang
	text, _ = callText(t, h, "get_person", map[string]any{"person": "张伟"}, peopleReadPermission)
	if want := homeZoneLineShanghai + "张伟\n照片：0 张（照片已删除）\n"; text != want {
		t.Fatalf("get_person 张伟 with no me yet:\n%s\nwant:\n%s", text, want)
	}

	// With the switch off (Waiting is nil) a preview shows while its folder is
	// there, and is unavailable once the folder is gone with the drive.
	p.status = faces.Status{}
	text, _ = callText(t, h, "get_person", map[string]any{"person": "#7"}, peopleReadPermission)
	if !strings.HasSuffix(text, "        预览："+p.preview(g7Last.ID)+"\n") {
		t.Fatalf("get_person #7 with the switch off:\n%s", text)
	}
	if err := os.RemoveAll(filepath.Dir(p.thumbs)); err != nil {
		t.Fatal(err)
	}
	text, _ = callText(t, h, "get_person", map[string]any{"person": "#7"}, peopleReadPermission)
	if !strings.HasSuffix(text, "        预览：文件暂时不可用（移动硬盘未连接）\n") {
		t.Fatalf("get_person #7 with the switch off and the drive unplugged:\n%s", text)
	}

	if text, isErr := callText(t, h, "get_person", map[string]any{}, peopleReadPermission); !isErr || text != "person 必填。" {
		t.Fatalf("get_person without person = %q, %v", text, isErr)
	}
}

func TestPeopleResolutionMessages(t *testing.T) {
	p := peopleFixture()
	var candidates []faces.PersonSummary
	for i := 1; i <= 12; i++ {
		candidates = append(candidates, faces.PersonSummary{Key: fmt.Sprintf("p-00000000-0000-4000-8000-%012d", i), Name: fmt.Sprintf("王%d", i), Photos: 100 - i})
	}
	candidates[0] = sumMe
	candidates[1] = faces.PersonSummary{Key: keyWang, Aliases: []string{"王老师"}, Photos: 7}
	p.resolve["王"] = faces.Resolution{Candidates: candidates}
	p.resolve["自己"] = faces.Resolution{} // no "me" person yet
	p.resolve["Me"] = faces.Resolution{}
	h := peopleMCP(t, p)

	text, isErr := callText(t, h, "get_person", map[string]any{"person": "王"}, peopleReadPermission)
	want := "\"王\" 对应多个人物，请说明是哪一个（可以用名字或“未命名 #编号”）：\n" +
		"- 王芳（我）  照片 1240 张\n" +
		"- 未命名（称呼：王老师）  照片 7 张\n"
	for i := 3; i <= 10; i++ {
		want += fmt.Sprintf("- 王%d  照片 %d 张\n", i, 100-i)
	}
	if !isErr || text != want {
		t.Fatalf("ambiguous:\n%s\nwant:\n%s", text, want)
	}

	text, isErr = callText(t, h, "get_person", map[string]any{"person": "李四"}, peopleReadPermission)
	if !isErr || text != `找不到人物 "李四"。可以先用 list_people 查看已起名的人物（include_unnamed 为 true 时也列出未起名的）。` {
		t.Fatalf("not found = %q, %v", text, isErr)
	}
	// Me words match case-insensitively (contract §10.6 rule 1): Me is me.
	for _, me := range []string{"自己", "Me"} {
		text, isErr = callText(t, h, "get_person", map[string]any{"person": me}, peopleReadPermission)
		if !isErr || text != "还没有设定哪个人物是你：请在桌面端“人物”页面回答“这是你吗？”，或在人物详情里点“设为我”。" {
			t.Fatalf("no me yet, asked as %q = %q, %v", me, text, isErr)
		}
	}
	// The service answers a hidden "me" with ErrNotFound: the AI hears
	// "not found", never that someone is hidden.
	text, isErr = callText(t, h, "get_person", map[string]any{"person": "本人"}, peopleReadPermission)
	if !isErr || text != `找不到人物 "本人"。可以先用 list_people 查看已起名的人物（include_unnamed 为 true 时也列出未起名的）。` {
		t.Fatalf("hidden me = %q, %v", text, isErr)
	}
	for _, c := range p.calls {
		if strings.HasPrefix(c, "PersonCard") {
			t.Fatalf("a card was read for an unresolved person: %v", p.calls)
		}
	}

	// A person hidden between Resolve and PersonCard reads as not found too.
	p.resolve["王磊"] = faces.Resolution{Key: keyWang, Label: "王磊"}
	text, isErr = callText(t, h, "get_person", map[string]any{"person": "王磊"}, peopleReadPermission)
	if !isErr || text != `找不到人物 "王磊"。可以先用 list_people 查看已起名的人物（include_unnamed 为 true 时也列出未起名的）。` {
		t.Fatalf("card not found = %q, %v", text, isErr)
	}
}

// Answering 这是你吗？ with yes marks a person as me without naming it, the
// usual state on a node: its header is a bare 我 (contract §10.3), never
// 我（我）, and it is not 还没起名 (no cover either, as it is not unnamed).
func TestPeopleHeadersForAMeWithNoName(t *testing.T) {
	first, last := meFirst, meLast
	first.SameDay, last.SameDay = 1, 1
	me := faces.PersonSummary{Key: keyMe, IsMe: true, Photos: 2, First: first, Last: last, Cover: last}
	p := &fakePeople{
		named: []faces.PersonSummary{me},
		cards: map[string]faces.PersonCard{keyMe: {PersonSummary: me,
			Years:  []faces.YearCount{{Year: 2019, Count: 1}, {Year: 2026, Count: 1}},
			HasMe:  true,
			Places: []faces.PlaceCount{{Label: "中国·浙江省·杭州市", Count: 1}},
			Recent: []faces.PhotoRef{meLast, meFirst}}},
		resolve: map[string]faces.Resolution{"我": {Key: keyMe, Label: "我"}},
		status:  faces.Status{Enabled: true, Clustered: true, Done: 19237, Total: 19237},
	}
	h := peopleMCP(t, p)

	text, isErr := callText(t, h, "list_people", map[string]any{"include_unnamed": true}, peopleReadPermission)
	want := homeZoneLineShanghai +
		"我  照片 2 张\n" +
		"    第一次：2019-06-02 中国·浙江省·杭州市   最近：2026-09-28\n"
	if isErr || text != want {
		t.Fatalf("list_people with a nameless me:\n%s\nwant:\n%s", text, want)
	}

	text, isErr = callText(t, h, "get_person", map[string]any{"person": "我"}, peopleReadPermission)
	want = homeZoneLineShanghai +
		"我\n" +
		"照片：2 张（2019 年 1 张、2026 年 1 张）\n" +
		"第一次出现：2019-06-02 04:15 中国·浙江省·杭州市·西湖区·灵隐寺（当天 1 张）\n" +
		"最近一次出现：2026-09-28 09:05（当天 1 张）\n" +
		"常出现的地点：中国·浙江省·杭州市（1 张）\n" +
		"最近的照片：\n" +
		"    [2026-09-28 09:05] 照片 4c8e2a6f-0b9d-4f1e-a3c5-7e9b1d3f5a8c\n" +
		"        预览：" + p.preview(meLast.ID) + "\n" +
		"    [2019-06-02 04:15] 照片 e1a7c3f9-2b4d-4e6a-8c0f-1d3b5a7c9e2f  中国·浙江省·杭州市·西湖区·灵隐寺\n" +
		"        预览：" + p.preview(meFirst.ID) + "\n"
	if isErr || text != want {
		t.Fatalf("get_person 我 with no name:\n%s\nwant:\n%s", text, want)
	}

	// Resolve offers only identities whose name or 称呼 matches (contract
	// §10.6 rules 4-5), so a nameless me is a candidate once it has a 称呼.
	withAlias := me
	withAlias.Aliases = []string{"老王"}
	p.resolve["王"] = faces.Resolution{Candidates: []faces.PersonSummary{withAlias, {Key: keyWang, Name: "王磊", Photos: 7}}}
	text, isErr = callText(t, h, "get_person", map[string]any{"person": "王"}, peopleReadPermission)
	want = "\"王\" 对应多个人物，请说明是哪一个（可以用名字或“未命名 #编号”）：\n" +
		"- 我（称呼：老王）  照片 2 张\n" +
		"- 王磊  照片 7 张\n"
	if !isErr || text != want {
		t.Fatalf("ambiguous with a nameless me:\n%s\nwant:\n%s", text, want)
	}
}

// A person with a 称呼 and no name is named, not unnamed (contract §6.10.3:
// unnamed means no name, 称呼 or me): its header is 未命名 and the 称呼, with
// no （还没起名） and no 代表照片, although the service gives it a cover.
func TestPeopleHeadersForAPersonWithOnlyAnAlias(t *testing.T) {
	// 09:30 on 8 March 2025 in Beijing; 20:30 on the 7th in New York.
	first := faces.PhotoRef{ID: "3233a1d3-990e-4b68-929e-76a97014d7ac", At: time.Date(2025, 3, 8, 1, 30, 0, 0, time.UTC),
		Kind: "photo", Spot: "中国·江苏省·南京市·鼓楼区·南京大学", City: "中国·江苏省·南京市", SameDay: 3}
	// 10:15 on 20 June 2026 in Beijing; 22:15 on the 19th in New York.
	last := faces.PhotoRef{ID: "ff73b91e-e516-4dc2-b54d-ed19543687f5", At: time.Date(2026, 6, 20, 2, 15, 0, 0, time.UTC),
		Kind: "photo", Spot: "中国·江苏省·南京市·玄武区", City: "中国·江苏省·南京市", SameDay: 2}
	// 11:00 on 10 September 2025 in Beijing; 23:00 on the 9th in New York.
	cover := faces.PhotoRef{ID: "d18ab476-698d-4033-9d95-6f162550729a", At: time.Date(2025, 9, 10, 3, 0, 0, 0, time.UTC),
		Kind: "photo", City: "中国·江苏省·南京市", SameDay: 1}
	wang := faces.PersonSummary{Key: keyWang, Aliases: []string{"王老师"}, Photos: 7, First: first, Last: last, Cover: cover}
	p := &fakePeople{
		named: []faces.PersonSummary{wang},
		cards: map[string]faces.PersonCard{keyWang: {PersonSummary: wang,
			Years:  []faces.YearCount{{Year: 2025, Count: 5}, {Year: 2026, Count: 2}},
			HasMe:  true,
			Places: []faces.PlaceCount{{Label: "中国·江苏省·南京市", Count: 7}},
			Recent: []faces.PhotoRef{last, first}}},
		resolve: map[string]faces.Resolution{"王老师": {Key: keyWang, Label: "未命名"}},
		status:  faces.Status{Enabled: true, Clustered: true, Done: 19237, Total: 19237},
	}
	h := peopleMCP(t, p)

	text, isErr := callText(t, h, "list_people", map[string]any{"include_unnamed": true}, peopleReadPermission)
	want := homeZoneLineShanghai +
		"未命名（称呼：王老师）  照片 7 张\n" +
		"    第一次：2025-03-08 中国·江苏省·南京市   最近：2026-06-20 中国·江苏省·南京市\n"
	if isErr || text != want {
		t.Fatalf("list_people with a person known only by a 称呼:\n%s\nwant:\n%s", text, want)
	}

	text, isErr = callText(t, h, "get_person", map[string]any{"person": "王老师"}, peopleReadPermission)
	want = homeZoneLineShanghai +
		"未命名（称呼：王老师）\n" +
		"照片：7 张（2025 年 5 张、2026 年 2 张）\n" +
		"第一次出现：2025-03-08 09:30 中国·江苏省·南京市·鼓楼区·南京大学（当天 3 张）\n" +
		"最近一次出现：2026-06-20 10:15 中国·江苏省·南京市·玄武区（当天 2 张）\n" +
		"最近一次与我的合照：没有\n" +
		"常出现的地点：中国·江苏省·南京市（7 张）\n" +
		"最近的照片：\n" +
		"    [2026-06-20 10:15] 照片 ff73b91e-e516-4dc2-b54d-ed19543687f5  中国·江苏省·南京市·玄武区\n" +
		"        预览：" + p.preview(last.ID) + "\n" +
		"    [2025-03-08 09:30] 照片 3233a1d3-990e-4b68-929e-76a97014d7ac  中国·江苏省·南京市·鼓楼区·南京大学\n" +
		"        预览：" + p.preview(first.ID) + "\n"
	if isErr || text != want {
		t.Fatalf("get_person 王老师:\n%s\nwant:\n%s", text, want)
	}
}

func TestRenamePerson(t *testing.T) {
	p := peopleFixture()
	h := peopleMCP(t, p)
	call := func(args map[string]any) (string, bool) {
		t.Helper()
		return callText(t, h, "rename_person", args, peopleWritePermission)
	}

	if text, isErr := call(map[string]any{"person": "未命名 #7", "name": " 陈静 "}); isErr || text != "已改名：未命名 #7 → 陈静。" {
		t.Fatalf("rename #7 = %q, %v", text, isErr)
	}
	if text, isErr := call(map[string]any{"name": "陈静"}); !isErr || text != "person 必填。" {
		t.Fatalf("no person = %q, %v", text, isErr)
	}
	if text, isErr := call(map[string]any{"person": "妈妈", "name": "  "}); !isErr || text != "name 必填。" {
		t.Fatalf("blank name = %q, %v", text, isErr)
	}
	p.writeErr = faces.ErrBadName
	if text, isErr := call(map[string]any{"person": "妈妈", "name": strings.Repeat("长", 41)}); !isErr || text != "名字不能为空，最多 40 个字" {
		t.Fatalf("refused name = %q, %v", text, isErr)
	}
	if got := strings.Join(p.calls, "; "); got != "Resolve 未命名 #7; Rename g-7 陈静; Resolve 妈妈; Rename "+keyMom+" "+strings.Repeat("长", 41) {
		t.Fatalf("calls = %s", got)
	}
}

func TestSetPersonAliases(t *testing.T) {
	p := peopleFixture()
	h := peopleMCP(t, p)
	call := func(args map[string]any) (string, bool) {
		t.Helper()
		return callText(t, h, "set_person_aliases", args, peopleWritePermission)
	}

	if text, isErr := call(map[string]any{"person": "李秀英", "aliases": []any{"妈妈", " 老妈 ", "", "妈妈"}}); isErr || text != "已设置 李秀英 的称呼：妈妈、老妈。" {
		t.Fatalf("set = %q, %v", text, isErr)
	}
	if text, isErr := call(map[string]any{"person": "李秀英", "aliases": []any{}}); isErr || text != "已清除 李秀英 的称呼。" {
		t.Fatalf("clear = %q, %v", text, isErr)
	}
	if text, isErr := call(map[string]any{"person": "李秀英"}); !isErr || text != "aliases 必填。" {
		t.Fatalf("no aliases = %q, %v", text, isErr)
	}
	p.writeErr = faces.ErrBadAliases
	if text, isErr := call(map[string]any{"person": "李秀英", "aliases": []any{"1", "2", "3", "4", "5", "6", "7", "8", "9"}}); !isErr || text != "称呼最多 8 个，每个最多 20 个字" {
		t.Fatalf("refused aliases = %q, %v", text, isErr)
	}
	if got := strings.Join(p.calls, "; "); got != "Resolve 李秀英; SetAliases "+keyMom+" [妈妈|老妈|妈妈]; Resolve 李秀英; SetAliases "+keyMom+" []; "+
		"Resolve 李秀英; SetAliases "+keyMom+" [1|2|3|4|5|6|7|8|9]" {
		t.Fatalf("calls = %s", got)
	}
}

func TestLinkPerson(t *testing.T) {
	p := peopleFixture()
	h := peopleMCP(t, p)
	all := []string{peopleWritePermission, contactsPermission, permission}

	p.summary, p.contact = "对上联系人：李秀英 ↔ 李秀英", "李秀英"
	if text, isErr := callText(t, h, "link_person", map[string]any{"person": "妈妈", "contact": "ct12"}, all...); isErr || text != "已把 李秀英 对上通讯录联系人 李秀英（ct12）。" {
		t.Fatalf("phone link = %q, %v", text, isErr)
	}
	// The name is the write's Label, whole even when a WeChat remark holds " ↔ ".
	p.summary, p.contact = "对上联系人：李秀英 ↔ 秀英（杭州 ↔ 上海）", "秀英（杭州 ↔ 上海）"
	if text, isErr := callText(t, h, "link_person", map[string]any{"person": "妈妈", "contact": "wxid_lxy1960"}, all...); isErr || text != "已把 李秀英 对上微信联系人 秀英（杭州 ↔ 上海）（wxid_lxy1960）。" {
		t.Fatalf("wechat link = %q, %v", text, isErr)
	}
	p.summary = "取消对上：李秀英 ↔ 秀英（杭州 ↔ 上海）"
	if text, isErr := callText(t, h, "link_person", map[string]any{"person": "妈妈", "contact": "wxid_lxy1960", "remove": true}, all...); isErr || text != "已取消 李秀英 与 秀英（杭州 ↔ 上海） 的对应。" {
		t.Fatalf("unlink = %q, %v", text, isErr)
	}
	// Without a Label (contract §6.10.4 promises only Key and Summary) the
	// name is the summary's last part; a contact with no name is （名字未知）.
	p.summary, p.contact = "对上联系人：李秀英 ↔ 秀英", ""
	if text, isErr := callText(t, h, "link_person", map[string]any{"person": "妈妈", "contact": "wxid_lxy1960"}, all...); isErr || text != "已把 李秀英 对上微信联系人 秀英（wxid_lxy1960）。" {
		t.Fatalf("wechat link without a label = %q, %v", text, isErr)
	}
	p.summary = "对上联系人：李秀英 ↔ "
	if text, isErr := callText(t, h, "link_person", map[string]any{"person": "妈妈", "contact": "ct12"}, all...); isErr || text != "已把 李秀英 对上通讯录联系人 （名字未知）（ct12）。" {
		t.Fatalf("phone link to a contact with no name = %q, %v", text, isErr)
	}
	p.writeErr = faces.ErrNoContact
	if text, isErr := callText(t, h, "link_person", map[string]any{"person": "妈妈", "contact": "ct999"}, all...); !isErr || text != "找不到这个联系人" {
		t.Fatalf("unknown contact = %q, %v", text, isErr)
	}
	want := "Resolve 妈妈; Link " + keyMom + " phone_contact 12; Resolve 妈妈; Link " + keyMom + " wechat wxid_lxy1960; " +
		"Resolve 妈妈; Unlink " + keyMom + " wechat wxid_lxy1960; Resolve 妈妈; Link " + keyMom + " wechat wxid_lxy1960; " +
		"Resolve 妈妈; Link " + keyMom + " phone_contact 12; Resolve 妈妈; Link " + keyMom + " phone_contact 999"
	if got := strings.Join(p.calls, "; "); got != want {
		t.Fatalf("calls = %s\nwant %s", got, want)
	}

	// The contact permission is checked before anything else: nothing about
	// the person or the contact is looked up or changed.
	p.calls = nil
	if text, isErr := callText(t, h, "link_person", map[string]any{"person": "妈妈", "contact": "ct12"}, peopleWritePermission, permission); !isErr || text != "令牌缺少 contacts.read，请在桌面端重新复制 MCP 配置" {
		t.Fatalf("ct without contacts.read = %q, %v", text, isErr)
	}
	if text, isErr := callText(t, h, "link_person", map[string]any{"person": "妈妈", "contact": "wxid_lxy1960", "remove": true}, peopleWritePermission, contactsPermission); !isErr || text != "令牌缺少 wechat.read，请在桌面端重新复制 MCP 配置" {
		t.Fatalf("wxid without wechat.read = %q, %v", text, isErr)
	}
	// Only ct followed by digits alone is a phone contact (contract §10.2):
	// ct12abc is a WeChat id, so it needs wechat.read.
	if text, isErr := callText(t, h, "link_person", map[string]any{"person": "妈妈", "contact": "ct12abc"}, peopleWritePermission, contactsPermission); !isErr || text != "令牌缺少 wechat.read，请在桌面端重新复制 MCP 配置" {
		t.Fatalf("ct12abc without wechat.read = %q, %v", text, isErr)
	}
	if text, isErr := callText(t, h, "link_person", map[string]any{"person": "妈妈"}, all...); !isErr || text != "contact 必填。" {
		t.Fatalf("no contact = %q, %v", text, isErr)
	}
	if text, isErr := callText(t, h, "link_person", map[string]any{"contact": "ct12"}, all...); !isErr || text != "person 必填。" {
		t.Fatalf("no person = %q, %v", text, isErr)
	}
	if len(p.calls) != 0 {
		t.Fatalf("calls without permission or arguments = %v", p.calls)
	}
}

func TestPeopleToolsForAnotherAccount(t *testing.T) {
	p := peopleFixture()
	h := peopleMCP(t, p)
	for tool, args := range map[string]map[string]any{
		"list_people":        {},
		"get_person":         {"person": "妈妈"},
		"rename_person":      {"person": "妈妈", "name": "李秀英"},
		"set_person_aliases": {"person": "妈妈", "aliases": []any{"妈妈"}},
		"link_person":        {"person": "妈妈", "contact": "ct12"},
	} {
		text, isErr := callTextAs(t, h, "u2", tool, args, peopleReadPermission, peopleWritePermission, contactsPermission)
		if !isErr || text != "人物识别只对本节点绑定的账号开放。" {
			t.Errorf("%s for another account = %q, %v", tool, text, isErr)
		}
	}
	for _, c := range p.calls {
		if !strings.HasPrefix(c, "ListPeople") && !strings.HasPrefix(c, "Resolve") {
			t.Fatalf("another account got past the first call: %v", p.calls)
		}
	}
}

// A fault (not a refusal) is a JSON-RPC error, as the photo tools' are: a
// read that fails, a card that fails after the person resolved (never shown
// as "not found"), and a write that fails after the person resolved.
func TestPeopleToolFaultsAreRPCErrors(t *testing.T) {
	rpcErrorOf := func(h http.Handler, tool string, args map[string]any, perms ...string) string {
		t.Helper()
		rec := do(t, h, "tools/call", map[string]any{"name": tool, "arguments": args}, withToken(tokenWith(t, perms...)))
		var resp struct {
			Error *rpcError `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Error == nil {
			return "no JSON-RPC error: " + rec.Body.String()
		}
		return resp.Error.Message
	}

	p := peopleFixture()
	p.fault = errors.New("faces index: database is locked")
	h := peopleMCP(t, p)
	for tool, args := range map[string]map[string]any{"list_people": {}, "get_person": {"person": "妈妈"}} {
		if got := rpcErrorOf(h, tool, args, peopleReadPermission); got != "faces index: database is locked" {
			t.Errorf("%s fault: %s", tool, got)
		}
	}

	p = peopleFixture()
	p.cardErr = errors.New("faces index: database is locked")
	h = peopleMCP(t, p)
	if got := rpcErrorOf(h, "get_person", map[string]any{"person": "妈妈"}, peopleReadPermission); got != "faces index: database is locked" {
		t.Errorf("get_person card fault: %s", got)
	}

	p = peopleFixture()
	p.writeErr = errors.New("database is locked")
	h = peopleMCP(t, p)
	for tool, args := range map[string]map[string]any{
		"rename_person":      {"person": "妈妈", "name": "李秀英"},
		"set_person_aliases": {"person": "妈妈", "aliases": []any{"妈妈"}},
		"link_person":        {"person": "妈妈", "contact": "ct12"},
	} {
		if got := rpcErrorOf(h, tool, args, peopleWritePermission, contactsPermission); got != "database is locked" {
			t.Errorf("%s fault: %s", tool, got)
		}
	}
}

func TestPhotoRefDateAndTimeAreInTheHomeZone(t *testing.T) {
	macZoneNewYork(t)
	loc := homeShanghai(t)()
	if got := photoRefDate(meFirst, loc); got != "2019-06-02" {
		t.Errorf("photoRefDate = %s, want 2019-06-02", got)
	}
	if got := photoRefTime(meFirst, loc); got != "2019-06-02 04:15" {
		t.Errorf("photoRefTime = %s, want 2019-06-02 04:15", got)
	}
}
