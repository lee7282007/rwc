package mesh

// chownTo does nothing on Windows, where no node runs as another account.
func chownTo(string, int, int) error { return nil }
