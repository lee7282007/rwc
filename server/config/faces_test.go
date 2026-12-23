package config

import (
	"encoding/json"
	"os"
	"testing"
)

// savedConfigKeys is the config file as saved, key by key.
func savedConfigKeys(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(configPath())
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatalf("saved config %s: %v", raw, err)
	}
	return keys
}

// 人物识别 defaults on: a zero Config, and a config file from before the
// switch existed, both read as on.
func TestFaceRecognitionDefaultsOn(t *testing.T) {
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	if !(&Config{}).FaceRecognitionEnabled() {
		t.Fatal("a zero Config has 人物识别 off; want on")
	}
	before := `{"data_dir": "/Volumes/My Passport/rwc", "port": 18081, "wechat_sync_enabled": true}`
	if err := os.WriteFile(configPath(), []byte(before), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Peek()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.FaceRecognitionEnabled() {
		t.Fatal("a config file without face_recognition_off reads as off; want on")
	}
}

// Turning the switch off saves face_recognition_off; turning it back on
// drops the key, so the file looks as it did before.
func TestFaceRecognitionSwitchRoundTrips(t *testing.T) {
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	cfg := &Config{DataDir: "/Volumes/My Passport/rwc", Port: DefaultPort}
	cfg.FaceRecognitionOff = true
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	if keys := savedConfigKeys(t); keys["face_recognition_off"] != true {
		t.Fatalf("saved face_recognition_off = %v, want true", keys["face_recognition_off"])
	}
	saved, err := Peek()
	if err != nil {
		t.Fatal(err)
	}
	if saved.FaceRecognitionEnabled() {
		t.Fatal("the saved switch reads back as on; want off")
	}

	cfg.FaceRecognitionOff = false
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	if keys := savedConfigKeys(t); keys["face_recognition_off"] != nil {
		t.Fatalf("saved face_recognition_off = %v after turning it on, want the key gone", keys["face_recognition_off"])
	}
	if saved, err = Peek(); err != nil {
		t.Fatal(err)
	}
	if !saved.FaceRecognitionEnabled() {
		t.Fatal("the saved switch reads back as off; want on")
	}
}
