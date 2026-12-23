package timeline

import (
	"context"
	"errors"
	"log"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/wechat"
)

// Vars so tests can shorten them (as faces_local.go's faceRestoreTick). A
// Runner reads them once, in NewRunner.
var (
	PhotoDebounce  = 30 * time.Second
	PhotoTick      = 15 * time.Minute
	WechatDebounce = 10 * time.Second
	WechatPoll     = time.Minute // while WeChat is on but its store is not up yet
	RetryAfter     = time.Hour   // after a failed build
)

// ReconcileHour is when the nightly reconcile runs: 04:00 in the home zone.
const ReconcileHour = 4

// What the Runner's one timer waits for.
const (
	waitNothing = iota
	waitBuild   // WeChat is starting: try the build again (WechatPoll)
	waitStart   // a build failed: run the whole start again (RetryAfter)
	waitWechat  // ready, WeChat is starting: run step 5 once its store is up (WechatPoll)
)

// Runner owns the Builder: it decides what to build and when (contract
// §7.10). Every Builder call happens on Run's goroutine; the other methods
// only signal it and never block.
type Runner struct {
	b             *Builder
	c             Config
	peopleCleared func()

	photoDebounce, photoTick, wechatDebounce, wechatPoll, retryAfter time.Duration

	photoKick, wechatKick, peopleKick, zoneKick chan struct{} // each holds at most one signal

	mu      sync.Mutex
	pending map[string]wechat.Change // WechatChanged, merged per chat, not yet taken by Run

	// Only Run's goroutine touches the fields below.
	held        map[string]wechat.Change // changes taken while the index was building
	hooked      *wechat.Store            // the store whose change hook is r.WechatChanged
	checked     *wechat.Store            // the store step 5 last ran with (nil: without one)
	building    bool                     // this build's "starting" line is logged
	corruptDone bool                     // the start has reset the index Open moved aside
	nightlyHeld bool                     // the nightly reconcile came due while building
	timer       *time.Timer              // the one wait of waiting
	waiting     int                      // what timer waits for (wait*)
}

// NewRunner: peopleCleared runs after PeopleOff cleared the people rows and
// refreshed the photo side, and after any refresh that cleared them itself
// (package main passes snapshot.Soon); nil = none.
// The caller then sets c.Kick = r.ZoneMaybeChanged before NewService(c).
func NewRunner(b *Builder, c Config, peopleCleared func()) *Runner {
	return &Runner{b: b, c: c, peopleCleared: peopleCleared,
		photoDebounce: PhotoDebounce, photoTick: PhotoTick, wechatDebounce: WechatDebounce,
		wechatPoll: WechatPoll, retryAfter: RetryAfter,
		photoKick: make(chan struct{}, 1), wechatKick: make(chan struct{}, 1),
		peopleKick: make(chan struct{}, 1), zoneKick: make(chan struct{}, 1)}
}

// PhotosChanged asks for a photo-side refresh after PhotoDebounce of quiet.
// Non-blocking.
func (r *Runner) PhotosChanged() { nudge(r.photoKick) }

// WechatChanged merges changes per chat (the earliest MinAt, the latest
// MaxAt) and applies them after WechatDebounce of quiet; while the index is
// building they wait for the build. It is the WeChat store's change hook.
// Non-blocking.
func (r *Runner) WechatChanged(changes []wechat.Change) {
	if len(changes) == 0 {
		return
	}
	r.mu.Lock()
	if r.pending == nil {
		r.pending = map[string]wechat.Change{}
	}
	for _, ch := range changes {
		mergeChange(r.pending, ch)
	}
	r.mu.Unlock()
	nudge(r.wechatKick)
}

// PeopleOff clears the people rows at once (人物识别 was turned off by
// deleting the face index). Non-blocking.
func (r *Runner) PeopleOff() { nudge(r.peopleKick) }

// ZoneMaybeChanged runs the home-zone check now. Non-blocking.
func (r *Runner) ZoneMaybeChanged() { nudge(r.zoneKick) }

