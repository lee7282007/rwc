//go:build !darwin && !linux && !windows

package storagehealth

const supportsStatfs = false

// platformStatfs knows nothing here: a zero total skips the space states and
// the probe decides.
func platformStatfs(string) (Volume, error) { return Volume{}, nil }
