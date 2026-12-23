package checkpoint

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestDiffBetweenSnapshots(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	write(t, dir, "keep.txt", "same\n")
	write(t, dir, "edit.txt", "one\ntwo\n")
	write(t, dir, "gone.txt", "bye\n")
	r := open(t, dir)
	a, err := r.Snapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "edit.txt", "one\nTWO\nthree\n")
	if err := os.Remove(dir + "/gone.txt"); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "new/file.txt", "hi\n")
	write(t, dir, "pic.png", "\x89PNG\x00\x01\x02")
	b, err := r.Snapshot(ctx, a.Commit)
	if err != nil {
		t.Fatal(err)
	}

	changes, err := r.Diff(ctx, a.Commit, b.Commit)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range changes {
		got = append(got, c.Path+" "+c.Status)
	}
	want := "edit.txt modified,gone.txt deleted,new/file.txt added,pic.png added"
	if strings.Join(got, ",") != want {
		t.Fatalf("changes = %v, want %s", got, want)
	}
	if c := changes[0]; c.Added != 2 || c.Removed != 1 {
		t.Errorf("edit.txt +%d -%d, want +2 -1", c.Added, c.Removed)
	}
	if !changes[3].Binary {
		t.Errorf("pic.png not binary: %+v", changes[3])
	}

	all, err := r.Diff(ctx, "", a.Commit)
	if err != nil || len(all) != 3 {
		t.Fatalf("from nothing: %v, %v", all, err)
	}

	patch, cut, err := r.Patch(ctx, a.Commit, b.Commit, "edit.txt", 64<<10)
	if err != nil || cut {
		t.Fatalf("patch: %v cut=%v", err, cut)
	}
	if !strings.Contains(patch, "-two") || !strings.Contains(patch, "+TWO") || !strings.Contains(patch, "@@") {
		t.Fatalf("patch = %q", patch)
	}
	if _, cut, _ := r.Patch(ctx, a.Commit, b.Commit, "edit.txt", 10); !cut {
		t.Errorf("a patch over max was not cut")
	}
}
