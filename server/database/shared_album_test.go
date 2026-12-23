package database

import (
	"testing"

	"github.com/lee7282007/rwc/server/model"
)

func newAlbum(t *testing.T, db *DB, id, name, owner string) *model.SharedAlbum {
	t.Helper()
	a := &model.SharedAlbum{ID: id, Name: name, CreatedBy: "device-1", OwnerUserID: owner}
	if err := db.CreateAlbum(a); err != nil {
		t.Fatalf("CreateAlbum(%s) error = %v", id, err)
	}
	return a
}

func albumNames(albums []*model.SharedAlbum) map[string]bool {
	out := map[string]bool{}
	for _, a := range albums {
		out[a.Name] = true
	}
	return out
}

// Creating an album must make its creator a member, or they would immediately
// lose sight of the album they just made.
func TestCreateAlbumSeedsItsOwnerAsMember(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	newAlbum(t, db, "a1", "Trip", "user-a")

	visible, err := db.AlbumVisibleTo("a1", "user-a")
	if err != nil {
		t.Fatalf("AlbumVisibleTo() error = %v", err)
	}
	if !visible {
		t.Error("the creator cannot see their own album")
	}

	members, err := db.ListAlbumMembers("a1")
	if err != nil {
		t.Fatalf("ListAlbumMembers() error = %v", err)
	}
	if len(members) != 1 || members[0].UserID != "user-a" || members[0].Role != "owner" {
		t.Errorf("members = %+v, want one owner user-a", members)
	}
}

func TestAlbumListsAreScopedToMembership(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	newAlbum(t, db, "a1", "Mine", "user-a")
	newAlbum(t, db, "a2", "Theirs", "user-b")

	mine, err := db.ListAlbums("user-a")
	if err != nil {
		t.Fatalf("ListAlbums() error = %v", err)
	}
	if got := albumNames(mine); len(got) != 1 || !got["Mine"] {
		t.Errorf("user-a saw %v, want only Mine", got)
	}

	// The node's owner is unscoped, same rule as photos.
	all, err := db.ListAlbums("")
	if err != nil {
		t.Fatalf("ListAlbums(all) error = %v", err)
	}
	if len(all) != 2 {
		t.Errorf("unscoped list returned %d albums, want 2", len(all))
	}
}

func TestSharingAnAlbumMakesItVisibleToTheMember(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	newAlbum(t, db, "a1", "Family", "user-a")
	if visible, _ := db.AlbumVisibleTo("a1", "user-b"); visible {
		t.Fatal("user-b could see the album before being added")
	}

	if err := db.AddAlbumMember("a1", "user-b"); err != nil {
		t.Fatalf("AddAlbumMember() error = %v", err)
	}

	if visible, _ := db.AlbumVisibleTo("a1", "user-b"); !visible {
		t.Error("user-b still cannot see the album after being added")
	}
	if got := albumNames(mustListAlbums(t, db, "user-b")); !got["Family"] {
		t.Errorf("user-b's album list = %v, want Family", got)
	}
}

func TestRemovingAMemberTakesTheAlbumAway(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	newAlbum(t, db, "a1", "Family", "user-a")
	if err := db.AddAlbumMember("a1", "user-b"); err != nil {
		t.Fatalf("AddAlbumMember() error = %v", err)
	}
	if err := db.RemoveAlbumMember("a1", "user-b"); err != nil {
		t.Fatalf("RemoveAlbumMember() error = %v", err)
	}

	if visible, _ := db.AlbumVisibleTo("a1", "user-b"); visible {
		t.Error("a removed member can still see the album")
	}
}

// Removing the owner would leave an album nobody can administer.
func TestTheAlbumOwnerCannotBeRemoved(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	newAlbum(t, db, "a1", "Family", "user-a")
	if err := db.RemoveAlbumMember("a1", "user-a"); err != nil {
		t.Fatalf("RemoveAlbumMember() error = %v", err)
	}

	if visible, _ := db.AlbumVisibleTo("a1", "user-a"); !visible {
		t.Error("the album owner was removed from their own album")
	}
}

// The point of stage 4: a photo I do not own becomes reachable because it is in
// an album I am a member of.
func TestSharedAlbumPhotosBecomeVisible(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	addOwnedPhoto(t, db, "hers", "user-a", "phone-a", 0, 0)
	addOwnedPhoto(t, db, "private", "user-a", "phone-a", 0, 0)
	newAlbum(t, db, "a1", "Family", "user-a")
	if err := db.AddPhotosToAlbum("a1", []string{"hers"}, "device-1"); err != nil {
		t.Fatalf("AddPhotosToAlbum() error = %v", err)
	}
	if err := db.AddAlbumMember("a1", "user-b"); err != nil {
		t.Fatalf("AddAlbumMember() error = %v", err)
	}

	visible, err := db.VisibleIDs("user-b", []string{"hers", "private"})
	if err != nil {
		t.Fatalf("VisibleIDs() error = %v", err)
	}
	if !visible["hers"] {
		t.Error("a photo shared with user-b is not visible to them")
	}
	if visible["private"] {
		t.Error("a photo that was never shared leaked through the album")
	}
}

// Sharing reaches the photo, not the whole account. The main timeline stays
// scoped to what you uploaded — the same way Photos keeps shared albums apart
// from your own library.
func TestSharedPhotosDoNotJoinTheTimeline(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	addOwnedPhoto(t, db, "hers", "user-a", "phone-a", 0, 0)
	addOwnedPhoto(t, db, "mine", "user-b", "phone-b", 0, 0)
	newAlbum(t, db, "a1", "Family", "user-a")
	if err := db.AddPhotosToAlbum("a1", []string{"hers"}, "device-1"); err != nil {
		t.Fatalf("AddPhotosToAlbum() error = %v", err)
	}
	if err := db.AddAlbumMember("a1", "user-b"); err != nil {
		t.Fatalf("AddAlbumMember() error = %v", err)
	}

	got, err := db.ListPhotos("user-b", nil, 50)
	if err != nil {
		t.Fatalf("ListPhotos() error = %v", err)
	}
	if len(got) != 1 || got[0].ID != "mine" {
		t.Errorf("timeline = %v, want only the photos user-b uploaded", idsOf(got))
	}
}

// Migration runs on every start.
func TestAlbumMigrationIsRerunnable(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("first Open() error = %v", err)
	}
	newAlbum(t, db, "a1", "Family", "user-a")
	db.Close()

	db2, err := Open(dir)
	if err != nil {
		t.Fatalf("second Open() error = %v", err)
	}
	defer db2.Close()

	if visible, _ := db2.AlbumVisibleTo("a1", "user-a"); !visible {
		t.Error("album membership did not survive a reopen")
	}
}

func mustListAlbums(t *testing.T, db *DB, user string) []*model.SharedAlbum {
	t.Helper()
	albums, err := db.ListAlbums(user)
	if err != nil {
		t.Fatalf("ListAlbums(%s) error = %v", user, err)
	}
	return albums
}
