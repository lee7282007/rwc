package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	DataDir                string `json:"data_dir"`
	Port                   int    `json:"port"`
	RegistryURL            string `json:"registry_url"`
	InstanceID             string `json:"instance_id"`              // UUID — unique pairing identity
	NodeID                 string `json:"node_id"`                  // UUID — unique node identity
	PairingSecret          string `json:"pairing_secret"`           // HMAC secret for dynamic QR tokens
	MobileBackupEnabled    bool   `json:"mobile_backup_enabled"`    // whether phones may back up to this desktop
	SecondaryBackupDir     string `json:"secondary_backup_dir"`     // secondary backup directory
	SecondaryBackupEnabled bool   `json:"secondary_backup_enabled"` // whether secondary backup is active
	SecondaryBackupMode    string `json:"secondary_backup_mode"`    // "immediate" (copy with each upload) or "idle" (copy when uploads quiet down)
	// SecondaryBackupTrees is what the secondary backup keeps (storage.SecondaryTreeChoices);
	// empty = the data folder's trees, as before the choice existed.
	SecondaryBackupTrees []string `json:"secondary_backup_trees,omitempty"`
	WechatSyncEnabled    bool     `json:"wechat_sync_enabled"`            // whether to sync local WeChat chat history for MCP query
	WechatDataDir        string   `json:"wechat_data_dir,omitempty"`      // folder WeChat's files were moved to; empty = WeChat's default location
	ProjectsDir          string   `json:"projects_dir,omitempty"`         // where project folders go; empty = projects/ in DataDir
	TranscribeModel      string   `json:"transcribe_model,omitempty"`     // whisper model path; empty = <state>/models/ggml-large-v3-turbo-q5_0.bin
	TranscribeVADModel   string   `json:"transcribe_vad_model,omitempty"` // VAD model path; empty = <state>/models/ggml-silero-v5.1.2.bin
	UserID               string   `json:"user_id,omitempty"`              // account user ID
	AccessToken          string   `json:"access_token,omitempty"`         // JWT access token
	RefreshToken         string   `json:"refresh_token,omitempty"`        // refresh token for JWT renewal

	// FaceRecognitionOff turns 人物识别 off. Zero (absent) means on: the switch defaults on.
	FaceRecognitionOff bool `json:"face_recognition_off,omitempty"`

	// HomeTimeZone is the IANA zone the owner lives in. A capture time that
	// carries no zone (a camera clock without an offset tag, a date in a
	// filename) is read in it, and the desktop shows times in it. Empty
	// means DefaultHomeTimeZone. Read it through HomeLocation and change it
	// through SetHomeTimeZone, which guard it against concurrent uploads.
	HomeTimeZone string `json:"home_time_zone,omitempty"`

	// AutoRemountDrive lets the node bring the data drive back by itself
	// after macOS drops it (macOS only). Absent means on. Read it through
	// AutoRemountDriveEnabled and change it through SetAutoRemountDrive: the
	// drive watcher reads it while the config API may change it.
	AutoRemountDrive *bool `json:"auto_remount_drive,omitempty"`

	// Plugins holds the switches of the built-in plugins (设置 › 插件) the
	// owner has touched; a plugin not in it is at its default. Read and
	// change it through PluginEnabled and SetPluginEnabled.
	Plugins map[string]bool `json:"plugins,omitempty"`

	// homeMu guards HomeTimeZone, homeLoc, homeFor, AutoRemountDrive and
	// Plugins; Save holds it while it marshals.
	homeMu  sync.RWMutex
	homeLoc *time.Location // HomeLocation's answer for homeFor
	homeFor string
}

const configFileName = "rwc-config.json"
const DefaultPort = 18081

// configPath returns the absolute path of the config file under the state dir.
func configPath() string {
	return filepath.Join(stateBaseDir(), configFileName)
}

// migrateLegacyConfig copies a pre-existing CWD config to the state dir once,
// when the state-dir config does not yet exist.
func migrateLegacyConfig(legacy, target string) error {
	data, err := os.ReadFile(legacy)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	return os.WriteFile(target, data, 0644)
}

// ProjectRoot is where this computer keeps its project folders: ProjectsDir,
// or projects/ in the backup folder; "" when there is neither. On the 主节点
// that is the 8T, which holds every project and its material; the other
// hosts keep only the memory there (package projsync).
func (c *Config) ProjectRoot() string {
	if c.ProjectsDir != "" {
		return c.ProjectsDir
	}
	if c.DataDir == "" {
		return ""
	}
	return filepath.Join(c.DataDir, "projects")
}

// StateDir returns the local directory holding config and database state.
func (c *Config) StateDir() string {
	return stateBaseDir()
}

// FaceRecognitionEnabled is the 人物识别 switch.
//
// 人物识别 is a plugin now (step 5): its switch is the plugin's, which
// starts from this setting.
func (c *Config) FaceRecognitionEnabled() bool {
	return c.PluginEnabled("faces", !c.FaceRecognitionOff)
}

// WechatSyncOn is the 微信聊天记录 switch: a plugin now (step 5), whose
// switch starts from WechatSyncEnabled.
func (c *Config) WechatSyncOn() bool { return c.PluginEnabled("wechat", c.WechatSyncEnabled) }

