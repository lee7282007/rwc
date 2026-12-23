package library

import "testing"

// Query.Only is how the MCP person filter narrows a search: nil leaves the
// search alone, an empty set finds nothing, and a set keeps only its photos,
// combined with every other condition.
func TestSearchOnlyKeepsTheGivenPhotos(t *testing.T) {
	s, _, _, _ := serviceFixture(t)
	for name, c := range map[string]struct {
		q    Query
		want string
	}{
		"nil means any photo":     {Query{}, "talk,desk,gate,temple"},
		"empty set finds nothing": {Query{Only: map[string]bool{}}, ""},
		"only these photos":       {Query{Only: map[string]bool{"gate": true, "talk": true}}, "talk,gate"},
		"false entries are out":   {Query{Only: map[string]bool{"gate": true, "temple": false}}, "gate"},
		"with a place":            {Query{Only: map[string]bool{"gate": true, "desk": true}, Place: "京都"}, "gate"},
		"with a kind":             {Query{Only: map[string]bool{"talk": true, "desk": true}, Kind: "photo"}, "desk"},
		"unknown ids":             {Query{Only: map[string]bool{"9b1f6c2e-4a7d-4e3b-8f21-6d5c4b3a2918": true}}, ""},
	} {
		page, err := s.Search(c.q)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := ids(page); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

// A narrowed search still pages: the cursor walks the kept photos only.
func TestSearchOnlyPages(t *testing.T) {
	s, _, _, _ := serviceFixture(t)
	only := map[string]bool{"talk": true, "gate": true, "temple": true}
	first, err := s.Search(Query{Only: only, Limit: 2})
	if err != nil || ids(first) != "talk,gate" || first.Next == "" {
		t.Fatalf("first page = %q next %q, %v", ids(first), first.Next, err)
	}
	second, err := s.Search(Query{Only: only, Limit: 2, After: first.Next})
	if err != nil || ids(second) != "temple" || second.Next != "" {
		t.Fatalf("second page = %q next %q, %v", ids(second), second.Next, err)
	}
}
