package database

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func addLibraryPhoto(t *testing.T, db *DB, id, mime, clientAssetID string, taken time.Time) {
	t.Helper()
	if err := db.CreatePhoto(&model.Photo{ID: id, Filename: id + ".jpg", MimeType: mime, Size: 1, Checksum: id,
		DeviceID: "d1", ClientAssetID: clientAssetID, TakenAt: &taken}); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryPhotosSkipsLiveMotionClips(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Now()
	addLibraryPhoto(t, db, "still", "image/jpeg", "A", now)
	addLibraryPhoto(t, db, "motion", "video/quicktime", "A"+liveSuffix, now)
	addLibraryPhoto(t, db, "clip", "video/mp4", "B", now.Add(-time.Hour))
	photos, err := db.LibraryPhotos()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range photos {
		ids = append(ids, p.ID)
	}
	if len(ids) != 2 || ids[0] != "still" || ids[1] != "clip" {
		t.Fatalf("LibraryPhotos = %v, want the still then the video, no motion clip", ids)
	}
}

func TestAlbumsAcrossPhoneAndRWC(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Now()
	addLibraryPhoto(t, db, "p1", "image/jpeg", "", now)
	addLibraryPhoto(t, db, "p2", "image/jpeg", "", now)
	if err := db.SaveLocalAlbumMemberships("d1", "p1", "", []model.LocalAlbum{{LocalID: "L1", Name: "日本旅行"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateAlbum(&model.SharedAlbum{ID: "s1", Name: "日本旅行精选", CreatedBy: "d1"}); err != nil {
		t.Fatal(err)
	}
	if err := db.AddPhotosToAlbum("s1", []string{"p2"}, "d1"); err != nil {
		t.Fatal(err)
	}

	ids, err := db.AlbumPhotoIDs("日本旅行")
	if err != nil || !ids["p1"] || !ids["p2"] {
		t.Fatalf("AlbumPhotoIDs(日本旅行) = %v, %v; want both albums' photos (substring match)", ids, err)
	}
	names, err := db.PhotoAlbumNames("p2")
	if err != nil || len(names) != 1 || names[0] != "日本旅行精选" {
		t.Fatalf("PhotoAlbumNames(p2) = %v, %v", names, err)
	}
	albums, err := db.LibraryAlbums()
	if err != nil || len(albums) != 2 {
		t.Fatalf("LibraryAlbums = %+v, %v", albums, err)
	}
	for _, a := range albums {
		if a.Count != 1 || (a.Name == "日本旅行") != a.Phone {
			t.Fatalf("album %+v: want count 1, phone only for the synced one", a)
		}
	}
}

func TestTranscriptProgressCountsLibraryVideos(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Now()
	addLibraryPhoto(t, db, "v1", "video/mp4", "", now)
	addLibraryPhoto(t, db, "v2", "video/mp4", "", now)
	addLibraryPhoto(t, db, "p1", "image/jpeg", "", now)
	if err := db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptNoSpeech}); err != nil {
		t.Fatal(err)
	}
	done, total, err := db.TranscriptProgress()
	if err != nil || done != 1 || total != 2 {
		t.Fatalf("TranscriptProgress = %d/%d, %v; want 1/2", done, total, err)
	}
}

func TestAlbumPhotoIDsMatchesLiterally(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Now()
	// Create photos for percent-wildcard test
	addLibraryPhoto(t, db, "p1", "image/jpeg", "", now)
	addLibraryPhoto(t, db, "p2", "image/jpeg", "", now)
	// Create photos for underscore-wildcard test
	addLibraryPhoto(t, db, "p3", "image/jpeg", "", now)
	addLibraryPhoto(t, db, "p4", "image/jpeg", "", now)

	// Album with % in name
	if err := db.SaveLocalAlbumMemberships("d1", "p1", "", []model.LocalAlbum{{LocalID: "L1", Name: "100%纪念"}}); err != nil {
		t.Fatal(err)
	}
	// Album that would match with % wildcard if not escaped
	if err := db.SaveLocalAlbumMemberships("d1", "p2", "", []model.LocalAlbum{{LocalID: "L2", Name: "100纪念"}}); err != nil {
		t.Fatal(err)
	}
	// Album with _ in name
	if err := db.SaveLocalAlbumMemberships("d1", "p3", "", []model.LocalAlbum{{LocalID: "L3", Name: "Q1_出游"}}); err != nil {
		t.Fatal(err)
	}
	// Album that would match with _ wildcard if not escaped
	if err := db.SaveLocalAlbumMemberships("d1", "p4", "", []model.LocalAlbum{{LocalID: "L4", Name: "Q12出游"}}); err != nil {
		t.Fatal(err)
	}

	// Search for "100%" — should only match "100%纪念" (p1), not "100纪念" (p2)
	ids, err := db.AlbumPhotoIDs("100%")
	if err != nil {
		t.Fatalf("AlbumPhotoIDs(100%%) = _, %v; want nil error", err)
	}
	if !ids["p1"] || ids["p2"] {
		t.Fatalf("AlbumPhotoIDs(100%%) = %v; want only p1, not p2 (wildcard not escaped)", ids)
	}

	// Search for "Q1_" — should only match "Q1_出游" (p3), not "Q12出游" (p4)
	ids, err = db.AlbumPhotoIDs("Q1_")
	if err != nil {
		t.Fatalf("AlbumPhotoIDs(Q1_) = _, %v; want nil error", err)
	}
	if !ids["p3"] || ids["p4"] {
		t.Fatalf("AlbumPhotoIDs(Q1_) = %v; want only p3, not p4 (wildcard not escaped)", ids)
	}
}
