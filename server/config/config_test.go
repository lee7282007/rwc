package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDataDirNextTo_MacBundle(t *testing.T) {
	exe := "/Volumes/Drive/rwc/RWC.app/Contents/MacOS/rwc-server"
	got := dataDirNextTo(exe)
	want := filepath.FromSlash("/Volumes/Drive/rwc/data")
	if got != want {
		t.Fatalf("bundle: got %q want %q", got, want)
	}
}

func TestDataDirNextTo_PlainExecutable(t *testing.T) {
	exe := filepath.FromSlash("/opt/rwc/rwc-server")
	got := dataDirNextTo(exe)
	want := filepath.FromSlash("/opt/rwc/data")
	if got != want {
		t.Fatalf("plain: got %q want %q", got, want)
	}
}

func TestStateBaseDir_EndsWithRWC(t *testing.T) {
	got := stateBaseDir()
	if filepath.Base(got) != "RWC" {
		t.Fatalf("stateBaseDir should end in RWC, got %q", got)
	}
}

func TestConfigPath_UnderStateDir(t *testing.T) {
	p := configPath()
	if filepath.Base(p) != "rwc-config.json" {
		t.Fatalf("config file name wrong: %q", p)
	}
	if filepath.Dir(p) != stateBaseDir() {
		t.Fatalf("config not under stateBaseDir: %q vs %q", filepath.Dir(p), stateBaseDir())
	}
}

func TestTranscribeModelPaths(t *testing.T) {
	state := t.TempDir()
	t.Setenv("RWC_STATE_DIR", state)
	c := &Config{}
	if got, want := c.TranscribeModelPath(), filepath.Join(state, "models", "ggml-large-v3-turbo-q5_0.bin"); got != want {
		t.Errorf("default model = %q, want %q", got, want)
	}
	if got, want := c.TranscribeVADModelPath(), filepath.Join(state, "models", "ggml-silero-v5.1.2.bin"); got != want {
		t.Errorf("default vad = %q, want %q", got, want)
	}
	c.TranscribeModel, c.TranscribeVADModel = "/x/m.bin", "/x/v.bin"
	if c.TranscribeModelPath() != "/x/m.bin" || c.TranscribeVADModelPath() != "/x/v.bin" {
		t.Error("configured paths ignored")
	}
}

func TestMigrateLegacyConfig(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "rwc-config.json")
	target := filepath.Join(dir, "state", "rwc-config.json")
	if err := os.WriteFile(legacy, []byte(`{"port":9090}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyConfig(legacy, target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("target not created: %v", err)
	}
}

// TestLoad_ConfiguredDataDirPreserved proves that a user-configured data_dir
// (written into the config file) pointing to a non-existent path is preserved
// verbatim by Load() — no fallback to the default, and no attempt to create the
// directory. This is the §3.4 graceful-degradation requirement: storage.New owns
// availability; Load() must not silently relocate data.
func TestLoad_ConfiguredDataDirPreserved(t *testing.T) {
	tmp := t.TempDir()
	nonExistent := filepath.Join(tmp, "nonexistent-drive", "data")
	// Precondition: path must not exist.
	if _, err := os.Stat(nonExistent); !os.IsNotExist(err) {
		t.Fatalf("precondition: path should not exist, got err=%v", err)
	}

	// Isolate the state dir into the temp dir so this test never reads or writes
	// the developer's real config (~/Library/Application Support/RWC/...).
	t.Setenv("RWC_STATE_DIR", filepath.Join(tmp, "state"))

	// Write a config file (in the isolated state dir) whose data_dir points to
	// the non-existent path.
	cfgJSON := `{"data_dir":"` + nonExistent + `","port":8080}`
	statePath := configPath()
	if err := os.MkdirAll(filepath.Dir(statePath), 0755); err != nil {
		t.Fatalf("could not create state dir: %v", err)
	}
	if err := os.WriteFile(statePath, []byte(cfgJSON), 0644); err != nil {
		t.Fatalf("could not write test config: %v", err)
	}

	// Clear any RWC_DATA_DIR env override so the config-file value is used.
	t.Setenv("RWC_DATA_DIR", "")

	cfg := Load()
	if cfg.DataDir != nonExistent {
		t.Fatalf("Load() changed configured data_dir: got %q, want %q (fallback must not happen)", cfg.DataDir, nonExistent)
	}
	// The directory must still not exist — Load() must not create it.
	if _, err := os.Stat(nonExistent); !os.IsNotExist(err) {
		t.Fatalf("Load() must not create a user-configured data_dir; path now exists")
	}
}
