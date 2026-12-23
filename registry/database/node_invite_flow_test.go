package database

import "testing"

// The whole point, end to end at the data layer: the owner shares before the
// family member exists, and the node shows up for them once they register.
//
// GetServersByUser is what the phone app calls, and what the storage node asks
// to decide whether to accept a device registration — so if the node appears
// here, backup works.
func TestInvitedFamilyMemberSeesTheNodeAfterRegistering(t *testing.T) {
	db := inviteDB(t)

	// The owner's node.
	if err := db.UpsertNode(&Node{
		NodeID: "node-1", InstanceID: "inst-1", NodeType: "server",
		NodeName: "家里的 Mac mini", Platform: "darwin", ServicePort: 18081,
		UserID: "owner-1",
	}); err != nil {
		t.Fatalf("UpsertNode() error = %v", err)
	}

	// Shared before the family member has installed anything.
	if err := db.InviteNodeMember("node-1", "138 0013 8000", "owner-1"); err != nil {
		t.Fatalf("InviteNodeMember() error = %v", err)
	}

	before, err := db.GetServersByUser("user-2")
	if err != nil {
		t.Fatalf("GetServersByUser() error = %v", err)
	}
	if len(before) != 0 {
		t.Fatalf("an uninvited-yet-unregistered account already saw %d nodes", len(before))
	}

	// They register, and the invite is claimed as part of signing in.
	if _, err := db.ClaimNodeInvites("user-2", "13800138000"); err != nil {
		t.Fatalf("ClaimNodeInvites() error = %v", err)
	}

	after, err := db.GetServersByUser("user-2")
	if err != nil {
		t.Fatalf("GetServersByUser() error = %v", err)
	}
	if len(after) != 1 || after[0].NodeID != "node-1" {
		t.Fatalf("after registering they saw %d nodes, want the shared one", len(after))
	}

	// And the owner keeps their own access, as owner.
	role, err := db.NodeRole("node-1", "owner-1")
	if err != nil {
		t.Fatalf("NodeRole() error = %v", err)
	}
	if role != RoleOwner {
		t.Errorf("owner's role = %q, want %q", role, RoleOwner)
	}
}

// Revoking has to actually take the node away again.
func TestRemovingAMemberHidesTheNodeAgain(t *testing.T) {
	db := inviteDB(t)
	if err := db.UpsertNode(&Node{
		NodeID: "node-1", InstanceID: "inst-1", NodeType: "server",
		NodeName: "Mac", Platform: "darwin", ServicePort: 18081, UserID: "owner-1",
	}); err != nil {
		t.Fatalf("UpsertNode() error = %v", err)
	}
	if err := db.AddNodeMember("node-1", "user-2", RoleMember); err != nil {
		t.Fatalf("AddNodeMember() error = %v", err)
	}

	if err := db.RemoveNodeMember("node-1", "user-2"); err != nil {
		t.Fatalf("RemoveNodeMember() error = %v", err)
	}

	got, err := db.GetServersByUser("user-2")
	if err != nil {
		t.Fatalf("GetServersByUser() error = %v", err)
	}
	if len(got) != 0 {
		t.Errorf("a removed member still saw %d nodes", len(got))
	}
}
