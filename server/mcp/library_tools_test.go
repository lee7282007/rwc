package mcp

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/vision"
)

// libraryHandler serves a real main database, storage and index with two
// photos in Kyoto and one with text.
func libraryHandler(t *testing.T) (http.Handler, string) {
	t.Helper()
	dataDir := t.TempDir()
	store, err := storage.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	return libraryHandlerWithStore(t, store), dataDir
}

// libraryHandlerWithStore is libraryHandler's seeding, but takes the store so
// a test can pass one that reports Available() == false (drive unplugged).
func libraryHandlerWithStore(t *testing.T, store *storage.Storage) http.Handler {
	t.Helper()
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
	lat, lon := 34.99490, 135.78501
	at := time.Date(2025, 4, 3, 10, 21, 0, 0, time.Local)
	for i, id := range []string{"temple", "desk"} {
		p := &model.Photo{ID: id, Filename: id + ".jpg", MimeType: "image/jpeg", Size: 1, Checksum: id, DeviceID: "d1", TakenAt: &at}
		if i == 0 {
			p.Latitude, p.Longitude = &lat, &lon
		}
		if err := db.CreatePhoto(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := idx.SavePlace(library.Place{Key: "34.995,135.785", Country: "日本", Province: "京都府", City: "京都市", District: "东山区", Name: "清水寺", POI: "清水寺"}); err != nil {
		t.Fatal(err)
	}
	if err := idx.SaveAnalysis("desk", library.Analysis{Text: "发票 抬头 某某公司", Labels: []vision.Label{{ID: "document", Confidence: 0.91}}, Source: "original"}); err != nil {
		t.Fatal(err)
	}
	svc := library.NewService(idx, db, store, "owner-1")
	return NewHandler(Deps{Media: Media{DB: db, Store: store, Library: svc}, Secret: testSecret})
}

func TestSearchPhotosByPlaceAndText(t *testing.T) {
	h, dataDir := libraryHandler(t)
	text, isErr := callText(t, h, "search_photos", map[string]any{"place": "京都"})
	if isErr || !strings.Contains(text, "照片 temple  日本·京都府·京都市·东山区·清水寺") ||
		!strings.Contains(text, "预览："+filepath.Join(dataDir, "thumbnails", "preview", "temple.jpg")) || strings.Contains(text, "desk") {
		t.Fatalf("search_photos place=京都:\n%s", text)
	}
	text, _ = callText(t, h, "search_photos", map[string]any{"text": "发票"})
	if !strings.Contains(text, "照片 desk") || !strings.Contains(text, "图中文字：发票 抬头 某某公司") || !strings.Contains(text, "标签：document") {
		t.Fatalf("search_photos text=发票:\n%s", text)
	}
	text, _ = callText(t, h, "search_photos", map[string]any{"place": "巴黎"})
	if !strings.Contains(text, "没有找到") {
		t.Fatalf("no match:\n%s", text)
	}
}

func TestGetPhotoAndListPlaces(t *testing.T) {
	h, _ := libraryHandler(t)
	text, isErr := callText(t, h, "get_photo", map[string]any{"id": "desk"})
	if isErr || !strings.Contains(text, "图中文字：\n发票 抬头 某某公司") || !strings.Contains(text, "document（0.91）") {
		t.Fatalf("get_photo:\n%s", text)
	}
	if text, isErr := callText(t, h, "get_photo", map[string]any{"id": "nope"}); !isErr || !strings.Contains(text, "找不到") {
		t.Fatalf("get_photo nope = %q, %v", text, isErr)
	}
	text, _ = callText(t, h, "list_places", map[string]any{})
	if !strings.Contains(text, "日本·京都府·京都市：1 张，2025-04-03") {
		t.Fatalf("list_places:\n%s", text)
	}
}

// TestLibraryToolsSayDriveUnpluggedForFiles covers a store whose root is
// unreachable (e.g. the external drive is unplugged): OriginalPath's glob
// and the constructed preview path both come up the same as a genuinely
// missing file, but the message must distinguish "unplugged" from "not
// found" by checking Available() first.
func TestLibraryToolsSayDriveUnpluggedForFiles(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	store, err := storage.New(filepath.Join(blocked, "data"))
	if err != nil {
		t.Fatal(err)
	}
	if store.Available() {
		t.Fatal("expected an unavailable store for this test")
	}
	h := libraryHandlerWithStore(t, store)

	text, isErr := callText(t, h, "get_photo", map[string]any{"id": "desk"})
	if isErr {
		t.Fatalf("get_photo isErr, text=%q", text)
	}
	if !strings.Contains(text, "预览：文件暂时不可用（移动硬盘未连接）") || !strings.Contains(text, "原图：文件暂时不可用（移动硬盘未连接）") {
		t.Fatalf("get_photo with unavailable store:\n%s", text)
	}

	text, _ = callText(t, h, "search_photos", map[string]any{"place": "京都"})
	if !strings.Contains(text, "预览：文件暂时不可用（移动硬盘未连接）") {
		t.Fatalf("search_photos with unavailable store:\n%s", text)
	}
}

// The drive unplugged while the node runs leaves the store's flag true; the
// tools still say the files cannot be opened now.
func TestLibraryToolsSayDriveUnpluggedAtRuntime(t *testing.T) {
	h, dataDir := libraryHandler(t)
	if err := os.RemoveAll(filepath.Join(dataDir, "originals")); err != nil {
		t.Fatal(err)
	}
	text, _ := callText(t, h, "get_photo", map[string]any{"id": "desk"})
	if !strings.Contains(text, "预览：文件暂时不可用（移动硬盘未连接）") || !strings.Contains(text, "原图：文件暂时不可用（移动硬盘未连接）") {
		t.Fatalf("get_photo after the drive was unplugged:\n%s", text)
	}
}

// TestGetPhotoCoordinatesOnlyBeforePlaceLookup covers a photo with GPS whose
// place name has not been looked up yet: the 地点 line must show the
// coordinates and say the name is still pending, not print an empty label
// with dangling parens.
func TestGetPhotoCoordinatesOnlyBeforePlaceLookup(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idx, err := library.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	lat, lon := 40.0, 116.0
	at := time.Date(2025, 5, 1, 9, 0, 0, 0, time.Local)
	if err := db.CreatePhoto(&model.Photo{ID: "pending", Filename: "pending.jpg", MimeType: "image/jpeg", Size: 1,
		Checksum: "pending", DeviceID: "d1", TakenAt: &at, Latitude: &lat, Longitude: &lon}); err != nil {
		t.Fatal(err)
	}
	svc := library.NewService(idx, db, store, "owner-1")
	h := NewHandler(Deps{Media: Media{DB: db, Store: store, Library: svc}, Secret: testSecret})

	text, isErr := callText(t, h, "get_photo", map[string]any{"id": "pending"})
	if isErr || !strings.Contains(text, "地点：坐标 40.00000,116.00000（地名还在查询中）") {
		t.Fatalf("get_photo coordinates-only:\n%s", text)
	}
}

// TestListAlbumsListsPhoneAndRWCAlbums covers a phone-synced album and a
// RWC (user-made) album together, checking each gets the right kind
// label and photo count. AI-made albums are covered in Task 7.
func TestListAlbumsListsPhoneAndRWCAlbums(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idx, err := library.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })

	at := time.Date(2025, 6, 1, 8, 0, 0, 0, time.Local)
	for _, id := range []string{"p1", "p2"} {
		if err := db.CreatePhoto(&model.Photo{ID: id, Filename: id + ".jpg", MimeType: "image/jpeg", Size: 1,
			Checksum: id, DeviceID: "d1", TakenAt: &at}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SaveLocalAlbumMemberships("d1", "p1", "", []model.LocalAlbum{{LocalID: "a1", Name: "手机相册A"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateAlbum(&model.SharedAlbum{ID: "album1", Name: "标准相册", CreatedBy: "d1", OwnerUserID: "owner-1"}); err != nil {
		t.Fatal(err)
	}
	if err := db.AddPhotosToAlbum("album1", []string{"p2"}, "owner-1"); err != nil {
		t.Fatal(err)
	}

	svc := library.NewService(idx, db, store, "owner-1")
	h := NewHandler(Deps{Media: Media{DB: db, Store: store, Library: svc}, Secret: testSecret})

	text, isErr := callText(t, h, "list_albums", map[string]any{})
	if isErr {
		t.Fatalf("list_albums isErr, text=%q", text)
	}
	if !strings.Contains(text, "手机相册A（手机相册，1 张，id d1/a1）") {
		t.Fatalf("list_albums missing phone album:\n%s", text)
	}
	if !strings.Contains(text, "标准相册（任我存相册，1 张，id album1）") {
		t.Fatalf("list_albums missing RWC album:\n%s", text)
	}
}

// TestGetPhotoUntranscribedVideoPointsAtRequestTranscript covers a video
// whose transcript has never been queued (Transcript is nil, not just
// empty): get_photo should say so and name the tool that queues it, rather
// than silently omitting the "转写" line.
func TestGetPhotoUntranscribedVideoPointsAtRequestTranscript(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idx, err := library.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	at := time.Date(2025, 4, 3, 10, 21, 0, 0, time.Local)
	if err := db.CreatePhoto(&model.Photo{ID: "clip", Filename: "clip.mov", MimeType: "video/quicktime", Size: 1,
		Checksum: "clip", DeviceID: "d1", TakenAt: &at}); err != nil {
		t.Fatal(err)
	}
	svc := library.NewService(idx, db, store, "owner-1")
	h := NewHandler(Deps{Media: Media{DB: db, Store: store, Library: svc}, Secret: testSecret})

	text, isErr := callText(t, h, "get_photo", map[string]any{"id": "clip"})
	if isErr || !strings.Contains(text, "转写：还没有（可用 request_transcript 提前排队）") {
		t.Fatalf("get_photo untranscribed video:\n%s", text)
	}
}

// Videos store taken_at in UTC; the tools show every time, and count every
// day, in the owner's home zone, as their descriptions say.
func TestLibraryToolsShowHomeZoneTimes(t *testing.T) {
	macZoneNewYork(t)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idx, err := library.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	at := time.Date(2025, 4, 3, 1, 21, 0, 0, time.UTC)
	lat, lon := 34.99490, 135.78501
	if err := db.CreatePhoto(&model.Photo{ID: "clip", Filename: "clip.mov", MimeType: "video/quicktime", Size: 1,
		Checksum: "clip", DeviceID: "d1", TakenAt: &at, Latitude: &lat, Longitude: &lon}); err != nil {
		t.Fatal(err)
	}
	if err := idx.SavePlace(library.Place{Key: "34.995,135.785", Country: "日本", Province: "京都府", City: "京都市", Name: "清水寺"}); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Deps{Media: Media{DB: db, Store: store, Library: library.NewService(idx, db, store, "owner-1")},
		Secret: testSecret, Home: homeShanghai(t)})

	if text, _ := callText(t, h, "search_photos", map[string]any{}); !strings.Contains(text, "[2025-04-03 09:21] 视频 clip") {
		t.Errorf("search_photos:\n%s", text)
	}
	if text, _ := callText(t, h, "get_photo", map[string]any{"id": "clip"}); !strings.Contains(text, "拍摄时间：2025-04-03 09:21:00") {
		t.Errorf("get_photo:\n%s", text)
	}
	// 01:21 UTC on 3 April is 09:21 on 3 April here; a UTC time 20:00 on 2
	// April would still be 3 April here, which list_places must show.
	late := time.Date(2025, 4, 2, 20, 0, 0, 0, time.UTC)
	if err := db.CreatePhoto(&model.Photo{ID: "late", Filename: "late.mov", MimeType: "video/quicktime", Size: 1,
		Checksum: "late", DeviceID: "d1", TakenAt: &late, Latitude: &lat, Longitude: &lon}); err != nil {
		t.Fatal(err)
	}
	if text, _ := callText(t, h, "list_places", map[string]any{}); !strings.Contains(text, "日本·京都府·京都市：2 张，2025-04-03\n") {
		t.Errorf("list_places:\n%s", text)
	}
}

func TestLibraryToolsNeedMediaRead(t *testing.T) {
	h, _ := libraryHandler(t)
	text, isErr := callText(t, h, "search_photos", map[string]any{}, permission)
	if !isErr || !strings.Contains(text, "media.read") {
		t.Fatalf("search_photos without media.read = %q, %v", text, isErr)
	}
}

func TestOrganizeToolsNeedTheirPermission(t *testing.T) {
	h, _ := libraryHandler(t)
	text, isErr := callText(t, h, "create_album", map[string]any{"name": "京都", "photo_ids": []any{"temple"}})
	if !isErr || !strings.Contains(text, "media.organize") {
		t.Fatalf("create_album without media.organize = %q, %v", text, isErr)
	}
	// A read-only token is not even shown the album tools.
	body := do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, mediaPermission))).Body.String()
	if !strings.Contains(body, "search_photos") || strings.Contains(body, "create_album") {
		t.Fatalf("tools/list for a media.read token:\n%s", body)
	}
	body = do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, mediaPermission, organizePermission))).Body.String()
	if !strings.Contains(body, "create_album") {
		t.Fatalf("tools/list with media.organize lacks create_album:\n%s", body)
	}
}

