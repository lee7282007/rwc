package database

import "testing"

func openOrgDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// The 全员相册 waits for a second user: alone on the node, it would be one
// more empty album in the owner's list.
func TestAllUsersAlbumWaitsForASecondUser(t *testing.T) {
	db := openOrgDB(t)
	if id, err := db.EnsureAllUsersAlbum("owner-1"); err != nil || id != "" {
		t.Fatalf("single user: EnsureAllUsersAlbum() = %q, %v; want none", id, err)
	}

	if _, err := db.IssueDeviceCredential("phone-2", "user-2"); err != nil {
		t.Fatalf("IssueDeviceCredential() error = %v", err)
	}
	id, err := db.EnsureAllUsersAlbum("owner-1")
	if err != nil || id == "" {
		t.Fatalf("two users: EnsureAllUsersAlbum() = %q, %v; want an album", id, err)
	}
	a, _ := db.GetAlbum(id)
	if a.Name != AllUsersAlbumName || a.Audience != AudienceAll || a.OwnerUserID != "owner-1" {
		t.Errorf("album = %+v, want the owner's %s shared with all", a, AllUsersAlbumName)
	}

	// Renamed, it is still the one: no second album appears.
	if err := db.UpdateAlbum(id, "公司相册"); err != nil {
		t.Fatal(err)
	}
	again, _ := db.EnsureAllUsersAlbum("owner-1")
	if again != id {
		t.Errorf("EnsureAllUsersAlbum() made %q, want the existing %q", again, id)
	}
}

// An album shared with all reaches every user of the node, one who joins
// later included, and nobody the node never registered.
func TestAudienceAllReachesEveryNodeUser(t *testing.T) {
	db := openOrgDB(t)
	_ = db.AddNodeUser("owner-1")
	newAlbum(t, db, "a1", "全员相册", "owner-1")
	if err := db.SetAlbumAudience("a1", AudienceAll); err != nil {
		t.Fatal(err)
	}

	if ok, _ := db.AlbumVisibleTo("a1", "late-user"); ok {
		t.Fatal("an account the node never registered sees the album")
	}
	if _, err := db.IssueDeviceCredential("phone-9", "late-user"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := db.AlbumVisibleTo("a1", "late-user"); !ok {
		t.Error("a user who joined later does not see the album shared with all")
	}
	if role, _ := db.AlbumRole("a1", "late-user"); role != RoleContributor {
		t.Errorf("role = %q, want contributor", role)
	}
	list, _ := db.ListAlbums("late-user")
	if !albumNames(list)["全员相册"] {
		t.Error("the album shared with all is missing from the user's list")
	}
}

// A group's grant reaches its members with the group's role.
func TestGroupGrantReachesItsMembers(t *testing.T) {
	db := openOrgDB(t)
	newAlbum(t, db, "a1", "项目资料", "owner-1")
	gid, err := db.CreateGroup("设计部", []string{"user-2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.GrantAlbumToGroup("a1", gid, RoleViewer); err != nil {
		t.Fatal(err)
	}
	if ok, _ := db.AlbumVisibleTo("a1", "user-2"); !ok {
		t.Error("a group member does not see the album granted to the group")
	}
	if ok, _ := db.AlbumVisibleTo("a1", "user-3"); ok {
		t.Error("someone outside the group sees the album")
	}
	if role, _ := db.AlbumRole("a1", "user-2"); role != RoleViewer {
		t.Errorf("role = %q, want viewer", role)
	}
	// A direct place stronger than the group's wins.
	if err := db.SetAlbumMemberRole("a1", "user-2", RoleContributor); err != nil {
		t.Fatal(err)
	}
	if role, _ := db.AlbumRole("a1", "user-2"); role != RoleContributor {
		t.Errorf("role = %q, want contributor", role)
	}
}

// Stage 4's "member" rows could add photos, so they are contributors; and
// setting a role never demotes the album's owner.
func TestRolesKeepLegacyMembersAndTheOwner(t *testing.T) {
	db := openOrgDB(t)
	newAlbum(t, db, "a1", "旧相册", "owner-1")
	if _, err := db.conn.Exec(`INSERT INTO shared_album_members (album_id, user_id, role) VALUES ('a1', 'old', 'member')`); err != nil {
		t.Fatal(err)
	}
	if role, _ := db.AlbumRole("a1", "old"); role != RoleContributor {
		t.Errorf("legacy member role = %q, want contributor", role)
	}
	if err := db.SetAlbumMemberRole("a1", "owner-1", RoleViewer); err != nil {
		t.Fatal(err)
	}
	if role, _ := db.AlbumRole("a1", "owner-1"); role != RoleOwner {
		t.Errorf("owner role = %q after a grant, want owner", role)
	}
}

// The 「显示共享给我的照片」 timeline: my photos and those shared with me,
// never someone's unshared ones; the total agrees.
func TestTimelineWithShared(t *testing.T) {
	db := openOrgDB(t)
	addOwnedPhoto(t, db, "mine", "user-b", "phone-b", 0, 0)
	addOwnedPhoto(t, db, "shared", "user-a", "phone-a", 0, 0)
	addOwnedPhoto(t, db, "private", "user-a", "phone-a", 0, 0)
	newAlbum(t, db, "a1", "活动", "user-a")
	if err := db.AddPhotosToAlbum("a1", []string{"shared"}, "device-1"); err != nil {
		t.Fatal(err)
	}
	if err := db.AddAlbumMember("a1", "user-b"); err != nil {
		t.Fatal(err)
	}

	got, err := db.ListPhotosWithShared("user-b", nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, p := range got {
		ids[p.ID] = true
	}
	if len(got) != 2 || !ids["mine"] || !ids["shared"] {
		t.Errorf("timeline = %v, want mine and shared", idsOf(got))
	}
	if n, _ := db.CountPhotosWithShared("user-b"); n != 2 {
		t.Errorf("count = %d, want 2", n)
	}
}
