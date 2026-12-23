package library

import "testing"

// A short keyword (fewer than 3 runes) is matched with LIKE; a literal % in
// the stored text must not act as a wildcard.
func TestSearchTextShortKeywordEscapesLikeWildcards(t *testing.T) {
	x := testIndex(t)
	if err := x.SaveAnalysis("a", Analysis{Text: "50%折扣", Source: "original"}); err != nil {
		t.Fatal(err)
	}
	if err := x.SaveAnalysis("b", Analysis{Text: "50元", Source: "original"}); err != nil {
		t.Fatal(err)
	}
	ids, err := x.SearchText("0%")
	if err != nil || len(ids) != 1 || !ids["a"] {
		t.Fatalf("SearchText(%q) = %v, %v; want only a", "0%", ids, err)
	}

	if err := x.SaveAnalysis("c", Analysis{Text: "a_b", Source: "original"}); err != nil {
		t.Fatal(err)
	}
	if err := x.SaveAnalysis("d", Analysis{Text: "axb", Source: "original"}); err != nil {
		t.Fatal(err)
	}
	ids, err = x.SearchText("a_")
	if err != nil || len(ids) != 1 || !ids["c"] {
		t.Fatalf("SearchText(%q) = %v, %v; want only c (_ must not act as a single-char wildcard)", "a_", ids, err)
	}
}
