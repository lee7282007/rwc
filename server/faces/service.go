package faces

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/wechat"
)

// Library is what the service reads from the main database (*database.DB).
type Library interface {
	library.Photos
	BurstReps() (map[string]string, error)
	SmartAlbumPhotoIDs(names []string) (map[string]string, error)
}

// ServiceConfig is what startFaces hands the service.
type ServiceConfig struct {
	Index        *Index
	Library      Library
	Files        library.Files
	Owner        string                // cfg.UserID
	Home         func() *time.Location // cfg.HomeLocation
	Info         EngineInfo            // the engine's, else DefaultInfo
	Enabled      bool                  // cfg.FaceRecognitionEnabled() at start
	Waiting      []string              // reasons found at start: a missing helper or model
	Worker       *Worker               // nil when no worker runs
	DriveCopies  []string              // copies removed by DeleteIndex (faceDriveCopies)
	StateDir     string                // cfg.StateDir(): DeleteIndex removes faces_index.db.corrupt-* and faces-tmp/* there
	StopSnapshot func()                // stops the face snapshot loop and waits for a copy in flight; nil = none
	Grouper      *Grouper              // Task 5: groups the faces; stopped for good by DeleteIndex; nil = none
	Users        UserStore             // Task 7: the owner's people data (*personal.Store); nil = none
	Places       PlaceNamer            // Task 7: names where photos were taken; nil = no place names
	Wechat       func() *wechat.Store  // Task 7: nil func or nil store = WeChat off
	Avatars      *AvatarWorker         // Task 8: the contact-avatar worker; DeleteIndex stops it first (D13 step 1); nil = none
}

// Service is the face index as the loopback API and MCP use it.
type Service struct {
	c            ServiceConfig
	engineBroken atomic.Bool
	now          func() time.Time // the clock of the status cache
	// onIndexDeleted runs at the end of each DeleteIndex that succeeded
	// (SetOnIndexDeleted); nil when unset.
	onIndexDeleted atomic.Pointer[func()]

	mu       sync.Mutex
	disabled bool      // DeleteIndex ran: 人物识别 is off for the rest of this process
	status   Status    // cached counts
	statusAt time.Time // when status was read; zero = no cache
	views    viewCache // Task 7: the people view (view.go)
	cropper  *Cropper  // face crops for the desktop 人物 page (Task 8)

	tl        atomic.Pointer[timelineFactsBox] // 时间线 Task 11: what SetTimeline set (wechat_suggest.go)
	wechatSug wechatSuggestCache               // 时间线 Task 11: every person's WeChat suggestions
}

func NewService(c ServiceConfig) *Service {
	if c.Info == (EngineInfo{}) {
		c.Info = DefaultInfo
	}
	return &Service{c: c, now: time.Now, cropper: NewCropper(c.Files)}
}

// Owner is ServiceConfig.Owner: the account the desktop (loopback) acts as. The HTTP layer passes it to every call.
func (s *Service) Owner() string { return s.c.Owner }

// Status is 人物识别's progress, as /library/status reports it under "faces".
type Status struct {
	Enabled   bool     `json:"enabled"`
	Clustered bool     `json:"clustered"` // a full grouping has run (Task 5)
	Done      int      `json:"done"`
	Failed    int      `json:"failed"`
	Total     int      `json:"total"` // library items (LibraryPhotos)
	Faces     int      `json:"faces"`
	People    int      `json:"people"` // Task 5: visible groups
	Named     int      `json:"named"`  // Task 7: named persons, hidden excluded
	Waiting   []string `json:"-"`
}

// statusTTL is how long Status reuses its counts.
const statusTTL = 5 * time.Second

