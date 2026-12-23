package timeline

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// coverageSeed: photos 2025-03-30…2026-10-01, WeChat 2025-04-01…2025-04-02,
// one transcript, one recording and one event day, and every sources row.
func coverageSeed(t *testing.T) *querySeed {
	q := newQuerySeed(t)
	q.day("2025-03-30", qsDay{photos: 3, gps: 3})
	q.day("2025-04-01", qsDay{photos: 2, gps: 1, wx: 10, private: 10, mine: qsInt(4)})
	q.day("2025-04-02", qsDay{wx: 5, group: 5, mine: qsInt(1), transcripts: 1})
	q.day("2025-04-03", qsDay{recordings: 1, events: 1})
	q.day("2026-10-01", qsDay{photos: 1})
	q.source(SourcePhoto, SourceOK, 1700000000, "")
	q.source(SourceWechat, SourceOK, 1000, "")
	q.source(SourceTranscript, SourceOK, 1700000000, "")
	q.source(SourceRecording, SourceOK, 1700000000, "")
	q.source(SourceCalendar, SourceOK, 50, "")
	q.source(SourcePeople, SourceOK, 0, "")
	q.dayPerson("2025-04-01", qsMom, 2)
	q.dayPerson("2025-04-01", qsWife, 1)
	q.dayPerson("2026-10-01", qsWife, 1)
	return q
}

func TestCoverageCountsDaysPerSource(t *testing.T) {
	q := coverageSeed(t)
	q.wechat.LastRunAt = time.Time{}
	ci, err := q.svc.Coverage(qsAll, "2025-04-01", "2025-04-30", false)
	if err != nil {
		t.Fatal(err)
	}
	want := CoverageInfo{From: "2025-04-01", To: "2025-04-30",
		Photo:      SourceCoverage{State: SourceOK, FirstDay: "2025-03-30", LastDay: "2026-10-01", SyncedAt: 1700000000, Days: 1, TotalDays: 3},
		Wechat:     SourceCoverage{State: SourceOK, FirstDay: "2025-04-01", LastDay: "2025-04-02", SyncedAt: 1000, Days: 2, TotalDays: 2},
		Transcript: SourceCoverage{State: SourceOK, FirstDay: "2025-04-02", LastDay: "2025-04-02", SyncedAt: 1700000000, Days: 1, TotalDays: 1},
		Recording:  SourceCoverage{State: SourceOK, FirstDay: "2025-04-03", LastDay: "2025-04-03", SyncedAt: 1700000000, Days: 1, TotalDays: 1},
		Calendar:   SourceCoverage{State: SourceOK, FirstDay: "2025-04-03", LastDay: "2025-04-03", SyncedAt: 50, Days: 1, TotalDays: 1},
		People:     SourceCoverage{State: SourceOK, Days: 1, TotalDays: 2},
		GPSDays:    1,
	}
	if !reflect.DeepEqual(ci, want) {
		t.Errorf("Coverage =\n%+v\nwant\n%+v", ci, want)
	}

	// A source the token may not read stays empty (MCP prints 未计入).
	media, err := q.svc.Coverage(qsReq(true, false, false, false), "2025-04-01", "2025-04-30", false)
	if err != nil {
		t.Fatal(err)
	}
	if media.Wechat != (SourceCoverage{}) || media.Calendar != (SourceCoverage{}) || media.People != (SourceCoverage{}) || media.Photo.Days != 1 {
		t.Errorf("media-only coverage = %+v", media)
	}
	wx, _ := q.svc.Coverage(qsReq(false, true, false, false), "2025-04-01", "2025-04-30", false)
	if wx.Photo != (SourceCoverage{}) || wx.GPSDays != 0 || wx.Wechat.Days != 2 {
		t.Errorf("wechat-only coverage = %+v", wx)
	}

	other := qsAll
	other.Owner = "u2"
	if _, err := q.svc.Coverage(other, "2025-04-01", "2025-04-30", false); !errors.Is(err, ErrOtherAccount) {
		t.Errorf("another account: err = %v, want ErrOtherAccount", err)
	}
}

// The first and last days come from the days table, so they are current
// while a build is running and the sources row has not been rewritten.
func TestCoverageSpansAreLive(t *testing.T) {
	q := coverageSeed(t)
	q.exec(`UPDATE sources SET first_day = '', last_day = '' WHERE source = ?`, SourceWechat)
	q.day("2025-05-20", qsDay{wx: 3, private: 3, mine: qsInt(0)})
	ci, _ := q.svc.Coverage(qsAll, "2025-04-01", "2025-05-31", false)
	if ci.Wechat.FirstDay != "2025-04-01" || ci.Wechat.LastDay != "2025-05-20" || ci.Wechat.Days != 3 {
		t.Errorf("wechat = %+v", ci.Wechat)
	}
}

