package model

import "time"

type Plugin struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Description string    `json:"description"`
	Author      string    `json:"author"`
	Entry       string    `json:"entry"`       // Base URL of plugin web UI + API
	Permissions []string  `json:"permissions"` // e.g. ["photos.read","credits.spend"]
	DataFlow    string    `json:"data_flow"`   // local | trusted | external | cloud
	Image       string    `json:"image"`       // Docker image reference
	Port        int       `json:"port"`
	Status      string    `json:"status"` // enabled | disabled
	InstalledAt time.Time `json:"installed_at"`
}

type Task struct {
	ID          string    `json:"id"`
	PluginID    string    `json:"plugin_id"`
	UserID      string    `json:"user_id"`
	Type        string    `json:"type"`
	Params      string    `json:"params"`   // JSON blob, plugin-defined
	Status      string    `json:"status"`   // queued | running | done | failed | cancelled
	Progress    int       `json:"progress"` // 0–100
	ResultURL   string    `json:"result_url,omitempty"`
	Error       string    `json:"error,omitempty"`
	CallbackURL string    `json:"callback_url,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}