// Status is cached statusTTL; never errors (logs "faces: status: %v"). The
// switch and the waiting reasons are read fresh on every call.
func (s *Service) Status() Status {
	s.mu.Lock()
	if s.statusAt.IsZero() || s.now().Sub(s.statusAt) >= statusTTL {
		st, err := s.counts()
		if err != nil {
			log.Printf("faces: status: %v", err)
		}
		s.status, s.statusAt = st, s.now()
	}
	st := s.status
	st.Enabled = s.c.Enabled && !s.disabled
	s.mu.Unlock()
	st.Waiting = s.waiting(st.Enabled)
	return st
}

// counts reads detection progress over the library and the grouping's state.
func (s *Service) counts() (Status, error) {
	photos, err := s.c.Library.LibraryPhotos()
	if err != nil {
		return Status{}, err
	}
	inLibrary := make(map[string]bool, len(photos))
	for _, p := range photos {
		inLibrary[p.ID] = true
	}
	c, err := s.c.Index.Counts(s.c.Info.Pipeline(), inLibrary)
	if err != nil {
		return Status{Total: len(photos)}, err
	}
	st := Status{Done: c.Done, Failed: c.Failed, Total: len(photos), Faces: c.Faces}
	if err := groupingStatus(s.c.Index, s.c.Info.Model, &st); err != nil {
		return st, err
	}
	if people, named, ok := s.viewCounts(); ok {
		st.People, st.Named = people, named
	}
	return st, nil
}

// waiting is what 人物识别 waits for, in order: the reasons found at start,
// a broken recognizer, the data drive. nil when it is off.
func (s *Service) waiting(enabled bool) []string {
	if !enabled {
		return nil
	}
	var out []string
	out = append(out, s.c.Waiting...)
	if s.engineBroken.Load() || (s.c.Worker != nil && s.c.Worker.Broken()) {
		out = append(out, "人物识别工具出错，详见节点日志")
	}
	if s.c.Files != nil && !usable(s.c.Files) {
		out = append(out, "移动硬盘未连接")
	}
	return out
}

// SetEngineBroken is set by startFaces: true while Engine.Check fails, false once it passes.
func (s *Service) SetEngineBroken(broken bool) { s.engineBroken.Store(broken) }

// SetOnIndexDeleted sets fn to run at the end of every DeleteIndex that
// returns no error, on its goroutine; nil clears. The 时间线 clears the people
// it holds from it.
func (s *Service) SetOnIndexDeleted(fn func()) {
	if fn == nil {
		s.onIndexDeleted.Store(nil)
		return
	}
	s.onIndexDeleted.Store(&fn)
}

// DeleteResult is the reply to POST /faces/index/delete.
type DeleteResult struct {
	DriveCopiesRemoved bool `json:"drive_copies_removed"`
}

// DeleteIndex deletes the face index, in order: it stops the worker,
// then the face snapshot (waiting for a copy in flight), then the grouper
// for good, so nothing in flight can put faces back; wipes the index in
// place and marks it wiped_at, so no restore brings it back; removes the
// drive copies; and removes the corrupt copies moved aside and the avatar
// temp files in the state dir (errors logged as "faces: delete: %v").
// 人物识别 then stays off for this process.
// Only an error wiping the index is returned. DriveCopiesRemoved is false
// when a copy's folder is missing (drive unplugged: the empty index's next
// snapshot replaces it) or it could not be removed.
func (s *Service) DeleteIndex(ctx context.Context) (DeleteResult, error) {
	if s.c.Worker != nil {
		s.c.Worker.Stop()
	}
	s.c.Avatars.Stop() // nil-safe; returns once a run in flight has stopped
	if s.c.StopSnapshot != nil {
		s.c.StopSnapshot()
	}
	if s.c.Grouper != nil {
		s.c.Grouper.Stop()
	}
	if err := s.c.Index.Wipe(); err != nil {
		return DeleteResult{}, err
	}
	if err := s.c.Index.SetMeta("wiped_at", strconv.FormatInt(time.Now().Unix(), 10)); err != nil {
		return DeleteResult{}, err
	}
	res := DeleteResult{DriveCopiesRemoved: true}
	for _, p := range s.c.DriveCopies {
		if info, err := os.Stat(filepath.Dir(p)); err != nil || !info.IsDir() {
			res.DriveCopiesRemoved = false
			continue
		}
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			res.DriveCopiesRemoved = false
		}
	}
	s.removeLeftovers()
	s.mu.Lock()
	s.disabled, s.statusAt = true, time.Time{}
	s.mu.Unlock()
	s.views.drop()
	if fn := s.onIndexDeleted.Load(); fn != nil {
		(*fn)()
	}
	return res, nil
}

