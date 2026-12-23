package sharedcfg

// On Windows the node runs as the signed-in user, never for someone else.
func isRoot() bool { return false }

func chownLike(path, ref string) error { return nil }
