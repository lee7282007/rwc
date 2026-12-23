package timeline

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// rnMom is the person in the Runner tests' photos (a people.id).
const rnMom = "0b6f3c1e-8d2a-4f5b-9c7e-3a1d2e4f5a6b"

// rnShortTimes shortens the Runner's waits for one test and puts them back
// after it. A Runner reads them in NewRunner, so a test changes one before
// rnEnv.run.
func rnShortTimes(t *testing.T) {
	saved := []time.Duration{PhotoDebounce, PhotoTick, WechatDebounce, WechatPoll, RetryAfter}
	PhotoDebounce, PhotoTick, WechatDebounce = 50*time.Millisecond, time.Hour, 50*time.Millisecond
	WechatPoll, RetryAfter = 20*time.Millisecond, time.Hour
	t.Cleanup(func() {
		PhotoDebounce, PhotoTick, WechatDebounce, WechatPoll, RetryAfter = saved[0], saved[1], saved[2], saved[3], saved[4]
	})
}

// rnPeople is a people source the test changes while the Runner reads it.
type rnPeople struct {
	mu       sync.Mutex
	byPhoto  map[string][]string
	progress PeopleProgress
	calls    int // NamedPeopleByPhoto calls
}

func (p *rnPeople) NamedPeopleByPhoto(owner string) (map[string][]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	out := make(map[string][]string, len(p.byPhoto))
	for id, people := range p.byPhoto {
		out[id] = append([]string(nil), people...)
	}
	return out, nil
}

func (p *rnPeople) PeopleProgress() PeopleProgress {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.progress
}

func (p *rnPeople) set(byPhoto map[string][]string, progress PeopleProgress) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.byPhoto, p.progress = byPhoto, progress
}

func (p *rnPeople) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// rnDB is the main database whose photo list the test can make fail; reads
// counts photo-list reads (one per photo-side refresh).
type rnDB struct {
	MainDB
	failing atomic.Bool
	reads   atomic.Int64
}

func (d *rnDB) LibraryPhotos() ([]*model.Photo, error) {
	d.reads.Add(1)
	if d.failing.Load() {
		return nil, errors.New("disk I/O error")
	}
	return d.MainDB.LibraryPhotos()
}

// rnLog is the captured log; the Runner writes it while the test reads it.
type rnLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *rnLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *rnLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (l *rnLog) count(sub string) int { return strings.Count(l.String(), sub) }

func (l *rnLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b.Reset()
}

// rnCleared is what the index holds when PeopleOff hands it to peopleCleared.
type rnCleared struct {
	people int               // day_people and moment_people rows, and moment_photos naming people
	source string            // the people sources row's state
	fps    map[string]string // days.photo_fp by day
}

// rnEnv is a Runner over its own index (in dir) and the fixture's main
// database, people store and WeChat store. The WeChat state, the home zone,
// the people source and the photo-list failure may change while the Runner
// runs; the log is captured.
type rnEnv struct {
	t       *testing.T
	fx      *tlFixture
	dir     string
	idx     *Index
	c       Config
	wx      atomic.Pointer[WechatState]
	home    atomic.Pointer[time.Location]
	people  *rnPeople
	db      *rnDB
	log     *rnLog
	cleared chan rnCleared
	r       *Runner
}

func newRnEnv(t *testing.T) *rnEnv {
	t.Helper()
	rnShortTimes(t)
	fx := newTLFixture(t)
	e := &rnEnv{t: t, fx: fx, dir: t.TempDir(), log: &rnLog{}, cleared: make(chan rnCleared, 4), db: &rnDB{MainDB: fx.main},
		people: &rnPeople{byPhoto: map[string][]string{}, progress: PeopleProgress{Available: true, Enabled: true, Ready: true}}}
	e.wx.Store(&WechatState{On: true, Store: fx.wc})
	e.home.Store(fx.home)
	log.SetOutput(e.log)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return e
}

// open opens the index in dir (after a test prepared it) and the Config.
func (e *rnEnv) open() {
	e.t.Helper()
	idx, err := Open(e.dir)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { idx.Close() })
	e.idx = idx
	e.c = Config{Index: idx, Owner: fixtureOwner, Home: func() *time.Location { return e.home.Load() }, DB: e.db,
		People: e.people, Users: e.fx.users, Places: e.fx.places, Wechat: func() WechatState { return *e.wx.Load() }, Now: e.fx.now}
}

// run starts the Runner and stops it when the test ends. The log holds
// what the Runner writes from here on.
func (e *rnEnv) run() {
	e.t.Helper()
	if e.idx == nil {
		e.open()
	}
	e.r = NewRunner(NewBuilder(e.c), e.c, func() {
		select {
		case e.cleared <- e.peopleNow():
		default:
		}
	})
	e.log.reset()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.r.Run(ctx)
	}()
	e.t.Cleanup(func() {
		cancel()
		<-done
	})
}