func TestCreateAlbumThenChangeOnlyIt(t *testing.T) {
	h, _ := libraryHandler(t)
	perms := []string{mediaPermission, organizePermission}
	text, isErr := callText(t, h, "create_album", map[string]any{"name": "京都之行", "photo_ids": []any{"temple"}}, perms...)
	if isErr || !strings.Contains(text, "已建相册「京都之行」") {
		t.Fatalf("create_album = %q, %v", text, isErr)
	}
	if text, _ := callText(t, h, "list_albums", map[string]any{}, perms...); !strings.Contains(text, "京都之行（AI 建的相册，1 张") {
		t.Fatalf("list_albums:\n%s", text)
	}
	if text, isErr := callText(t, h, "add_to_album", map[string]any{"album": "京都之行", "photo_ids": []any{"desk"}}, perms...); isErr || !strings.Contains(text, "加入 1 张") {
		t.Fatalf("add_to_album = %q, %v", text, isErr)
	}
	if text, isErr := callText(t, h, "remove_from_album", map[string]any{"album": "京都之行", "photo_ids": []any{"temple"}}, perms...); isErr || !strings.Contains(text, "移出 1 张") {
		t.Fatalf("remove_from_album = %q, %v", text, isErr)
	}
	if text, isErr := callText(t, h, "add_to_album", map[string]any{"album": "不存在", "photo_ids": []any{"desk"}}, perms...); !isErr || !strings.Contains(text, "找不到这个相册") {
		t.Fatalf("add_to_album unknown = %q, %v", text, isErr)
	}
}
