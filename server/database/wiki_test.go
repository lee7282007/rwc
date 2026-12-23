package database

import (
	"errors"
	"testing"

	"github.com/lee7282007/rwc/server/model"
)

func writeWiki(t *testing.T, db *DB, owner, slug, body string, baseRev int) *model.WikiPage {
	t.Helper()
	p, err := db.WriteWikiPage(&model.WikiPage{Slug: slug, Title: slug, Kind: model.WikiPerson, Body: body,
		Sources: []string{"微信 2026-05-03"}}, owner, "Mac mini · Claude Code", baseRev)
	if err != nil {
		t.Fatalf("WriteWikiPage %s: %v", slug, err)
	}
	return p
}

func TestWikiWriteNeedsTheRevItRead(t *testing.T) {
	db := openTestDB(t)
	p := writeWiki(t, db, "u1", "何伟", "大学同学", 0)
	if p.Rev != 1 || p.Body != "大学同学" || len(p.Sources) != 1 {
		t.Fatalf("created %+v", p)
	}
	// Creating it again, or writing from a stale rev, is refused with the page as it is.
	for _, base := range []int{0, 2} {
		cur, err := db.WriteWikiPage(&model.WikiPage{Slug: "何伟", Title: "何伟", Kind: model.WikiPerson, Body: "x"},
			"u1", "Windows · Claude Code", base)
		if !errors.Is(err, ErrWikiConflict) || cur == nil || cur.Rev != 1 || cur.Body != "大学同学" {
			t.Errorf("base %d: %+v %v", base, cur, err)
		}
	}
	p = writeWiki(t, db, "u1", "何伟", "大学同学，现在在深圳", 1)
	if p.Rev != 2 {
		t.Errorf("rev after update = %d", p.Rev)
	}
	// Writing a page that does not exist from a rev other than 0 is a conflict with no page.
	if cur, err := db.WriteWikiPage(&model.WikiPage{Slug: "李娜", Title: "李娜", Kind: model.WikiPerson, Body: "x"},
		"u1", "a", 3); !errors.Is(err, ErrWikiConflict) || cur != nil {
		t.Errorf("stale create = %+v %v", cur, err)
	}
}

func TestWikiPagesBelongToTheirOwner(t *testing.T) {
	db := openTestDB(t)
	writeWiki(t, db, "u1", "何伟", "u1 的", 0)
	writeWiki(t, db, "u2", "何伟", "u2 的", 0)
	p, err := db.GetWikiPage("u2", "何伟")
	if err != nil || p.Body != "u2 的" || p.Rev != 1 {
		t.Errorf("u2 page = %+v %v", p, err)
	}
	if pages, _ := db.SearchWikiPages("u1", "u2", 0); len(pages) != 0 {
		t.Errorf("u1 search found u2's page: %+v", pages)
	}
}

func TestWikiDeleteKeepsHistoryAndRecreateCarriesOn(t *testing.T) {
	db := openTestDB(t)
	writeWiki(t, db, "u1", "何伟", "v1", 0)
	writeWiki(t, db, "u1", "何伟", "v2", 1)
	if _, err := db.DeleteWikiPage("u1", "何伟", "a", 1); !errors.Is(err, ErrWikiConflict) {
		t.Errorf("stale delete = %v", err)
	}
	if _, err := db.DeleteWikiPage("u1", "何伟", "a", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetWikiPage("u1", "何伟"); !errors.Is(err, ErrWikiNotFound) {
		t.Errorf("after delete: %v", err)
	}
	if _, err := db.DeleteWikiPage("u1", "何伟", "a", 2); !errors.Is(err, ErrWikiNotFound) {
		t.Errorf("second delete = %v", err)
	}
	p := writeWiki(t, db, "u1", "何伟", "v4", 0)
	if p.Rev != 4 {
		t.Errorf("recreated at rev %d, want 4", p.Rev)
	}
	revs, err := db.WikiRevisions("u1", "何伟")
	if err != nil || len(revs) != 4 {
		t.Fatalf("revisions = %+v %v", revs, err)
	}
	if revs[0].Rev != 4 || revs[1].Rev != 3 || !revs[1].Deleted || revs[1].Body != "v2" || revs[3].Body != "v1" {
		t.Errorf("revisions = %+v", revs)
	}
}

func TestWikiSearchAndBacklinks(t *testing.T) {
	db := openTestDB(t)
	writeWiki(t, db, "u1", "何伟", "大学同学，一起去过 [[2026-05 京都]]", 0)
	writeWiki(t, db, "u1", "2026-05 京都", "和 [[何伟|老何]] 去的，住在祇园", 0)
	writeWiki(t, db, "u1", "李娜", "同事，100% 靠谱", 0)
	writeWiki(t, db, "u1", "何伟伟", "不相干的人，提到 [[何伟伟]] 自己", 0)

	if pages, _ := db.SearchWikiPages("u1", "京都", 0); len(pages) != 2 || pages[0].Slug != "2026-05 京都" {
		t.Errorf("search 京都 = %v", slugs(pages))
	}
	// Every word must match.
	if pages, _ := db.SearchWikiPages("u1", "京都 祇园", 0); len(pages) != 1 {
		t.Errorf("search 京都 祇园 = %v", slugs(pages))
	}
	// % is literal, not a wildcard.
	if pages, _ := db.SearchWikiPages("u1", "0%", 0); len(pages) != 1 || pages[0].Slug != "李娜" {
		t.Errorf("search 0%% = %v", slugs(pages))
	}
	back, err := db.WikiBacklinks("u1", "何伟")
	if err != nil || len(back) != 1 || back[0].Slug != "2026-05 京都" {
		t.Errorf("backlinks 何伟 = %v %v", slugs(back), err)
	}
	if pages, _ := db.ListWikiPages(WikiFilter{Owner: "u1", Limit: 2}); len(pages) != 2 || pages[0].Slug != "何伟伟" {
		t.Errorf("list = %v", slugs(pages))
	}
}

func slugs(pages []*model.WikiPage) []string {
	var out []string
	for _, p := range pages {
		out = append(out, p.Slug)
	}
	return out
}
