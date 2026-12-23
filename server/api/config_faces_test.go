package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/config"
)

// The desktop's 人物识别 switch: on by default, saved as
// face_recognition_off only while it is off, and left alone by other changes.
func TestConfigFaceRecognitionSwitch(t *testing.T) {
	r, cfg := homeZoneConfigRouter(t)

	if code, got := configCall(t, r, http.MethodGet, ""); code != http.StatusOK || got["face_recognition_enabled"] != true {
		t.Fatalf("GET = %d face_recognition_enabled %v, want true by default", code, got["face_recognition_enabled"])
	}

	code, got := configCall(t, r, http.MethodPut, `{"face_recognition_enabled":false}`)
	if code != http.StatusOK || got["face_recognition_enabled"] != false {
		t.Fatalf("PUT false = %d face_recognition_enabled %v, want 200 and false", code, got["face_recognition_enabled"])
	}
	if cfg.FaceRecognitionEnabled() {
		t.Fatal("the node's switch is still on after PUT false")
	}
	saved, err := config.Peek()
	if err != nil {
		t.Fatal(err)
	}
	if saved.FaceRecognitionEnabled() {
		t.Fatal("the saved config has 人物识别 on after PUT false")
	}

	if code, got := configCall(t, r, http.MethodPut, `{"wechat_sync_enabled":true}`); code != http.StatusOK || got["face_recognition_enabled"] != false {
		t.Fatalf("PUT of another setting = %d face_recognition_enabled %v, want the switch left off", code, got["face_recognition_enabled"])
	}

	code, got = configCall(t, r, http.MethodPut, `{"face_recognition_enabled":true}`)
	if code != http.StatusOK || got["face_recognition_enabled"] != true {
		t.Fatalf("PUT true = %d face_recognition_enabled %v, want 200 and true", code, got["face_recognition_enabled"])
	}
	raw, err := os.ReadFile(filepath.Join(os.Getenv("RWC_STATE_DIR"), "rwc-config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "face_recognition_off") {
		t.Fatalf("saved config still names face_recognition_off after PUT true: %s", raw)
	}
}