// NextReconcile is the first ReconcileHour:00 in loc strictly after t.
func NextReconcile(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	next := time.Date(l.Year(), l.Month(), l.Day(), ReconcileHour, 0, 0, 0, loc)
	if !next.After(t) {
		next = time.Date(l.Year(), l.Month(), l.Day()+1, ReconcileHour, 0, 0, 0, loc)
	}
	return next
}

// Run blocks until ctx ends: the start plan, then every event, one at a
// time (contract §7.10).
func (r *Runner) Run(ctx context.Context) {
	r.timer = stoppedTimer()
	photoQuiet, wechatQuiet := stoppedTimer(), stoppedTimer()
	tick := time.NewTicker(r.photoTick)
	nightly := time.NewTimer(r.untilReconcile())
	defer func() {
		r.timer.Stop()
		photoQuiet.Stop()
		wechatQuiet.Stop()
		tick.Stop()
		nightly.Stop()
	}()
	r.start(ctx, true)
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-r.photoKick:
			photoQuiet.Reset(r.photoDebounce)
		case <-photoQuiet.C:
			r.refresh(ctx, false)
		case <-r.wechatKick:
			wechatQuiet.Reset(r.wechatDebounce)
		case <-wechatQuiet.C:
			r.takeChanges(ctx)
		case <-r.peopleKick:
			r.peopleOff(ctx)
		case <-r.zoneKick:
			r.zoneCheck(ctx)
		case <-tick.C:
			r.tick(ctx)
		case <-r.timer.C:
			r.wake(ctx)
		case <-nightly.C:
			r.nightly(ctx)
			nightly.Reset(r.untilReconcile())
		}
	}
}

// start is the start plan (contract §7.10 steps 1–6). After a reset made on
// the way (the zone check), full is false and it begins at step 3.
func (r *Runner) start(ctx context.Context, full bool) {
	r.wait(waitNothing, 0)
	if full {
		if err := r.resetOnStart(); err != nil { // step 1
			r.buildFailed(err)
			return
		}
	}
	r.hookStore() // step 2
	meta, err := r.c.Index.MetaAll()
	if err != nil {
		r.buildFailed(err)
		return
	}
	// Step 3: the home is recomputed for a build and for a due nightly reconcile.
	r.refresh(ctx, meta[MetaState] != StateReady || reconcileDue(meta, r.c.nowTime(), r.c.homeZone()))
	r.settle(ctx) // steps 4–6
}

// resetOnStart is step 1: a full reset when Open moved an unreadable file
// aside, or the index was written under another schema, is new, was cut by
// other rules or in another home zone.
func (r *Runner) resetOnStart() error {
	meta, err := r.c.Index.MetaAll()
	if err != nil {
		return err
	}
	var reason string
	switch {
	case r.c.Index.Recovered() && !r.corruptDone:
		reason = ReasonCorrupt
	case meta[MetaSchema] != "" && meta[MetaSchema] != SchemaVersion:
		reason = ReasonSchema
	case meta[MetaState] == "":
		reason = ReasonNew
	case meta[MetaRules] != RulesVersion:
		reason = ReasonRules
	case meta[MetaHomeZone] != r.c.homeZone().String():
		reason = ReasonZone
	default:
		return nil
	}
	if err := r.reset(reason); err != nil {
		return err
	}
	r.corruptDone = true
	return nil
}

// reset starts a new build: ResetWechat for self and backfill, FullReset for
// every other reason (contract D7).
func (r *Runner) reset(reason string) error {
	var err error
	if reason == ReasonSelf || reason == ReasonBackfill {
		err = r.b.ResetWechat(reason)
	} else {
		err = r.b.FullReset(reason)
	}
	if err == nil {
		r.building = false // the next build attempt logs "starting"
	}
	return err
}

