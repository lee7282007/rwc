package api

import (
	"net/http"
	"testing"

	"github.com/lee7282007/rwc/server/config"
)

// auto_remount_drive (bring the data drive back after macOS drops it): on by
// default, changed and saved through PUT /api/config, and left alone by
// other changes.
func TestConfigAutoRemountDriveSwitch(t *testing.T) {
	r, cfg := homeZoneConfigRouter(t)

	if code, got := configCall(t, r, http.MethodGet, ""); code != http.StatusOK || got["auto_remount_drive"] != true {
		t.Fatalf("GET = %d auto_remount_drive %v, want true by default", code, got["auto_remount_drive"])
	}
	code, got := configCall(t, r, http.MethodPut, `{"auto_remount_drive":false}`)
	if code != http.StatusOK || got["auto_remount_drive"] != false {
		t.Fatalf("PUT false = %d auto_remount_drive %v, want 200 and false", code, got["auto_remount_drive"])
	}
	if cfg.AutoRemountDriveEnabled() {
		t.Fatal("the node's switch is still on after PUT false")
	}
	saved, err := config.Peek()
	if err != nil {
		t.Fatal(err)
	}
	if saved.AutoRemountDriveEnabled() {
		t.Fatal("the saved config has auto_remount_drive on after PUT false")
	}
	if code, got := configCall(t, r, http.MethodPut, `{"wechat_sync_enabled":true}`); code != http.StatusOK || got["auto_remount_drive"] != false {
		t.Fatalf("PUT of another setting = %d auto_remount_drive %v, want the switch left off", code, got["auto_remount_drive"])
	}
	code, got = configCall(t, r, http.MethodPut, `{"auto_remount_drive":true}`)
	if code != http.StatusOK || got["auto_remount_drive"] != true || !cfg.AutoRemountDriveEnabled() {
		t.Fatalf("PUT true = %d auto_remount_drive %v, want 200 and true", code, got["auto_remount_drive"])
	}
}
