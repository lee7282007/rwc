package checkpoint

import (
	"context"
	"sort"
	"strconv"
	"strings"
)

// Change is one file that differs between two snapshots.
type Change struct {
	Path    string `json:"path"`
	Status  string `json:"status"` // added, modified, deleted
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Binary  bool   `json:"binary,omitempty"`
	// Gitlink: a nested repository an older snapshot kept as a commit id
	// (mode 160000). Apply never writes or removes it.
	Gitlink bool `json:"-"`
}

// Diff lists the files that differ from snapshot from to snapshot to, by
// path; from "" is the empty folder.
func (r *Repo) Diff(ctx context.Context, from, to string) ([]Change, error) {
	if from == "" {
		from = emptyTree
	}
	ns, err := r.run(ctx, nil, "diff-tree", "-r", "-z", "--no-renames", "--raw", from, to)
	if err != nil {
		return nil, err
	}
	num, err := r.run(ctx, nil, "diff-tree", "-r", "-z", "--no-renames", "--numstat", from, to)
	if err != nil {
		return nil, err
	}
	byPath := map[string]*Change{}
	var order []string
	// :<old mode> <new mode> <old sha> <new sha> <status> NUL <path> NUL
	parts := splitNul(ns)
	for i := 0; i+1 < len(parts); i += 2 {
		meta := strings.Fields(strings.TrimPrefix(parts[i], ":"))
		if len(meta) < 5 {
			continue
		}
		status := "modified"
		switch meta[4] {
		case "A":
			status = "added"
		case "D":
			status = "deleted"
		}
		c := &Change{Path: parts[i+1], Status: status, Gitlink: meta[0] == "160000" || meta[1] == "160000"}
		byPath[c.Path] = c
		order = append(order, c.Path)
	}
	for _, line := range splitNul(num) {
		f := strings.SplitN(line, "\t", 3)
		if len(f) != 3 {
			continue
		}
		c := byPath[f[2]]
		if c == nil {
			continue
		}
		if f[0] == "-" {
			c.Binary = true
			continue
		}
		c.Added, _ = strconv.Atoi(f[0])
		c.Removed, _ = strconv.Atoi(f[1])
	}
	sort.Strings(order)
	out := make([]Change, 0, len(order))
	for _, p := range order {
		out = append(out, *byPath[p])
	}
	return out, nil
}

// Patch is path's unified diff from snapshot from to snapshot to; cut when
// it is over max bytes, and then it is left out.
func (r *Repo) Patch(ctx context.Context, from, to, path string, max int) (string, bool, error) {
	if from == "" {
		from = emptyTree
	}
	b, err := r.run(ctx, nil, "diff", "--no-color", "--no-renames", "--no-ext-diff", "-U3", from, to, "--", ":(literal)"+path)
	if err != nil {
		return "", false, err
	}
	if len(b) > max {
		return "", true, nil
	}
	return string(b), false, nil
}
