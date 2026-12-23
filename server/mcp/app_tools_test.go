package mcp

import (
	"encoding/base64"
	"strings"
	"testing"
)

func vocabArgs(perms ...string) map[string]any {
	p := []any{}
	for _, x := range perms {
		p = append(p, x)
	}
	return map[string]any{
		"id":    "local.vocab",
		"agent": mac,
		"manifest": map[string]any{"name": "背单词", "version": "1.0.0", "api": 1, "permissions": p,
			"icon": "icon.png"},
		"files": []any{
			map[string]any{"path": "index.html", "content": "<h1>背单词</h1>"},
			map[string]any{"path": "icon.png", "content": base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G'}), "encoding": "base64"},
		},
	}
}

func TestAppToolsAreListedByPermission(t *testing.T) {
	h, _ := newMemoHandler(t)
	list := func(perms ...string) string {
		return do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, perms...))).Body.String()
	}
	if body := list(mediaPermission); strings.Contains(body, "app_sdk") {
		t.Error("app tools listed without apps.read")
	}
	if body := list(appsReadPermission); !strings.Contains(body, "app_sdk") || strings.Contains(body, "write_app") {
		t.Errorf("apps.read lists %s", body)
	}
	if body := list(appsReadPermission, appsWritePermission); !strings.Contains(body, "write_app") || !strings.Contains(body, "set_tabs") {
		t.Error("apps.write does not list the write tools")
	}
	text, isErr := callText(t, h, "write_app", vocabArgs(), appsReadPermission)
	if !isErr || !strings.Contains(text, "apps.write") {
		t.Errorf("read-only write = %q %v", text, isErr)
	}
}

func TestWriteAppThenTabsThenReadBack(t *testing.T) {
	h, db := newMemoHandler(t)
	rw := []string{appsReadPermission, appsWritePermission}

	text, isErr := callText(t, h, "write_app", vocabArgs(), rw...)
	if isErr || !strings.Contains(text, "第 1 版") || !strings.Contains(text, "set_tabs") {
		t.Fatalf("write = %q", text)
	}
	a, err := db.GetApp("u1", "local.vocab")
	if err != nil || a.Rev != 1 {
		t.Fatalf("app = %+v %v", a, err)
	}
	if data, _, _ := db.AppFileData("u1", "local.vocab", 1, "icon.png"); string(data) != "\x89PNG" {
		t.Errorf("icon = %q", data)
	}

	// An edit without a manifest keeps it and the other files.
	text, isErr = callText(t, h, "write_app", map[string]any{"id": "local.vocab", "agent": mac,
		"files": []any{map[string]any{"path": "app.js", "content": "start()"}}}, rw...)
	if isErr || !strings.Contains(text, "第 2 版") {
		t.Fatalf("edit = %q", text)
	}
	text, _ = callText(t, h, "get_app", map[string]any{"id": "local.vocab"}, rw...)
	if !strings.Contains(text, "app.js") || !strings.Contains(text, "icon.png") || !strings.Contains(text, mac) {
		t.Errorf("get_app = %q", text)
	}
	if text, _ = callText(t, h, "get_app", map[string]any{"id": "local.vocab", "path": "app.js"}, rw...); text != "start()" {
		t.Errorf("file = %q", text)
	}
	if text, _ = callText(t, h, "get_app", map[string]any{"id": "local.vocab", "path": "icon.png"}, rw...); !strings.Contains(text, "二进制") {
		t.Errorf("binary file = %q", text)
	}

	text, isErr = callText(t, h, "set_tabs", map[string]any{"agent": mac, "tabs": []any{"builtin:work", "app:local.vocab", "builtin:audio"}}, rw...)
	if isErr {
		t.Fatalf("set_tabs = %q", text)
	}
	text, _ = callText(t, h, "list_apps", map[string]any{}, rw...)
	if !strings.Contains(text, "builtin:work | app:local.vocab | builtin:audio | （我的）") || !strings.Contains(text, "背单词 1.0.0，第 2 版") {
		t.Errorf("list_apps = %q", text)
	}

	// A version asking for more waits on the phone.
	text, isErr = callText(t, h, "write_app", vocabArgs("memo.write"), rw...)
	if isErr || !strings.Contains(text, "往你的备忘录里加待办") || !strings.Contains(text, "第 2 版") {
		t.Errorf("waiting write = %q", text)
	}

	db.AppKVSet("u1", "local.vocab", "streak", []byte(`4`))
	if text, _ = callText(t, h, "get_app_data", map[string]any{"id": "local.vocab"}, rw...); !strings.Contains(text, "streak = 4") {
		t.Errorf("data = %q", text)
	}
}

func TestWriteAppRefusals(t *testing.T) {
	h, _ := newMemoHandler(t)
	rw := []string{appsReadPermission, appsWritePermission}
	cases := map[string]map[string]any{
		"not local":   {"id": "com.x.vocab", "agent": mac, "manifest": map[string]any{"name": "x", "version": "1", "api": 1}},
		"no manifest": {"id": "local.new", "agent": mac},
		"no agent":    {"id": "local.vocab", "manifest": map[string]any{"name": "x", "version": "1", "api": 1}},
		"id mismatch": {"id": "local.vocab", "agent": mac, "manifest": map[string]any{"id": "local.other", "name": "x", "version": "1", "api": 1}},
		"no entry":    {"id": "local.vocab", "agent": mac, "manifest": map[string]any{"name": "x", "version": "1", "api": 1}},
		"bad base64": {"id": "local.vocab", "agent": mac, "manifest": map[string]any{"name": "x", "version": "1", "api": 1},
			"files": []any{map[string]any{"path": "index.html", "content": "%%%", "encoding": "base64"}}},
	}
	for name, args := range cases {
		if text, isErr := callText(t, h, "write_app", args, rw...); !isErr {
			t.Errorf("%s accepted: %q", name, text)
		}
	}
	if text, isErr := callText(t, h, "set_tabs", map[string]any{"agent": mac, "tabs": []any{"app:local.none"}}, rw...); !isErr {
		t.Errorf("tab for a missing app accepted: %q", text)
	}
}

func TestAppSDKNamesEveryPermission(t *testing.T) {
	h, _ := newMemoHandler(t)
	text, _ := callText(t, h, "app_sdk", map[string]any{}, appsReadPermission)
	for _, want := range []string{"memo.read", "memo.write", "rwc.storage.set", "rwc.ready", "CSP"} {
		if !strings.Contains(text, want) {
			t.Errorf("sdk lacks %s", want)
		}
	}
}
