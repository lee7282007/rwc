package storagehealth

import (
	"sync/atomic"
	"testing"
	"time"
)

// TestALookThatDoesNotComeBackIsStuck: a drive hung in the kernel (11-18,
// exFAT) answers stuck within StuckAfter, never holds a check, and starts no
// second look while the first is still out.
func TestALookThatDoesNotComeBackIsStuck(t *testing.T) {
	vol := newFakeVol(50*gib, 100*gib)
	c, logs := newTestChecker(dataFolder(t), vol, &fakeProbe{})
	c.StuckAfter = 50 * time.Millisecond
	release := make(chan struct{})
	var hanging atomic.Bool
	hanging.Store(true)
	var started atomic.Int64
	c.Statfs = func(p string) (Volume, error) {
		if hanging.Load() {
			started.Add(1)
			<-release
		}
		return vol.statfs(p)
	}

	begin := time.Now()
	if st := c.Check(false); st.State != StateStuck {
		t.Fatalf("got %s, want stuck", st.State)
	}
	if d := time.Since(begin); d > time.Second {
		t.Fatalf("the check took %v", d)
	}
	if !Blocking(StateStuck) {
		t.Fatal("a stuck drive must refuse backups")
	}
	// The first look is still out: no second one starts.
	if st := c.Check(true); st.State != StateStuck || started.Load() != 1 {
		t.Fatalf("got %s with %d looks started, want stuck with 1", st.State, started.Load())
	}

	// The drive answers again: the hung look ends and asks for a check.
	hanging.Store(false)
	close(release)
	select {
	case <-c.kickChan():
	case <-time.After(time.Second):
		t.Fatal("no check was asked for once the look came back")
	}
	if st := c.Check(true); st.State != StateOK {
		t.Fatalf("got %s after the drive answered, want ok", st.State)
	}
	if got := logs.got(); len(got) != 2 || got[0] != "storage: data folder unknown -> stuck" || got[1] != "storage: data folder stuck -> ok" {
		t.Fatalf("logs %q", got)
	}
}

func TestUsable(t *testing.T) {
	for st, want := range map[string]bool{
		StateOK: true, StateLowSpace: true, StateReadOnly: true, StateUnknown: true,
		StateMissing: false, StateStuck: false,
	} {
		c := &Checker{}
		c.last.State = st
		SetGlobal(c)
		if got := Usable(); got != want {
			t.Errorf("%s: Usable() = %v, want %v", st, got, want)
		}
	}
	SetGlobal(nil)
	if !Usable() {
		t.Error("with no checker the folder is tried, as before")
	}
}
