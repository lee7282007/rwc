package model

import "time"

// StorageHealth is the node's latest look at the data folder on the 移动硬盘 and
// at the secondary mirror folder (移动硬盘状态提醒). /api/system/status reports
// it under "storage". It holds no paths: that route answers without a
// credential.
type StorageHealth struct {
	// State: unknown, ok, low_space, full, missing, read_only or unwritable.
	State string `json:"state"`
	// Error is set for unwritable only: permission, io or other.
	Error string `json:"error,omitempty"`
	// FreeBytes is the free space on the data folder's volume at the last check.
	FreeBytes uint64     `json:"free_bytes"`
	Since     *time.Time `json:"since,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	// SecondaryState is the mirror folder's state; empty (omitted) when the
	// mirror is off.
	SecondaryState string `json:"secondary_state,omitempty"`
}
