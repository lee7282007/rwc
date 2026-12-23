package thumbnail

import (
	"sync"
	"testing"
	"time"
)

// TestEnqueueDropsWhenQueueFull documents the live-upload behavior: submission
// never blocks the uploader, at the cost of losing jobs once the queue is full.
// Those losses are recoverable via the startup backfill.
func TestEnqueueDropsWhenQueueFull(t *testing.T) {
	w := NewWorker(nil, nil, 2) // not started: nothing drains the queue

	for i := 0; i < 5; i++ {
		w.Enqueue(Job{PhotoID: string(rune('a' + i))})
	}

	if got, want := w.QueueLen(), 2; got != want {
		t.Fatalf("QueueLen() = %d, want %d", got, want)
	}
}

// TestEnqueueWaitDeliversEveryJob is the guard for the import regression: a bulk
// producer submitting far more jobs than the queue holds must not silently lose
// them. With the non-blocking Enqueue, 5-of-8 here would vanish and those photos
// would stay thumbnail-less forever (blank tiles in the app).
func TestEnqueueWaitDeliversEveryJob(t *testing.T) {
	const total = 8
	w := NewWorker(nil, nil, 2) // queue far smaller than the batch

	var mu sync.Mutex
	got := []string{}
	done := make(chan struct{})

	// A deliberately slow consumer, so the producer genuinely hits a full queue.
	go func() {
		defer close(done)
		for i := 0; i < total; i++ {
			job := <-w.queue
			time.Sleep(2 * time.Millisecond)
			mu.Lock()
			got = append(got, job.PhotoID)
			mu.Unlock()
		}
	}()

	want := []string{}
	for i := 0; i < total; i++ {
		id := string(rune('a' + i))
		want = append(want, id)
		w.EnqueueWait(Job{PhotoID: id})
	}

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("consumer did not receive all jobs within 10s")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(got) != total {
		t.Fatalf("consumer got %d job(s), want %d: %v", len(got), total, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("job %d = %q, want %q (order must be preserved)", i, got[i], want[i])
		}
	}
}

// TestEnqueueMissingQueuesEachPhotoOnce: the phone asks the batch endpoint
// for the same missing thumbnail on every scroll past it; it must be queued
// once until the worker has made it, and may be queued again after.
func TestEnqueueMissingQueuesEachPhotoOnce(t *testing.T) {
	w := NewWorker(nil, nil, 10) // not started: nothing drains the queue

	for i := 0; i < 3; i++ {
		w.EnqueueMissing(Job{PhotoID: "a"})
	}
	w.EnqueueMissing(Job{PhotoID: "b"})
	if got, want := w.QueueLen(), 2; got != want {
		t.Fatalf("QueueLen() = %d, want %d", got, want)
	}

	job := <-w.queue
	w.pending.Delete(job.PhotoID) // what the worker loop does once it is made
	w.EnqueueMissing(Job{PhotoID: job.PhotoID})
	if got, want := w.QueueLen(), 2; got != want {
		t.Fatalf("after done, QueueLen() = %d, want %d", got, want)
	}
}

// TestEnqueueMissingFullQueueForgets: a job dropped on a full queue is not
// remembered as queued, or the photo would never be asked for again.
func TestEnqueueMissingFullQueueForgets(t *testing.T) {
	w := NewWorker(nil, nil, 1)
	w.EnqueueMissing(Job{PhotoID: "a"})
	w.EnqueueMissing(Job{PhotoID: "b"}) // dropped
	<-w.queue
	w.pending.Delete("a")
	w.EnqueueMissing(Job{PhotoID: "b"})
	if got := (<-w.queue).PhotoID; got != "b" {
		t.Fatalf("queued %q, want b", got)
	}
}
