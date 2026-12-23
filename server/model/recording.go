package model

import "time"

// Recording is a meeting recording stored under the node's 录音 folder.
type Recording struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// RelPath is relative to the recordings folder, e.g.
	// "2026/2026-09-24 1430 周会.m4a".
	RelPath    string    `json:"rel_path"`
	Size       int64     `json:"size"`
	DurationMs int64     `json:"duration_ms"`
	RecordedAt time.Time `json:"recorded_at"`
	// TzOffsetMin is the phone's UTC offset when recording began, so names
	// and listings show the time the person saw.
	TzOffsetMin int       `json:"tz_offset_min"`
	Checksum    string    `json:"checksum"`
	DeviceID    string    `json:"device_id"`
	OwnerUserID string    `json:"owner_user_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	// Path is the absolute file path, only filled in for the desktop app
	// running beside the node.
	Path string `json:"path,omitempty"`
	// Items are the pieces of a meeting recorded on the phone, in time order;
	// empty for a plain recording.
	Items []MeetingItem `json:"items,omitempty"`
}

// The kinds of piece a meeting is made of.
const (
	MeetingAudio = "audio"
	MeetingVideo = "video"
	MeetingPhoto = "photo"
)

// MeetingItem is one piece of a meeting: a stretch of audio, a video clip or
// a photo. Videos and photos live in the photo library; the recording's file
// holds the audio of the audio stretches and the videos, joined in order.
type MeetingItem struct {
	ItemID     string    `json:"item_id"`
	Kind       string    `json:"kind"`
	StartedAt  time.Time `json:"started_at"`
	DurationMs int64     `json:"duration_ms"`
	Checksum   string    `json:"checksum,omitempty"`
	// PhotoID is the video's or photo's row in the photo library.
	PhotoID string `json:"photo_id,omitempty"`
	// OffsetMs is where the piece falls in the recording's file.
	OffsetMs int64 `json:"offset_ms"`
}
