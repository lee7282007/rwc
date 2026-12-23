package transcribe

import "testing"

func TestSwitchedOffNothingIsQueuedAndTheRunningJobStops(t *testing.T) {
	w := &Worker{queue: make(chan Job, 2)}
	running := switchContext()
	SetEnabled(false)
	t.Cleanup(func() { SetEnabled(true) })
	if w.Enqueue(Job{ID: "a"}) {
		t.Fatal("queued while off")
	}
	select {
	case <-running.Done():
	default:
		t.Fatal("switching off left the running job going")
	}
	SetEnabled(true)
	if !w.Enqueue(Job{ID: "a"}) {
		t.Fatal("not queued once on again")
	}
	if switchContext().Err() != nil {
		t.Fatal("a job started after switching on is stopped already")
	}
}