// buildNow builds the index to ready with a Builder of its own, as a
// previous run of the node did.
func (e *rnEnv) buildNow() {
	e.t.Helper()
	b := NewBuilder(e.c)
	if err := b.FullReset(ReasonNew); err != nil {
		e.t.Fatal(err)
	}
	if _, err := b.RefreshPhotos(context.Background(), true); err != nil {
		e.t.Fatal(err)
	}
	if err := b.BuildWechat(context.Background(), nil); err != nil {
		e.t.Fatal(err)
	}
}

// peopleNow is what peopleCleared sees (it runs on the Runner's goroutine,
// with the writer free).
func (e *rnEnv) peopleNow() rnCleared {
	c := rnCleared{fps: map[string]string{}}
	db := e.idx.DB()
	_ = db.QueryRow(`SELECT (SELECT count(*) FROM day_people) + (SELECT count(*) FROM moment_people) +
		(SELECT count(*) FROM moment_photos WHERE people != '')`).Scan(&c.people)
	_ = db.QueryRow(`SELECT state FROM sources WHERE source = ?`, SourcePeople).Scan(&c.source)
	rows, err := db.Query(`SELECT day, photo_fp FROM days`)
	if err != nil {
		return c
	}
	defer rows.Close()
	for rows.Next() {
		var day, fp string
		if rows.Scan(&day, &fp) == nil {
			c.fps[day] = fp
		}
	}
	return c
}

// waitFor polls cond for up to 10 seconds.
func (e *rnEnv) waitFor(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s; log:\n%s", what, e.log)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (e *rnEnv) waitLog(sub string) {
	e.t.Helper()
	e.waitFor("the log line "+strconv.Quote(sub), func() bool { return strings.Contains(e.log.String(), sub) })
}

func (e *rnEnv) waitReady() {
	e.t.Helper()
	e.waitFor("the index to be ready", func() bool { return e.meta(MetaState) == StateReady })
}

// started waits for the end of the start plan of a new index: its nightly
// reconcile (due, since FullReset left no reconciled_at) writes
// reconciled_at last.
func (e *rnEnv) started() {
	e.t.Helper()
	e.waitFor("the start plan to finish", func() bool { return e.meta(MetaReconciledAt) != "" })
}

// quiet returns once the Runner has done everything queued before it: it
// asks for a photo refresh and waits for that refresh's log line. Only for
// a moment when nothing else will refresh.
func (e *rnEnv) quiet() {
	e.t.Helper()
	n := e.log.count("timeline: refresh: ")
	e.r.PhotosChanged()
	e.waitFor("a photo refresh", func() bool { return e.log.count("timeline: refresh: ") > n })
}

func (e *rnEnv) meta(key string) string {
	e.t.Helper()
	v, err := e.idx.Meta(key)
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

func (e *rnEnv) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.idx.DB().QueryRow(query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *rnEnv) source(name string) sourceRow {
	e.t.Helper()
	rows, err := readSourceRows(e.idx.DB())
	if err != nil {
		e.t.Fatal(err)
	}
	return rows[name]
}

// rnReady writes the meta of an index a previous run finished, with kv
// changed, into dir.
func rnReady(t *testing.T, dir string, kv ...string) {
	t.Helper()
	idx, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	meta := map[string]string{MetaSchema: SchemaVersion, MetaRules: RulesVersion, MetaHomeZone: "Asia/Shanghai",
		MetaState: StateReady, MetaRebuildReason: "", MetaBuiltAt: "1791400000"}
	for i := 0; i+1 < len(kv); i += 2 {
		meta[kv[i]] = kv[i+1]
	}
	for k, v := range meta {
		if err := idx.SetMeta(k, v); err != nil {
			t.Fatal(err)
		}
	}
}

// The start resets the index for each reason of contract §7.10 step 1, and
// leaves a finished index of this version and zone alone. WeChat is still
// starting, so the build waits and the reason can be read while building.
func TestRunnerStartResetsWhatNeedsIt(t *testing.T) {
	for _, c := range []struct {
		name   string
		prep   func(t *testing.T, dir string)
		reason string // "" = no reset
	}{
		{"new", func(*testing.T, string) {}, ReasonNew},
		{"schema", func(t *testing.T, dir string) { rnReady(t, dir, MetaSchema, "0") }, ReasonSchema},
		{"rules", func(t *testing.T, dir string) { rnReady(t, dir, MetaRules, "0") }, ReasonRules},
		{"zone", func(t *testing.T, dir string) { rnReady(t, dir, MetaHomeZone, "Europe/London") }, ReasonZone},
		{"corrupt", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, IndexFile), []byte("not a database, just text"), 0600); err != nil {
				t.Fatal(err)
			}
		}, ReasonCorrupt},
		{"none", func(t *testing.T, dir string) { rnReady(t, dir) }, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newRnEnv(t)
			c.prep(t, e.dir)
			e.wx.Store(&WechatState{On: true, Starting: true})
			e.run()
			if c.reason == "" {
				e.waitFor("the start's nightly reconcile", func() bool { return e.meta(MetaReconciledAt) != "" })
				if strings.Contains(e.log.String(), "timeline: build: starting") || e.meta(MetaState) != StateReady || e.meta(MetaBuiltAt) != "1791400000" {
					t.Fatalf("a finished index was reset: state %q, built_at %q; log:\n%s", e.meta(MetaState), e.meta(MetaBuiltAt), e.log)
				}
				return
			}
			e.waitLog("timeline: build: starting (" + c.reason + ")")
			if s, r := e.meta(MetaState), e.meta(MetaRebuildReason); s != StateBuilding || r != c.reason {
				t.Fatalf("while building: state %q, rebuild_reason %q; want building, %q", s, r, c.reason)
			}
			if s, r, z := e.meta(MetaSchema), e.meta(MetaRules), e.meta(MetaHomeZone); s != SchemaVersion || r != RulesVersion || z != "Asia/Shanghai" {
				t.Fatalf("after the reset: schema %q, rules %q, zone %q", s, r, z)
			}
			if e.meta(MetaBuiltAt) != "" || e.idx.Err() != "" {
				t.Fatalf("after the reset: built_at %q, error %q", e.meta(MetaBuiltAt), e.idx.Err())
			}
			e.wx.Store(&WechatState{On: true, Store: e.fx.wc})
			e.waitReady()
			e.waitLog("timeline: build done in ")
			if r := e.meta(MetaRebuildReason); r != "" {
				t.Fatalf("rebuild_reason after the build = %q", r)
			}
		})
	}
}

