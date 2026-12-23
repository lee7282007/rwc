package library

import (
	"reflect"
	"testing"

	"github.com/lee7282007/rwc/server/vision"
)

// The timeline's search_timeline reads picture text through these two:
// which photos hold a word, and each photo's text with its labels.
func TestTextHitsAndPhotoText(t *testing.T) {
	s, _, x, _ := serviceFixture(t)
	if err := x.SaveAnalysis("gate", Analysis{Labels: []vision.Label{{ID: "temple", Confidence: 0.8}, {ID: "outdoor", Confidence: 0.7}}, Source: "original"}); err != nil {
		t.Fatal(err)
	}
	if err := x.SaveAnalysis("temple", Analysis{Text: "清水寺 参拜", Source: "original"}); err != nil {
		t.Fatal(err)
	}
	for keyword, want := range map[string]map[string]bool{
		"发票":       {"desk": true},
		"document": {"desk": true},
		"temple":   {"gate": true},
		"清水寺":      {"temple": true},
		"巴黎":       {},
		"  ":       {},
	} {
		got, err := s.TextHits(keyword)
		if err != nil {
			t.Fatalf("%q: %v", keyword, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("TextHits(%q) = %v, want %v", keyword, got, want)
		}
	}
	for id, want := range map[string]struct {
		text string
		ok   bool
	}{
		"desk":   {"发票 抬头 某某公司\n标签：document", true},
		"gate":   {"标签：temple, outdoor", true},
		"temple": {"清水寺 参拜", true},
		"talk":   {"", false},
	} {
		text, ok, err := s.PhotoText(id)
		if err != nil || text != want.text || ok != want.ok {
			t.Errorf("PhotoText(%q) = %q, %v, %v; want %q, %v", id, text, ok, err, want.text, want.ok)
		}
	}
}
