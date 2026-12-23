package mcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/vision"
)

// Photo ids as the node gives them (uuid.New().String()).
const (
	beachID  = "3f6a2c1e-8d4b-4f7a-9e21-5b0c7d8e9f10" // 10:30 on 2 August 2025 in Beijing, at 朱家尖, in the album 家庭, a sign read from it
	dinnerID = "7c9e1b2d-4a5f-4e6c-8b3a-2d1f0e9c8b7a" // 19:10 on 1 August 2025 in Beijing, no position
	parkID   = "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d" // a video, 17:00 on 30 July 2025 in Beijing
)

// peopleLibraryHandler serves the photo tools over a real main database,
// storage and index holding three items from the owner's iPhone, with p as
// the people service. The beach photo has text and a label read from it, so
// its hit has a 图中文字/标签 line after 预览. The Mac runs on New York time;
// the home zone is Asia/Shanghai. p == nil leaves the people service out.
func peopleLibraryHandler(t *testing.T, p *fakePeople) (http.Handler, string) {
	t.Helper()
	macZoneNewYork(t)
	dataDir := t.TempDir()
	store, err := storage.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	idx, err := library.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	nameDevice(t, db, iphoneID, "iPhone 15 Pro")
	lat, lon := 29.98762, 122.20618
	for _, ph := range []*model.Photo{
		{ID: beachID, Filename: "IMG_4821.HEIC", MimeType: "image/heic", Size: 2_400_000, Width: 4032, Height: 3024,
			TakenAt: ptrTime(time.Date(2025, 8, 2, 2, 30, 0, 0, time.UTC)), Latitude: &lat, Longitude: &lon},
		{ID: dinnerID, Filename: "IMG_4790.HEIC", MimeType: "image/heic", Size: 1_900_000, Width: 4032, Height: 3024,
			TakenAt: ptrTime(time.Date(2025, 8, 1, 11, 10, 0, 0, time.UTC))},
		{ID: parkID, Filename: "IMG_4702.MOV", MimeType: "video/quicktime", Size: 48_000_000, Width: 1920, Height: 1080,
			TakenAt: ptrTime(time.Date(2025, 7, 30, 9, 0, 0, 0, time.UTC))},
	} {
		ph.Checksum, ph.DeviceID, ph.OwnerUserID = phoneFP(ph.ID), iphoneID, peopleOwner
		if err := db.CreatePhoto(ph); err != nil {
			t.Fatal(err)
		}
	}
	if err := idx.SavePlace(library.Place{Key: "29.988,122.206", Country: "中国", Province: "浙江省", City: "舟山市", District: "普陀区", Name: "朱家尖", POI: "南沙"}); err != nil {
		t.Fatal(err)
	}
	if err := idx.SaveAnalysis(beachID, library.Analysis{Text: "南沙海滩 浴场", Labels: []vision.Label{{ID: "beach", Confidence: 0.92}}, Source: "original"}); err != nil {
		t.Fatal(err)
	}
	const albumID = "d5e6f7a8-b9c0-4d1e-8f2a-3b4c5d6e7f80"
	if err := db.CreateAlbum(&model.SharedAlbum{ID: albumID, Name: "家庭", CreatedBy: iphoneID, OwnerUserID: peopleOwner}); err != nil {
		t.Fatal(err)
	}
	if err := db.AddPhotosToAlbum(albumID, []string{beachID}, iphoneID); err != nil {
		t.Fatal(err)
	}
	media := Media{DB: db, Store: store, Library: library.NewService(idx, db, store, peopleOwner)}
	if p != nil {
		media.People = p
	}
	return NewHandler(Deps{Media: media, Secret: testSecret, Home: homeShanghai(t)}), dataDir
}

func ptrTime(t time.Time) *time.Time { return &t }

// photoPeopleFixture is peopleFixture plus who is in the three photos and
// which of them hold both me and 妈妈. NamesIn labels as the service does:
// "我" first (never the me person's name), then names, then 未命名 #n.
func photoPeopleFixture() *fakePeople {
	p := peopleFixture()
	p.names = map[string][]string{beachID: {"我", "李秀英"}, dinnerID: {"李秀英", "未命名 #7"}}
	p.with = map[string]map[string]bool{
		keyMe + "," + keyMom: {beachID: true},
		keyMom:               {beachID: true, dinnerID: true},
	}
	return p
}