// A build stopped after its first month goes on from the next month: the
// start does not reset an index that is building.
func TestRunnerResumesABuildItDidNotFinish(t *testing.T) {
	e := newRnEnv(t)
	e.open()
	pal := "wxid_test_pal"
	e.fx.addMessage(pal, 1, pal, e.fx.local("2026-08-20 09:00"), "text")
	e.fx.addMessage(pal, 2, pal, e.fx.local("2026-10-08 09:00"), "text")
	b := NewBuilder(e.c)
	if err := b.FullReset(ReasonNew); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := b.BuildWechat(ctx, func(string) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatalf("the stopped build = %v", err)
	}
	if from := e.meta(MetaWechatDoneFrom); from != "2026-10" {
		t.Fatalf("wechat_done_from after the stop = %q, want 2026-10", from)
	}

	e.run()
	e.waitReady()
	out := e.log.String()
	if strings.Contains(out, "month 2026-10 done") || !strings.Contains(out, "month 2026-09 done") || !strings.Contains(out, "month 2026-08 done") {
		t.Fatalf("the build did not go on from 2026-09:\n%s", out)
	}
	if n := e.count(`SELECT count(*) FROM chat_days WHERE chat_id = ?`, pal); n != 2 {
		t.Fatalf("chat_days rows = %d, want 2 (August and October)", n)
	}
}

// While WeChat is still starting the build waits (no build error), polling
// every WechatPoll; once the store is up it builds.
func TestRunnerWaitsForWechatThenBuilds(t *testing.T) {
	e := newRnEnv(t)
	pal := "wxid_test_pal"
	e.fx.addMessage(pal, 1, pal, e.fx.local("2026-09-12 09:00"), "text")
	e.wx.Store(&WechatState{On: true, Starting: true})
	e.run()
	e.waitLog("timeline: build: starting (new)")
	time.Sleep(10 * WechatPoll)
	if s, n := e.meta(MetaState), e.count(`SELECT count(*) FROM chat_days`); s != StateBuilding || n != 0 {
		t.Fatalf("while WeChat starts: state %q, %d chat_days rows; want building, none", s, n)
	}
	if e.idx.Err() != "" || e.log.count("timeline: build: starting") != 1 {
		t.Fatalf("waiting set the build error %q or logged the start again:\n%s", e.idx.Err(), e.log)
	}
	e.wx.Store(&WechatState{On: true, Store: e.fx.wc})
	e.waitReady()
	if n := e.count(`SELECT count(*) FROM chat_days WHERE chat_id = ?`, pal); n != 1 {
		t.Fatalf("chat_days rows = %d, want 1", n)
	}
}

// WeChat was starting, then its start failed (no store, not starting): the
// build finishes with WeChat off, so the index is ready and its days are no
// longer unbuilt (list_days lists them again, D5).
func TestRunnerFinishesWhenWechatFailsToStart(t *testing.T) {
	e := newRnEnv(t)
	e.fx.addPhoto("p1", e.fx.local("2026-09-12 10:00"))
	e.wx.Store(&WechatState{On: true, Starting: true})
	e.run()
	e.waitLog("timeline: build: starting (new)")
	svc := NewService(e.c)
	if st := svc.Status(); svc.Ready() || st.State != StateBuilding {
		t.Fatalf("while WeChat starts: Ready %v, %+v", svc.Ready(), st)
	}
	e.wx.Store(&WechatState{On: true})
	e.waitFor("the build to finish with WeChat off", func() bool {
		return svc.Ready() && e.source(SourceWechat).State == SourceOff
	})
	if st := svc.Status(); st.State != StateReady || st.Days != 1 {
		t.Fatalf("after the failed start: %+v; want ready with 1 day", st)
	}
}

