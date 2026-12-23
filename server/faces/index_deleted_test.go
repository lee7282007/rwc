package faces

import (
	"context"
	"testing"
)

// The hook runs once at the end of a DeleteIndex that succeeded: the index
// is wiped and marked by then. The 时间线 clears the people it holds from it.
func TestSetOnIndexDeletedRunsAfterASuccessfulDelete(t *testing.T) {
	s, _, _, x := serviceFixture(t)
	var calls int
	var wiped []bool
	s.SetOnIndexDeleted(func() {
		calls++
		wiped = append(wiped, metaOf(t, x, "wiped_at") != "" && faceRowCount(t, x.DB(), "face_analysis") == 0)
	})
	if _, err := s.DeleteIndex(context.Background()); err != nil {
		t.Fatalf("DeleteIndex: %v", err)
	}
	if calls != 1 || !wiped[0] {
		t.Fatalf("hook calls = %d, index wiped when it ran = %v; want one call after the wipe", calls, wiped)
	}
}

// A DeleteIndex that fails (here the index is closed, so the wipe fails)
// runs no hook, and a cleared hook runs on no delete.
func TestSetOnIndexDeletedSkipsAFailedDeleteAndNil(t *testing.T) {
	s, _, _, x := serviceFixture(t)
	var calls int
	s.SetOnIndexDeleted(func() { calls++ })
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteIndex(context.Background()); err == nil {
		t.Fatal("DeleteIndex on a closed index succeeded")
	}
	if calls != 0 {
		t.Fatalf("a failed DeleteIndex ran the hook %d times", calls)
	}

	s2, _, _, _ := serviceFixture(t)
	s2.SetOnIndexDeleted(func() { calls++ })
	s2.SetOnIndexDeleted(nil)
	if _, err := s2.DeleteIndex(context.Background()); err != nil {
		t.Fatalf("DeleteIndex: %v", err)
	}
	if calls != 0 {
		t.Fatalf("a cleared hook ran %d times", calls)
	}
}