// Contract §7.9: while a store is up and the syncer has run, its last run
// is the WeChat sync time; otherwise the sources row's.
func TestCoverageTakesWechatSyncedAtFromTheRunningSyncer(t *testing.T) {
	q := coverageSeed(t)
	q.wechat.LastRunAt = time.Unix(5000, 0)
	ci, _ := q.svc.Coverage(qsAll, "2025-04-01", "2025-04-30", false)
	if ci.Wechat.SyncedAt != 5000 {
		t.Errorf("store up: SyncedAt = %d, want 5000", ci.Wechat.SyncedAt)
	}
	q.wechat = WechatState{On: true, LastRunAt: time.Unix(6000, 0)} // its start failed: no store
	ci, _ = q.svc.Coverage(qsAll, "2025-04-01", "2025-04-30", false)
	if ci.Wechat.SyncedAt != 1000 {
		t.Errorf("no store: SyncedAt = %d, want the row's 1000", ci.Wechat.SyncedAt)
	}
}

// Contract §14.6 P13: while building, a range is partial when its first
// month is unbuilt, or when it starts where an open range starts (all time,
// or no from), which is only the earliest built day.
func TestCoverageMarksWechatPartialWhileBuilding(t *testing.T) {
	q := coverageSeed(t)
	q.meta(MetaState, StateBuilding)
	q.meta(MetaWechatDoneFrom, "2025-04")
	wx := qsReq(false, true, false, false)
	for _, c := range []struct {
		req      Request
		from, to string
		allTime  bool
		want     bool
	}{
		{qsAll, "2025-04-01", "2025-04-30", false, false},
		{qsAll, "2025-03-01", "2025-04-30", false, true},
		{qsAll, "2025-03-31", "2025-03-31", false, true},
		{qsAll, "2015-01-01", "2015-12-31", false, true}, // wholly before the built months
		{wx, "2025-04-01", "2026-10-09", true, true},     // all time: from is the oldest built day
		{wx, "2025-04-01", "2025-12-31", false, true},    // only to: the same start
		{wx, "2025-04-02", "2025-12-31", false, false},   // a from inside the built months
	} {
		ci, err := q.svc.Coverage(c.req, c.from, c.to, c.allTime)
		if err != nil {
			t.Fatal(err)
		}
		if ci.Wechat.Partial != c.want {
			t.Errorf("%s～%s (all time %v, media %v): Partial = %v, want %v",
				c.from, c.to, c.allTime, c.req.Media, ci.Wechat.Partial, c.want)
		}
	}
	// Before the built months the index's WeChat first day is only the
	// oldest built one: MCP must not print it as where WeChat starts.
	if ci, _ := q.svc.Coverage(qsAll, "2015-01-01", "2015-12-31", false); ci.Wechat.FirstDay != "2025-04-01" || ci.Wechat.Days != 0 {
		t.Errorf("before the built months: FirstDay %q, Days %d; want 2025-04-01, 0", ci.Wechat.FirstDay, ci.Wechat.Days)
	}
	q.meta(MetaWechatDoneFrom, "")
	for _, r := range [][2]string{{"2026-10-01", "2026-10-09"}, {"2015-01-01", "2015-12-31"}} {
		if ci, _ := q.svc.Coverage(qsAll, r[0], r[1], false); !ci.Wechat.Partial {
			t.Errorf("nothing built yet, %s～%s: Partial = false", r[0], r[1])
		}
	}
	q.meta(MetaState, StateReady)
	if ci, _ := q.svc.Coverage(qsAll, "2025-03-01", "2025-04-30", false); ci.Wechat.Partial {
		t.Error("ready: Partial = true")
	}
	if ci, _ := q.svc.Coverage(wx, "2025-04-01", "2026-10-09", true); ci.Wechat.Partial {
		t.Error("ready, all time: Partial = true")
	}
}

func TestCoverageSparseYears(t *testing.T) {
	q := newQuerySeed(t)
	q.day("2009-10-10", qsDay{photos: 1})
	q.day("2009-12-01", qsDay{photos: 1})
	for i := 0; i < 30; i++ { // 2010: exactly SparseYearDays days, not sparse
		q.day(AddDays("2010-03-01", i), qsDay{photos: 1})
	}
	for i := 0; i < 29; i++ { // 2012: one day short
		q.day(AddDays("2012-03-01", i), qsDay{photos: 1})
	}
	ci, err := q.svc.Coverage(qsReq(true, false, false, false), "2009-10-10", "2026-10-09", true)
	if err != nil {
		t.Fatal(err)
	}
	// 2011 has no photo day at all; years after the last photo day are not listed.
	if want := []int{2009, 2011, 2012}; !reflect.DeepEqual(ci.SparseYears, want) {
		t.Errorf("all time: SparseYears = %v, want %v", ci.SparseYears, want)
	}
	if ci, _ := q.svc.Coverage(qsReq(true, false, false, false), "2010-01-01", "2011-06-30", false); !reflect.DeepEqual(ci.SparseYears, []int{2011}) {
		t.Errorf("546 days: SparseYears = %v, want [2011]", ci.SparseYears)
	}
	if ci, _ := q.svc.Coverage(qsReq(true, false, false, false), "2011-01-01", "2012-01-01", false); ci.SparseYears != nil {
		t.Errorf("366 days: SparseYears = %v, want none", ci.SparseYears)
	}
	// A year is judged over the whole calendar year; the range only picks
	// the years. From mid-March, 2010 still has its 30 days.
	if ci, _ := q.svc.Coverage(qsReq(true, false, false, false), "2010-03-15", "2011-06-30", false); !reflect.DeepEqual(ci.SparseYears, []int{2011}) {
		t.Errorf("from 2010-03-15: SparseYears = %v, want [2011]", ci.SparseYears)
	}
	// The year of today (2026-10-09) is not over, so it is never listed.
	q.day("2026-01-05", qsDay{photos: 1})
	if ci, _ := q.svc.Coverage(qsReq(true, false, false, false), "2025-01-01", "2026-10-09", false); !reflect.DeepEqual(ci.SparseYears, []int{2025}) {
		t.Errorf("2025～today: SparseYears = %v, want [2025]", ci.SparseYears)
	}
}

