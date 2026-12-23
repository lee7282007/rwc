package checkpoint

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Apply turns the folder, which is as snapshot from has it, into snapshot
// to: the files that differ are written or removed, nothing else. Ignored
// files, files over LargeFile on disk and nested repositories are left as
// they are; where putting a file back would take one of them with it (a
// folder of ignored files where a file goes, a large file where a folder
// must be made) or would go through a symlink, Apply refuses before it
// changes anything. On an error the folder may be half done;
// Apply(ctx, to, from) puts it back.
func (r *Repo) Apply(ctx context.Context, from, to string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ensure(ctx); err != nil {
		return err
	}
	changes, err := r.Diff(ctx, from, to)
	if err != nil {
		return err
	}
	var write, del []string
	for _, c := range changes {
		if c.Gitlink {
			continue
		}
		if c.Status == "deleted" {
			del = append(del, c.Path)
		} else {
			write = append(write, c.Path)
		}
	}
	ignored, err := r.ignored(ctx, append(append([]string{}, write...), del...))
	if err != nil {
		return err
	}
	keep := func(p string) bool {
		if ignored[p] {
			return false
		}
		info, err := os.Lstat(r.abs(p))
		return !(err == nil && info.Mode().IsRegular() && info.Size() > LargeFile)
	}
	write, del = filter(write, keep), filter(del, keep)
	if err := r.safe(write, del); err != nil {
		return err
	}

	for _, p := range del {
		if info, err := os.Lstat(r.abs(p)); err == nil && info.IsDir() {
			continue // a folder now where the file was: not the file's to remove
		}
		if err := os.Remove(r.abs(p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("删不掉 %s：%w", p, err)
		}
		r.removeEmptyParents(filepath.Dir(r.abs(p)))
	}
	if len(write) == 0 {
		return nil
	}
	idx := filepath.Join(r.gitDir, fmt.Sprintf("apply-index-%d", time.Now().UnixNano()))
	defer os.Remove(idx)
	if _, err := r.runIndex(ctx, idx, nil, "read-tree", to); err != nil {
		return err
	}
	if _, err := r.runIndex(ctx, idx, nulJoin(write), "checkout-index", "-f", "-z", "--stdin"); err != nil {
		return fmt.Errorf("写不回文件：%w", err)
	}
	return nil
}

// safe refuses what Apply must not do: go through a symlink to a parent
// folder (it may lead out of the project); write a file where a folder is
// that holds anything Apply does not remove itself (git would delete the
// whole folder, ignored and large files in it included); or make a folder
// where a file is that Apply does not remove itself (git would unlink it).
func (r *Repo) safe(write, del []string) error {
	gone := map[string]bool{}
	for _, p := range del {
		gone[p] = true
	}
	parents := func(p string, write bool) error {
		parts := strings.Split(p, "/")
		for i := 1; i < len(parts); i++ {
			q := strings.Join(parts[:i], "/")
			info, err := os.Lstat(r.abs(q))
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			switch {
			case info.Mode()&fs.ModeSymlink != 0:
				return fmt.Errorf("%s 是一个符号链接，不能经过它改 %s", q, p)
			case info.IsDir():
			case write && !gone[q]:
				return fmt.Errorf("%s 要变回文件夹，但现在那里有一个不在检查点里的文件，没有动它", q)
			default:
				return nil
			}
		}
		return nil
	}
	for _, p := range del {
		if err := parents(p, false); err != nil {
			return err
		}
	}
	for _, p := range write {
		if err := parents(p, true); err != nil {
			return err
		}
		info, err := os.Lstat(r.abs(p))
		if err != nil || !info.IsDir() {
			continue
		}
		// Every file in the folder must be one Apply removes first.
		err = filepath.WalkDir(r.abs(p), func(fp string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(r.work, fp)
			if !gone[filepath.ToSlash(rel)] {
				return fmt.Errorf("%s 要变回文件，但现在那里是一个还有别的文件（%s）的文件夹，没有动它", p, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// ignored are the paths the project's .gitignore or the checkpoint's own
// exclude list leaves out, as they read now.
func (r *Repo) ignored(ctx context.Context, paths []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(paths) == 0 {
		return out, nil
	}
	b, err := r.run(ctx, nulJoin(paths), "check-ignore", "-z", "--stdin", "--no-index")
	if err != nil {
		// Exit status 1: none of them is ignored.
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return out, nil
		}
		return nil, err
	}
	for _, p := range splitNul(b) {
		out[p] = true
	}
	return out, nil
}

// removeEmptyParents removes dir and the folders above it while they are
// empty, up to the project folder.
func (r *Repo) removeEmptyParents(dir string) {
	for dir != r.work && strings.HasPrefix(dir, r.work) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

func filter(paths []string, keep func(string) bool) []string {
	out := paths[:0]
	for _, p := range paths {
		if keep(p) {
			out = append(out, p)
		}
	}
	return out
}
