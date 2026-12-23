package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

type janitorFixture struct {
	t     *testing.T
	db    *database.DB
	store *storage.Storage
	dir   string
	now   time.Time
}

// newJanitorFixture is a real node: a real database and a real data folder
// with originals/ and an (empty) .uploads.
func newJanitorFixture(t *testing.T) *janitorFixture {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, err := store.StagingDir()
	if err != nil {
		t.Fatal(err)
	}
	return &janitorFixture{t: t, db: db, store: store, dir: dir, now: time.Now()}
}

// photo writes a photo session as ResumableInit does, with part bytes
// received (part < 0: no .part yet), both files last touched idle ago.
func (f *janitorFixture) photo(device, checksum string, part int, idle time.Duration) string {
	f.t.Helper()
	id := resumableUploadID(device, checksum)
	raw, _ := json.Marshal(resumableMeta{Checksum: checksum, Size: 1000, Filename: "a.mov", DeviceID: device})
	f.session(id, raw, part, idle)
	return id
}

// recording writes a recording session as RecordingHandler.UploadInit does.
func (f *janitorFixture) recording(device, checksum string, part int, idle time.Duration) string {
	f.t.Helper()
	id := resumableUploadID(device, "recording\x00"+checksum)
	raw, _ := json.Marshal(recordingUploadMeta{Kind: recordingUploadKind, Checksum: checksum, Size: 1000,
		RecordedAt: "2026-09-24T06:30:00Z", DeviceID: device})
	f.session(id, raw, part, idle)
	return id
}

func (f *janitorFixture) session(id string, meta []byte, part int, idle time.Duration) {
	f.t.Helper()
	f.write(id+".json", meta, idle)
	if part >= 0 {
		f.write(id+".part", make([]byte, part), idle)
	}
}

func (f *janitorFixture) write(name string, data []byte, idle time.Duration) {
	f.t.Helper()
	p := filepath.Join(f.dir, name)
	if err := os.WriteFile(p, data, 0644); err != nil {
		f.t.Fatal(err)
	}
	f.touch(name, idle)
}

func (f *janitorFixture) touch(name string, idle time.Duration) {
	f.t.Helper()
	at := f.now.Add(-idle)
	if err := os.Chtimes(filepath.Join(f.dir, name), at, at); err != nil {
		f.t.Fatal(err)
	}
}