// A range entirely before a source's first day reports 0 days and that
// first day, so MCP writes "0 天有（记录从 … 开始）".
func TestCoverageBeforeTheFirstDay(t *testing.T) {
	q := coverageSeed(t)
	ci, _ := q.svc.Coverage(qsAll, "2012-01-01", "2012-12-31", false)
	if ci.Wechat.Days != 0 || ci.Wechat.FirstDay != "2025-04-01" || ci.Photo.Days != 0 || ci.Photo.FirstDay != "2025-03-30" {
		t.Errorf("2012: wechat %+v photo %+v", ci.Wechat, ci.Photo)
	}
}

func TestCoveragePeopleState(t *testing.T) {
	q := coverageSeed(t)
	q.source(SourcePeople, SourceError, 0, "")
	ci, _ := q.svc.Coverage(qsAll, "2025-04-01", "2025-04-30", false)
	if ci.People.State != SourceError {
		t.Errorf("people = %+v, want error", ci.People)
	}
	q.source(SourcePeople, SourceOK, 0, "人物识别进行中（1,200/3,400）")
	ci, _ = q.svc.Coverage(qsAll, "2025-04-01", "2025-04-30", false)
	if ci.People.Note != "人物识别进行中（1,200/3,400）" {
		t.Errorf("people note = %q", ci.People.Note)
	}
	// People without Media (P12): the state and note still come from the
	// sources row, but the photo-side day_people counts are not read.
	ci, err := q.svc.Coverage(qsReq(false, true, true, false), "2025-04-01", "2025-04-30", false)
	if err != nil {
		t.Fatal(err)
	}
	want := SourceCoverage{State: SourceOK, Note: "人物识别进行中（1,200/3,400）"}
	if ci.People != want {
		t.Errorf("people without media = %+v, want %+v", ci.People, want)
	}
}

func TestResolveRange(t *testing.T) {
	spans := map[string]liveSpan{SourcePhoto: {"2009-10-10", "2026-10-01"}, SourceWechat: {"2013-09-17", "2026-10-08"},
		SourceCalendar: {"2008-01-01", "2026-12-31"}}
	for _, c := range []struct {
		name             string
		req              Request
		from, to         string
		wantFrom, wantTo string
		all              bool
	}{
		{"all time, media", qsReq(true, false, false, false), "", "", "2009-10-10", "2026-10-09", true},
		{"all time, wechat", qsReq(false, true, false, false), "", "", "2013-09-17", "2026-10-09", true},
		{"all time, calendar too", qsAll, "", "", "2008-01-01", "2026-10-09", true},
		{"only from", qsAll, "2025-01-01", "", "2025-01-01", "2026-10-09", false},
		{"only to", qsReq(true, false, false, false), "", "2020-12-31", "2009-10-10", "2020-12-31", false},
		{"only to, before every source", qsReq(true, false, false, false), "", "2001-01-01", "2001-01-01", "2001-01-01", false},
		{"only from, after today", qsAll, "2027-01-01", "", "2027-01-01", "2027-01-01", false},
		{"no source yet", qsReq(true, false, false, false), "", "", "2026-10-09", "2026-10-09", true},
	} {
		sp := spans
		if c.name == "no source yet" {
			sp = map[string]liveSpan{}
		}
		from, to, all := rangeOf(c.req, sp, c.from, c.to)
		if from != c.wantFrom || to != c.wantTo || all != c.all {
			t.Errorf("%s: %s～%s all=%v, want %s～%s all=%v", c.name, from, to, all, c.wantFrom, c.wantTo, c.all)
		}
	}

	// The method reads the first days live from the index.
	q := coverageSeed(t)
	for _, c := range []struct {
		req  Request
		from string
	}{{qsReq(false, true, false, false), "2025-04-01"}, {qsReq(true, true, false, false), "2025-03-30"}} {
		from, to, all, err := q.svc.resolveRange(c.req, "", "")
		if err != nil || from != c.from || to != "2026-10-09" || !all {
			t.Errorf("resolveRange %+v = %s～%s all=%v err=%v, want %s～2026-10-09 all time", c.req, from, to, all, err, c.from)
		}
	}
}
