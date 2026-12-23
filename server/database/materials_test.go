package database

import (
	"errors"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func mat(owner, folder, name, kind string, size int64) *model.Material {
	rel := "materials/" + name
	if folder != "" {
		rel = "materials/" + folder + "/" + name
	}
	return &model.Material{OwnerUserID: owner, Folder: folder, Name: name, Kind: kind, Size: size, MtimeMS: 1, RelPath: rel}
}

func TestMaterialsListMoveDelete(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	in := []*model.Material{
		mat("u1", "惯导/实拍", "a.mp4", model.MaterialVideo, 10),
		mat("u1", "惯导", "b.png", model.MaterialImage, 5),
		mat("u2", "惯导", "c.png", model.MaterialImage, 5),
		mat("u1", "", "top.png", model.MaterialImage, 5),
	}
	if n, err := db.InsertMaterials(in); err != nil || n != 4 {
		t.Fatalf("insert = %d, %v", n, err)
	}
	if n, err := db.InsertMaterials(in[:1]); err != nil || n != 0 {
		t.Fatalf("same path again = %d, %v", n, err)
	}
	list := func(f MaterialFilter) int {
		t.Helper()
		ms, err := db.ListMaterials(f)
		if err != nil {
			t.Fatal(err)
		}
		return len(ms)
	}
	for _, c := range []struct {
		what string
		f    MaterialFilter
		want int
	}{
		{"one folder", MaterialFilter{Owner: "u1", Folder: "惯导"}, 1},
		{"with subfolders", MaterialFilter{Owner: "u1", Folder: "惯导", Recursive: true}, 2},
		{"everything", MaterialFilter{Owner: "u1"}, 3},
		{"videos", MaterialFilter{Owner: "u1", Kind: model.MaterialVideo}, 1},
		{"words over folder and name", MaterialFilter{Owner: "u1", Query: "实拍 A"}, 1},
		{"a word that is a wildcard", MaterialFilter{Owner: "u1", Query: "%"}, 0},
	} {
		if n := list(c.f); n != c.want {
			t.Errorf("%s = %d, want %d", c.what, n, c.want)
		}
	}
	m, err := db.GetMaterial("u1", in[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetMaterial("u2", m.ID); !errors.Is(err, ErrMaterialNotFound) {
		t.Fatalf("another user's material = %v", err)
	}
	if err := db.MoveMaterial(m.ID, "materials/stale", "x", "y.mp4", "materials/x/y.mp4"); !errors.Is(err, ErrMaterialNotFound) {
		t.Fatalf("move from a stale path = %v", err)
	}
	// One stale row: none of them moves.
	if err := db.MoveMaterials([]MaterialMove{{m.ID, m.RelPath, "x", "y.mp4", "materials/x/y.mp4"}, {in[1].ID, "materials/stale", "x", "b.png", "materials/x/b.png"}}); err == nil {
		t.Fatal("a stale row in a folder move was let through")
	}
	if err := db.MarkMaterialDeleted(m.ID, m.RelPath, ".material-trash/1-a"); err != nil {
		t.Fatal(err)
	}
	if n := list(MaterialFilter{Owner: "u1", Deleted: true}); n != 1 {
		t.Fatalf("trash = %d", n)
	}
	// 原路径空出来了，可以再登记一个新的。
	if n, err := db.InsertMaterials([]*model.Material{mat("u1", m.Folder, m.Name, m.Kind, 1)}); err != nil || n != 1 {
		t.Fatalf("path reused = %d, %v", n, err)
	}
	if ms, _ := db.DeletedMaterialsBefore(time.Now().Add(-time.Hour)); len(ms) != 0 {
		t.Fatalf("deleted an hour ago = %d", len(ms))
	}
	if ms, _ := db.DeletedMaterialsBefore(time.Now().Add(time.Hour)); len(ms) != 1 {
		t.Fatalf("deleted by now = %d", len(ms))
	}
}

// What the background worked out about a file that changed meanwhile must
// not be kept for the new one.
func TestMaterialResultsOfAnOldFileAreDropped(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := mat("u1", "", "a.mp4", model.MaterialVideo, 10)
	if _, err := db.InsertMaterials([]*model.Material{m}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetMaterialFile(m.ID, 20, 2); err != nil {
		t.Fatal(err)
	}
	m.Width, m.ThumbStatus = 640, model.ThumbReady
	if err := db.SetMaterialMedia(m); err != nil {
		t.Fatal(err)
	}
	if err := db.SetMaterialSHA(m.ID, "old", m.Size, m.MtimeMS); err != nil {
		t.Fatal(err)
	}
	got, _ := db.GetMaterial("", m.ID)
	if got.SHA256 != "" || got.Width != 0 || got.ThumbStatus != model.ThumbPending {
		t.Fatalf("kept the old file's results: %+v", got)
	}
}