// settle is steps 4–6: the WeChat build while the index is building; once
// it is ready, the WeChat checks (the rebuild WechatDue asks for, else the
// reconcile of chat marks) and a nightly reconcile that is due. A build that
// waits or fails leaves the rest to the timer.
func (r *Runner) settle(ctx context.Context) {
	for ctx.Err() == nil {
		state, err := r.c.Index.Meta(MetaState)
		if err != nil {
			r.buildFailed(err)
			return
		}
		if state != StateReady {
			if !r.build(ctx) {
				return
			}
			continue
		}
		if reason := r.wechatDue(); reason != "" {
			if err := r.reset(reason); err != nil {
				r.buildFailed(err)
				return
			}
			continue
		}
		r.reconcileWechat(ctx)
		if meta, err := r.c.Index.MetaAll(); err == nil && (r.nightlyHeld || reconcileDue(meta, r.c.nowTime(), r.c.homeZone())) {
			r.reconcile(ctx)
		}
		r.pollWechat()
		return
	}
}

// build is one BuildWechat attempt (step 4) and reports whether the index is
// ready now. WeChat still starting: tried again after WechatPoll. Any other
// error: the build error is set and the whole start runs again after
// RetryAfter. Success clears the build error and applies the changes held
// meanwhile.
func (r *Runner) build(ctx context.Context) bool {
	if !r.building {
		reason, err := r.c.Index.Meta(MetaRebuildReason)
		if err != nil {
			r.buildFailed(err)
			return false
		}
		log.Printf("timeline: build: starting (%s)", reason)
		r.building = true
	}
	r.hookStore()
	began := time.Now()
	err := r.b.BuildWechat(ctx, nil)
	switch {
	case ctx.Err() != nil:
		return false
	case errors.Is(err, ErrWechatNotReady):
		r.wait(waitBuild, r.wechatPoll)
		return false
	case err != nil:
		r.buildFailed(err)
		return false
	}
	took := time.Since(began)
	r.building = false
	r.c.Index.SetError("")
	days, trips, segments := r.counts()
	log.Printf("timeline: build done in %s (%d days, %d trips, %d segments)", logDuration(took), days, trips, segments)
	if len(r.held) > 0 {
		held := sortedChanges(r.held)
		r.held = nil
		r.apply(ctx, held)
	}
	return true
}

// buildFailed records a build error for the status (at most 80 runes), logs
// it, and runs the whole start again after RetryAfter.
func (r *Runner) buildFailed(err error) {
	r.c.Index.SetError(clipRunes(err.Error(), maxErrorRunes))
	log.Printf("timeline: build: %v", err)
	r.wait(waitStart, r.retryAfter)
}

// counts is what the "build done" line reports.
func (r *Runner) counts() (days, trips, segments int) {
	_ = r.c.Index.DB().QueryRow(`SELECT (SELECT count(*) FROM days), (SELECT count(*) FROM trips),
		(SELECT count(*) FROM segments)`).Scan(&days, &trips, &segments)
	return days, trips, segments
}

// wait arms the one timer for what; waitNothing stops it.
func (r *Runner) wait(what int, d time.Duration) {
	r.timer.Stop()
	r.waiting = what
	if what != waitNothing {
		r.timer.Reset(d)
	}
}

// wake is the timer: a build attempt, the whole start again, or step 5 for a
// WeChat store that has come up (the sources rows, when its start failed).
func (r *Runner) wake(ctx context.Context) {
	what := r.waiting
	r.waiting = waitNothing
	switch what {
	case waitStart:
		r.start(ctx, true)
	case waitBuild:
		r.settle(ctx)
	case waitWechat:
		r.hookStore()
		st := r.c.wechatState()
		if st.Store != nil && st.Store != r.checked && r.ready() {
			r.settle(ctx)
			return
		}
		if st.Store == nil && !st.Starting {
			// The start failed: the wechat row, kept while starting, turns
			// off now rather than at the next photo refresh (§7.9).
			if err := r.b.RefreshSources(); err != nil {
				log.Printf("timeline: wechat: %v", err)
			}
		}
		r.pollWechat()
	}
}

// pollWechat waits WechatPoll while step 5 has not run with the store
// WeChat has now: the store is still starting (step 5 ran without one), or
// it came up after wechatDue read the state, while the reconciles ran.
func (r *Runner) pollWechat() {
	st := r.c.wechatState()
	if (st.Store == nil && st.On && st.Starting) || (st.Store != nil && st.Store != r.checked) {
		r.wait(waitWechat, r.wechatPoll)
	}
}

