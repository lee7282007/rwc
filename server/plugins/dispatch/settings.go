package dispatch

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Settings say which model the assistant talks with. They live on this
// computer only (the API key never goes to the phone) and are changed
// from this computer's rwc.
type Settings struct {
	// Provider is deepseek, qwen or custom (any OpenAI-compatible API).
	Provider string `json:"provider"`
	APIKey   string `json:"api_key"`
	// BaseURL and Model override the provider's defaults.
	BaseURL string `json:"base_url,omitempty"`
	Model   string `json:"model,omitempty"`
	// TaskMode is how the AI on a host may work on a dispatched task:
	// default (asks before edits and commands), acceptEdits or plan.
	// Never bypassPermissions: approvals always come back to the owner.
	TaskMode string `json:"task_mode,omitempty"`
	// NoConfirm skips repeating back where a task goes before sending it.
	NoConfirm bool `json:"no_confirm,omitempty"`
}

// SettingsView is what the settings page shows: the key only as a hint.
type SettingsView struct {
	Provider  string `json:"provider"`
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	TaskMode  string `json:"task_mode"`
	NoConfirm bool   `json:"no_confirm"`
	HasKey    bool   `json:"has_key"`
	KeyHint   string `json:"key_hint,omitempty"`
}

// Providers the settings page offers, with their OpenAI-compatible
// endpoints. Both answer from inside China without a proxy.
var providerDefaults = map[string][2]string{
	"deepseek": {"https://api.deepseek.com", "deepseek-chat"},
	"qwen":     {"https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen-plus"},
}

// Endpoint is the base URL and model to use.
func (s Settings) Endpoint() (baseURL, model string) {
	d := providerDefaults[s.provider()]
	baseURL, model = d[0], d[1]
	if s.BaseURL != "" {
		baseURL = s.BaseURL
	}
	if s.Model != "" {
		model = s.Model
	}
	return strings.TrimRight(baseURL, "/"), model
}

func (s Settings) provider() string {
	if s.Provider == "" {
		return "deepseek"
	}
	return s.Provider
}

func (s Settings) taskMode() string {
	switch s.TaskMode {
	case "acceptEdits", "plan":
		return s.TaskMode
	}
	return "default"
}

// Ready reports whether the assistant can talk: a key and somewhere to send it.
func (s Settings) Ready() bool {
	base, model := s.Endpoint()
	return strings.TrimSpace(s.APIKey) != "" && base != "" && model != ""
}

func (s Settings) View() SettingsView {
	base, model := s.Endpoint()
	v := SettingsView{Provider: s.provider(), BaseURL: base, Model: model, TaskMode: s.taskMode(),
		NoConfirm: s.NoConfirm, HasKey: strings.TrimSpace(s.APIKey) != ""}
	if v.HasKey && utf8.RuneCountInString(s.APIKey) > 8 {
		r := []rune(strings.TrimSpace(s.APIKey))
		v.KeyHint = "…" + string(r[len(r)-4:])
	}
	return v
}

// SettingsChange is a partial update; an empty APIKey keeps the saved one.
type SettingsChange struct {
	Provider  *string `json:"provider"`
	APIKey    *string `json:"api_key"`
	BaseURL   *string `json:"base_url"`
	Model     *string `json:"model"`
	TaskMode  *string `json:"task_mode"`
	NoConfirm *bool   `json:"no_confirm"`
}

func (s Settings) Apply(c SettingsChange) (Settings, error) {
	if c.Provider != nil {
		p := strings.TrimSpace(*c.Provider)
		if _, ok := providerDefaults[p]; !ok && p != "custom" {
			return s, errors.New("不认识这个模型服务商")
		}
		s.Provider = p
	}
	if c.APIKey != nil && strings.TrimSpace(*c.APIKey) != "" {
		s.APIKey = strings.TrimSpace(*c.APIKey)
	}
	if c.BaseURL != nil {
		u := strings.TrimSpace(*c.BaseURL)
		if u != "" && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			return s, errors.New("接口地址要以 https:// 开头")
		}
		s.BaseURL = u
	}
	if c.Model != nil {
		s.Model = strings.TrimSpace(*c.Model)
	}
	if c.TaskMode != nil {
		switch *c.TaskMode {
		case "default", "acceptEdits", "plan":
			s.TaskMode = *c.TaskMode
		default:
			return s, errors.New("任务只能是：逐项批准、自动改文件、只出方案")
		}
	}
	if c.NoConfirm != nil {
		s.NoConfirm = *c.NoConfirm
	}
	if s.Provider == "custom" {
		if base, model := s.Endpoint(); base == "" || model == "" {
			return s, errors.New("自定义服务商要填接口地址和模型名")
		}
	}
	return s, nil
}

func settingsFile(dir string) string { return filepath.Join(dir, "settings.json") }

// LoadSettings reads the saved settings; nothing saved means DeepSeek, no key.
func LoadSettings(dir string) Settings {
	var s Settings
	if data, err := os.ReadFile(settingsFile(dir)); err == nil {
		_ = json.Unmarshal(data, &s)
	}
	return s
}

// SaveSettings writes them readable by the owner only: they hold the key.
func SaveSettings(dir string, s Settings) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(s, "", "  ")
	tmp := settingsFile(dir) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, settingsFile(dir))
}
