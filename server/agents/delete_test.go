package agents

import (
	"errors"
	"testing"
)

func TestDeleteStopsAndRemovesTheConversation(t *testing.T) {
	m, l, _ := newTestManager(t)
	keep := create(t, m, "keep")
	l.proc().expectInit()
	gone := create(t, m, "gone")
	l.proc().expectInit()

	if err := m.Delete(gone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Thread(gone.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("thread after delete: %v", err)
	}
	list, _, err := m.List()
	if err != nil || len(list) != 1 || list[0].ID != keep.ID {
		t.Fatalf("list = %+v %v", list, err)
	}
	if err := m.Delete(gone.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}