// hookStore points the WeChat store's change hook here, once per store
// (step 2).
func (r *Runner) hookStore() {
	if st := r.c.wechatState(); st.Store != nil && st.Store != r.hooked {
		st.Store.SetOnChanged(r.WechatChanged)
		r.hooked = st.Store
	}
}

// wechatDue is WechatDue, remembering the store step 5 ran with; "" on an
// error (logged).
func (r *Runner) wechatDue() string {
	r.checked = r.c.wechatState().Store
	reason, err := r.b.WechatDue()
	if err != nil {
		log.Printf("timeline: wechat: %v", err)
		return ""
	}
	return reason
}

// reconcileWechat is ReconcileWechat and its log line.
func (r *Runner) reconcileWechat(ctx context.Context) {
	began := time.Now()
	n, err := r.b.ReconcileWechat(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("timeline: reconcile: %v", err)
		}
		return
	}
	log.Printf("timeline: reconcile: %d chats recomputed in %s", n, logDuration(time.Since(began)))
}

// ready: meta state is ready.
func (r *Runner) ready() bool {
	state, err := r.c.Index.Meta(MetaState)
	return err == nil && state == StateReady
}

// refresh is a photo-side refresh and the WeChat windows it found: applied
// when the index is ready, held while it is building. A failed refresh is
// logged and tried again at the next PhotosChanged or PhotoTick. A refresh
// that cleared the people rows itself (people turned unavailable without a
// PeopleOff here, as across a restart after a face-index delete) hands the
// index to peopleCleared at once, failed or not (contract §7.10).
func (r *Runner) refresh(ctx context.Context, rehome bool) {
	began := time.Now()
	rep, err := r.b.RefreshPhotos(ctx, rehome)
	if rep.PeopleCleared {
		r.snapshotCleared()
	}
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("timeline: refresh: %v", err)
		}
		return
	}
	log.Printf("timeline: refresh: %d days changed in %s", rep.ChangedDays, logDuration(time.Since(began)))
	if len(rep.Windows) == 0 {
		return
	}
	if r.ready() {
		r.apply(ctx, rep.Windows)
		return
	}
	r.hold(rep.Windows)
}

// takeChanges runs WechatDebounce after the last WechatChanged.
func (r *Runner) takeChanges(ctx context.Context) {
	r.mu.Lock()
	got := sortedChanges(r.pending)
	r.pending = nil
	r.mu.Unlock()
	if len(got) == 0 {
		return
	}
	if !r.ready() {
		r.hold(got)
		return
	}
	r.apply(ctx, got)
}

// hold keeps changes for the end of the build.
func (r *Runner) hold(changes []wechat.Change) {
	if r.held == nil {
		r.held = map[string]wechat.Change{}
	}
	for _, ch := range changes {
		mergeChange(r.held, ch)
	}
}

// apply is ApplyWechatChanges and its log line.
func (r *Runner) apply(ctx context.Context, changes []wechat.Change) {
	began := time.Now()
	if err := r.b.ApplyWechatChanges(ctx, changes); err != nil {
		if ctx.Err() == nil {
			log.Printf("timeline: wechat: %v", err)
		}
		return
	}
	log.Printf("timeline: wechat: %d chats updated in %s", len(changes), logDuration(time.Since(began)))
}

// peopleOff clears the people rows, refreshes the photo side (no people now,
// so the days that had them get new fingerprints), rewrites the sources
// rows (people off even when no day changed), then hands the index to
// peopleCleared, the snapshot (spec §3.4 "立刻清空 … 照片侧刷新一次，并立刻快照").
// The refresh finds no people row left, so it does not snapshot itself.
func (r *Runner) peopleOff(ctx context.Context) {
	if err := r.b.ClearPeople(); err != nil {
		log.Printf("timeline: refresh: %v", err)
		return
	}
	r.refresh(ctx, false)
	if err := r.b.RefreshSources(); err != nil {
		log.Printf("timeline: refresh: %v", err)
	}
	r.snapshotCleared()
}

