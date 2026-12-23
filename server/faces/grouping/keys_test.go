package grouping

import "testing"

func TestKeysRoundTrip(t *testing.T) {
	const person = "5b0c7a1e-8f3d-4c2a-9e61-0d4f7b2c9a18"
	if got := PersonKey(person); got != "p-"+person {
		t.Fatalf("PersonKey = %q", got)
	}
	if id, g, ok := ParseKey(PersonKey(person)); !ok || id != person || g != 0 {
		t.Errorf("ParseKey(PersonKey) = %q, %d, %v", id, g, ok)
	}
	for _, n := range []int64{1, 7, 1873, 9223372036854775807} {
		key := GroupKey(n)
		id, g, ok := ParseKey(key)
		if !ok || id != "" || g != n {
			t.Errorf("ParseKey(%q) = %q, %d, %v; want \"\", %d, true", key, id, g, ok, n)
		}
	}
	if got := GroupKey(42); got != "g-42" {
		t.Errorf("GroupKey(42) = %q", got)
	}
}

func TestParseKeyRejectsAnythingElse(t *testing.T) {
	for _, key := range []string{"", "p-", "g-", "g-0", "g--3", "g-007", "g-+7", "g-7x", "g-1.5", "p:5b0c", "g:7", "x-1", "P-5b0c", "#7"} {
		if id, g, ok := ParseKey(key); ok {
			t.Errorf("ParseKey(%q) = %q, %d, true; want not ok", key, id, g)
		}
	}
}
