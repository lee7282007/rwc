package faces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/library"
)

// serviceFixture is a service over a temp index and a library of four
// photos: p1 with two faces, p2 with none, p3 given up on, p4 not read yet;
// plus a photo deleted from the library whose faces are still indexed.
func serviceFixture(t *testing.T) (*Service, *fakeLibrary, *fakeFiles, *Index) {
	t.Helper()
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	for i, id := range []string{"p1", "p2", "p3", "p4"} {
		lib.add(id, "image/heic", now.Add(-time.Duration(i)*time.Hour))
	}
	mustSaveFaces(t, x, "p1", faceAt(grouping.Box{X: 0.2, Y: 0.2, W: 0.1, H: 0.1}, vecOf(1)), faceAt(grouping.Box{X: 0.6, Y: 0.2, W: 0.1, H: 0.1}, vecOf(2)))
	mustSaveFaces(t, x, "p2")
	mustSaveFaces(t, x, "deleted", faceAt(grouping.Box{X: 0.3, Y: 0.3, W: 0.2, H: 0.2}, vecOf(3)))
	for i := 0; i < maxFaceAttempts; i++ {
		if err := x.FailFaces("p3", "cannot read image", time.Unix(1_790_000_000, 0)); err != nil {
			t.Fatal(err)
		}
	}
	files := newFakeFiles(t)
	s := NewService(ServiceConfig{Index: x, Library: lib, Files: files, Owner: "u1", Info: DefaultInfo, Enabled: true, StateDir: t.TempDir()})
	return s, lib, files, x
}

func TestServiceOwnerIsTheNodesAccount(t *testing.T) {
	s, _, _, _ := serviceFixture(t)
	if got := s.Owner(); got != "u1" {
		t.Fatalf("Owner = %q, want u1", got)
	}
}

func TestServiceStatusCountsTheLibrary(t *testing.T) {
	s, _, _, _ := serviceFixture(t)
	st := s.Status()
	if want := (Status{Enabled: true, Done: 2, Failed: 1, Total: 4, Faces: 2}); !reflect.DeepEqual(st, want) {
		t.Fatalf("Status = %+v, want %+v", st, want)
	}
	raw, err := json.Marshal(st)
	if err != nil || string(raw) != `{"enabled":true,"clustered":false,"done":2,"failed":1,"total":4,"faces":2,"people":0,"named":0}` {
		t.Fatalf("Status JSON = %s, %v", raw, err)
	}
}

// /library/status is polled every few seconds; the counts behind it read the
// whole library, so they are kept for statusTTL.
func TestServiceStatusIsCachedBriefly(t *testing.T) {
	s, lib, _, _ := serviceFixture(t)
	clock := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }
	if st := s.Status(); st.Total != 4 {
		t.Fatalf("Total = %d, want 4", st.Total)
	}
	lib.add("p5", "image/heic", time.Date(2026, 9, 21, 10, 0, 0, 0, time.UTC))
	clock = clock.Add(statusTTL - time.Second)
	if st := s.Status(); st.Total != 4 {
		t.Fatalf("Total within the TTL = %d, want the cached 4", st.Total)
	}
	clock = clock.Add(2 * time.Second)
	if st := s.Status(); st.Total != 5 {
		t.Fatalf("Total after the TTL = %d, want 5", st.Total)
	}
}

// The reasons come in a fixed order and follow the engine and the drive at
// once, cache or not.
func TestServiceStatusNamesWhatItWaitsFor(t *testing.T) {
	s, _, files, _ := serviceFixture(t)
	s.c.Waiting = []string{"缺少人脸模型 AuraFace-v1"}
	s.SetEngineBroken(true)
	files.unplug(t)
	want := []string{"缺少人脸模型 AuraFace-v1", "人物识别工具出错，详见节点日志", "移动硬盘未连接"}
	if got := s.Status().Waiting; !reflect.DeepEqual(got, want) {
		t.Fatalf("Waiting = %q, want %q", got, want)
	}
	s.SetEngineBroken(false)
	if err := os.MkdirAll(files.OriginalsDir(), 0755); err != nil {
		t.Fatal(err)
	}
	if got := s.Status().Waiting; !reflect.DeepEqual(got, []string{"缺少人脸模型 AuraFace-v1"}) {
		t.Fatalf("Waiting once the engine and the drive are back = %q", got)
	}
}

