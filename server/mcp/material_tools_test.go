package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/materials"
)

func TestMaterialTools(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	data := t.TempDir()
	mats := &materials.Store{DB: db, DataDir: func() string { return data }}
	h := NewHandler(Deps{Media: Media{DB: db, Materials: mats}, Secret: testSecret})
	put := func(owner, folder, name string) {
		t.Helper()
		if _, err := mats.Put(owner, folder, name, strings.NewReader(name)); err != nil {
			t.Fatal(err)
		}
	}
	put("u1", "惯导/实拍", "a.mp4") // u1 is the account tokenWith signs
	put("u1", "惯导", "b.png")
	put("u2", "别人的", "实拍.mp4")

	if body := do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, documentsPermission))).Body.String(); strings.Contains(body, "search_materials") {
		t.Error("material tools listed without materials.read")
	}
	body := do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, materialsPermission))).Body.String()
	if !strings.Contains(body, "search_materials") || !strings.Contains(body, "list_material_folders") {
		t.Errorf("materials.read-only token: %s", body)
	}
	if text, isErr := callText(t, h, "search_materials", map[string]any{"query": "实拍"}, documentsPermission); !isErr || !strings.Contains(text, "令牌缺少 materials.read") {
		t.Errorf("without the permission = %q", text)
	}

	text, isErr := callText(t, h, "search_materials", map[string]any{"query": "实拍"}, materialsPermission)
	want := filepath.Join(data, "materials", "惯导", "实拍", "a.mp4")
	if isErr || !strings.Contains(text, "#1 a.mp4 · 惯导/实拍 · 视频") || !strings.Contains(text, want) || strings.Contains(text, "别人的") {
		t.Errorf("search = %q", text)
	}
	if _, err := os.Stat(want); err != nil {
		t.Error(err)
	}
	text, _ = callText(t, h, "search_materials", map[string]any{"folder": "惯导", "kind": "image"}, materialsPermission)
	if !strings.Contains(text, "b.png") || strings.Contains(text, "a.mp4") {
		t.Errorf("pictures = %q", text)
	}
	text, _ = callText(t, h, "search_materials", map[string]any{"limit": 1}, materialsPermission)
	if !strings.Contains(text, "offset=1") {
		t.Errorf("one of two = %q", text)
	}
	text, _ = callText(t, h, "list_material_folders", map[string]any{}, materialsPermission)
	if !strings.Contains(text, "惯导/实拍（1）") {
		t.Errorf("folders = %q", text)
	}
}
