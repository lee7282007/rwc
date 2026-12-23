package mcp

import (
	"net/http"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
)

func newWikiHandler(t *testing.T) http.Handler {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, _ := storage.New(t.TempDir())
	return NewHandler(Deps{Media: Media{DB: db, Store: store}, Secret: testSecret})
}

const (
	wikiMac = "Mac mini · Claude Code"
	wikiWin = "Windows · Claude Code"
)

func TestWikiToolsAreListedByPermission(t *testing.T) {
	h := newWikiHandler(t)
	list := func(perms ...string) string {
		return do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, perms...))).Body.String()
	}
	if body := list(mediaPermission); strings.Contains(body, "wiki_search") {
		t.Error("wiki tools listed without wiki.read")
	}
	if body := list(wikiReadPermission); !strings.Contains(body, "wiki_search") || !strings.Contains(body, "wiki_history") ||
		strings.Contains(body, `"name":"wiki_write"`) {
		t.Errorf("wiki.read lists %s", body)
	}
	if body := list(wikiReadPermission, wikiWritePermission); !strings.Contains(body, `"name":"wiki_write"`) || !strings.Contains(body, `"name":"wiki_delete"`) {
		t.Error("wiki.write does not list the write tools")
	}
	// A token with only the wiki permissions is accepted.
	if rec := do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, wikiReadPermission))); rec.Code != http.StatusOK {
		t.Errorf("wiki.read-only token: %d", rec.Code)
	}
	text, isErr := callText(t, h, "wiki_write", map[string]any{"slug": "x", "kind": "topic", "body": "x", "base_rev": 0, "agent": wikiMac},
		wikiReadPermission)
	if !isErr || !strings.Contains(text, "wiki.write") {
		t.Errorf("read-only write = %q %v", text, isErr)
	}
}

func TestInstructionsAskForTheWiki(t *testing.T) {
	h := newWikiHandler(t)
	body := do(t, h, "initialize", map[string]any{}, withToken(tokenWith(t, wikiReadPermission))).Body.String()
	if !strings.Contains(body, "wiki_search") || !strings.Contains(body, "sources") {
		t.Errorf("initialize = %s", body)
	}
}

// Two AI tools on two computers keep one page: the second one's stale write
// is refused, it re-reads, merges and writes again.
func TestTwoAgentsEditOnePage(t *testing.T) {
	h := newWikiHandler(t)
	rw := []string{wikiReadPermission, wikiWritePermission}

	text, isErr := callText(t, h, "wiki_write", map[string]any{"slug": "  何伟 ", "kind": "person", "base_rev": 0, "agent": wikiMac,
		"body": "大学同学，一起去过 [[2026-05 京都]]。", "sources": []any{"微信 何伟 2026-05-03", "微信 何伟 2026-05-03", " "}}, rw...)
	if isErr || !strings.Contains(text, "已新建 [[何伟]]") || !strings.Contains(text, "rev 1") || !strings.Contains(text, "[[2026-05 京都]]") {
		t.Fatalf("create = %q", text)
	}

	text, _ = callText(t, h, "wiki_get", map[string]any{"slug": "何伟"}, rw...)
	if !strings.Contains(text, "rev 1") || !strings.Contains(text, wikiMac) || strings.Count(text, "- 微信 何伟 2026-05-03") != 1 ||
		!strings.Contains(text, "[[2026-05 京都]]（还没有）") || !strings.Contains(text, "base_rev 1") {
		t.Errorf("get = %q", text)
	}

	callText(t, h, "wiki_write", map[string]any{"slug": "何伟", "kind": "person", "base_rev": 1, "agent": wikiMac,
		"body": "大学同学，现在在深圳。"}, rw...)
	text, isErr = callText(t, h, "wiki_write", map[string]any{"slug": "何伟", "kind": "person", "base_rev": 1, "agent": wikiWin,
		"body": "大学同学，电话 138。"}, rw...)
	if !isErr || !strings.Contains(text, "rev 2") || !strings.Contains(text, wikiMac) || !strings.Contains(text, "base_rev 2") {
		t.Errorf("stale write = %q %v", text, isErr)
	}
	text, isErr = callText(t, h, "wiki_write", map[string]any{"slug": "何伟", "kind": "person", "base_rev": 2, "agent": wikiWin,
		"body": "大学同学，现在在深圳，电话 138。"}, rw...)
	if isErr || !strings.Contains(text, "已更新") || !strings.Contains(text, "rev 3") {
		t.Errorf("merged write = %q", text)
	}

	callText(t, h, "wiki_write", map[string]any{"slug": "2026-05 京都", "kind": "trip", "base_rev": 0, "agent": wikiWin,
		"body": "和 [[何伟]] 去的，住在祇园。"}, rw...)
	text, _ = callText(t, h, "wiki_get", map[string]any{"slug": "何伟"}, rw...)
	if !strings.Contains(text, "被这些页面链接：[[2026-05 京都]]") {
		t.Errorf("backlinks in get = %q", text)
	}

	text, _ = callText(t, h, "wiki_search", map[string]any{"query": "深圳"}, rw...)
	if !strings.Contains(text, "[[何伟]]") || !strings.Contains(text, "现在在深圳") || strings.Contains(text, "京都]]（") {
		t.Errorf("search = %q", text)
	}
	text, _ = callText(t, h, "wiki_search", map[string]any{"query": "何伟", "kind": "trip"}, rw...)
	if !strings.Contains(text, "[[2026-05 京都]]") || strings.Contains(text, "· [[何伟]]") {
		t.Errorf("search trip = %q", text)
	}

	text, _ = callText(t, h, "wiki_history", map[string]any{"slug": "何伟"}, rw...)
	if !strings.Contains(text, "rev 3") || !strings.Contains(text, "rev 1") || !strings.Contains(text, wikiWin) {
		t.Errorf("history = %q", text)
	}
	text, _ = callText(t, h, "wiki_get", map[string]any{"slug": "何伟", "rev": 2}, rw...)
	if !strings.Contains(text, "现在在深圳。") || strings.Contains(text, "138") {
		t.Errorf("rev 2 = %q", text)
	}
}