func TestServiceStatusSaysWhenTheWorkerIsBroken(t *testing.T) {
	s, lib, files, x := serviceFixture(t)
	lib.add("p5", "image/heic", time.Date(2026, 9, 21, 10, 0, 0, 0, time.UTC))
	files.addPreview(t, "p4")
	files.addPreview(t, "p5")
	w := NewWorker(x, lib, files, &fakeEngine{err: errors.New("rwc-vision: exit status 3: cannot load face model")})
	if _, err := w.RunOnce(context.Background()); err == nil || !w.Broken() {
		t.Fatalf("RunOnce = %v, Broken %v; want a broken recognizer", err, w.Broken())
	}
	s.c.Worker = w
	// The helper broke after Check passed: only the worker knows.
	if got := s.Status().Waiting; !reflect.DeepEqual(got, []string{"人物识别工具出错，详见节点日志"}) {
		t.Fatalf("Waiting with a broken worker = %q, want the broken recognizer named", got)
	}
	s.SetEngineBroken(true)
	if got := s.Status().Waiting; !reflect.DeepEqual(got, []string{"人物识别工具出错，详见节点日志"}) {
		t.Fatalf("Waiting with a broken worker and a failing Check = %q, want the broken recognizer named once", got)
	}
}

func TestServiceStatusWithTheSwitchOff(t *testing.T) {
	s, _, files, _ := serviceFixture(t)
	s.c.Enabled = false
	s.c.Waiting = []string{"缺少识别工具 rwc-vision"}
	s.SetEngineBroken(true)
	files.unplug(t)
	if st := s.Status(); st.Enabled || st.Waiting != nil || st.Total != 4 {
		t.Fatalf("Status with the switch off = %+v; want disabled, no waiting, counts kept", st)
	}
}

