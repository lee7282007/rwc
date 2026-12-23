//go:build !windows

package mesh

import "os"

// removeStaleSocket clears a socket file left by a node that did not
// shut down cleanly, so the new one can listen at the same path.
func removeStaleSocket(path string) { _ = os.Remove(path) }