// AutoRemountDriveEnabled is the auto_remount_drive switch; on by default.
func (c *Config) AutoRemountDriveEnabled() bool {
	c.homeMu.RLock()
	defer c.homeMu.RUnlock()
	return c.AutoRemountDrive == nil || *c.AutoRemountDrive
}

// SetAutoRemountDrive changes the auto_remount_drive switch. The caller
// saves the config.
func (c *Config) SetAutoRemountDrive(on bool) {
	c.homeMu.Lock()
	c.AutoRemountDrive = &on
	c.homeMu.Unlock()
}

// PluginEnabled is the built-in plugin id's switch, def when untouched.
func (c *Config) PluginEnabled(id string, def bool) bool {
	c.homeMu.RLock()
	defer c.homeMu.RUnlock()
	if on, ok := c.Plugins[id]; ok {
		return on
	}
	return def
}

// SetPluginEnabled changes the built-in plugin id's switch. The caller
// saves the config.
func (c *Config) SetPluginEnabled(id string, on bool) {
	c.homeMu.Lock()
	defer c.homeMu.Unlock()
	if c.Plugins == nil {
		c.Plugins = map[string]bool{}
	}
	c.Plugins[id] = on
}

// Default speech-to-text models, looked up under <state>/models.
const (
	DefaultTranscribeModel    = "ggml-large-v3-turbo-q5_0.bin"
	DefaultTranscribeVADModel = "ggml-silero-v5.1.2.bin"
)

// TranscribeModelPath is the whisper model to use.
func (c *Config) TranscribeModelPath() string {
	if c.TranscribeModel != "" {
		return c.TranscribeModel
	}
	return filepath.Join(c.StateDir(), "models", DefaultTranscribeModel)
}

// TranscribeVADModelPath is the voice-activity model whisper uses to skip silence.
func (c *Config) TranscribeVADModelPath() string {
	if c.TranscribeVADModel != "" {
		return c.TranscribeVADModel
	}
	return filepath.Join(c.StateDir(), "models", DefaultTranscribeVADModel)
}

func Load() *Config {
	defaultDir := defaultDataDir()
	cfg := &Config{
		DataDir: defaultDir,
		Port:    DefaultPort,
	}

	// Ensure state dir exists and migrate a legacy CWD config once.
	_ = os.MkdirAll(stateBaseDir(), 0755)
	cfgPath := configPath()
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		if _, lerr := os.Stat(configFileName); lerr == nil {
			_ = migrateLegacyConfig(configFileName, cfgPath)
		}
	}
	// Load from config file if exists
	if data, err := os.ReadFile(cfgPath); err == nil {
		json.Unmarshal(data, cfg)
	}

	// NOTE: we intentionally do NOT create or validate cfg.DataDir here.
	// For user-configured directories (e.g. an external drive mount), storage.New
	// is the sole authority on availability (spec §3.4 graceful degradation).
	// Creating or falling back silently would scatter data onto the wrong volume.

	// Env vars override config file
	if v := os.Getenv("RWC_DATA_DIR"); v != "" {
		cfg.DataDir = v
	}
	if p := os.Getenv("RWC_PORT"); p != "" {
		if v, err := strconv.Atoi(p); err == nil {
			cfg.Port = v
		}
	}
	if v := os.Getenv("REGISTRY_URL"); v != "" {
		cfg.RegistryURL = v
	}
	if cfg.RegistryURL == "" {
		cfg.RegistryURL = "https://registry.example.com"
	}

	// Auto-generate secrets on first run
	needSave := false
	if cfg.InstanceID == "" {
		cfg.InstanceID = generateUUID()
		needSave = true
	}
	if cfg.NodeID == "" {
		cfg.NodeID = generateUUID()
		needSave = true
	}
	if cfg.PairingSecret == "" {
		b := make([]byte, 32)
		rand.Read(b)
		cfg.PairingSecret = hex.EncodeToString(b)
		needSave = true
	}
	if needSave {
		cfg.Save()
	}

	return cfg
}

func (c *Config) Save() error {
	c.homeMu.RLock()
	data, err := json.MarshalIndent(c, "", "  ")
	c.homeMu.RUnlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(stateBaseDir(), 0755); err != nil {
		return err
	}
	return os.WriteFile(configPath(), data, 0644)
}

// generateUUID returns a v4 UUID string (no external dependency).
func generateUUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func defaultDataDir() string {
	if exe, err := os.Executable(); err == nil && exe != "" {
		return dataDirNextTo(exe)
	}
	return filepath.Join(stateBaseDir(), "data")
}

// stateBaseDir is the local per-user directory holding software state:
// config, SQLite catalog, and future analysis DBs.
func stateBaseDir() string {
	if v := os.Getenv("RWC_STATE_DIR"); v != "" {
		return v
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "RWC")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".rwc")
	}
	return "./rwc-state"
}

// dataDirNextTo returns the default data_dir given the running executable's
// path: a "data" folder beside the app. On macOS the executable lives inside
// RWC.app/Contents/MacOS/, so we walk out of the bundle and place "data"
// beside the .app.
func dataDirNextTo(exePath string) string {
	marker := filepath.FromSlash(".app/Contents/MacOS/")
	if idx := strings.Index(exePath, marker); idx >= 0 {
		// exePath[:idx] is ".../RWC"; its parent is the dir holding the .app.
		appPath := exePath[:idx] + ".app"
		return filepath.Join(filepath.Dir(appPath), "data")
	}
	return filepath.Join(filepath.Dir(exePath), "data")
}
