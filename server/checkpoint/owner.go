package checkpoint

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Owner is the account a project folder belongs to when the node runs as
// another one: on a server the node runs as root and Claude Code as the
// owner's account. Snapshots are taken and put back as that account, so
// the checkpoint repository and every file a rewind writes are its own,
// as if Claude Code had written them.
type Owner struct {
	Uid, Gid uint32
	Groups   []uint32
	Home     string
}

// OpenAs is Open for a folder that belongs to owner; nil is Open.
func OpenAs(project string, owner *Owner) (*Repo, error) {
	r, err := Open(project)
	if err != nil {
		return nil, err
	}
	r.owner = owner
	return r, nil
}

// env is git's environment: the node's, less git's own variables, and for
// an owner that account's home, so git reads its config and not one the
// account cannot open.
func (r *Repo) env() []string {
	env := cleanEnv()
	if r.owner == nil || r.owner.Home == "" {
		return env
	}
	out := env[:0]
	for _, kv := range env {
		if strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "XDG_CONFIG_HOME=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "HOME="+r.owner.Home)
}

// mkdirAll makes dir and gives what it made to the owner.
func (r *Repo) mkdirAll(dir string) error {
	var made []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil {
			break
		}
		made = append(made, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return r.chown(made...)
}

// writeFile writes p, giving it to the owner when it is new.
func (r *Repo) writeFile(p string, data []byte) error {
	_, statErr := os.Lstat(p)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return err
	}
	if errors.Is(statErr, fs.ErrNotExist) {
		return r.chown(p)
	}
	return nil
}

func (r *Repo) chown(paths ...string) error {
	if r.owner == nil {
		return nil
	}
	for _, p := range paths {
		if err := lchown(p, r.owner); err != nil {
			return err
		}
	}
	return nil
}