// removeLeftovers removes <StateDir>/faces_index.db.corrupt-* and every entry
// of <StateDir>/faces-tmp.
func (s *Service) removeLeftovers() {
	if s.c.StateDir == "" {
		return
	}
	aside, err := filepath.Glob(filepath.Join(s.c.StateDir, IndexFile+".corrupt-*"))
	if err != nil {
		log.Printf("faces: delete: %v", err)
	}
	for _, p := range aside {
		if err := os.Remove(p); err != nil {
			log.Printf("faces: delete: %v", err)
		}
	}
	tmp := filepath.Join(s.c.StateDir, "faces-tmp")
	entries, err := os.ReadDir(tmp)
	if err != nil && !os.IsNotExist(err) {
		log.Printf("faces: delete: %v", err)
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(tmp, e.Name())); err != nil {
			log.Printf("faces: delete: %v", err)
		}
	}
}

// Refusals: user-facing sentinel errors; their text is shown as is.
var (
	ErrNotFound      = errors.New("找不到这个人物")
	ErrOtherAccount  = errors.New("人物识别只对本节点绑定的账号开放")
	ErrBadName       = errors.New("名字不能为空，最多 40 个字")
	ErrBadAliases    = errors.New("称呼最多 8 个，每个最多 20 个字")
	ErrNoFaces       = errors.New("没有选中属于这个人物的脸")
	ErrSamePerson    = errors.New("不能合并到自己")
	ErrMergeCycle    = errors.New("不能合并：这两个人物已经互相合并过")
	ErrNotMerged     = errors.New("这两个人物没有合并过")
	ErrNoContact     = errors.New("找不到这个联系人")
	ErrBadLinkKind   = errors.New("联系人类型只能是通讯录或微信")
	ErrNothingToUndo = errors.New("没有可以撤销的操作")
	ErrNotReady      = errors.New("人物识别还没有完成第一次归类，请稍后再试")
	ErrBadBox        = errors.New("脸的位置不对")
	ErrNoPreview     = errors.New("这张照片还没有预览图")
)

// refusals are every user-facing sentinel (ErrLinkedElsewhere and
// ErrSelfAccount are declared in link_rules.go).
var refusals = []error{ErrNotFound, ErrOtherAccount, ErrBadName, ErrBadAliases, ErrNoFaces, ErrSamePerson, ErrMergeCycle,
	ErrNotMerged, ErrNoContact, ErrBadLinkKind, ErrNothingToUndo, ErrNotReady, ErrBadBox, ErrNoPreview,
	ErrLinkedElsewhere, ErrSelfAccount}

// IsRefusal reports whether err is (or wraps) one of the refusals above.
func IsRefusal(err error) bool {
	for _, r := range refusals {
		if errors.Is(err, r) {
			return true
		}
	}
	return false
}

// groupingStatus fills st.Clustered (a full grouping has run) and st.People
// (groups shown: support >= MinSupport of space's Params) from the index.
func groupingStatus(idx *Index, space string, st *Status) error {
	p, ok := grouping.ParamsFor(space)
	if !ok {
		return nil
	}
	c, err := idx.GroupingCounts(space, p.MinSupport)
	if err != nil {
		return err
	}
	st.Clustered = c.ClusteredAt != 0
	st.People = c.Visible
	return nil
}