func TestSearchPhotosByPerson(t *testing.T) {
	p := photoPeopleFixture()
	h, dataDir := peopleLibraryHandler(t, p)
	preview := func(id string) string { return filepath.Join(dataDir, "thumbnails", "preview", id+".jpg") }

	// Several people in one photo: names split on , ， 、 or ;, trimmed, with
	// empty names dropped. 人物 comes right after 预览, before 图中文字/标签.
	want := homeZoneLineShanghai +
		"[2025-08-02 10:30] 照片 " + beachID + "  中国·浙江省·舟山市·普陀区·南沙（iPhone 15 Pro）\n" +
		"    预览：" + preview(beachID) + "\n" +
		"    人物：我、李秀英\n" +
		"    图中文字：南沙海滩 浴场   标签：beach\n"
	for _, person := range []string{"我，妈妈", "我,妈妈", "我、妈妈", " 我 ; 妈妈 ;"} {
		p.calls = nil
		text, isErr := callText(t, h, "search_photos", map[string]any{"person": person}, mediaPermission, peopleReadPermission)
		if isErr || text != want {
			t.Fatalf("search_photos person=%q:\n%s\nwant:\n%s", person, text, want)
		}
		if got := strings.Join(p.calls, "; "); got != "Resolve 我; Resolve 妈妈; PhotosWith "+keyMe+","+keyMom+"; NamesIn "+beachID {
			t.Fatalf("person=%q: calls = %s", person, got)
		}
	}

	// The person filter combines with the others.
	text, _ := callText(t, h, "search_photos", map[string]any{"person": "妈妈", "place": "舟山"}, mediaPermission, peopleReadPermission)
	if !strings.Contains(text, beachID) || strings.Contains(text, dinnerID) {
		t.Fatalf("search_photos person=妈妈 place=舟山:\n%s", text)
	}
	// Someone in no photo finds nothing (an empty set, not "any photo").
	text, isErr := callText(t, h, "search_photos", map[string]any{"person": "张伟"}, mediaPermission, peopleReadPermission)
	if isErr || text != homeZoneLineShanghai+"没有找到符合条件的照片或视频。" {
		t.Fatalf("search_photos person=张伟 = %q, %v", text, isErr)
	}
}

