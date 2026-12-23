package agents

// On Windows the node runs as the signed-in user, never for someone else.
func chownLike(path, ref string) error { return nil }
