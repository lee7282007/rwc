//go:build !windows

package mesh

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// TestASharedSocketIsTheOtherAccountsAlone: on a server whose node runs as
// root, the AI's account gets a socket of its own, in its own folder.
func TestASharedSocketIsTheOtherAccountsAlone(t *testing.T) {
	// Sun socket paths are short: keep the folder under /tmp.
	base, err := os.MkdirTemp("/tmp", "pbshare")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	s := &Share{Dir: filepath.Join(base, ".config", "rwc", "mesh"), Uid: os.Getuid(), Gid: os.Getgid()}
	ln, err := listenShared(s)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	fi, err := os.Stat(s.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket mode %v", fi.Mode())
	}
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.Close()
		}
	}()
	c, err := net.Dial("unix", s.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	// A socket left by a node that was killed is replaced.
	ln.Close()
	ln2, err := listenShared(s)
	if err != nil {
		t.Fatalf("second listen: %v", err)
	}
	ln2.Close()
}