func TestSearchPhotosPersonRefusals(t *testing.T) {
	p := photoPeopleFixture()
	h, _ := peopleLibraryHandler(t, p)

	// The first name that does not resolve answers; no photos are looked up.
	text, isErr := callText(t, h, "search_photos", map[string]any{"person": "我, 李四"}, mediaPermission, peopleReadPermission)
	if !isErr || text != `找不到人物 "李四"。可以先用 list_people 查看已起名的人物（include_unnamed 为 true 时也列出未起名的）。` {
		t.Fatalf("unknown person = %q, %v", text, isErr)
	}
	p.resolve["王"] = faces.Resolution{Candidates: []faces.PersonSummary{sumMe, {Key: keyWang, Name: "王磊", Photos: 7}}}
	text, isErr = callText(t, h, "search_photos", map[string]any{"person": "王"}, mediaPermission, peopleReadPermission)
	if want := "\"王\" 对应多个人物，请说明是哪一个（可以用名字或“未命名 #编号”）：\n- 王芳（我）  照片 1240 张\n- 王磊  照片 7 张\n"; !isErr || text != want {
		t.Fatalf("ambiguous person = %q, %v", text, isErr)
	}
	if got := strings.Join(p.calls, "; "); got != "Resolve 我; Resolve 李四; Resolve 王" {
		t.Fatalf("calls = %s", got)
	}

	p.calls = nil
	if text, isErr := callText(t, h, "search_photos", map[string]any{"person": "妈妈"}, mediaPermission); !isErr || text != "令牌缺少 people.read，请在桌面端重新复制 MCP 配置" {
		t.Fatalf("person without people.read = %q, %v", text, isErr)
	}
	if len(p.calls) != 0 {
		t.Fatalf("calls without people.read = %v", p.calls)
	}
	if text, isErr := callTextAs(t, h, "u2", "search_photos", map[string]any{"person": "妈妈"}, mediaPermission, peopleReadPermission); !isErr || text != "人物识别只对本节点绑定的账号开放。" {
		t.Fatalf("person for another account = %q, %v", text, isErr)
	}

	// PhotosWith failing after the names resolved never reads as "no photos":
	// a person hidden in between is the service's refusal (contract §6.10.2:
	// a hidden key → ErrNotFound), and any other error is a JSON-RPC error.
	p.withErr = faces.ErrNotFound
	if text, isErr := callText(t, h, "search_photos", map[string]any{"person": "妈妈"}, mediaPermission, peopleReadPermission); !isErr || text != "找不到这个人物" {
		t.Fatalf("person hidden after it resolved = %q, %v", text, isErr)
	}
	p.withErr = errors.New("faces index: database is locked")
	rec := do(t, h, "tools/call", map[string]any{"name": "search_photos", "arguments": map[string]any{"person": "妈妈"}}, withToken(tokenWith(t, mediaPermission, peopleReadPermission)))
	var resp struct {
		Error *rpcError `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Error == nil || resp.Error.Message != "faces index: database is locked" {
		t.Fatalf("search_photos with a PhotosWith fault: %s", rec.Body.String())
	}

	// Without the service that is the answer, checked before the token's
	// people.read (contract §10.5 steps 1 and 2).
	h, _ = peopleLibraryHandler(t, nil)
	if text, isErr := callText(t, h, "search_photos", map[string]any{"person": "妈妈"}, mediaPermission, peopleReadPermission); !isErr || text != "本节点没有开启人物识别" {
		t.Fatalf("person without the people service = %q, %v", text, isErr)
	}
	if text, isErr := callText(t, h, "search_photos", map[string]any{"person": "妈妈"}, mediaPermission); !isErr || text != "本节点没有开启人物识别" {
		t.Fatalf("person without the people service or people.read = %q, %v", text, isErr)
	}
}

// Every hit names the people in it, but only for a token with people.read;
// without it the answer is exactly what it was before people existed.
func TestSearchPhotosNamesThePeople(t *testing.T) {
	p := photoPeopleFixture()
	h, dataDir := peopleLibraryHandler(t, p)
	preview := func(id string) string { return filepath.Join(dataDir, "thumbnails", "preview", id+".jpg") }
	plain := homeZoneLineShanghai +
		"[2025-08-02 10:30] 照片 " + beachID + "  中国·浙江省·舟山市·普陀区·南沙（iPhone 15 Pro）\n" +
		"    预览：" + preview(beachID) + "\n" +
		"    图中文字：南沙海滩 浴场   标签：beach\n" +
		"[2025-08-01 19:10] 照片 " + dinnerID + "（iPhone 15 Pro）\n" +
		"    预览：" + preview(dinnerID) + "\n" +
		"[2025-07-30 17:00] 视频 " + parkID + "（iPhone 15 Pro）\n" +
		"    预览：" + preview(parkID) + "\n"

	// 人物 comes right after 预览, before the beach photo's 图中文字/标签 line.
	text, isErr := callText(t, h, "search_photos", map[string]any{}, mediaPermission, peopleReadPermission)
	want := homeZoneLineShanghai +
		"[2025-08-02 10:30] 照片 " + beachID + "  中国·浙江省·舟山市·普陀区·南沙（iPhone 15 Pro）\n" +
		"    预览：" + preview(beachID) + "\n" +
		"    人物：我、李秀英\n" +
		"    图中文字：南沙海滩 浴场   标签：beach\n" +
		"[2025-08-01 19:10] 照片 " + dinnerID + "（iPhone 15 Pro）\n" +
		"    预览：" + preview(dinnerID) + "\n" +
		"    人物：李秀英、未命名 #7\n" +
		"[2025-07-30 17:00] 视频 " + parkID + "（iPhone 15 Pro）\n" +
		"    预览：" + preview(parkID) + "\n"
	if isErr || text != want {
		t.Fatalf("search_photos with people.read:\n%s\nwant:\n%s", text, want)
	}
	if got := strings.Join(p.calls, "; "); got != "NamesIn "+beachID+","+dinnerID+","+parkID {
		t.Fatalf("calls = %s", got)
	}

	p.calls = nil
	if text, _ := callText(t, h, "search_photos", map[string]any{}, mediaPermission); text != plain {
		t.Fatalf("search_photos without people.read:\n%s\nwant:\n%s", text, plain)
	}
	if len(p.calls) != 0 {
		t.Fatalf("calls without people.read = %v", p.calls)
	}
	// Another account's token still gets its photos, without names.
	if text, _ := callTextAs(t, h, "u2", "search_photos", map[string]any{}, mediaPermission, peopleReadPermission); text != plain {
		t.Fatalf("search_photos for another account:\n%s\nwant:\n%s", text, plain)
	}
	// A fault naming the people (not a refusal) is a JSON-RPC error.
	p.fault = errors.New("faces index: database is locked")
	rec := do(t, h, "tools/call", map[string]any{"name": "search_photos", "arguments": map[string]any{}}, withToken(tokenWith(t, mediaPermission, peopleReadPermission)))
	var resp struct {
		Error *rpcError `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Error == nil || resp.Error.Message != "faces index: database is locked" {
		t.Fatalf("search_photos with a NamesIn fault: %s", rec.Body.String())
	}
	h, _ = peopleLibraryHandler(t, nil)
	if text, _ := callText(t, h, "search_photos", map[string]any{}, mediaPermission, peopleReadPermission); strings.Contains(text, "人物：") {
		t.Fatalf("search_photos without the people service:\n%s", text)
	}
}

func TestGetPhotoNamesThePeople(t *testing.T) {
	p := photoPeopleFixture()
	h, dataDir := peopleLibraryHandler(t, p)

	// 人物 follows 相册 and precedes 分辨率.
	text, isErr := callText(t, h, "get_photo", map[string]any{"id": beachID}, mediaPermission, peopleReadPermission)
	want := homeZoneLineShanghai +
		"照片 " + beachID + "\n" +
		"拍摄时间：2025-08-02 10:30:00\n" +
		"设备：iPhone 15 Pro\n" +
		"地点：中国·浙江省·舟山市·普陀区·南沙（坐标 29.98762,122.20618）\n" +
		"相册：家庭\n" +
		"人物：我、李秀英\n" +
		"分辨率：4032×3024，大小 2.4 MB\n" +
		"预览：" + filepath.Join(dataDir, "thumbnails", "preview", beachID+".jpg") + "\n" +
		"原图：找不到文件\n" +
		"图中文字：\n南沙海滩 浴场\n" +
		"场景标签：beach（0.92）\n"
	if isErr || text != want {
		t.Fatalf("get_photo with an album:\n%s\nwant:\n%s", text, want)
	}
	// Without an album line it follows the last of 拍摄时间 / 设备 / 地点.
	text, _ = callText(t, h, "get_photo", map[string]any{"id": dinnerID}, mediaPermission, peopleReadPermission)
	if !strings.Contains(text, "设备：iPhone 15 Pro\n人物：李秀英、未命名 #7\n分辨率：4032×3024，大小 1.9 MB\n") {
		t.Fatalf("get_photo without an album:\n%s", text)
	}
	// Nobody recognized: no line.
	if text, _ := callText(t, h, "get_photo", map[string]any{"id": parkID}, mediaPermission, peopleReadPermission); strings.Contains(text, "人物：") {
		t.Fatalf("get_photo with nobody in it:\n%s", text)
	}
	if text, _ := callText(t, h, "get_photo", map[string]any{"id": beachID}, mediaPermission); strings.Contains(text, "人物：") || !strings.Contains(text, "相册：家庭\n分辨率：") {
		t.Fatalf("get_photo without people.read:\n%s", text)
	}
	// A fault naming the people (not a refusal) is a JSON-RPC error.
	p.fault = errors.New("faces index: database is locked")
	rec := do(t, h, "tools/call", map[string]any{"name": "get_photo", "arguments": map[string]any{"id": beachID}}, withToken(tokenWith(t, mediaPermission, peopleReadPermission)))
	var resp struct {
		Error *rpcError `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Error == nil || resp.Error.Message != "faces index: database is locked" {
		t.Fatalf("get_photo with a NamesIn fault: %s", rec.Body.String())
	}
}

func TestSearchPhotosDescribesThePersonFilter(t *testing.T) {
	var def toolDef
	for _, d := range libraryToolDefs() {
		if d.Name == "search_photos" {
			def = d
		}
	}
	var schema struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(def.InputSchema, &schema); err != nil || schema.Properties["person"]["type"] != "string" {
		t.Fatalf("search_photos schema = %s (%v)", def.InputSchema, err)
	}
	for _, part := range []string{
		"device（设备名）、person（照片里认出的人：名字、称呼、“我”或“未命名 #编号”；多人用逗号分隔表示同框，如 我,妈妈；需要 people.read）、kind（",
		"每项列出照片里认出的人（需要 people.read）。时间按常用时区",
	} {
		if !strings.Contains(def.Description, part) {
			t.Errorf("search_photos description lacks %q:\n%s", part, def.Description)
		}
	}
}