// The photo list cannot be read at the start: the refresh is logged (not a
// build error), the WeChat build still runs, and the next PhotosChanged
// brings the photo side in.
func TestRunnerGoesOnWhenThePhotoListFails(t *testing.T) {
	e := newRnEnv(t)
	pal := "wxid_test_pal"
	e.fx.addPhoto("p1", e.fx.local("2026-09-12 10:00"))
	e.fx.addMessage(pal, 1, pal, e.fx.local("2026-09-13 09:00"), "text")
	e.db.failing.Store(true)
	e.run()
	e.waitReady()
	e.waitLog("timeline: build done in ")
	if !strings.Contains(e.log.String(), "timeline: refresh: photo list: disk I/O error") || e.idx.Err() != "" {
		t.Fatalf("build error %q; log:\n%s", e.idx.Err(), e.log)
	}
	if n := e.count(`SELECT count(*) FROM days WHERE day = '2026-09-13' AND wx_total = 1`); n != 1 {
		t.Fatal("the WeChat side was not built")
	}
	if n := e.count(`SELECT count(*) FROM days WHERE photo_items > 0`); n != 0 || e.source(SourcePhoto).State != SourceError {
		t.Fatalf("%d photo days, photo source %+v; want none, error", n, e.source(SourcePhoto))
	}
	e.db.failing.Store(false)
	e.r.PhotosChanged()
	e.waitFor("the photo day and the photo source ok", func() bool {
		return e.count(`SELECT count(*) FROM days WHERE day = '2026-09-12' AND photo_items = 1`) == 1 &&
			e.source(SourcePhoto).State == SourceOK
	})
}

// A build that fails (here: the WeChat store cannot be read) sets the build
// error, and the whole start runs again after RetryAfter.
func TestRunnerRetriesAFailedBuildAfterRetryAfter(t *testing.T) {
	e := newRnEnv(t)
	RetryAfter = 200 * time.Millisecond
	broken, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	broken.Close()
	e.wx.Store(&WechatState{On: true, Store: broken})
	e.run()
	e.waitLog("timeline: build: self account: ")
	svc := NewService(e.c)
	if st := svc.Status(); st.State != "error" || !strings.HasPrefix(st.Error, "self account: ") {
		t.Fatalf("after the failed build: %+v", st)
	}
	e.wx.Store(&WechatState{On: true, Store: e.fx.wc})
	e.waitFor("the retried build", func() bool {
		st := svc.Status()
		return st.State == StateReady && st.Error == ""
	})
	if n := e.log.count("timeline: build: starting"); n != 1 {
		t.Fatalf("the build's start was logged %d times, want once:\n%s", n, e.log)
	}
}

// A burst of PhotosChanged makes one refresh, PhotoDebounce after the last;
// a refresh that changed nothing still logs its line (the measurement).
func TestRunnerCoalescesPhotoBursts(t *testing.T) {
	e := newRnEnv(t)
	PhotoDebounce = 200 * time.Millisecond
	e.fx.addPhoto("p1", e.fx.local("2026-09-12 10:00"))
	e.run()
	e.started()
	reads, lines := e.db.reads.Load(), e.log.count("timeline: refresh: ")
	for range 5 {
		e.r.PhotosChanged()
	}
	e.waitFor("the refresh", func() bool { return e.log.count("timeline: refresh: ") > lines })
	time.Sleep(4 * PhotoDebounce)
	if got := e.db.reads.Load() - reads; got != 1 {
		t.Fatalf("%d refreshes for a burst of 5 signals, want 1", got)
	}
	if !regexp.MustCompile(`timeline: refresh: 0 days changed in [0-9]`).MatchString(e.log.String()) {
		t.Fatalf("no line for the refresh that changed nothing:\n%s", e.log)
	}
}

// Changes reported while the index is building wait for the build, merged
// per chat, and are applied right after it.
func TestRunnerHoldsWechatChangesWhileBuilding(t *testing.T) {
	e := newRnEnv(t)
	pal := "wxid_test_pal"
	at := e.fx.local("2026-09-12 09:00").Unix()
	e.fx.addMessage(pal, 1, pal, time.Unix(at, 0), "text")
	e.wx.Store(&WechatState{On: true, Starting: true})
	e.run()
	e.waitLog("timeline: build: starting (new)")
	e.r.WechatChanged([]wechat.Change{{ChatID: pal, MinAt: at, MaxAt: at}})
	e.r.WechatChanged([]wechat.Change{{ChatID: pal, MinAt: at - 60, MaxAt: at}})
	time.Sleep(10 * WechatDebounce)
	if strings.Contains(e.log.String(), "chats updated") {
		t.Fatalf("changes applied while building:\n%s", e.log)
	}
	e.wx.Store(&WechatState{On: true, Store: e.fx.wc})
	e.waitLog("timeline: wechat: 1 chats updated in ")
	out := e.log.String()
	if strings.Index(out, "timeline: build done in ") > strings.Index(out, "timeline: wechat: 1 chats updated in ") {
		t.Fatalf("the held changes were applied before the build finished:\n%s", out)
	}
}