// snapshotCleared hands an index without people rows to peopleCleared (the
// snapshot) and logs it.
func (r *Runner) snapshotCleared() {
	if r.peopleCleared != nil {
		r.peopleCleared()
	}
	log.Printf("timeline: people cleared")
}

// zoneCheck compares the home zone with the one the index was built in; a
// change resets the index and runs the start from step 3. It reports
// whether it reset. An index the start has not reset yet (no state) is left
// to the start.
func (r *Runner) zoneCheck(ctx context.Context) bool {
	meta, err := r.c.Index.MetaAll()
	if err != nil || meta[MetaState] == "" || meta[MetaHomeZone] == r.c.homeZone().String() {
		return false
	}
	if err := r.reset(ReasonZone); err != nil {
		r.buildFailed(err)
		return true
	}
	r.start(ctx, false)
	return true
}

// tick is PhotoTick: the zone check; then, when the index is ready, step 5
// for a WeChat store that has come up, or the rebuild WechatDue asks for;
// then a photo refresh.
func (r *Runner) tick(ctx context.Context) {
	if r.zoneCheck(ctx) {
		return
	}
	r.hookStore()
	if r.ready() {
		if st := r.c.wechatState(); st.Store != nil && st.Store != r.checked {
			r.settle(ctx)
		} else if reason := r.wechatDue(); reason != "" {
			if err := r.reset(reason); err != nil {
				r.buildFailed(err)
			} else {
				r.settle(ctx)
			}
		}
	}
	r.refresh(ctx, false)
}

// nightly is the ReconcileHour timer. While the index is building the
// reconcile waits for the build.
func (r *Runner) nightly(ctx context.Context) {
	if !r.ready() {
		r.nightlyHeld = true
		return
	}
	r.reconcile(ctx)
}

// reconcile is the nightly reconcile: the photo side with the home
// recomputed, every chat against its mark, the sources rows, then meta
// reconciled_at.
func (r *Runner) reconcile(ctx context.Context) {
	r.nightlyHeld = false
	r.refresh(ctx, true)
	r.reconcileWechat(ctx)
	if err := r.b.RefreshSources(); err != nil {
		log.Printf("timeline: reconcile: %v", err)
	}
	if ctx.Err() != nil {
		return
	}
	if err := r.c.Index.SetMeta(MetaReconciledAt, strconv.FormatInt(r.c.nowTime().Unix(), 10)); err != nil {
		log.Printf("timeline: reconcile: %v", err)
	}
}

// untilReconcile is how long until the next ReconcileHour:00.
func (r *Runner) untilReconcile() time.Duration {
	now := r.c.nowTime()
	return NextReconcile(now, r.c.homeZone()).Sub(now)
}

// reconcileDue: meta reconciled_at (unset: never) is before the latest
// ReconcileHour:00 in loc at or before now.
func reconcileDue(meta map[string]string, now time.Time, loc *time.Location) bool {
	at, _ := strconv.ParseInt(meta[MetaReconciledAt], 10, 64)
	return at < NextReconcile(now, loc).AddDate(0, 0, -1).Unix()
}

// nudge sends one signal without blocking; one already pending is enough.
func nudge(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// mergeChange adds ch to into: one Change per chat, the earliest MinAt and
// the latest MaxAt.
func mergeChange(into map[string]wechat.Change, ch wechat.Change) {
	if old, ok := into[ch.ChatID]; ok {
		ch.MinAt, ch.MaxAt = min(old.MinAt, ch.MinAt), max(old.MaxAt, ch.MaxAt)
	}
	into[ch.ChatID] = ch
}

// sortedChanges is the changes of m by ChatID.
func sortedChanges(m map[string]wechat.Change) []wechat.Change {
	out := make([]wechat.Change, 0, len(m))
	for _, ch := range m {
		out = append(out, ch)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ChatID < out[j].ChatID })
	return out
}

// stoppedTimer is a timer that waits for a Reset.
func stoppedTimer() *time.Timer {
	t := time.NewTimer(time.Hour)
	t.Stop()
	return t
}

// logDuration is a duration as the log lines write it, to the millisecond.
func logDuration(d time.Duration) time.Duration { return d.Round(time.Millisecond) }
