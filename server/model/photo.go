package model

import "time"

type Photo struct {
	ID            string     `json:"id"`
	Filename      string     `json:"filename"`
	MimeType      string     `json:"mime_type"`
	Size          int64      `json:"size"`
	Width         int        `json:"width,omitempty"`
	Height        int        `json:"height,omitempty"`
	TakenAt       *time.Time `json:"taken_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	Checksum      string     `json:"checksum"`
	HasThumb      bool       `json:"has_thumb"`
	DeviceID      string     `json:"device_id"`
	ClientAssetID string     `json:"client_asset_id"`
	// OwnerUserID is the account the photo belongs to. Empty on rows that
	// predate multi-account until AssignMissingOwners claims them.
	OwnerUserID string `json:"owner_user_id,omitempty"`
	// OwnerName says whose photo it is, on lists, when it is not the
	// caller's own (shared with them, or the owner's view of everyone).
	OwnerName string `json:"owner_name,omitempty"`
	// LivePhotoID is the photo id of this still's motion clip, when it has one.
	// Clients play it to reproduce the Live Photo effect.
	LivePhotoID string `json:"live_photo_id,omitempty"`
	// Latitude/Longitude are nil when the photo carries no usable GPS fix.
	Latitude  *float64 `json:"latitude,omitempty"`
	Longitude *float64 `json:"longitude,omitempty"`
	// BurstRepID is set when the photo is one of a burst: the id of the shot
	// that stands for the run (its own id for the representative). BurstCount
	// is the run's size, on the representative only.
	BurstRepID string `json:"burst_rep_id,omitempty"`
	BurstCount int    `json:"burst_count,omitempty"`
}

type SharedAlbum struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	CoverPhotoID  string `json:"cover_photo_id,omitempty"`
	CreatedBy     string `json:"created_by"`
	CreatedByName string `json:"created_by_name,omitempty"`
	// Account that owns the album. Membership, not this field, decides who can
	// see it — but only the owner can rename, delete, or change the member list.
	OwnerUserID string `json:"owner_user_id,omitempty"`
	// OwnerName is that account's name, when it is not the caller.
	OwnerName string `json:"owner_name,omitempty"`
	// Audience is "members" (the member list and groups decide) or "all"
	// (every user of the node, the 全员相册).
	Audience string `json:"audience"`
	// MyRole is the caller's role on it: owner, contributor or viewer.
	MyRole     string    `json:"my_role,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	PhotoCount int       `json:"photo_count"`
}

type AlbumPhotoEntry struct {
	Photo
	AddedBy     string    `json:"added_by"`
	AddedByName string    `json:"added_by_name,omitempty"`
	AddedAt     time.Time `json:"added_at"`
}

type LocalAlbum struct {
	DeviceID  string    `json:"device_id,omitempty"`
	LocalID   string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

type Device struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Platform    string     `json:"platform"`
	NodeAddress string     `json:"node_address,omitempty"`
	LastSync    *time.Time `json:"last_sync,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

type SystemStatus struct {
	DiskTotal        uint64 `json:"disk_total"`
	DiskUsed         uint64 `json:"disk_used"`
	DiskFree         uint64 `json:"disk_free"`
	PhotoCount       int    `json:"photo_count"`
	VideoCount       int    `json:"video_count"`
	ThumbQueue       int    `json:"thumb_queue"`
	Uptime           string `json:"uptime"`
	StorageAvailable bool   `json:"storage_available"`
	// RelayCert is the relay certificate check (中转证书到期提醒).
	RelayCert RelayCert `json:"relay_cert"`
	// Storage is the data drive check (移动硬盘状态提醒).
	Storage StorageHealth `json:"storage"`
}

// Place is a cluster of photos taken near each other, for the map view.
type Place struct {
	// Latitude/Longitude are the cluster centre (mean of its photos).
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Count     int     `json:"count"`
	// CoverPhotoID is the most recent photo in the cluster.
	CoverPhotoID string `json:"cover_photo_id"`
	// Bounds let the client zoom to fit the cluster.
	MinLatitude  float64 `json:"min_latitude"`
	MaxLatitude  float64 `json:"max_latitude"`
	MinLongitude float64 `json:"min_longitude"`
	MaxLongitude float64 `json:"max_longitude"`
}