// PeopleOff clears the people rows, refreshes the photo side (the people
// row reads off and the day that had people gets a new fingerprint) and
// only then calls peopleCleared; later refreshes never ask for people.
func TestRunnerPeopleOffClearsThenSnapshots(t *testing.T) {
	e := newRnEnv(t)
	e.fx.addPhoto("p1", e.fx.local("2026-09-12 10:00"))
	e.fx.addPhoto("p2", e.fx.local("2026-09-13 10:00"))
	e.people.set(map[string][]string{"p1": {rnMom}}, PeopleProgress{Available: true, Enabled: true, Ready: true})
	e.run()
	e.started()
	before := e.peopleNow()
	if before.people == 0 || before.source != SourceOK {
		t.Fatalf("before: %+v; want people rows and the people source ok", before)
	}
	calls := e.people.callCount()

	e.people.set(nil, PeopleProgress{}) // the face index was deleted
	e.r.PeopleOff()
	var got rnCleared
	select {
	case got = <-e.cleared:
	case <-time.After(10 * time.Second):
		t.Fatalf("peopleCleared never ran; log:\n%s", e.log)
	}
	if got.people != 0 || got.source != SourceOff {
		t.Fatalf("when peopleCleared ran: %d people rows, people source %q; want 0, off", got.people, got.source)
	}
	if got.fps["2026-09-12"] == before.fps["2026-09-12"] || got.fps["2026-09-13"] != before.fps["2026-09-13"] {
		t.Fatalf("fingerprints %v → %v; want only 2026-09-12's to change", before.fps, got.fps)
	}
	e.waitLog("timeline: people cleared")
	e.quiet()
	if n := e.people.callCount(); n != calls {
		t.Fatalf("NamedPeopleByPhoto called %d more times after PeopleOff", n-calls)
	}
	if now := e.peopleNow(); now.people != 0 {
		t.Fatalf("%d people rows written after PeopleOff", now.people)
	}
}

// The face index was deleted and the node restarted before the old Runner
// got to PeopleOff: the start's refresh clears the people rows the index
// still holds and calls peopleCleared right after, once (contract §7.10;
// spec §3.4 "立刻快照").
func TestRunnerSnapshotsWhenARefreshClearsPeople(t *testing.T) {
	e := newRnEnv(t)
	e.open()
	e.fx.addPhoto("p1", e.fx.local("2026-09-12 10:00"))
	e.people.set(map[string][]string{"p1": {rnMom}}, PeopleProgress{Available: true, Enabled: true, Ready: true})
	e.buildNow()
	if got := e.peopleNow(); got.people == 0 {
		t.Fatal("the index built before the restart holds no people rows")
	}
	e.people.set(nil, PeopleProgress{}) // deleted; this process never saw it on
	e.run()
	var got rnCleared
	select {
	case got = <-e.cleared:
	case <-time.After(10 * time.Second):
		t.Fatalf("peopleCleared never ran; log:\n%s", e.log)
	}
	if got.people != 0 || got.source != SourceOff {
		t.Fatalf("when peopleCleared ran: %d people rows, people source %q; want 0, off", got.people, got.source)
	}
	e.waitLog("timeline: people cleared")
	e.started()
	e.quiet()
	select {
	case again := <-e.cleared:
		t.Fatalf("peopleCleared ran again with nothing left to clear: %+v", again)
	default:
	}
	if n := e.log.count("timeline: people cleared"); n != 1 {
		t.Fatalf("%d people cleared lines, want 1; log:\n%s", n, e.log)
	}
}

// A new home zone, seen at PhotoTick or at once through ZoneMaybeChanged,
// rebuilds the whole index in it.
func TestRunnerRebuildsInANewHomeZone(t *testing.T) {
	for _, via := range []string{"PhotoTick", "ZoneMaybeChanged"} {
		t.Run(via, func(t *testing.T) {
			e := newRnEnv(t)
			if via == "PhotoTick" {
				PhotoTick = 50 * time.Millisecond
			}
			// 23:30 in Shanghai is 00:30 of the next day in Tokyo.
			e.fx.addPhoto("p1", e.fx.local("2026-09-12 23:30"))
			e.run()
			e.started()
			if n := e.count(`SELECT count(*) FROM days WHERE day = '2026-09-12' AND photo_items = 1`); n != 1 {
				t.Fatal("no Shanghai day before the change")
			}
			e.home.Store(zoneForTest(t, "Asia/Tokyo"))
			if via == "ZoneMaybeChanged" {
				e.r.ZoneMaybeChanged()
			}
			e.waitFor("the rebuild in Tokyo", func() bool {
				return e.meta(MetaHomeZone) == "Asia/Tokyo" && e.meta(MetaState) == StateReady
			})
			if !strings.Contains(e.log.String(), "timeline: build: starting (zone)") {
				t.Fatalf("no zone rebuild in the log:\n%s", e.log)
			}
			if n := e.count(`SELECT count(*) FROM days WHERE day = '2026-09-13' AND photo_items = 1`); n != 1 || e.count(`SELECT count(*) FROM days`) != 1 {
				t.Fatalf("days after the rebuild: want only 2026-09-13 (Tokyo)")
			}
		})
	}
}

