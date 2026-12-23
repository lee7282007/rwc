package database

import "testing"

func mustNode(t *testing.T, db *DB, nodeID, userID string) {
	t.Helper()
	n := &Node{
		NodeID: nodeID, InstanceID: nodeID + "-inst", NodeType: "server",
		NodeName: nodeID, Platform: "darwin", ServicePort: 18081,
		BackupEnabled: true, UserID: userID,
	}
	if err := db.UpsertNode(n); err != nil {
		t.Fatalf("UpsertNode(%s) error = %v", nodeID, err)
	}
}

// The migration must not make a node vanish from its owner's list: lookups
// switch from nodes.user_id to the membership table, so every existing owner
// needs a membership row seeded.
func TestExistingOwnersKeepTheirNodes(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	mustNode(t, db, "node-a", "user-1")

	// Re-run migrate, as happens on every registry start.
	if err := db.migrate(); err != nil {
		t.Fatalf("migrate() error = %v", err)
	}

	got, err := db.GetServersByUser("user-1")
	if err != nil {
		t.Fatalf("GetServersByUser() error = %v", err)
	}
	if len(got) != 1 || got[0].NodeID != "node-a" {
		t.Fatalf("owner sees %d nodes, want their own", len(got))
	}

	role, _ := db.NodeRole("node-a", "user-1")
	if role != RoleOwner {
		t.Errorf("seeded role = %q, want %q", role, RoleOwner)
	}
}

func TestMemberSeesSharedNodeAndStrangerDoesNot(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	mustNode(t, db, "node-a", "owner-1")

	if got, _ := db.GetServersByUser("guest-1"); len(got) != 0 {
		t.Fatalf("stranger sees %d nodes, want 0", len(got))
	}

	if err := db.AddNodeMember("node-a", "guest-1", RoleMember); err != nil {
		t.Fatalf("AddNodeMember() error = %v", err)
	}
	got, _ := db.GetServersByUser("guest-1")
	if len(got) != 1 {
		t.Fatalf("invited member sees %d nodes, want 1", len(got))
	}

	if err := db.RemoveNodeMember("node-a", "guest-1"); err != nil {
		t.Fatalf("RemoveNodeMember() error = %v", err)
	}
	if got, _ := db.GetServersByUser("guest-1"); len(got) != 0 {
		t.Errorf("removed member still sees %d nodes", len(got))
	}
}

// Removing the owner would leave the node with nobody able to manage it.
func TestOwnerCannotBeRemoved(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	mustNode(t, db, "node-a", "owner-1")
	if err := db.RemoveNodeMember("node-a", "owner-1"); err != nil {
		t.Fatalf("RemoveNodeMember() error = %v", err)
	}
	if role, _ := db.NodeRole("node-a", "owner-1"); role != RoleOwner {
		t.Error("owner was removed from their own node")
	}
}

func TestListNodeMembersPutsOwnerFirst(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	mustNode(t, db, "node-a", "owner-1")
	db.AddNodeMember("node-a", "guest-1", RoleMember)

	members, err := db.ListNodeMembers("node-a")
	if err != nil {
		t.Fatalf("ListNodeMembers() error = %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("got %d members, want 2", len(members))
	}
	if members[0].Role != RoleOwner {
		t.Errorf("first member role = %q, want owner", members[0].Role)
	}
}

// A membership grant must not leak into other nodes.
func TestMembershipIsPerNode(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	mustNode(t, db, "node-a", "owner-1")
	mustNode(t, db, "node-b", "owner-2")
	db.AddNodeMember("node-a", "guest-1", RoleMember)

	got, _ := db.GetServersByUser("guest-1")
	if len(got) != 1 || got[0].NodeID != "node-a" {
		t.Errorf("guest sees %+v, want only node-a", got)
	}
	// And the same person can hold different roles on different nodes.
	db.AddNodeMember("node-b", "guest-1", RoleOwner)
	if r, _ := db.NodeRole("node-a", "guest-1"); r != RoleMember {
		t.Errorf("role on node-a = %q, want member", r)
	}
	if r, _ := db.NodeRole("node-b", "guest-1"); r != RoleOwner {
		t.Errorf("role on node-b = %q, want owner", r)
	}
}
