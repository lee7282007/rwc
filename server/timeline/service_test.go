package timeline

import (
	"encoding/json"
	"testing"
	"time"
)

// svEnv is a Service over a fresh index (Open only: no meta yet) whose home
// zone the test can change; kicks counts Config.Kick calls.
type svEnv struct {
	idx   *Index
	home  *time.Location
	kicks int
	svc   *Service
	b     *Builder
}

func newSvEnv(t *testing.T) *svEnv {
	t.Helper()
	idx, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	e := &svEnv{idx: idx, home: zoneForTest(t, "Asia/Shanghai")}
	c := Config{Index: idx, Owner: fixtureOwner, Home: func() *time.Location { return e.home }, Kick: func() { e.kicks++ }}
	e.svc, e.b = NewService(c), NewBuilder(c)
	return e
}

func (e *svEnv) meta(t *testing.T, kv ...string) {
	t.Helper()
	for i := 0; i+1 < len(kv); i += 2 {
		if err := e.idx.SetMeta(kv[i], kv[i+1]); err != nil {
			t.Fatal(err)
		}
	}
}

func TestServiceStatusFollowsTheBuild(t *testing.T) {
	e := newSvEnv(t)

	// A new index (and one whose schema reset ran): no state yet.
	if got, want := e.svc.Status(), (Status{State: StateBuilding}); got != want {
		t.Fatalf("new index: %+v, want %+v", got, want)
	}
	if e.svc.Ready() || e.kicks != 0 {
		t.Fatalf("new index: Ready %v, kicks %d; want not ready and no kick", e.svc.Ready(), e.kicks)
	}

	// The first build, two months in.
	if err := e.b.FullReset(ReasonNew); err != nil {
		t.Fatal(err)
	}
	e.meta(t, MetaWechatDoneFrom, "2026-09", MetaRefreshedAt, "1791500000")
	if _, err := e.idx.DB().Exec(`INSERT INTO days (day, photo_items, updated_at) VALUES ('2026-09-12', 3, 1), ('2026-09-13', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	want := Status{State: StateBuilding, DoneFrom: "2026-09", Reason: ReasonNew, Days: 2, UpdatedAt: 1791500000}
	if got := e.svc.Status(); got != want {
		t.Fatalf("building: %+v, want %+v", got, want)
	}

	// The build failed: error, with the progress kept.
	e.idx.SetError("disk I/O error")
	want.State, want.Error = "error", "disk I/O error"
	if got := e.svc.Status(); got != want {
		t.Fatalf("failed: %+v, want %+v", got, want)
	}
	e.idx.SetError("")

	// Ready: counts and the last refresh; no progress or reason.
	e.meta(t, MetaState, StateReady, MetaRebuildReason, "")
	if _, err := e.idx.DB().Exec(`INSERT INTO trips (trip_id, start_day, end_day, days, bridged_days, max_km, photos)
		VALUES ('t:2026-09-12', '2026-09-12', '2026-09-13', 2, 0, 1067.3, 4)`); err != nil {
		t.Fatal(err)
	}
	if got, want := e.svc.Status(), (Status{State: StateReady, Days: 2, Trips: 1, UpdatedAt: 1791500000}); got != want {
		t.Fatalf("ready: %+v, want %+v", got, want)
	}
	if !e.svc.Ready() || e.kicks != 0 {
		t.Fatalf("ready: Ready %v, kicks %d", e.svc.Ready(), e.kicks)
	}
	if e.svc.Gen() != e.idx.Gen() {
		t.Fatalf("Gen = %d, Index.Gen = %d", e.svc.Gen(), e.idx.Gen())
	}

	// The home zone changed before the Runner noticed: building in the new
	// zone, nothing done yet, and the Runner is kicked on every read.
	e.home = zoneForTest(t, "Asia/Tokyo")
	if got, want := e.svc.Status(), (Status{State: StateBuilding, Reason: ReasonZone, Days: 2, Trips: 1, UpdatedAt: 1791500000}); got != want {
		t.Fatalf("zone changed: %+v, want %+v", got, want)
	}
	if e.svc.Ready() || e.kicks != 2 {
		t.Fatalf("zone changed: Ready %v, kicks %d; want not ready, 2 kicks", e.svc.Ready(), e.kicks)
	}
}

// /library/status carries the Status as JSON with exactly these keys (contract §9.2).
func TestStatusJSONKeys(t *testing.T) {
	raw, err := json.Marshal(Status{State: StateBuilding, DoneFrom: "2019-04", Reason: ReasonZone, Days: 4339, Trips: 27, UpdatedAt: 1791500000})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"state":"building","done_from":"2019-04","reason":"zone","days":4339,"trips":27,"updated_at":1791500000,"error":""}`; string(raw) != want {
		t.Fatalf("JSON = %s\nwant   %s", raw, want)
	}
}

// An index that cannot be read answers an error status, never a panic.
func TestServiceStatusOfAClosedIndex(t *testing.T) {
	e := newSvEnv(t)
	if err := e.idx.Close(); err != nil {
		t.Fatal(err)
	}
	if got := e.svc.Status(); got.State != "error" || got.Error == "" {
		t.Fatalf("closed index: %+v, want state error with a reason", got)
	}
	if e.svc.Ready() {
		t.Fatal("a closed index is Ready")
	}
}