// The start runs the nightly reconcile when reconciled_at is before the
// last 04:00 in the home zone, and not when it is at or after it.
func TestRunnerReconcilesAtStartWhenTheNightIsDue(t *testing.T) {
	// The fixture clock reads 10:00 in Shanghai on 2026-10-09.
	night := time.Date(2026, 10, 9, ReconcileHour, 0, 0, 0, zoneForTest(t, "Asia/Shanghai")).Unix()
	for _, c := range []struct {
		name string
		at   int64
		due  bool
	}{{"due", night - 1, true}, {"done", night, false}} {
		t.Run(c.name, func(t *testing.T) {
			e := newRnEnv(t)
			e.open()
			e.fx.addPhoto("p1", e.fx.local("2026-09-12 10:00"))
			e.buildNow()
			if err := e.idx.SetMeta(MetaReconciledAt, strconv.FormatInt(c.at, 10)); err != nil {
				t.Fatal(err)
			}
			e.run()
			e.waitLog("timeline: reconcile: ") // the start's check of the chat marks (step 5)
			if c.due {
				e.waitFor("the nightly reconcile", func() bool {
					at, _ := strconv.ParseInt(e.meta(MetaReconciledAt), 10, 64)
					return at > night
				})
				return
			}
			e.quiet()
			if got := e.meta(MetaReconciledAt); got != strconv.FormatInt(night, 10) {
				t.Fatalf("reconciled_at = %s; the nightly reconcile ran though it was done (%d)", got, night)
			}
		})
	}
}

func TestNextReconcileIsTheNextFourOClock(t *testing.T) {
	sh, ny := zoneForTest(t, "Asia/Shanghai"), zoneForTest(t, "America/New_York")
	for _, c := range []struct {
		loc       *time.Location
		now, want time.Time
	}{
		{sh, time.Date(2026, 10, 9, 3, 59, 59, 0, sh), time.Date(2026, 10, 9, 4, 0, 0, 0, sh)},
		{sh, time.Date(2026, 10, 9, 4, 0, 0, 0, sh), time.Date(2026, 10, 10, 4, 0, 0, 0, sh)}, // strictly after
		{sh, time.Date(2026, 12, 31, 23, 30, 0, 0, sh), time.Date(2027, 1, 1, 4, 0, 0, 0, sh)},
		// New York leaves daylight saving at 02:00 on 2026-11-01, a 25-hour day.
		{ny, time.Date(2026, 10, 31, 4, 0, 0, 0, ny), time.Date(2026, 11, 1, 4, 0, 0, 0, ny)},
		{ny, time.Date(2026, 11, 1, 1, 30, 0, 0, ny), time.Date(2026, 11, 1, 4, 0, 0, 0, ny)},
	} {
		if got := NextReconcile(c.now.UTC(), c.loc); !got.Equal(c.want) {
			t.Errorf("NextReconcile(%s, %s) = %s, want %s", c.now, c.loc, got, c.want)
		}
	}
}

// Nothing the Runner logs names a person, a WeChat contact or chat, or
// message text (contract §0 markers).
func TestRunnerLogsNoNames(t *testing.T) {
	e := newRnEnv(t)
	if _, err := e.fx.users.ApplyPeopleChange(fixtureOwner, fixtureEpoch, personal.PeopleChange{Kind: "name", Summary: "起名：测试妈妈",
		Upsert: []personal.Person{{ID: rnMom, Name: "测试妈妈", Aliases: []string{"测试妈妈"}}}}); err != nil {
		t.Fatal(err)
	}
	e.fx.addPhoto("p1", e.fx.local("2026-09-12 10:00"))
	e.people.set(map[string][]string{"p1": {rnMom}}, PeopleProgress{Available: true, Enabled: true, Ready: true})
	at := e.fx.local("2026-09-12 21:00")
	e.fx.addMessages(
		wechat.Message{ChatID: "marker@chatroom", LocalID: 1, Sender: "wxid_test_marker", SentAt: at, Kind: "text", Text: "标记关键词"},
		wechat.Message{ChatID: "wxid_test_marker", LocalID: 1, Sender: "wxid_test_marker", SentAt: at, Kind: "text", Text: "标记关键词"},
	)
	e.run()
	e.started()
	e.r.WechatChanged([]wechat.Change{{ChatID: "marker@chatroom", MinAt: at.Unix(), MaxAt: at.Unix()}})
	e.waitLog("timeline: wechat: 1 chats updated in ")
	e.people.set(nil, PeopleProgress{})
	e.r.PeopleOff()
	e.waitLog("timeline: people cleared")
	out := e.log.String()
	for _, want := range []string{"timeline: build: starting (new)", "timeline: build done in ", "timeline: refresh: ", "timeline: reconcile: "} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q", want)
		}
	}
	for _, marker := range []string{"测试妈妈", "wxid_test_marker", "marker@chatroom", "标记关键词"} {
		if strings.Contains(out, marker) {
			t.Errorf("the log names %q:\n%s", marker, out)
		}
	}
}

