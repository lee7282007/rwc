package apps

import (
	"reflect"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/model"
)

func TestCheckManifestFillsDefaultsAndRefusesBadOnes(t *testing.T) {
	m := model.AppManifest{ID: "local.vocab", Name: " 背单词 ", Version: "1.0.0", API: 1,
		Permissions: []string{"memo.write", "memo.write"}, Network: []string{"https://API.example.com/", "https://api.example.com"}}
	if msg := CheckManifest(&m); msg != "" {
		t.Fatal(msg)
	}
	if m.Kind != KindWeb || m.Entry != "index.html" || m.Name != "背单词" {
		t.Errorf("defaults = %+v", m)
	}
	if !reflect.DeepEqual(m.Permissions, []string{"memo.write"}) || !reflect.DeepEqual(m.Network, []string{"https://api.example.com"}) {
		t.Errorf("cleaned = %v %v", m.Permissions, m.Network)
	}
	if got := Required(m); !reflect.DeepEqual(got, []string{"memo.write", "net:https://api.example.com"}) {
		t.Errorf("required = %v", got)
	}

	bad := map[string]model.AppManifest{
		"id":         {ID: "Vocab", Name: "x", Version: "1", API: 1},
		"api":        {ID: "local.x", Name: "x", Version: "1", API: 2},
		"perm":       {ID: "local.x", Name: "x", Version: "1", API: 1, Permissions: []string{"wechat.read"}},
		"http":       {ID: "local.x", Name: "x", Version: "1", API: 1, Network: []string{"http://example.com"}},
		"path":       {ID: "local.x", Name: "x", Version: "1", API: 1, Network: []string{"https://example.com/api"}},
		"entry":      {ID: "local.x", Name: "x", Version: "1", API: 1, Entry: "../index.html"},
		"entry-type": {ID: "local.x", Name: "x", Version: "1", API: 1, Entry: "app.js"},
	}
	for name, m := range bad {
		if msg := CheckManifest(&m); msg == "" {
			t.Errorf("%s: accepted %+v", name, m)
		}
	}
}

func TestValidPath(t *testing.T) {
	for _, p := range []string{"index.html", "js/app.js", "words-2026.json", "a/b/c_d.png"} {
		if !ValidPath(p) {
			t.Errorf("%q refused", p)
		}
	}
	for _, p := range []string{"", "/index.html", "../x", "a/../b", ".env", "a//b", "a/.git/x", "空格 x.js"} {
		if ValidPath(p) {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestMissingAndAllowed(t *testing.T) {
	m := model.AppManifest{Permissions: []string{"memo.read"}}
	if !Allowed(m, []string{"memo.read"}, "memo.read") {
		t.Error("granted permission refused")
	}
	if Allowed(m, []string{"memo.read", "memo.write"}, "memo.write") {
		t.Error("a permission the version never asked for is allowed")
	}
	if Allowed(m, nil, "memo.read") {
		t.Error("a permission the owner never granted is allowed")
	}
	if got := Missing([]string{"a", "b"}, []string{"b"}); !reflect.DeepEqual(got, []string{"a"}) {
		t.Errorf("missing = %v", got)
	}
	if got := CleanGrants([]string{"memo.read", "bogus", "net:https://X.com", "memo.read"}); !reflect.DeepEqual(got, []string{"memo.read", "net:https://x.com"}) {
		t.Errorf("clean = %v", got)
	}
}

func TestCheckTabs(t *testing.T) {
	has := func(id string) bool { return id == "local.vocab" }
	tabs, msg := CheckTabs([]string{"builtin:work", "app:local.vocab", "builtin:audio"}, has)
	if msg != "" || len(tabs) != 3 {
		t.Fatalf("tabs = %v %q", tabs, msg)
	}
	for _, bad := range [][]string{
		{},
		{"app:local.none"},
		{"builtin:work", "builtin:work"},
		{"builtin:me"},
		{"builtin:work", "builtin:photos", "builtin:audio", "app:local.vocab", "builtin:x"},
	} {
		if _, msg := CheckTabs(bad, has); msg == "" {
			t.Errorf("%v accepted", bad)
		}
	}
	if _, msg := CheckTabs([]string{"builtin:work", "builtin:photos", "builtin:audio", "app:local.vocab", "app:local.vocab"}, has); !strings.Contains(msg, "重复") {
		t.Errorf("five with a repeat: %q", msg)
	}
}

func TestContentType(t *testing.T) {
	if ContentType("a/b.JS") != "text/javascript; charset=utf-8" || ContentType("x.unknownext") != "application/octet-stream" {
		t.Error("content types")
	}
	if !IsText("words.json") || IsText("icon.png") || !IsText("icon.svg") {
		t.Error("IsText")
	}
}
