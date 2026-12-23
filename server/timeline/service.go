package timeline

import (
	"errors"
	"strconv"
	"unicode/utf8"
)

// Status is the timeline's progress, as /library/status reports it under "timeline".
type Status struct {
	State     string `json:"state"`      // "building" | "ready" | "error" (building with Index.Err() != "")
	DoneFrom  string `json:"done_from"`  // meta wechat_done_from while building; "" when ready
	Reason    string `json:"reason"`     // meta rebuild_reason while building ("zone" also when the Service saw a home-zone mismatch first); "" when ready
	Days      int    `json:"days"`       // SELECT count(*) FROM days
	Trips     int    `json:"trips"`      // SELECT count(*) FROM trips
	UpdatedAt int64  `json:"updated_at"` // meta refreshed_at (0 when unset)
	Error     string `json:"error"`      // Index.Err()
}

// stateError is Status.State while a build that failed waits for its retry.
const stateError = "error"

// maxErrorRunes caps the build error the status shows (contract §7.10 step 4).
const maxErrorRunes = 80

var ErrOtherAccount = errors.New("时间线只对本节点绑定的账号开放")

// Service answers the timeline's reads, always through the index's reader
// handle; only the Runner writes.
type Service struct {
	c Config
	q queryCache // the queries' people and place caches (names.go, Task 6)
}

func NewService(c Config) *Service { return &Service{c: c} }

// Status reads meta and two counts (reader handle) on every call. When
// Home().String() differs from meta home_zone it calls c.Kick and answers
// State "building", Reason "zone", DoneFrom "". A missing meta state (a new
// index, or one whose schema reset ran, D4) reads as State "building" with
// Reason meta rebuild_reason ("" until FullReset writes one). While not
// ready, a build error makes the State "error".
func (s *Service) Status() Status {
	x := s.c.Index
	meta, err := x.MetaAll()
	if err == nil {
		var st Status
		err = x.ReadDB().QueryRow(`SELECT (SELECT count(*) FROM days), (SELECT count(*) FROM trips)`).Scan(&st.Days, &st.Trips)
		if err == nil {
			return s.status(meta, st)
		}
	}
	return Status{State: stateError, Error: clipRunes(err.Error(), maxErrorRunes)}
}

// status fills st (its counts read) from meta.
func (s *Service) status(meta map[string]string, st Status) Status {
	st.Error = s.c.Index.Err()
	st.UpdatedAt, _ = strconv.ParseInt(meta[MetaRefreshedAt], 10, 64)
	switch {
	case meta[MetaState] == "":
		st.State, st.Reason = StateBuilding, meta[MetaRebuildReason]
	case s.zoneMoved(meta):
		st.State, st.Reason = StateBuilding, ReasonZone
	case meta[MetaState] == StateReady:
		st.State = StateReady
		return st
	default:
		st.State, st.DoneFrom, st.Reason = StateBuilding, meta[MetaWechatDoneFrom], meta[MetaRebuildReason]
	}
	if st.Error != "" {
		st.State = stateError
	}
	return st
}

// Ready: the first build finished (meta state ready) and the home zone is
// the one the index was built in.
func (s *Service) Ready() bool {
	meta, err := s.c.Index.MetaAll()
	return err == nil && meta[MetaState] == StateReady && !s.zoneMoved(meta)
}

// Gen is Index.Gen(): it moves after every committed index write.
func (s *Service) Gen() int64 { return s.c.Index.Gen() }

// zoneMoved: the home zone is not the one meta says the index was built in.
// It kicks the Runner (Config.Kick), whose zone check rebuilds.
func (s *Service) zoneMoved(meta map[string]string) bool {
	if meta[MetaHomeZone] == s.c.homeZone().String() {
		return false
	}
	if s.c.Kick != nil {
		s.c.Kick()
	}
	return true
}

// clipRunes is s cut to at most n runes.
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
