package database

import "testing"

func TestDeviceCredentialRoundTrip(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	token, err := db.IssueDeviceCredential("dev-1", "user-1")
	if err != nil {
		t.Fatalf("IssueDeviceCredential() error = %v", err)
	}
	if len(token) < 32 {
		t.Fatalf("token too short to be unguessable: %d chars", len(token))
	}

	got, err := db.LookupDeviceCredential(token)
	if err != nil {
		t.Fatalf("LookupDeviceCredential() error = %v", err)
	}
	if got == nil {
		t.Fatal("credential not found")
	}
	if got.DeviceID != "dev-1" || got.UserID != "user-1" {
		t.Errorf("got device=%q user=%q, want dev-1/user-1", got.DeviceID, got.UserID)
	}
}

// The raw token must not be recoverable from the database.
func TestDeviceCredentialIsStoredHashed(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	token, err := db.IssueDeviceCredential("dev-1", "user-1")
	if err != nil {
		t.Fatalf("IssueDeviceCredential() error = %v", err)
	}

	var stored string
	if err := db.conn.QueryRow(
		`SELECT token_hash FROM device_credentials WHERE device_id = ?`, "dev-1",
	).Scan(&stored); err != nil {
		t.Fatalf("read back error = %v", err)
	}
	if stored == token {
		t.Error("credential stored in the clear")
	}
}

func TestUnknownCredentialReturnsNil(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	for _, tok := range []string{"", "not-a-real-token"} {
		got, err := db.LookupDeviceCredential(tok)
		if err != nil {
			t.Fatalf("LookupDeviceCredential(%q) error = %v", tok, err)
		}
		if got != nil {
			t.Errorf("LookupDeviceCredential(%q) = %+v, want nil", tok, got)
		}
	}
}

// Re-registering a device must invalidate its previous credential, so a token
// captured from an old install can't keep uploading.
func TestReissueInvalidatesThePrevious(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	first, _ := db.IssueDeviceCredential("dev-1", "user-1")
	second, err := db.IssueDeviceCredential("dev-1", "user-1")
	if err != nil {
		t.Fatalf("second issue error = %v", err)
	}
	if first == second {
		t.Fatal("reissue returned the same token")
	}

	if got, _ := db.LookupDeviceCredential(first); got != nil {
		t.Error("the superseded credential still works")
	}
	if got, _ := db.LookupDeviceCredential(second); got == nil {
		t.Error("the new credential does not work")
	}
}

func TestRevokeDeviceCredentials(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	token, _ := db.IssueDeviceCredential("dev-1", "user-1")
	keep, _ := db.IssueDeviceCredential("dev-2", "user-1")

	if err := db.RevokeDeviceCredentials("dev-1"); err != nil {
		t.Fatalf("RevokeDeviceCredentials() error = %v", err)
	}
	if got, _ := db.LookupDeviceCredential(token); got != nil {
		t.Error("revoked credential still resolves")
	}
	if got, _ := db.LookupDeviceCredential(keep); got == nil {
		t.Error("revoking one device took out another")
	}
}

func TestTouchRecordsUse(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	token, _ := db.IssueDeviceCredential("dev-1", "user-1")
	if got, _ := db.LookupDeviceCredential(token); got.LastUsedAt != nil {
		t.Fatal("LastUsedAt set before any use")
	}
	if err := db.TouchDeviceCredential(token); err != nil {
		t.Fatalf("TouchDeviceCredential() error = %v", err)
	}
	got, _ := db.LookupDeviceCredential(token)
	if got.LastUsedAt == nil {
		t.Error("LastUsedAt not recorded")
	}
}
