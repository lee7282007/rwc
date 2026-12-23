// Package sharedcfg keeps the owner's Claude Code global settings the same on
// every computer of the account.
//
// The 主节点 holds the only copy to edit, ~/.claude/CLAUDE.shared.md. Every
// other host pulls it over 主机互联 into its own ~/.claude/CLAUDE.shared.md,
// and makes sure ~/.claude/CLAUDE.md imports it, so what stays in each
// CLAUDE.md is only what belongs to that one computer.
package sharedcfg

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	// FileName is the shared settings file inside ~/.claude.
	FileName = "CLAUDE.shared.md"
	// ImportLine is how CLAUDE.md pulls the shared file in.
	ImportLine = "@~/.claude/" + FileName
	// MaxSize bounds what is served and accepted: settings, not a dump.
	MaxSize = 256 << 10
)

// Shared is the shared settings as the 主节点 serves them.
type Shared struct {
	Exists  bool   `json:"exists"`
	Content string `json:"content"`
	SHA256  string `json:"sha256"`
}

// Read returns the shared settings under home. A missing file is not an
// error: Exists is false.
func Read(home string) (Shared, error) {
	data, err := os.ReadFile(filepath.Join(home, ".claude", FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return Shared{}, nil
	}
	if err != nil {
		return Shared{}, err
	}
	if len(data) > MaxSize {
		return Shared{}, errors.New("CLAUDE.shared.md is too large to share")
	}
	return Shared{Exists: true, Content: string(data), SHA256: Sum(data)}, nil
}

// Sum is the hex SHA-256 of data.
func Sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// Apply writes content as home's shared settings and makes CLAUDE.md import
// them. It reports whether anything changed. It never empties the file: an
// empty content is refused, so a 主节点 without settings cannot wipe a host's.
func Apply(home string, content []byte) (bool, error) {
	if len(bytes.TrimSpace(content)) == 0 {
		return false, errors.New("shared settings are empty")
	}
	if len(content) > MaxSize {
		return false, errors.New("shared settings are too large")
	}
	dir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	changed := false
	path := filepath.Join(dir, FileName)
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err != nil || !bytes.Equal(old, content) {
		if err := writeFile(path, content, dir); err != nil {
			return false, err
		}
		changed = true
	}
	imported, err := ensureImport(filepath.Join(dir, "CLAUDE.md"), dir)
	return changed || imported, err
}

// ensureImport puts ImportLine at the top of CLAUDE.md unless some line
// already is it, keeping everything the file had below it.
func ensureImport(path, dir string) (bool, error) {
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if HasImport(old) {
		return false, nil
	}
	data := []byte(ImportLine + "\n")
	if len(old) > 0 {
		data = append(data, '\n')
		data = append(data, old...)
	}
	return true, writeFile(path, data, dir)
}

// HasImport reports whether a CLAUDE.md already imports the shared file.
func HasImport(claudeMD []byte) bool {
	sc := bufio.NewScanner(bytes.NewReader(claudeMD))
	sc.Buffer(make([]byte, 64<<10), MaxSize)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == ImportLine {
			return true
		}
	}
	return false
}

// writeFile replaces path atomically, owned like dir (the user's ~/.claude)
// when the node writes as root on someone's behalf.
func writeFile(path string, data []byte, dir string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op after the rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		return err
	}
	if err := chownLike(name, dir); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// Homes lists the home directories whose Claude settings this node keeps.
// A node running as the user keeps the user's. A server's node runs as root
// (`mesh run` under systemd) while the people using Claude there are other
// accounts: it keeps every home that already has a ~/.claude, root's too.
func Homes() []string {
	if !isRoot() {
		if h, err := os.UserHomeDir(); err == nil {
			return []string{h}
		}
		return nil
	}
	var out []string
	cands := []string{"/root"}
	if ms, _ := filepath.Glob("/home/*"); ms != nil {
		cands = append(cands, ms...)
	}
	for _, h := range cands {
		if st, err := os.Stat(filepath.Join(h, ".claude")); err == nil && st.IsDir() {
			out = append(out, h)
		}
	}
	return out
}