// deleteFixture lays out what DeleteIndex removes: the drive and secondary
// copies, a corrupt index moved aside and avatar temp files.
func deleteFixture(t *testing.T, s *Service) (copies []string, corrupt, tmp string) {
	t.Helper()
	for _, root := range []string{t.TempDir(), t.TempDir()} {
		p := filepath.Join(root, "ai-index", IndexFile)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("SQLite format 3\x00"), 0600); err != nil {
			t.Fatal(err)
		}
		copies = append(copies, p)
	}
	corrupt = filepath.Join(s.c.StateDir, IndexFile+".corrupt-20261001-101500")
	tmp = filepath.Join(s.c.StateDir, "faces-tmp")
	if err := os.MkdirAll(filepath.Join(tmp, "batch"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{corrupt, filepath.Join(tmp, "ct12"), filepath.Join(tmp, "batch", "ct13")} {
		if err := os.WriteFile(p, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s.c.DriveCopies = copies
	return copies, corrupt, tmp
}

// Deleting the face index stops the worker, then the snapshot, before it
// wipes: nothing in flight can put faces back. It then removes every copy.
func TestDeleteIndexStopsTheWorkersThenWipesEveryCopy(t *testing.T) {
	s, lib, files, x := serviceFixture(t)
	copies, corrupt, tmp := deleteFixture(t, s)
	files.addPreview(t, "p4")
	started := make(chan struct{})
	var once sync.Once
	w := NewWorker(x, lib, files, &fakeEngine{hang: map[string]bool{"p4.jpg": true}, hook: func([]string) { once.Do(func() { close(started) }) }})
	runDone := make(chan struct{})
	go func() { w.Run(context.Background(), time.Hour); close(runDone) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the recognizer never ran")
	}
	s.c.Worker = w
	var order []string
	s.c.StopSnapshot = func() {
		// The worker's own done channel, which Stop waits on (runDone is
		// closed a moment after Run returns).
		w.mu.Lock()
		workerDone := w.done
		w.mu.Unlock()
		select {
		case <-workerDone:
			order = append(order, "worker stopped")
		default:
			order = append(order, "worker still running")
		}
		// The fixture's p1, p2 and p3 stay analysed until the wipe.
		if faceRowCount(t, x.DB(), "face_analysis") == 0 || metaOf(t, x, "wiped_at") != "" {
			order = append(order, "already wiped")
		}
		order = append(order, "snapshot stopped")
	}

	res, err := s.DeleteIndex(context.Background())
	if err != nil || !res.DriveCopiesRemoved {
		t.Fatalf("DeleteIndex = %+v, %v; want every copy removed", res, err)
	}
	if want := []string{"worker stopped", "snapshot stopped"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	for _, table := range faceTables[1:] {
		if n := faceRowCount(t, x.DB(), table); n != 0 {
			t.Errorf("%s has %d rows after the delete", table, n)
		}
	}
	at, err := strconv.ParseInt(metaOf(t, x, "wiped_at"), 10, 64)
	if err != nil || time.Since(time.Unix(at, 0)) > time.Minute || faceRowCount(t, x.DB(), "face_meta") != 1 {
		t.Fatalf("wiped_at = %q (%v), %d meta rows; want only wiped_at, now", metaOf(t, x, "wiped_at"), err, faceRowCount(t, x.DB(), "face_meta"))
	}
	if ok, _ := x.Restorable(); ok {
		t.Fatal("a deleted index is Restorable: the drive copy would bring the faces back")
	}
	for _, p := range append(copies, corrupt) {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s is still there (%v)", filepath.Base(p), err)
		}
	}
	emptyDir(t, tmp)
	if _, err := os.Stat(filepath.Join(s.c.StateDir, "faces-tmp")); err != nil {
		t.Fatalf("faces-tmp itself went: %v", err)
	}
	if st := s.Status(); st.Enabled || st.Done != 0 || st.Faces != 0 {
		t.Fatalf("Status after the delete = %+v; want disabled and empty", st)
	}
}

// A copy on an unplugged drive cannot be removed now: the reply says so, and
// the empty index's next snapshot replaces it. A copy never made is fine.
func TestDeleteIndexReportsADriveItCouldNotReach(t *testing.T) {
	s, _, _, x := serviceFixture(t)
	present := filepath.Join(t.TempDir(), "ai-index")
	if err := os.MkdirAll(present, 0700); err != nil {
		t.Fatal(err)
	}
	s.c.DriveCopies = []string{filepath.Join(present, IndexFile)}
	if res, err := s.DeleteIndex(context.Background()); err != nil || !res.DriveCopiesRemoved {
		t.Fatalf("DeleteIndex with no copy made yet = %+v, %v; want removed (nothing to do)", res, err)
	}

	s2, _, _, x2 := serviceFixture(t)
	s2.c.DriveCopies = []string{filepath.Join(t.TempDir(), "My Passport", "rwc", "ai-index", IndexFile)}
	res, err := s2.DeleteIndex(context.Background())
	if err != nil || res.DriveCopiesRemoved {
		t.Fatalf("DeleteIndex with the drive unplugged = %+v, %v; want not removed", res, err)
	}
	for _, idx := range []*Index{x, x2} {
		if n := faceRowCount(t, idx.DB(), "faces"); n != 0 {
			t.Fatalf("%d faces left; the local index is wiped either way", n)
		}
	}
}

// The refusals are shown to the user as they are; IsRefusal tells them from
// internal errors, also when wrapped.
func TestRefusalsAreTheUserFacingText(t *testing.T) {
	want := map[error]string{
		ErrNotFound:      "找不到这个人物",
		ErrOtherAccount:  "人物识别只对本节点绑定的账号开放",
		ErrBadName:       "名字不能为空，最多 40 个字",
		ErrBadAliases:    "称呼最多 8 个，每个最多 20 个字",
		ErrNoFaces:       "没有选中属于这个人物的脸",
		ErrSamePerson:    "不能合并到自己",
		ErrMergeCycle:    "不能合并：这两个人物已经互相合并过",
		ErrNotMerged:     "这两个人物没有合并过",
		ErrNoContact:     "找不到这个联系人",
		ErrBadLinkKind:   "联系人类型只能是通讯录或微信",
		ErrNothingToUndo: "没有可以撤销的操作",
		ErrNotReady:      "人物识别还没有完成第一次归类，请稍后再试",
		ErrBadBox:        "脸的位置不对",
		ErrNoPreview:     "这张照片还没有预览图",
	}
	for err, text := range want {
		if err.Error() != text || !IsRefusal(err) || !IsRefusal(fmt.Errorf("people: %w", err)) {
			t.Errorf("%q: IsRefusal %v; want the text %q and a refusal, wrapped or not", err.Error(), IsRefusal(err), text)
		}
	}
	for _, err := range []error{nil, errors.New("找不到这个人物"), library.ErrStorageUnavailable, context.Canceled} {
		if IsRefusal(err) {
			t.Errorf("IsRefusal(%v) = true", err)
		}
	}
}

// waitForConnWaiters waits until n requests have queued for the index's one
// connection.
func waitForConnWaiters(t *testing.T, x *Index, n int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for x.DB().Stats().WaitCount < n {
		if time.Now().After(deadline) {
			t.Fatalf("%d requests wait for the index's connection, want %d", x.DB().Stats().WaitCount, n)
		}
		time.Sleep(time.Millisecond)
	}
}

// The restore phase can queue for the index's one connection while
// DeleteIndex wipes. Whichever of the two the pool serves first, the restore
// restores nothing and no face survives the delete. When the wipe went
// first, the restore used to land between its commit and wiped_at and fill
// the index again.
func TestDeleteIndexLeavesNothingForARestoreQueuedBehindIt(t *testing.T) {
	src := openTestFaceIndex(t)
	fillEveryFaceTable(t, src, "p1")
	full := filepath.Join(t.TempDir(), "faces_index.db")
	faceSnapshotOf(t, src, full)

	// The pool serves a random waiter first: 20 runs leave a 1 in 2^20
	// chance that the wipe never went first.
	for run := 0; run < 20; run++ {
		x := openTestFaceIndex(t)
		s := NewService(ServiceConfig{Index: x})
		held, err := x.DB().Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		deleted := make(chan error, 1)
		go func() {
			_, err := s.DeleteIndex(context.Background())
			deleted <- err
		}()
		waitForConnWaiters(t, x, 1)
		tmp := t.TempDir()
		type result struct {
			restored bool
			err      error
		}
		restore := make(chan result, 1)
		go func() {
			restored, err := x.RestoreFrom(full, tmp)
			restore <- result{restored, err}
		}()
		waitForConnWaiters(t, x, 2)
		held.Close()
		if err := <-deleted; err != nil {
			t.Fatalf("DeleteIndex: %v", err)
		}
		if r := <-restore; r.err != nil || r.restored {
			t.Fatalf("run %d: RestoreFrom queued behind DeleteIndex = %v, %v; want false, nil", run, r.restored, r.err)
		}
		for _, table := range faceTables[1:] {
			if n := faceRowCount(t, x.DB(), table); n != 0 {
				t.Fatalf("run %d: %s has %d rows after the delete; the restore filled the wiped index again", run, table, n)
			}
		}
		if got := metaOf(t, x, "wiped_at"); got == "" {
			t.Fatalf("run %d: no wiped_at after the delete", run)
		}
	}
}
