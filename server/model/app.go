package model

import (
	"encoding/json"
	"time"
)

// An app (应用) is a small web page that can take a tab in the phone app:
// a manifest plus static files, stored on the node and run on the phone.
// See docs/superpowers/specs/2026-11-07-app-platform-design.md.

// AppManifest is an app's manifest.json.
type AppManifest struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	API         int      `json:"api"`
	Kind        string   `json:"kind"`
	Entry       string   `json:"entry"`
	Icon        string   `json:"icon,omitempty"`
	Description string   `json:"description,omitempty"`
	Author      string   `json:"author,omitempty"`
	Permissions []string `json:"permissions"`
	// Network lists the outside origins the app may reach, e.g.
	// "https://api.example.com".
	Network []string `json:"network"`
}

// AppFile is one file of an app version.
type AppFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// AppVersion is one write of an app: every file, not only the changed ones.
// Rev counts writes of that app from 1.
type AppVersion struct {
	AppID     string      `json:"app_id"`
	Rev       int         `json:"rev"`
	Manifest  AppManifest `json:"manifest"`
	Files     []AppFile   `json:"files"`
	CreatedBy string      `json:"created_by"`
	CreatedAt time.Time   `json:"created_at"`
}

// App is an installed app as the phone and the AI tools see it.
type App struct {
	ID      string `json:"id"`
	Source  string `json:"source"` // local | package | market
	Enabled bool   `json:"enabled"`
	// Rev is the version the phone runs; 0 while no version has been agreed
	// to. Manifest is that version's.
	Rev       int          `json:"rev"`
	LatestRev int          `json:"latest_rev"`
	Manifest  *AppManifest `json:"manifest,omitempty"`
	// Granted is what the owner agreed to: permissions, and "net:<origin>"
	// for each outside site.
	Granted []string `json:"granted"`
	// Pending is the newest version while it waits on the owner's agreement.
	Pending   *AppPending `json:"pending,omitempty"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
}

// AppPending is a version that needs more than the owner agreed to.
type AppPending struct {
	Rev       int         `json:"rev"`
	Manifest  AppManifest `json:"manifest"`
	Needs     []string    `json:"needs"`
	CreatedBy string      `json:"created_by"`
}

// AppKV is one item of an app's own data.
type AppKV struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value,omitempty"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// AppError is a failed call an app made, kept so an AI tool can debug it.
type AppError struct {
	Method  string    `json:"method"`
	Code    string    `json:"code"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}