func TestWikiWriteChecksItsArguments(t *testing.T) {
	h := newWikiHandler(t)
	rw := []string{wikiReadPermission, wikiWritePermission}
	base := func() map[string]any {
		return map[string]any{"slug": "何伟", "kind": "person", "body": "x", "base_rev": 0, "agent": wikiMac}
	}
	cases := []struct {
		change func(map[string]any)
		want   string
	}{
		{func(a map[string]any) { delete(a, "agent") }, "agent 必填"},
		{func(a map[string]any) { delete(a, "base_rev") }, "base_rev 必填"},
		{func(a map[string]any) { a["kind"] = "friend" }, "kind 必填"},
		{func(a map[string]any) { a["body"] = "  " }, "body 必填"},
		{func(a map[string]any) { a["slug"] = "[[何伟]]" }, "不能含"},
		{func(a map[string]any) { a["body"] = strings.Repeat("字", maxWikiBody+1) }, "body 太长"},
	}
	for _, c := range cases {
		args := base()
		c.change(args)
		if text, isErr := callText(t, h, "wiki_write", args, rw...); !isErr || !strings.Contains(text, c.want) {
			t.Errorf("want %q, got %q %v", c.want, text, isErr)
		}
	}
}

func TestWikiDeleteAndOwners(t *testing.T) {
	h := newWikiHandler(t)
	rw := []string{wikiReadPermission, wikiWritePermission}
	callText(t, h, "wiki_write", map[string]any{"slug": "何伟", "kind": "person", "body": "u1 的", "base_rev": 0, "agent": wikiMac}, rw...)

	// Another account sees none of it.
	if text, isErr := callTextAs(t, h, "u2", "wiki_get", map[string]any{"slug": "何伟"}, rw...); !isErr || strings.Contains(text, "u1 的") {
		t.Errorf("u2 get = %q %v", text, isErr)
	}
	if text, _ := callTextAs(t, h, "u2", "wiki_list", map[string]any{}, rw...); !strings.Contains(text, "还没有页面") {
		t.Errorf("u2 list = %q", text)
	}

	if text, isErr := callText(t, h, "wiki_delete", map[string]any{"slug": "何伟", "base_rev": 0, "agent": wikiMac}, rw...); !isErr ||
		!strings.Contains(text, "rev 1") {
		t.Errorf("stale delete = %q %v", text, isErr)
	}
	if text, isErr := callText(t, h, "wiki_delete", map[string]any{"slug": "何伟", "base_rev": 1, "agent": wikiMac}, rw...); isErr ||
		!strings.Contains(text, "已删除") {
		t.Errorf("delete = %q", text)
	}
	if text, isErr := callText(t, h, "wiki_write", map[string]any{"slug": "何伟", "kind": "person", "body": "y", "base_rev": 1, "agent": wikiMac},
		rw...); !isErr || !strings.Contains(text, "base_rev 0") {
		t.Errorf("write over deleted = %q %v", text, isErr)
	}
	text, _ := callText(t, h, "wiki_history", map[string]any{"slug": "何伟"}, rw...)
	if !strings.Contains(text, "删除了这一页") {
		t.Errorf("history after delete = %q", text)
	}
	text, _ = callText(t, h, "wiki_get", map[string]any{"slug": "何伟", "rev": 2}, rw...)
	if !strings.Contains(text, "u1 的") || !strings.Contains(text, "删除前") {
		t.Errorf("deleted rev = %q", text)
	}
}
