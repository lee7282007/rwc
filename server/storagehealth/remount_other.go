//go:build !darwin

package storagehealth

// Only macOS drops its drives this way, and only it has diskutil.
const remountSupported = false

var platformRunner Runner
