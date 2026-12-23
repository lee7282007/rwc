package library

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/vision"
)

// fakeGeocoder answers from a table; keys missing from it get no result.
type fakeGeocoder struct {
	answers map[string]vision.GeocodeResult
	calls   [][]string
}

func (g *fakeGeocoder) Geocode(_ context.Context, keys []string) (map[string]vision.GeocodeResult, error) {
	g.calls = append(g.calls, keys)
	out := map[string]vision.GeocodeResult{}
	for _, k := range keys {
		if r, ok := g.answers[k]; ok {
			out[k] = r
		}
	}
	return out, nil
}

func TestGeocodeWorkerNamesEachPlaceOnce(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	now := time.Now()
	lib.add("a", "image/jpeg", now, ptr(34.99490), ptr(135.78501))
	lib.add("b", "image/jpeg", now.Add(-time.Hour), ptr(34.99492), ptr(135.78503)) // same ~100 m cell
	lib.add("c", "image/jpeg", now.Add(-2*time.Hour), nil, nil)                    // no GPS
	g := &fakeGeocoder{answers: map[string]vision.GeocodeResult{
		"34.995,135.785": {Place: vision.Place{Key: "34.995,135.785", Country: "日本", Province: "京都府", City: "京都市", District: "东山区", Name: "清水寺", POI: []string{"清水寺"}}},
	}}
	w := NewGeocodeWorker(x, lib, g)
	if n, err := w.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v; want one place", n, err)
	}
	places, err := x.Places()
	if err != nil || places["34.995,135.785"].Label() != "日本·京都府·京都市·东山区·清水寺" {
		t.Fatalf("Places = %+v, %v", places, err)
	}
	if n, _ := w.RunOnce(context.Background()); n != 0 || len(g.calls) != 1 {
		t.Fatalf("second RunOnce = %d with %d calls; want nothing left", n, len(g.calls))
	}
}

// A throttled place costs no attempt; the worker reports the pause.
func TestGeocodeWorkerPausesWhenThrottled(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("a", "image/jpeg", time.Now(), ptr(39.99994), ptr(116.27551))
	g := &fakeGeocoder{answers: map[string]vision.GeocodeResult{"40.000,116.276": {Err: vision.ErrThrottled}}}
	w := NewGeocodeWorker(x, lib, g)
	for i := 0; i < 5; i++ {
		if _, err := w.RunOnce(context.Background()); !errors.Is(err, vision.ErrThrottled) {
			t.Fatalf("RunOnce = %v, want ErrThrottled", err)
		}
	}
	if done, failed, _ := x.PlaceCounts(); done != 0 || failed != 0 {
		t.Fatalf("PlaceCounts = %d, %d; throttling must not count as failure", done, failed)
	}
}

// Real failures are retried three times, then skipped until the node restarts.
func TestGeocodeWorkerGivesUpAfterThreeFailuresUntilReset(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("a", "image/jpeg", time.Now(), ptr(1.0), ptr(1.0))
	g := &fakeGeocoder{answers: map[string]vision.GeocodeResult{"1.000,1.000": {Err: errors.New("geocoder exploded")}}}
	w := NewGeocodeWorker(x, lib, g)
	for i := 0; i < 3; i++ {
		if _, err := w.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := w.RunOnce(context.Background()); n != 0 {
		t.Fatalf("RunOnce after three failures = %d, want 0", n)
	}
	if _, failed, _ := x.PlaceCounts(); failed != 1 {
		t.Fatalf("failed = %d, want 1", failed)
	}
	if err := x.ResetFailedPlaces(); err != nil {
		t.Fatal(err)
	}
	if n, _ := w.RunOnce(context.Background()); n != 1 {
		t.Fatalf("RunOnce after reset = %d, want the place tried again", n)
	}
}

// blockingGeocoder never answers on its own.
type blockingGeocoder struct{}

func (blockingGeocoder) Geocode(ctx context.Context, _ []string) (map[string]vision.GeocodeResult, error) {
	return nil, untilDeadline(ctx)
}

// A helper run has a deadline; one that overruns it returns the error, so
// Run waits, and charges no place.
func TestGeocodeWorkerGivesTheHelperADeadline(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("a", "image/jpeg", time.Now(), ptr(34.99490), ptr(135.78501))
	w := NewGeocodeWorker(x, lib, blockingGeocoder{})
	w.runTimeout = 20 * time.Millisecond
	start := time.Now()
	n, err := w.RunOnce(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) || n != 0 {
		t.Fatalf("RunOnce = %d, %v; want 0 and the deadline error", n, err)
	}
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("RunOnce took %v; the run should stop at its deadline", took)
	}
	if done, failed, _ := x.PlaceCounts(); done != 0 || failed != 0 {
		t.Fatalf("PlaceCounts = %d, %d; a timed-out run must charge no place", done, failed)
	}
}
