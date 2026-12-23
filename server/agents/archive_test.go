package agents

import (
	"errors"
	"testing"
)

func TestArchiveStopsAndHidesNothingButTheFlag(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "first")
	l.proc().expectInit()

	got, err := m.Archive(th.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Archived {
		t.Fatalf("archived = false after archiving")
	}
	if got.Live {
		t.Errorf("an archived conversation is still running")
	}
	list, _, err := m.List()
	if err != nil || len(list) != 1 || !list[0].Archived {
		t.Fatalf("list = %+v %v; want the thread, archived", list, err)
	}

	back, err := m.Archive(th.ID, false)
	if err != nil || back.Archived {
		t.Fatalf("unarchive = %+v %v", back, err)
	}
	if back.Title != got.Title {
		t.Errorf("title changed: %q -> %q", got.Title, back.Title)
	}
	if _, err := m.Archive("t_missing", true); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing thread: %v", err)
	}
}
