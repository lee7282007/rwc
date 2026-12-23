package library

import (
	"errors"
	"testing"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

func aiAlbumID(t *testing.T, s *Service, name string) string {
	t.Helper()
	albums, err := s.Albums()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range albums {
		if a.Name == name {
			if !a.ByAI {
				t.Fatalf("album %q not marked as the AI's", name)
			}
			return a.ID
		}
	}
	t.Fatalf("album %q not listed", name)
	return ""
}

func TestCreateAlbumAndChangeIt(t *testing.T) {
	s, lib, _, _ := serviceFixture(t)
	id, err := s.CreateAlbum("京都之行", []string{"temple"})
	if err != nil || id == "" {
		t.Fatalf("CreateAlbum = %q, %v", id, err)
	}
	if got := aiAlbumID(t, s, "京都之行"); got != id {
		t.Fatalf("listed id %q, want %q", got, id)
	}
	if n, err := s.AddToAlbum("京都之行", []string{"gate"}); err != nil || n != 1 {
		t.Fatalf("AddToAlbum by name = %d, %v", n, err)
	}
	if n, err := s.RemoveFromAlbum(id, []string{"temple"}); err != nil || n != 1 {
		t.Fatalf("RemoveFromAlbum by id = %d, %v", n, err)
	}
	if got := lib.albums["京都之行"]; len(got) != 1 || got[0] != "gate" {
		t.Fatalf("album holds %v, want [gate]", got)
	}
}

// The AI may not touch phone albums or albums the user made.
func TestOrganizeRefusesOtherAlbums(t *testing.T) {
	s, lib, _, _ := serviceFixture(t)
	lib.albums = map[string][]string{"我的收藏": {"desk"}}
	for _, album := range []string{"我的收藏", "album-我的收藏", "日本旅行", "d1/日本旅行"} {
		if _, err := s.AddToAlbum(album, []string{"temple"}); !errors.Is(err, ErrNotAIAlbum) {
			t.Errorf("AddToAlbum(%q) = %v, want ErrNotAIAlbum", album, err)
		}
		if _, err := s.RemoveFromAlbum(album, []string{"desk"}); !errors.Is(err, ErrNotAIAlbum) {
			t.Errorf("RemoveFromAlbum(%q) = %v, want ErrNotAIAlbum", album, err)
		}
	}
	if _, err := s.AddToAlbum("没有这个相册", []string{"temple"}); !errors.Is(err, ErrAlbumNotFound) {
		t.Errorf("unknown album = %v, want ErrAlbumNotFound", err)
	}
	if got := lib.albums["我的收藏"]; len(got) != 1 {
		t.Fatalf("user album changed: %v", got)
	}
}

func TestOrganizeRejectsUnknownPhotos(t *testing.T) {
	s, _, _, _ := serviceFixture(t)
	if _, err := s.CreateAlbum("空", []string{"no-such-photo"}); err == nil {
		t.Fatal("CreateAlbum with an unknown photo succeeded")
	}
	if _, err := s.CreateAlbum("", []string{"temple"}); err == nil {
		t.Fatal("CreateAlbum without a name succeeded")
	}
}

// CreateAlbum must refuse a name that collides with any existing album,
// phone-synced or RWC, rather than making a second album with the same
// name that add_to_album could never tell apart from the first by name.
func TestCreateAlbumRefusesTakenName(t *testing.T) {
	s, _, _, _ := serviceFixture(t)
	if _, err := s.CreateAlbum("日本旅行", nil); !errors.Is(err, ErrAlbumNameTaken) {
		t.Fatalf("CreateAlbum with a taken name = %v, want ErrAlbumNameTaken", err)
	}
}

// A system fault (not a validation refusal) partway through CreateAlbum must
// come back as a plain error, not as one of the sentinel refusals -- and
// since the album is marked as the AI's before it is created, the album and
// its mark survive an AddPhotosToAlbum failure and can be retried.
func TestCreateAlbumSystemFaultIsNotARefusal(t *testing.T) {
	s, lib, _, _ := serviceFixture(t)
	lib.addErr = errors.New("disk full")
	if _, err := s.CreateAlbum("新相册", []string{"temple"}); err == nil {
		t.Fatal("CreateAlbum with a failing AddPhotosToAlbum succeeded")
	} else if IsRefusal(err) {
		t.Fatalf("system fault treated as a refusal: %v", err)
	} else if !errors.Is(err, lib.addErr) {
		t.Fatalf("CreateAlbum error = %v, want to wrap %v", err, lib.addErr)
	}

	lib.addErr = nil
	found := aiAlbumID(t, s, "新相册")
	if n, err := s.AddToAlbum(found, []string{"temple"}); err != nil || n != 1 {
		t.Fatalf("retry AddToAlbum after the fault = %d, %v", n, err)
	}
}

// shared_albums.name has no unique constraint, so add_to_album/remove_from_album
// must cope with two albums sharing a name -- a case the fake library cannot
// represent (it keys RWC albums by name), so this uses the real database.
func TestAddToAlbumAmbiguousSameName(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	x := testIndex(t)
	s := NewService(x, db, newFakeFiles(t), "u1")

	if err := db.CreateAlbum(&model.SharedAlbum{ID: "album-a", Name: "京都之行", CreatedBy: aiCreator, OwnerUserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateAlbum(&model.SharedAlbum{ID: "album-b", Name: "京都之行", CreatedBy: aiCreator, OwnerUserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	if err := x.markAIAlbum("album-a"); err != nil {
		t.Fatal(err)
	}
	if err := x.markAIAlbum("album-b"); err != nil {
		t.Fatal(err)
	}

	if _, err := s.AddToAlbum("京都之行", nil); !errors.Is(err, ErrAmbiguousAlbum) {
		t.Fatalf("ambiguous AddToAlbum by name = %v, want ErrAmbiguousAlbum", err)
	}
	if _, err := s.AddToAlbum("album-a", nil); err != nil {
		t.Fatalf("AddToAlbum by id = %v", err)
	}
}

// When one AI album and one user-made album share a name, the AI one must
// be the one used -- not an ambiguity error, and never the user's.
func TestAddToAlbumPicksAIAlbumOverSameNamedUserAlbum(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	x := testIndex(t)
	if err := db.CreatePhoto(&model.Photo{ID: "pic", Filename: "pic.jpg", MimeType: "image/jpeg", Size: 1, Checksum: "pic", DeviceID: "d1"}); err != nil {
		t.Fatal(err)
	}
	s := NewService(x, db, newFakeFiles(t), "u1")

	if err := db.CreateAlbum(&model.SharedAlbum{ID: "album-user", Name: "旅行", CreatedBy: "d1", OwnerUserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateAlbum(&model.SharedAlbum{ID: "album-ai", Name: "旅行", CreatedBy: aiCreator, OwnerUserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	if err := x.markAIAlbum("album-ai"); err != nil {
		t.Fatal(err)
	}

	if n, err := s.AddToAlbum("旅行", []string{"pic"}); err != nil || n != 1 {
		t.Fatalf("AddToAlbum = %d, %v", n, err)
	}
	ai, err := db.GetAlbum("album-ai")
	if err != nil || ai == nil || ai.PhotoCount != 1 {
		t.Fatalf("AI album = %+v, %v, want PhotoCount 1", ai, err)
	}
	user, err := db.GetAlbum("album-user")
	if err != nil || user == nil || user.PhotoCount != 0 {
		t.Fatalf("user album = %+v, %v, want untouched (PhotoCount 0)", user, err)
	}
}