// PeopleOff on an index where no photo had anyone still marks the people
// source off before peopleCleared (no day changes, so the refresh writes
// nothing).
func TestRunnerPeopleOffMarksTheSourceOffWithoutPeopleRows(t *testing.T) {
	e := newRnEnv(t)
	e.fx.addPhoto("p1", e.fx.local("2026-09-12 10:00"))
	e.run()
	e.started()
	e.people.set(nil, PeopleProgress{})
	e.r.PeopleOff()
	select {
	case got := <-e.cleared:
		if got.source != SourceOff {
			t.Fatalf("people source when peopleCleared ran = %q, want off", got.source)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("peopleCleared never ran; log:\n%s", e.log)
	}
}

// The Runner is the store's change hook: a stored message reaches the
// index WechatDebounce later.
func TestRunnerFollowsTheStoreHook(t *testing.T) {
	e := newRnEnv(t)
	pal := "wxid_test_pal"
	e.fx.addMessage(pal, 1, pal, e.fx.local("2026-09-12 09:00"), "text")
	e.run()
	e.started()
	e.fx.addMessage(pal, 2, pal, e.fx.local("2026-09-14 09:00"), "text")
	e.waitLog("timeline: wechat: 1 chats updated in ")
	if n := e.count(`SELECT count(*) FROM chat_days WHERE chat_id = ?`, pal); n != 2 {
		t.Fatalf("chat_days rows = %d, want 2", n)
	}
}

// The index is ready from an earlier run while WeChat is still starting:
// once the store is up, the start's WeChat check runs for it (here the
// reconcile brings in the chats the index lacks).
func TestRunnerChecksAStoreThatComesUpLater(t *testing.T) {
	e := newRnEnv(t)
	e.open()
	e.wx.Store(&WechatState{On: true}) // the earlier run had no WeChat
	e.buildNow()
	pal := "wxid_test_pal"
	e.fx.addMessage(pal, 1, pal, e.fx.local("2026-09-12 09:00"), "text")
	e.wx.Store(&WechatState{On: true, Starting: true})
	e.run()
	e.waitLog("timeline: reconcile: 0 chats recomputed in ")
	e.wx.Store(&WechatState{On: true, Store: e.fx.wc})
	e.waitLog("timeline: reconcile: 1 chats recomputed in ")
	if n := e.count(`SELECT count(*) FROM chat_days WHERE chat_id = ?`, pal); n != 1 {
		t.Fatalf("chat_days rows = %d, want 1", n)
	}
}

// The store comes up while the start's checks run: after WechatDue read the
// state (no store yet), here while the nightly reconcile writes the sources
// rows. The next WechatPoll runs step 5 for it; PhotoTick (an hour here)
// does not have to.
func TestRunnerChecksAStoreThatComesUpDuringTheStartChecks(t *testing.T) {
	e := newRnEnv(t)
	e.open()
	e.wx.Store(&WechatState{On: true}) // the earlier run had no WeChat
	e.buildNow()
	pal := "wxid_test_pal"
	e.fx.addMessage(pal, 1, pal, e.fx.local("2026-09-12 09:00"), "text")
	e.wx.Store(&WechatState{On: true, Starting: true})
	// The second "0 chats" line is the nightly reconcile's ReconcileWechat;
	// its RefreshSources reads the people progress next, on the Runner's
	// goroutine, before the start plan ends.
	e.c.People = &rnSwapPeople{rnPeople: e.people,
		when: func() bool { return e.log.count("timeline: reconcile: 0 chats recomputed in ") == 2 },
		swap: func() { e.wx.Store(&WechatState{On: true, Store: e.fx.wc}) }}
	e.run()
	e.waitLog("timeline: reconcile: 1 chats recomputed in ")
	if n := e.count(`SELECT count(*) FROM chat_days WHERE chat_id = ?`, pal); n != 1 {
		t.Fatalf("chat_days rows = %d, want 1", n)
	}
}

// rnSwapPeople is rnPeople that runs swap once, on the Runner's goroutine,
// at the first PeopleProgress call for which when holds.
type rnSwapPeople struct {
	*rnPeople
	when func() bool
	swap func()
	done atomic.Bool
}

func (p *rnSwapPeople) PeopleProgress() PeopleProgress {
	if !p.done.Load() && p.when() {
		p.done.Store(true)
		p.swap()
	}
	return p.rnPeople.PeopleProgress()
}

// When the store learns the self wxid, the next PhotoTick rebuilds the
// WeChat side (ResetWechat), so "你发" is counted.
func TestRunnerRebuildsWechatWhenTheSelfWxidIsKnown(t *testing.T) {
	e := newRnEnv(t)
	PhotoTick = 50 * time.Millisecond
	pal, self := "wxid_test_pal", "wxid_test_self"
	e.fx.addMessage(pal, 1, pal, e.fx.local("2026-09-12 09:00"), "text")
	e.fx.addMessage(pal, 2, self, e.fx.local("2026-09-12 09:01"), "text")
	e.run()
	e.started()
	if n := e.count(`SELECT count(*) FROM chat_days WHERE mine IS NULL`); n != 1 {
		t.Fatal("mine is known before the self wxid")
	}
	if err := e.fx.wc.SetSelf("wxid_test_self_8c1d"); err != nil {
		t.Fatal(err)
	}
	e.waitLog("timeline: build: starting (self)")
	e.waitFor("the WeChat rebuild", func() bool {
		return e.meta(MetaState) == StateReady && e.count(`SELECT count(*) FROM chat_days WHERE mine = 1`) == 1
	})
}

// A home-zone change while the first build waits for WeChat resets it as a
// zone rebuild, with its own "starting" line.
func TestRunnerZoneChangeWhileTheBuildWaits(t *testing.T) {
	e := newRnEnv(t)
	e.wx.Store(&WechatState{On: true, Starting: true})
	e.run()
	e.waitLog("timeline: build: starting (new)")
	e.home.Store(zoneForTest(t, "Asia/Tokyo"))
	e.r.ZoneMaybeChanged()
	e.waitLog("timeline: build: starting (zone)")
	if z, r, s := e.meta(MetaHomeZone), e.meta(MetaRebuildReason), e.meta(MetaState); z != "Asia/Tokyo" || r != ReasonZone || s != StateBuilding {
		t.Fatalf("home_zone %q, rebuild_reason %q, state %q; want Asia/Tokyo, zone, building", z, r, s)
	}
}

// A restart into WeChat off (sync switched off, or its start failed) with
// 人物识别 grouping: the start's refresh changes no day, yet both sources
// rows follow at once (contract §7.9), and a later change of the people
// progress shows at the next refresh.
func TestRunnerStartBringsTheSourceRowsUpToDate(t *testing.T) {
	e := newRnEnv(t)
	e.open()
	e.fx.addPhoto("p1", e.fx.local("2026-09-12 10:00"))
	pal := "wxid_test_pal"
	e.fx.addMessage(pal, 1, pal, e.fx.local("2026-09-12 09:00"), "text")
	e.buildNow()
	if err := e.idx.SetMeta(MetaReconciledAt, strconv.FormatInt(e.fx.now().Unix(), 10)); err != nil {
		t.Fatal(err)
	}
	wxOK := e.source(SourceWechat)
	if wxOK.State != SourceOK {
		t.Fatalf("wechat row after the earlier run = %+v, want ok", wxOK)
	}
	e.wx.Store(&WechatState{})
	e.people.set(nil, PeopleProgress{Available: true, Enabled: true, Done: 1, Total: 10})
	e.run()
	e.waitLog("timeline: reconcile: 0 chats recomputed in ") // step 5, after the start's refresh
	off := wxOK
	off.State = SourceOff
	if r := e.source(SourceWechat); r != off {
		t.Errorf("wechat row after a restart with WeChat off = %+v, want %+v", r, off)
	}
	if r := e.source(SourcePeople); r.State != SourceOK || r.Note != "人物识别进行中（1/10）" {
		t.Errorf("people row while grouping = %+v", r)
	}
	if e.log.count("timeline: refresh: 0 days changed in ") != 1 {
		t.Fatalf("the start's refresh changed days; log:\n%s", e.log)
	}
	e.people.set(nil, PeopleProgress{})
	e.quiet()
	if r := e.source(SourcePeople); r.State != SourceOff || r.Note != "人物识别已关闭" {
		t.Errorf("people row after 人物识别 turned off = %+v", r)
	}
}

// While WeChat is still starting, the wechat row keeps what the earlier
// run stored; when the start fails, the row turns off at the next
// WechatPoll, not at the next photo refresh (PhotoTick is an hour here).
func TestRunnerTurnsTheWechatRowOffWhenItsStartFails(t *testing.T) {
	e := newRnEnv(t)
	e.open()
	pal := "wxid_test_pal"
	e.fx.addMessage(pal, 1, pal, e.fx.local("2026-09-12 09:00"), "text")
	e.buildNow()
	if err := e.idx.SetMeta(MetaReconciledAt, strconv.FormatInt(e.fx.now().Unix(), 10)); err != nil {
		t.Fatal(err)
	}
	wxOK := e.source(SourceWechat)
	e.wx.Store(&WechatState{On: true, Starting: true})
	e.run()
	e.waitLog("timeline: reconcile: 0 chats recomputed in ")
	if r := e.source(SourceWechat); r != wxOK {
		t.Errorf("wechat row while starting = %+v, want the stored %+v", r, wxOK)
	}
	e.wx.Store(&WechatState{On: true})
	off := wxOK
	off.State = SourceOff
	e.waitFor("the wechat row to turn off", func() bool { return e.source(SourceWechat) == off })
}
