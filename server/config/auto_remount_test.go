package config

import (
	"os"
	"testing"
)

// auto_remount_drive defaults on: a zero Config, and a config file from
// before the switch existed, both read as on.
func TestAutoRemountDriveDefaultsOn(t *testing.T) {
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	if !(&Config{}).AutoRemountDriveEnabled() {
		t.Fatal("a zero Config has auto_remount_drive off; want on")
	}
	before := `{"data_dir": "/Volumes/My Passport/rwc", "port": 18081}`
	if err := os.WriteFile(configPath(), []byte(before), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Peek()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.AutoRemountDriveEnabled() {
		t.Fatal("a config file without auto_remount_drive reads as off; want on")
	}
}

// The switch is saved as auto_remount_drive and reads back.
func TestAutoRemountDriveRoundTrips(t *testing.T) {
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	cfg := &Config{DataDir: "/Volumes/My Passport/rwc", Port: DefaultPort}
	for _, on := range []bool{false, true} {
		cfg.SetAutoRemountDrive(on)
		if cfg.AutoRemountDriveEnabled() != on {
			t.Fatalf("after SetAutoRemountDrive(%v) the switch reads %v", on, !on)
		}
		if err := cfg.Save(); err != nil {
			t.Fatal(err)
		}
		if keys := savedConfigKeys(t); keys["auto_remount_drive"] != on {
			t.Fatalf("saved auto_remount_drive = %v, want %v", keys["auto_remount_drive"], on)
		}
		saved, err := Peek()
		if err != nil {
			t.Fatal(err)
		}
		if saved.AutoRemountDriveEnabled() != on {
			t.Fatalf("the saved switch reads back as %v, want %v", !on, on)
		}
	}
}
