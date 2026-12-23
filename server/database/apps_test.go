package database

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/apps"
	"github.com/lee7282007/rwc/server/model"
)

func openAppsDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func vocabManifest(perms ...string) model.AppManifest {
	return model.AppManifest{ID: "local.vocab", Name: "背单词", Version: "1.0.0", API: 1, Permissions: perms}
}

func TestAppVersionsCarryFilesOverAndGoLiveWhenAgreed(t *testing.T) {
	db := openAppsDB(t)
	a, v, err := db.WriteAppVersion("u1", AppWrite{Manifest: vocabManifest(), CreatedBy: "Mac mini · Claude Code",
		Files: map[string][]byte{"index.html": []byte("<p>1</p>"), "words.json": []byte(`["apple"]`)}})
	if err != nil {
		t.Fatal(err)
	}
	if a.Rev != 1 || v.Rev != 1 || len(v.Files) != 2 || a.Pending != nil || a.Source != "local" {
		t.Fatalf("first write: app %+v version %+v", a, v)
	}

	// Rev 2 changes one file and drops another; the rest carries over.
	_, v, err = db.WriteAppVersion("u1", AppWrite{Manifest: vocabManifest(), Files: map[string][]byte{"app.js": []byte("1")},
		Delete: []string{"words.json"}})
	if err != nil {
		t.Fatal(err)
	}
	if paths := filePaths(v.Files); paths != "app.js,index.html" {
		t.Errorf("rev 2 files = %s", paths)
	}

	// Rev 3 asks for memo.write: it waits, rev 2 keeps running.
	a, _, err = db.WriteAppVersion("u1", AppWrite{Manifest: vocabManifest("memo.write"), CreatedBy: "Windows · Codex"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Rev != 2 || a.LatestRev != 3 || a.Pending == nil || a.Pending.Rev != 3 ||
		strings.Join(a.Pending.Needs, ",") != "memo.write" || a.Pending.CreatedBy != "Windows · Codex" {
		t.Fatalf("waiting write: %+v pending %+v", a, a.Pending)
	}

	// Agreeing to too little does not run it; agreeing to it does.
	if _, err := db.SetAppGrants("u1", "local.vocab", nil, 3); !isProblem(err) {
		t.Errorf("rev 3 without memo.write: %v", err)
	}
	a, err = db.SetAppGrants("u1", "local.vocab", []string{"memo.write", "nonsense"}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if a.Rev != 3 || a.Pending != nil || strings.Join(a.Granted, ",") != "memo.write" {
		t.Errorf("after agreeing: %+v", a)
	}

	// Rolling back goes to rev 2; the same bytes are stored once.
	a, err = db.RollbackApp("u1", "local.vocab")
	if err != nil || a.Rev != 2 {
		t.Fatalf("rollback = %+v %v", a, err)
	}
	data, f, err := db.AppFileData("u1", "local.vocab", 2, "index.html")
	if err != nil || string(data) != "<p>1</p>" || f.Size != 8 {
		t.Errorf("file = %q %+v %v", data, f, err)
	}
	if _, _, err := db.AppFileData("u1", "local.vocab", 2, "words.json"); !errors.Is(err, ErrAppNotFound) {
		t.Errorf("a dropped file is still served: %v", err)
	}
	var blobs int
	db.conn.QueryRow(`SELECT COUNT(*) FROM app_blobs`).Scan(&blobs)
	if blobs != 3 {
		t.Errorf("blobs = %d, want 3 (index, words, app.js)", blobs)
	}

	// Another account sees nothing of it.
	if _, err := db.GetApp("u2", "local.vocab"); !errors.Is(err, ErrAppNotFound) {
		t.Errorf("u2 sees u1's app: %v", err)
	}
}

func filePaths(files []model.AppFile) string {
	var out []string
	for _, f := range files {
		out = append(out, f.Path)
	}
	return strings.Join(out, ",")
}

func isProblem(err error) bool {
	var p *AppProblem
	return errors.As(err, &p)
}

func TestAppWritesTheRulesRefuse(t *testing.T) {
	db := openAppsDB(t)
	cases := map[string]AppWrite{
		"no entry":   {Manifest: vocabManifest(), Files: map[string][]byte{"app.js": []byte("x")}},
		"bad path":   {Manifest: vocabManifest(), Files: map[string][]byte{"index.html": nil, "../x": []byte("x")}},
		"bad perm":   {Manifest: vocabManifest("wechat.read"), Files: map[string][]byte{"index.html": nil}},
		"too big":    {Manifest: vocabManifest(), Files: map[string][]byte{"index.html": make([]byte, apps.MaxFileSize+1)}},
		"no version": {Manifest: model.AppManifest{ID: "local.vocab", Name: "x", API: 1}, Files: map[string][]byte{"index.html": nil}},
	}
	for name, w := range cases {
		if _, _, err := db.WriteAppVersion("u1", w); !isProblem(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if list, _ := db.ListApps("u1"); len(list) != 0 {
		t.Errorf("a refused write left an app: %+v", list)
	}
}

func TestAppDataAndDelete(t *testing.T) {
	db := openAppsDB(t)
	if _, _, err := db.WriteAppVersion("u1", AppWrite{Manifest: vocabManifest(), Files: map[string][]byte{"index.html": []byte("x")}}); err != nil {
		t.Fatal(err)
	}
	db.AppKVSet("u1", "local.vocab", "words/apple", json.RawMessage(`{"seen":3}`))
	db.AppKVSet("u1", "local.vocab", "words/bear", json.RawMessage(`{"seen":1}`))
	db.AppKVSet("u1", "local.vocab", "streak", json.RawMessage(`5`))
	db.AppKVSet("u1", "local.vocab", "streak", json.RawMessage(`6`))
	v, ok, err := db.AppKVGet("u1", "local.vocab", "streak")
	if err != nil || !ok || string(v) != "6" {
		t.Errorf("streak = %s %v %v", v, ok, err)
	}
	items, _ := db.AppKVList("u1", "local.vocab", "words/", 0, false)
	if len(items) != 2 || items[0].Key != "words/apple" || items[0].Value != nil {
		t.Errorf("list = %+v", items)
	}
	if _, ok, _ := db.AppKVGet("u2", "local.vocab", "streak"); ok {
		t.Error("u2 reads u1's data")
	}

	if err := db.SetTabLayout("u1", []string{"builtin:work", "app:local.vocab"}); err != nil {
		t.Fatal(err)
	}
	db.LogAppError("u1", "local.vocab", "memo.add", "permission_denied", "x")
	if err := db.DeleteApp("u1", "local.vocab"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := db.AppKVGet("u1", "local.vocab", "streak"); ok {
		t.Error("data outlived the app")
	}
	if tabs, _ := db.TabLayout("u1"); strings.Join(tabs, ",") != "builtin:work" {
		t.Errorf("tabs after delete = %v", tabs)
	}
	var blobs int
	db.conn.QueryRow(`SELECT COUNT(*) FROM app_blobs`).Scan(&blobs)
	if blobs != 0 {
		t.Errorf("blobs after delete = %d", blobs)
	}
	if err := db.DeleteApp("u1", "local.vocab"); !errors.Is(err, ErrAppNotFound) {
		t.Errorf("second delete = %v", err)
	}
}

func TestAppErrorsKeepTheLatestHundred(t *testing.T) {
	db := openAppsDB(t)
	for i := 0; i < 105; i++ {
		db.LogAppError("u1", "local.vocab", "storage.set", "too_large", "x")
	}
	var n int
	db.conn.QueryRow(`SELECT COUNT(*) FROM app_errors`).Scan(&n)
	if n != 100 {
		t.Errorf("kept %d errors", n)
	}
	if errs, _ := db.RecentAppErrors("u1", "local.vocab", 20); len(errs) != 20 {
		t.Errorf("recent = %d", len(errs))
	}
}

func TestTabLayoutDefaultsAndDisabledAppsLeave(t *testing.T) {
	db := openAppsDB(t)
	if tabs, _ := db.TabLayout("u1"); strings.Join(tabs, ",") != strings.Join(apps.DefaultTabs, ",") {
		t.Errorf("default = %v", tabs)
	}
	db.WriteAppVersion("u1", AppWrite{Manifest: vocabManifest(), Files: map[string][]byte{"index.html": []byte("x")}})
	db.SetTabLayout("u1", []string{"app:local.vocab"})
	if _, err := db.SetAppEnabled("u1", "local.vocab", false); err != nil {
		t.Fatal(err)
	}
	if tabs, _ := db.TabLayout("u1"); strings.Join(tabs, ",") != strings.Join(apps.DefaultTabs, ",") {
		t.Errorf("after turning the only app tab off = %v", tabs)
	}
}