func (f *janitorFixture) storePhoto(device, checksum string) {
	f.t.Helper()
	if err := f.db.CreatePhoto(&model.Photo{ID: uuid.NewString(), Filename: "a.mov", MimeType: "video/quicktime",
		Size: 1000, Checksum: checksum, DeviceID: device}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *janitorFixture) storeRecording(device, checksum string) {
	f.t.Helper()
	if err := f.db.CreateRecording(&model.Recording{ID: uuid.NewString(), Title: "会议", RelPath: "x.m4a",
		Size: 1000, RecordedAt: f.now, Checksum: checksum, DeviceID: device}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *janitorFixture) names() []string {
	f.t.Helper()
	es, err := os.ReadDir(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	out := []string{}
	for _, e := range es {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func (f *janitorFixture) sweeper() stagingSweep {
	return newStagingSweep(f.db, f.store, f.now)
}

func (f *janitorFixture) sweep() stagingResult { return f.sweeper().run() }

func sessionFiles(ids ...string) []string {
	var out []string
	for _, id := range ids {
		out = append(out, id+".json", id+".part")
	}
	sort.Strings(out)
	return out
}

func sameNames(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	w := append([]string(nil), want...)
	sort.Strings(w)
	for i := range got {
		if got[i] != w[i] {
			return false
		}
	}
	return true
}

// Rule A: a session idle past the grace whose bytes are already in the
// library, under any device id (the phone's id changed and it finished the
// file under the new one), is removed. Photos are looked up among photos and
// recordings among recordings.
func TestStagingJanitorDropsSessionsAlreadyStoredOnAnyDevice(t *testing.T) {
	f := newJanitorFixture(t)
	f.storePhoto("new-phone", "photo-sum")
	f.storeRecording("new-phone", "rec-sum")
	f.storeRecording("new-phone", "only-a-recording")
	photo := f.photo("old-phone", "photo-sum", 40, 2*time.Hour)
	rec := f.recording("old-phone", "rec-sum", -1, 2*time.Hour)
	wrongTable := f.photo("old-phone", "only-a-recording", 40, 2*time.Hour)
	unrelated := f.photo("phone", "not-stored", 40, 2*time.Hour)
	var want int64
	for _, name := range []string{photo + ".json", photo + ".part", rec + ".json"} {
		fi, err := os.Stat(filepath.Join(f.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		want += fi.Size()
	}

	res := f.sweep()
	if res.Stored != 2 || res.Stale != 0 || res.Kept[stagingKeepFresh] != 2 || res.Errors != 0 {
		t.Fatalf("result = %+v", res)
	}
	if got := f.names(); !sameNames(got, sessionFiles(wrongTable, unrelated)) {
		t.Fatalf("left %v", got)
	}
	if res.Freed != want {
		t.Fatalf("freed = %d, want %d", res.Freed, want)
	}
	if len(res.Dropped) != 0 {
		t.Fatalf("already-stored sessions reported as unfinished: %+v", res.Dropped)
	}
}

// Rule A waits out a grace period, so a request between two chunks of a
// file that another device already sent is not cut off.
func TestStagingJanitorKeepsAStoredSessionWithinTheGrace(t *testing.T) {
	f := newJanitorFixture(t)
	f.storePhoto("phone", "sum")
	f.photo("phone", "sum", 40, 50*time.Minute)
	res := f.sweep()
	if res.Stored != 0 || res.Kept[stagingKeepFresh] != 1 || len(f.names()) != 2 {
		t.Fatalf("result = %+v, left %v", res, f.names())
	}
}

// Rule B: a session no phone has touched for 30 days is dropped, stored or
// not; one just under that is kept. Activity is the newer of .part and .json.
func TestStagingJanitorDropsStaleSessionsAndKeepsRecentOnes(t *testing.T) {
	f := newJanitorFixture(t)
	stale := f.photo("phone", "old", 30, stagingStaleAfter+time.Hour)
	recent := f.photo("phone", "new", 30, stagingStaleAfter-time.Hour)
	chunkJustArrived := f.photo("phone", "slow", 30, stagingStaleAfter+time.Hour)
	f.touch(chunkJustArrived+".part", time.Minute)
	reInited := f.photo("phone", "reinit", 30, stagingStaleAfter+time.Hour)
	f.touch(reInited+".json", time.Minute)
	noMeta := resumableUploadID("phone", "lost-meta")
	f.write(noMeta+".part", make([]byte, 7), stagingStaleAfter+time.Hour)

	res := f.sweep()
	if res.Stale != 2 || res.Stored != 0 || res.Kept[stagingKeepFresh] != 3 {
		t.Fatalf("result = %+v", res)
	}
	if got := f.names(); !sameNames(got, sessionFiles(recent, chunkJustArrived, reInited)) {
		t.Fatalf("left %v", got)
	}
	sort.Slice(res.Dropped, func(i, j int) bool { return res.Dropped[i].Received > res.Dropped[j].Received })
	if len(res.Dropped) != 2 || res.Dropped[0].ID != stale || res.Dropped[0].Received != 30 ||
		res.Dropped[0].Size != 1000 || res.Dropped[0].Idle < stagingStaleAfter ||
		res.Dropped[1].ID != noMeta || res.Dropped[1].Received != 7 || res.Dropped[1].Size != 0 {
		t.Fatalf("dropped = %+v", res.Dropped)
	}
}

// A session whose lock is held has a request running right now (an init, a
// chunk being streamed, or a complete): it is left alone, and the next pass
// deals with it.
func TestStagingJanitorSkipsASessionWhoseLockIsHeld(t *testing.T) {
	f := newJanitorFixture(t)
	id := f.photo("phone", "busy", 30, stagingStaleAfter+time.Hour)
	mu := resumableLock(id)
	mu.Lock()
	res := f.sweep()
	mu.Unlock()
	if res.Kept[stagingKeepActive] != 1 || res.Stale != 0 || len(f.names()) != 2 {
		t.Fatalf("result = %+v, left %v", res, f.names())
	}
	if res := f.sweep(); res.Stale != 1 || len(f.names()) != 0 {
		t.Fatalf("next pass = %+v, left %v", res, f.names())
	}
	if resumableLock(id) != mu {
		t.Fatal("the janitor replaced the session lock")
	}
}

// Unplugged: with no originals/ folder (or storage unavailable since
// startup) the pass is skipped and touches nothing. A missing .uploads is
// never created.
func TestStagingJanitorDoesNothingWithoutTheDrive(t *testing.T) {
	f := newJanitorFixture(t)
	f.photo("phone", "old", 30, stagingStaleAfter+time.Hour)
	if err := os.Remove(f.store.OriginalsDir()); err != nil {
		t.Fatal(err)
	}
	if res := f.sweep(); !res.Skipped || res.Stale != 0 || len(f.names()) != 2 {
		t.Fatalf("drive gone: result = %+v, left %v", res, f.names())
	}

	blocker := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	gone, _ := storage.New(filepath.Join(blocker, "data"))
	if gone.Available() {
		t.Fatal("storage under a file should be unavailable")
	}
	if res := newStagingSweep(f.db, gone, f.now).run(); !res.Skipped {
		t.Fatalf("unavailable storage: result = %+v", res)
	}

	fresh, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	res := newStagingSweep(f.db, fresh, f.now).run()
	if _, err := os.Lstat(fresh.StagingPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the janitor created %s (err = %v)", fresh.StagingPath(), err)
	}
	if res.Skipped || res.Errors != 0 || res.Aborted {
		t.Fatalf("no staging folder: result = %+v", res)
	}
}

// If the drive goes away during a pass, the pass stops at the first failed
// removal and the rest is left for a later pass.
func TestStagingJanitorStopsWhenTheDriveGoesAwayMidPass(t *testing.T) {
	f := newJanitorFixture(t)
	for _, cs := range []string{"a", "b", "c"} {
		f.photo("phone", cs, 10, stagingStaleAfter+time.Hour)
	}
	s := f.sweeper()
	calls := 0
	s.Remove = func(p string) error {
		calls++
		os.Remove(f.store.OriginalsDir()) // the drive is unplugged
		return &os.PathError{Op: "remove", Path: p, Err: syscall.EIO}
	}
	res := s.run()
	if !res.Aborted || res.Stale != 0 || calls != 1 || len(f.names()) != 6 {
		t.Fatalf("result = %+v, calls %d, left %d", res, calls, len(f.names()))
	}
}

// A removal that fails while the drive is still there is counted, its
// session is kept as it is (the .json stays with its .part), and the pass
// goes on with the next session.
func TestStagingJanitorCountsAFailedRemovalAndCarriesOn(t *testing.T) {
	f := newJanitorFixture(t)
	stuck := f.photo("phone", "a", 10, stagingStaleAfter+time.Hour)
	f.photo("phone", "b", 10, stagingStaleAfter+time.Hour)
	s := f.sweeper()
	s.Remove = func(p string) error {
		if strings.HasPrefix(filepath.Base(p), stuck) {
			return &os.PathError{Op: "remove", Path: p, Err: syscall.EACCES}
		}
		return os.Remove(p)
	}
	res := s.run()
	if res.Aborted || res.Errors != 1 || res.Stale != 1 {
		t.Fatalf("result = %+v", res)
	}
	if got := f.names(); !sameNames(got, sessionFiles(stuck)) {
		t.Fatalf("left %v", got)
	}
}

// A failed database lookup never deletes: the session is kept, even when it
// is also old enough to be stale.
func TestStagingJanitorKeepsASessionWhenTheLookupFails(t *testing.T) {
	f := newJanitorFixture(t)
	f.photo("phone", "recent", 30, 2*time.Hour)
	f.photo("phone", "old", 30, stagingStaleAfter+time.Hour)
	f.db.Close()
	res := f.sweep()
	if res.Kept[stagingKeepError] != 2 || res.Stored+res.Stale != 0 || len(f.names()) != 4 {
		t.Fatalf("result = %+v, left %v", res, f.names())
	}
}

// A pass whose lookups all fail is not a quiet pass: a database that keeps
// failing would otherwise stop every cleanup without a word. The failures
// count as errors, so the summary is written, and the first one's message is
// logged once per pass, with its id cut to eight characters and no file names.
func TestStagingJanitorLogsFailedLookups(t *testing.T) {
	f := newJanitorFixture(t)
	ids := []string{
		f.photo("phone", "recent", 30, 2*time.Hour),
		f.recording("phone", "old", 30, stagingStaleAfter+time.Hour),
	}
	sort.Strings(ids)
	f.db.Close()
	res := f.sweep()
	if res.Errors != 2 || res.Kept[stagingKeepError] != 2 || len(f.names()) != 4 {
		t.Fatalf("result = %+v, left %v", res, f.names())
	}

	var lines []string
	logStagingResult(func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }, res)
	if len(lines) != 2 {
		t.Fatalf("lines = %q", lines)
	}
	lookup := fmt.Sprintf("staging: 2 database lookups failed, sessions kept; first %s…: ", ids[0][:8])
	if !strings.HasPrefix(lines[0], lookup) || !strings.Contains(lines[0], "database is closed") {
		t.Errorf("lookup line = %q\nwant prefix   %q and the error", lines[0], lookup)
	}
	if want := "staging: removed 0 already-backed-up and 0 stale sessions, 0 orphan ._ files, freed 0 B; kept 2 (0 in use); 2 errors"; lines[1] != want {
		t.Errorf("summary = %q\nwant      %q", lines[1], want)
	}
	for _, l := range lines {
		for _, leak := range []string{ids[0], ids[1], ".json", ".part", f.dir} {
			if strings.Contains(l, leak) {
				t.Errorf("line %q leaks %q", l, leak)
			}
		}
	}
}

// Metadata that is unreadable or belongs to another id is never taken as
// proof that the bytes are stored; such a session can only go stale.
func TestStagingJanitorMetaThatDoesNotMatchItsIDIsOnlyStale(t *testing.T) {
	f := newJanitorFixture(t)
	f.storePhoto("phone", "other")
	f.storeRecording("phone", "rec")
	mismatched := resumableUploadID("phone", "real")
	raw, _ := json.Marshal(resumableMeta{Checksum: "other", Size: 1, DeviceID: "phone"})
	f.session(mismatched, raw, 10, 2*time.Hour)
	// A recording's meta under a photo-style id.
	wrongKind := resumableUploadID("phone", "rec")
	raw, _ = json.Marshal(recordingUploadMeta{Kind: recordingUploadKind, Checksum: "rec", Size: 1, DeviceID: "phone"})
	f.session(wrongKind, raw, 10, 2*time.Hour)
	unknownKind := resumableUploadID("phone", "other")
	raw, _ = json.Marshal(map[string]any{"kind": "album", "checksum": "other", "device_id": "phone"})
	f.session(unknownKind, raw, 10, 2*time.Hour)
	garbage := resumableUploadID("phone", "garbage")
	f.session(garbage, []byte("{not json"), 10, 2*time.Hour)
	huge := resumableUploadID("phone", "huge")
	raw, _ = json.Marshal(resumableMeta{Checksum: "other", Size: 1, DeviceID: "phone",
		Filename: strings.Repeat("x", stagingMetaMax)})
	f.session(huge, raw, 10, 2*time.Hour)

	res := f.sweep()
	if res.Stored != 0 || res.Kept[stagingKeepFresh] != 5 || len(f.names()) != 10 {
		t.Fatalf("result = %+v, left %v", res, f.names())
	}
	for _, id := range []string{mismatched, wrongKind, unknownKind, garbage, huge} {
		f.touch(id+".json", stagingStaleAfter+time.Hour)
		f.touch(id+".part", stagingStaleAfter+time.Hour)
	}
	if res := f.sweep(); res.Stale != 5 || len(f.names()) != 0 {
		t.Fatalf("stale pass = %+v, left %v", res, f.names())
	}
}

// AppleDouble companions ("._x", where a file system without extended
// attributes keeps them) go with their file; an orphan is removed once it
// has been quiet for an hour; anything that is not ours is never touched,
// and nothing is followed through a symlink.
func TestStagingJanitorAppleDoubleAndForeignFiles(t *testing.T) {
	f := newJanitorFixture(t)
	dropped := f.photo("phone", "dropped", 10, stagingStaleAfter+time.Hour)
	f.write("._"+dropped+".json", []byte("ad"), stagingStaleAfter+time.Hour)
	f.write("._"+dropped+".part", []byte("ad"), stagingStaleAfter+time.Hour)
	live := f.photo("phone", "live", 10, time.Minute)
	f.write("._"+live+".json", []byte("ad"), 3*time.Hour) // companion of a live file
	oldOrphan := "._" + resumableUploadID("x", "gone") + ".part"
	f.write(oldOrphan, []byte("ad"), 2*time.Hour)
	newOrphan := "._" + resumableUploadID("x", "justnow") + ".json"
	f.write(newOrphan, []byte("ad"), time.Minute)
	keep := []string{".DS_Store", "._.DS_Store", "notes.txt", "._notes.txt", "abc.part"}
	for _, name := range keep {
		f.write(name, []byte("x"), 1000*time.Hour)
	}
	outside := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(outside, []byte("keep me"), 0644); err != nil {
		t.Fatal(err)
	}
	link := resumableUploadID("x", "link") + ".part"
	if err := os.Symlink(outside, filepath.Join(f.dir, link)); err != nil {
		t.Fatal(err)
	}
	asDir := resumableUploadID("x", "dir") + ".json"
	if err := os.Mkdir(filepath.Join(f.dir, asDir), 0755); err != nil {
		t.Fatal(err)
	}

	res := f.sweep()
	if res.Stale != 1 || res.Orphans != 1 || res.Unknown != len(keep) || res.Errors != 0 {
		t.Fatalf("result = %+v", res)
	}
	want := append(append([]string{}, keep...), live+".json", live+".part", "._"+live+".json", newOrphan, link, asDir)
	if got := f.names(); !sameNames(got, want) {
		t.Fatalf("left %v\nwant %v", got, want)
	}
	if b, err := os.ReadFile(outside); err != nil || string(b) != "keep me" {
		t.Fatalf("symlink target touched: %q, %v", b, err)
	}
}

// The .part goes first (it holds the space), then the .json, then their
// AppleDouble companions.
func TestStagingJanitorRemovesPartThenMetaThenCompanions(t *testing.T) {
	f := newJanitorFixture(t)
	id := f.photo("phone", "a", 10, stagingStaleAfter+time.Hour)
	f.write("._"+id+".part", []byte("ad"), stagingStaleAfter+time.Hour)
	f.write("._"+id+".json", []byte("ad"), stagingStaleAfter+time.Hour)
	s := f.sweeper()
	var order []string
	s.Remove = func(p string) error {
		order = append(order, filepath.Base(p))
		return os.Remove(p)
	}
	s.run()
	want := []string{id + ".part", id + ".json", "._" + id + ".part", "._" + id + ".json"}
	if fmt.Sprint(order) != fmt.Sprint(want) {
		t.Fatalf("order = %v\nwant    %v", order, want)
	}
}

func TestStagingJanitorLogsOnlyWhenSomethingHappened(t *testing.T) {
	var lines []string
	logf := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }

	logStagingResult(logf, stagingResult{Kept: map[stagingReason]int{stagingKeepFresh: 3}})
	logStagingResult(logf, stagingResult{Skipped: true, Kept: map[stagingReason]int{}})
	if len(lines) != 0 {
		t.Fatalf("quiet passes logged %q", lines)
	}

	id := strings.Repeat("e6f7dfb7", 8)
	logStagingResult(logf, stagingResult{
		Stored: 284, Stale: 1, Orphans: 2, Freed: 4073691539, Errors: 1, Aborted: true,
		Kept:    map[stagingReason]int{stagingKeepFresh: 1, stagingKeepActive: 2, stagingKeepError: 1},
		Dropped: []stagingDrop{{ID: id, Received: 100663296, Size: 2012560604, Idle: 72*24*time.Hour + time.Hour}},
	})
	if len(lines) != 2 {
		t.Fatalf("lines = %q", lines)
	}
	if want := "staging: dropped unfinished upload e6f7dfb7… idle 72 days (96.0 MB of 1.9 GB received)"; lines[0] != want {
		t.Errorf("drop line = %q\nwant        %q", lines[0], want)
	}
	if strings.Contains(lines[0], id) || strings.Contains(lines[1], "e6f7dfb7") {
		t.Errorf("a full id was logged: %q", lines)
	}
	want := "staging: removed 284 already-backed-up and 1 stale sessions, 2 orphan ._ files, freed 3.8 GB; kept 4 (2 in use); 1 errors; stopped: data drive unavailable"
	if lines[1] != want {
		t.Errorf("summary = %q\nwant      %q", lines[1], want)
	}
}

// End to end against the real handlers: a stale session swept away answers
// 404 to the phone's next chunk, and its re-init starts again from zero.
func TestStagingJanitorStaleSessionRestartsFromZero(t *testing.T) {
	n := newPhotoRaceNode(t)
	payload, _ := json.Marshal(map[string]any{"checksum": "c0ffee", "size": 100, "filename": "big.mov"})
	var out struct {
		UploadID string  `json:"upload_id"`
		Offset   float64 `json:"offset"`
	}
	json.Unmarshal(n.do(http.MethodPost, "/api/photos/resumable/init", payload).Body.Bytes(), &out)
	id := out.UploadID
	if w := n.do(http.MethodPut, "/api/photos/resumable/"+id+"?offset=0", make([]byte, 40)); w.Code != http.StatusOK {
		t.Fatalf("append = %d %s", w.Code, w.Body)
	}
	old := time.Now().Add(-stagingStaleAfter - time.Hour)
	for _, ext := range []string{".json", ".part"} {
		os.Chtimes(filepath.Join(n.store.StagingPath(), id+ext), old, old)
	}

	if res := newStagingSweep(n.db, n.store, time.Now()).run(); res.Stale != 1 {
		t.Fatalf("sweep = %+v", res)
	}
	if w := n.do(http.MethodPut, "/api/photos/resumable/"+id+"?offset=40", make([]byte, 10)); w.Code != http.StatusNotFound {
		t.Fatalf("chunk after sweep = %d %s, want 404", w.Code, w.Body)
	}
	out.Offset = -1
	json.Unmarshal(n.do(http.MethodPost, "/api/photos/resumable/init", payload).Body.Bytes(), &out)
	if out.UploadID != id || out.Offset != 0 {
		t.Fatalf("re-init = %+v, want offset 0", out)
	}
}

// End to end: a session whose file the phone finished under a new device id
// is swept after the grace, and its re-init is answered as a duplicate.
func TestStagingJanitorStoredSessionReinitsAsDuplicate(t *testing.T) {
	n := newPhotoRaceNode(t)
	payload, _ := json.Marshal(map[string]any{"checksum": "c0ffee", "size": 100, "filename": "big.mov"})
	var out struct {
		UploadID string `json:"upload_id"`
	}
	json.Unmarshal(n.do(http.MethodPost, "/api/photos/resumable/init", payload).Body.Bytes(), &out)
	id := out.UploadID
	if w := n.do(http.MethodPut, "/api/photos/resumable/"+id+"?offset=0", make([]byte, 40)); w.Code != http.StatusOK {
		t.Fatalf("append = %d %s", w.Code, w.Body)
	}
	if err := n.db.CreatePhoto(&model.Photo{ID: "p1", Filename: "big.mov", MimeType: "video/quicktime",
		Size: 100, Checksum: "c0ffee", DeviceID: "new-device-id"}); err != nil {
		t.Fatal(err)
	}

	if res := newStagingSweep(n.db, n.store, time.Now()).run(); res.Stored != 0 || len(stagingLeft(t, n.store)) != 2 {
		t.Fatalf("within the grace: %+v", res)
	}
	if res := newStagingSweep(n.db, n.store, time.Now().Add(stagingStoredGrace+time.Minute)).run(); res.Stored != 1 {
		t.Fatalf("after the grace: %+v", res)
	}
	if left := stagingLeft(t, n.store); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
	if w := n.do(http.MethodPut, "/api/photos/resumable/"+id+"?offset=40", make([]byte, 10)); w.Code != http.StatusNotFound {
		t.Fatalf("chunk after sweep = %d %s, want 404", w.Code, w.Body)
	}
	if w := n.do(http.MethodPost, "/api/photos/resumable/init", payload); !strings.Contains(w.Body.String(), `"duplicate":true`) {
		t.Fatalf("re-init = %d %s, want duplicate", w.Code, w.Body)
	}
}

// Sweeps running while a phone streams chunks into a fresh session neither
// disturb it nor race with it (run with -race). The appends wait for a pass
// over the fresh session before the first chunk and for another one halfway,
// so passes overlap the upload however the goroutines are scheduled (with
// -cpu 1 the sweeper used to get no turn before all the chunks were in).
func TestStagingJanitorSweepsAlongsideAppends(t *testing.T) {
	n := newPhotoRaceNode(t)
	const chunk, chunks = 1024, 64
	payload, _ := json.Marshal(map[string]any{"checksum": "c0ffee", "size": chunk * chunks, "filename": "big.mov"})
	var out struct {
		UploadID string `json:"upload_id"`
	}
	json.Unmarshal(n.do(http.MethodPost, "/api/photos/resumable/init", payload).Body.Bytes(), &out)
	id := out.UploadID

	var done atomic.Bool
	var sweeps atomic.Int64
	passed := make(chan struct{}, 1) // a pass ended since the last receive
	quit := make(chan struct{})      // the sweeper returned
	go func() {
		defer close(quit)
		for {
			res := newStagingSweep(n.db, n.store, time.Now()).run()
			if res.Stored+res.Stale+res.Orphans != 0 || res.Errors != 0 {
				t.Errorf("sweep removed something from a live session: %+v", res)
				return
			}
			sweeps.Add(1)
			select {
			case passed <- struct{}{}:
			default:
			}
			if done.Load() {
				return
			}
		}
	}()
	// nextPass waits for a pass that ends after it is called; false when the
	// sweeper gave up (it has reported why).
	nextPass := func() bool {
		select {
		case <-passed:
		default:
		}
		select {
		case <-passed:
			return true
		case <-quit:
			return false
		}
	}

	if nextPass() {
		for i := 0; i < chunks; i++ {
			if i == chunks/2 && !nextPass() {
				break
			}
			w := n.do(http.MethodPut, fmt.Sprintf("/api/photos/resumable/%s?offset=%d", id, i*chunk), make([]byte, chunk))
			if w.Code != http.StatusOK {
				t.Errorf("chunk %d = %d %s", i, w.Code, w.Body)
				break
			}
		}
	}
	done.Store(true)
	<-quit
	if t.Failed() {
		return
	}
	fi, err := os.Stat(filepath.Join(n.store.StagingPath(), id+".part"))
	if err != nil || fi.Size() != chunk*chunks {
		t.Fatalf("part after appends = %v, %v", fi, err)
	}
	if got := sweeps.Load(); got < 2 {
		t.Fatalf("%d sweeps ran alongside the appends, want at least 2", got)
	}
}

// The schedule: a first pass after the startup delay, then one per period,
// until the context ends.
func TestStagingJanitorScheduleStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	passes := make(chan struct{}, 100)
	stopped := make(chan struct{})
	go func() {
		runStagingJanitor(ctx, time.Millisecond, time.Millisecond, func() { passes <- struct{}{} })
		close(stopped)
	}()
	for i := 0; i < 3; i++ {
		select {
		case <-passes:
		case <-time.After(5 * time.Second):
			t.Fatalf("pass %d never ran", i+1)
		}
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("janitor did not stop with its context")
	}

	// Nothing runs before the first delay.
	ctx2, cancel2 := context.WithCancel(context.Background())
	ran := make(chan struct{}, 1)
	go runStagingJanitor(ctx2, time.Hour, time.Hour, func() { ran <- struct{}{} })
	time.Sleep(20 * time.Millisecond)
	cancel2()
	select {
	case <-ran:
		t.Fatal("a pass ran before the startup delay")
	default:
	}
	if stagingFirstSweep != 2*time.Minute || stagingSweepEvery != 6*time.Hour ||
		stagingStaleAfter != 30*24*time.Hour || stagingStoredGrace != time.Hour {
		t.Fatal("schedule or thresholds differ from the approved values")
	}
}
