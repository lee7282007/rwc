package model

import "time"

// What a material is, by its extension.
const (
	MaterialImage = "image"
	MaterialVideo = "video"
	MaterialAudio = "audio"
)

// The states of a material's cover.
const (
	ThumbPending = "pending" // not made yet
	ThumbReady   = "ready"
	ThumbFailed  = "failed" // could not be made; tried again only when the file changes
	ThumbNone    = "none"   // there is nothing to show (audio)
)

// Material is a picture, video or sound of the 素材区: a file under
// materials/, never a photo of the library.
type Material struct {
	ID          int64      `json:"id"`
	OwnerUserID string     `json:"owner_user_id,omitempty"`
	Folder      string     `json:"folder"`
	Name        string     `json:"name"`
	Ext         string     `json:"ext"`
	Kind        string     `json:"kind"`
	Size        int64      `json:"size"`
	MtimeMS     int64      `json:"mtime_ms"`
	SHA256      string     `json:"sha256,omitempty"` // filled in later, in the background
	Width       int        `json:"width"`
	Height      int        `json:"height"`
	DurationMS  int64      `json:"duration_ms"`
	Codec       string     `json:"codec,omitempty"`
	ThumbStatus string     `json:"thumb_status"`
	RelPath     string     `json:"rel_path"` // materials/<folder>/<name>; in the trash, where it is there
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	DeletedAt   *time.Time `json:"deleted_at,omitempty"`
}

// MaterialFolder is a folder of the 素材区 with how many materials are right
// in it, and how many other files, which are left alone and not listed.
type MaterialFolder struct {
	Folder  string `json:"folder"`
	Count   int    `json:"count"`
	Skipped int    `json:"skipped"`
}
