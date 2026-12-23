package wechat

import (
	"strings"
	"testing"
)

// Every link runs this once per image message (60k in a migrated history), and
// links now also run during a pass, so it must look each link's file up by
// key, never scan every file (282k in a migrated history).
func TestDeleteMessageImageLinksLooksFilesUpByKey(t *testing.T) {
	s := testStore(t)
	rows, err := s.db.Query(`EXPLAIN QUERY PLAN `+deleteMessageImageLinks, "chat", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, step := range plan {
		if strings.HasPrefix(step, "SCAN ") {
			t.Fatalf("plan scans a table: %q", plan)
		}
	}
}

// Replacing a message's images leaves its other files linked.
func TestReplaceMessageImagesKeepsOtherFiles(t *testing.T) {
	s := testStore(t)
	for _, asset := range []MediaAsset{
		{SHA256: sha256Hex("old image"), RelPath: "old.png", MIME: "image/png", Kind: "image", Size: 1},
		{SHA256: sha256Hex("new image"), RelPath: "new.png", MIME: "image/png", Kind: "image", Size: 1},
		{SHA256: sha256Hex("a file"), RelPath: "a.pdf", MIME: "application/pdf", Kind: "file", Size: 1},
	} {
		if err := s.UpsertMediaAsset(asset); err != nil {
			t.Fatal(err)
		}
	}
	for _, sha := range []string{sha256Hex("old image"), sha256Hex("a file")} {
		if err := s.LinkMessageMedia("chat", 1, sha, "file_key"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.replaceMessageImages("chat", 1, []MediaSource{{SHA256: sha256Hex("new image")}}, "file_key"); err != nil {
		t.Fatal(err)
	}
	links, err := s.MessageMedia("chat", 1)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, link := range links {
		got[link.SHA256] = true
	}
	if len(got) != 2 || !got[sha256Hex("new image")] || !got[sha256Hex("a file")] {
		t.Fatalf("links = %+v; want the new image and the file", links)
	}
}

// A link rewrites a message's image links only when sameImageLinks says they
// differ from what it found, so it must say so for any difference.
func TestSameImageLinks(t *testing.T) {
	links := func(pairs ...string) []imageLink {
		var out []imageLink
		for i := 0; i < len(pairs); i += 2 {
			out = append(out, imageLink{sha256: pairs[i], method: pairs[i+1]})
		}
		return out
	}
	files := func(shas ...string) []MediaSource {
		var out []MediaSource
		for _, sha := range shas {
			out = append(out, MediaSource{SHA256: sha})
		}
		return out
	}
	for _, c := range []struct {
		name string
		have []imageLink
		want []MediaSource
		same bool
	}{
		{"no links, none wanted", nil, nil, true},
		{"the same files", links("a", "file_key", "b", "file_key"), files("b", "a"), true},
		{"two versions with the same bytes", links("a", "file_key"), files("a", "a"), true},
		{"a version added", links("a", "file_key"), files("a", "b"), false},
		{"a version gone", links("a", "file_key", "b", "file_key"), files("a"), false},
		{"another file", links("a", "file_key"), files("b"), false},
		{"links, none wanted", links("a", "file_key"), nil, false},
		{"another match method", links("a", "legacy"), files("a"), false},
	} {
		if got := sameImageLinks(c.have, c.want, "file_key"); got != c.same {
			t.Errorf("%s: sameImageLinks = %v, want %v", c.name, got, c.same)
		}
	}
}
