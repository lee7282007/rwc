package database

import "testing"

func inviteDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestNormalizePhoneIgnoresHowItWasTyped(t *testing.T) {
	// The owner types a number from memory; the member registered from their
	// own handset. These have to meet.
	for _, typed := range []string{
		"13800138000", "138 0013 8000", "138-0013-8000",
		"+8613800138000", "+86 138 0013 8000", "(138)00138000",
	} {
		if got := NormalizePhone(typed); got != "13800138000" {
			t.Errorf("NormalizePhone(%q) = %q, want 13800138000", typed, got)
		}
	}
}

// An invite is what makes the natural order work: the owner wants to add family
// before those people have installed anything.
func TestClaimingAnInviteGrantsMembership(t *testing.T) {
	db := inviteDB(t)

	if err := db.InviteNodeMember("node-1", "138 0013 8000", "owner-1"); err != nil {
		t.Fatalf("InviteNodeMember() error = %v", err)
	}

	// They register later, typing the number the way their phone shows it.
	claimed, err := db.ClaimNodeInvites("user-2", "+8613800138000")
	if err != nil {
		t.Fatalf("ClaimNodeInvites() error = %v", err)
	}
	if claimed != 1 {
		t.Fatalf("claimed = %d, want 1", claimed)
	}

	role, err := db.NodeRole("node-1", "user-2")
	if err != nil {
		t.Fatalf("NodeRole() error = %v", err)
	}
	if role != RoleMember {
		t.Errorf("role = %q, want %q", role, RoleMember)
	}
}

// Claiming runs on every login, so it has to be free the rest of the time.
func TestClaimingIsIdempotent(t *testing.T) {
	db := inviteDB(t)
	if err := db.InviteNodeMember("node-1", "13800138000", "owner-1"); err != nil {
		t.Fatalf("InviteNodeMember() error = %v", err)
	}

	if _, err := db.ClaimNodeInvites("user-2", "13800138000"); err != nil {
		t.Fatalf("first claim error = %v", err)
	}
	again, err := db.ClaimNodeInvites("user-2", "13800138000")
	if err != nil {
		t.Fatalf("second claim error = %v", err)
	}
	if again != 0 {
		t.Errorf("second claim took %d invites, want 0", again)
	}
}

// A claimed invite must not linger in the owner's pending list.
func TestClaimingClearsThePendingInvite(t *testing.T) {
	db := inviteDB(t)
	if err := db.InviteNodeMember("node-1", "13800138000", "owner-1"); err != nil {
		t.Fatalf("InviteNodeMember() error = %v", err)
	}
	if _, err := db.ClaimNodeInvites("user-2", "13800138000"); err != nil {
		t.Fatalf("ClaimNodeInvites() error = %v", err)
	}

	pending, err := db.ListNodeInvites("node-1")
	if err != nil {
		t.Fatalf("ListNodeInvites() error = %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("pending = %+v, want empty", pending)
	}
}

func TestInvitingTwiceDoesNotDuplicate(t *testing.T) {
	db := inviteDB(t)
	for i := 0; i < 3; i++ {
		if err := db.InviteNodeMember("node-1", "13800138000", "owner-1"); err != nil {
			t.Fatalf("InviteNodeMember() error = %v", err)
		}
	}

	pending, err := db.ListNodeInvites("node-1")
	if err != nil {
		t.Fatalf("ListNodeInvites() error = %v", err)
	}
	if len(pending) != 1 {
		t.Errorf("pending = %d, want 1", len(pending))
	}
}

// An invite reaches exactly the node it was made for.
func TestAnInviteDoesNotLeakToOtherNodes(t *testing.T) {
	db := inviteDB(t)
	if err := db.InviteNodeMember("node-1", "13800138000", "owner-1"); err != nil {
		t.Fatalf("InviteNodeMember() error = %v", err)
	}
	if _, err := db.ClaimNodeInvites("user-2", "13800138000"); err != nil {
		t.Fatalf("ClaimNodeInvites() error = %v", err)
	}

	if role, _ := db.NodeRole("node-2", "user-2"); role != "" {
		t.Errorf("user-2 gained role %q on an unrelated node", role)
	}
}

func TestCancellingAnInvite(t *testing.T) {
	db := inviteDB(t)
	if err := db.InviteNodeMember("node-1", "13800138000", "owner-1"); err != nil {
		t.Fatalf("InviteNodeMember() error = %v", err)
	}
	if err := db.CancelNodeInvite("node-1", "138 0013 8000"); err != nil {
		t.Fatalf("CancelNodeInvite() error = %v", err)
	}

	pending, _ := db.ListNodeInvites("node-1")
	if len(pending) != 0 {
		t.Errorf("pending = %+v, want empty after cancelling", pending)
	}

	// And it must not spring back to life when they register.
	claimed, _ := db.ClaimNodeInvites("user-2", "13800138000")
	if claimed != 0 {
		t.Errorf("a cancelled invite was still claimed (%d)", claimed)
	}
}

// A number with no digits is not an invite; storing it would sit in the owner's
// list forever matching nobody.
func TestInviteRejectsAnUnusablePhone(t *testing.T) {
	db := inviteDB(t)
	if err := db.InviteNodeMember("node-1", "   ", "owner-1"); err == nil {
		t.Error("want an error for a blank phone number")
	}
	pending, _ := db.ListNodeInvites("node-1")
	if len(pending) != 0 {
		t.Errorf("pending = %+v, want empty", pending)
	}
}

func TestMigrationIsRerunnable(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("first Open() error = %v", err)
	}
	if err := db.InviteNodeMember("node-1", "13800138000", "owner-1"); err != nil {
		t.Fatalf("InviteNodeMember() error = %v", err)
	}
	db.Close()

	db2, err := Open(dir)
	if err != nil {
		t.Fatalf("second Open() error = %v", err)
	}
	defer db2.Close()

	pending, err := db2.ListNodeInvites("node-1")
	if err != nil {
		t.Fatalf("ListNodeInvites() error = %v", err)
	}
	if len(pending) != 1 {
		t.Errorf("pending after reopen = %d, want 1", len(pending))
	}
}

// Registration stores whatever the member typed, so an exact lookup misses
// numbers that differ only in formatting — and an invite for someone already
// registered would leave them waiting until their next login.
func TestFindUserMatchesAcrossPhoneFormats(t *testing.T) {
	db := inviteDB(t)
	if err := db.CreateUser(&User{
		ID: "user-2", Phone: "+8613800138000", NetworkUser: "pb_user2",
	}); err != nil {
		t.Fatalf("CreateUser() error = %v", err)
	}

	for _, typed := range []string{"13800138000", "138 0013 8000", "+8613800138000"} {
		got, err := db.FindUserByNormalizedPhone(typed)
		if err != nil {
			t.Fatalf("FindUserByNormalizedPhone(%q) error = %v", typed, err)
		}
		if got == nil || got.ID != "user-2" {
			t.Errorf("FindUserByNormalizedPhone(%q) = %v, want user-2", typed, got)
		}
	}
}

func TestFindUserReturnsNothingForAStranger(t *testing.T) {
	db := inviteDB(t)
	got, err := db.FindUserByNormalizedPhone("13900000009")
	if err != nil {
		t.Fatalf("FindUserByNormalizedPhone() error = %v", err)
	}
	if got != nil {
		t.Errorf("got %v, want nil", got)
	}
}
