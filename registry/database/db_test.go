package database

import "testing"

func TestUpsertNodePersistsInternalServicePort(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	err = db.UpsertNode(&Node{
		NodeID:        "server-node-id",
		InstanceID:    "server-node-id",
		NodeType:      "server",
		NodeName:      "macOS",
		Platform:      "darwin",
		NodeAddress:   "192.168.1.7",
		PairingSecret: "secret",
		UserID:        "user-id",
		ServicePort:   18081,
		BackupEnabled: true,
	})
	if err != nil {
		t.Fatalf("upsert node: %v", err)
	}

	nodes, err := db.GetServersByUser("user-id")
	if err != nil {
		t.Fatalf("get servers: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("expected 1 server, got %d", len(nodes))
	}
	if nodes[0].ServicePort != 18081 {
		t.Fatalf("expected service port 18081, got %d", nodes[0].ServicePort)
	}
	if !nodes[0].BackupEnabled {
		t.Fatalf("expected backup enabled")
	}
	if err := db.UpdateBackupEnabled("server-node-id", false); err != nil {
		t.Fatalf("update backup enabled: %v", err)
	}
	nodes, err = db.GetServersByUser("user-id")
	if err != nil {
		t.Fatalf("get servers after update: %v", err)
	}
	if nodes[0].BackupEnabled {
		t.Fatalf("expected backup disabled")
	}
}
