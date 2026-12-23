package timeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/wechat"
)

// ErrWechatNotReady: WeChat sync is on and still starting (WechatState.Starting);
// the Runner retries after WechatPoll. A failed start is not this error: it
// reads as off.
var ErrWechatNotReady = errors.New("timeline: wechat not started")

// BuildWechat runs or resumes the monthly WeChat build (contract §7.8):
// from the newest month (the later of the current home-zone month and the
// last message's) down to the month of the first message, one transaction
// per month, progress(month) after each commit. A fresh build (meta
// wechat_done_from "") first records what it starts from: meta self_wxid
// and wechat_reparse as the store has them, and the counted chats' tallies
// as chat_marks; a resumed build cuts with the self_wxid recorded. The
// finish writes state=ready, built_at, rebuild_reason="" and the sources
// rows. WeChat off or its start failed (no store and not Starting): it only
// finishes the state (wechat source off, chat_marks dropped, §7.8 step 1).
// WeChat still starting: ErrWechatNotReady. An index that is not building
// is left alone.
func (b *Builder) BuildWechat(ctx context.Context, progress func(month string)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	meta, err := b.c.Index.MetaAll()
	if err != nil {
		return err
	}
	if meta[MetaState] != StateBuilding {
		return nil
	}
	st := b.c.wechatState()
	if st.Store == nil {
		if st.On && st.Starting {
			return ErrWechatNotReady
		}
		return b.finishWechat(false)
	}
	loc := b.c.homeZone()
	doneFrom, self := meta[MetaWechatDoneFrom], meta[MetaSelf]
	if doneFrom == "" {
		if self, err = b.beginWechat(st.Store); err != nil {
			return err
		}
	}
	first, last, ok, err := st.Store.MessageBounds()
	if err != nil {
		return fmt.Errorf("message bounds: %w", err)
	}
	if ok {
		lib, err := b.wxLibraryImages("")
		if err != nil {
			return err
		}
		m := PrevMonth(doneFrom)
		if doneFrom == "" {
			m = max(MonthOf(DayOf(b.c.nowTime(), loc)), MonthOf(DayOfUnix(last, loc)))
		}
		for oldest := MonthOf(DayOfUnix(first, loc)); m != "" && m >= oldest; m = PrevMonth(m) {
			if err := ctx.Err(); err != nil {
				return err
			}
			n, err := b.buildMonth(st.Store, m, self, loc, lib)
			if err != nil {
				return err
			}
			log.Printf("timeline: build: month %s done (%d messages)", m, n)
			if progress != nil {
				progress(m)
			}
		}
	}
	return b.finishWechat(true)
}

// beginWechat starts a fresh build: it reads the store's self wxid, its
// history re-read marker and every chat's tally once, and writes meta
// self_wxid, wechat_reparse and the counted chats' chat_marks in one
// transaction before the first month.
func (b *Builder) beginWechat(store *wechat.Store) (string, error) {
	_, self, err := store.Self()
	if err != nil {
		return "", fmt.Errorf("self account: %w", err)
	}
	backfill, err := store.BackfillState()
	if err != nil {
		return "", fmt.Errorf("backfill state: %w", err)
	}
	tallies, err := store.ChatTallies()
	if err != nil {
		return "", fmt.Errorf("chat tallies: %w", err)
	}
	return self, b.c.Index.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM chat_marks`); err != nil {
			return err
		}
		for chatID, t := range tallies {
			if _, counted := wechat.ChatKindOf(chatID); counted {
				if err := wxWriteMark(tx, chatID, t); err != nil {
					return err
				}
			}
		}
		if err := setMetaTx(tx, MetaSelf, self); err != nil {
			return err
		}
		return setMetaTx(tx, MetaWechatReparse, backfill)
	})
}

// buildMonth cuts month m (contract §7.8 steps 3–4) and commits it with meta
// wechat_done_from = m in one transaction. It returns how many messages of
// counted chats the month holds.
func (b *Builder) buildMonth(store *wechat.Store, m, self string, loc *time.Location, lib wxLibrary) (int, error) {
	from, err := MonthStart(m, loc)
	if err != nil {
		return 0, err
	}
	to, err := MonthStart(NextMonth(m), loc)
	if err != nil {
		return 0, err
	}
	rows, err := store.MessageRowsBetween(from, to)
	if err != nil {
		return 0, fmt.Errorf("month rows: %w", err)
	}
	type chatCut struct {
		kind string
		rows []wechat.MessageRow
		segs []Segment
	}
	var cuts []chatCut
	n := 0
	for i := 0; i < len(rows); {
		j := i + 1
		for j < len(rows) && rows[j].ChatID == rows[i].ChatID {
			j++
		}
		if kind, counted := wechat.ChatKindOf(rows[i].ChatID); counted {
			cuts = append(cuts, chatCut{kind, rows[i:j], CutSegments(rows[i:j], kind, self, loc, lib.of(rows[i].ChatID))})
			n += j - i
		}
		i = j
	}
	now := b.c.nowTime().Unix()
	return n, b.c.Index.tx(func(tx *sql.Tx) error {
		w, err := newWxWriter(tx)
		if err != nil {
			return err
		}
		defer w.close()
		for _, c := range cuts {
			chatID, last := c.rows[0].ChatID, &c.segs[len(c.segs)-1]
			// The cross-month merge (step 4): the next month's first stored
			// segment joins this month's last one across a short gap.
			next, err := wxReadSegments(tx, `chat_id = ? AND start_at >= ? ORDER BY start_at LIMIT 1`, chatID, to)
			if err != nil {
				return err
			}
			merged := len(next) == 1 && next[0].StartAt-last.EndAt <= SegmentGap
			if merged {
				if _, err := tx.Exec(`DELETE FROM segments WHERE chat_id = ? AND start_local_id = ?`, chatID, next[0].StartLocalID); err != nil {
					return err
				}
				*last = joinSegments(*last, next[0])
			}
			if err := w.insert(c.segs, ChatDaysOf(c.rows, c.segs, c.kind, self, loc)); err != nil {
				return err
			}
			if merged {
				if err := wxRecount(tx, chatID, next[0].Day, next[0].EndDay); err != nil {
					return err
				}
				w.touchSpan(next[0].Day, next[0].EndDay)
			}
		}
		if err := w.rewriteDays(now); err != nil {
			return err
		}
		return setMetaTx(tx, MetaWechatDoneFrom, m)
	})
}

// joinSegments is l ∪ e, e the later (contract §7.8 step 4).
func joinSegments(l, e Segment) Segment {
	j := l
	j.EndLocalID, j.EndAt, j.EndDay = e.EndLocalID, e.EndAt, e.EndDay
	j.Total = l.Total + e.Total
	j.Mine = nil
	if l.Mine != nil && e.Mine != nil {
		mine := *l.Mine + *e.Mine
		j.Mine = &mine
	}
	j.Kinds = map[string]int{}
	for _, kinds := range []map[string]int{l.Kinds, e.Kinds} {
		for k, n := range kinds {
			j.Kinds[k] += n
		}
	}
	return j
}

// finishWechat ends a build (contract §7.8 steps 1 and 5): state ready,
// built_at now and rebuild_reason "" in one transaction, then the sources
// rows. read says the build read the store, which clears the wechat failure
// flag. A finish without a store (WeChat off or its start failed) also
// drops chat_marks: the marks of an unfinished fresh build would hide its
// unbuilt months from the reconcile that completes them once a store is up.
func (b *Builder) finishWechat(read bool) error {
	now := strconv.FormatInt(b.c.nowTime().Unix(), 10)
	err := b.c.Index.tx(func(tx *sql.Tx) error {
		if !read {
			if _, err := tx.Exec(`DELETE FROM chat_marks`); err != nil {
				return err
			}
		}
		for _, kv := range [][2]string{{MetaState, StateReady}, {MetaBuiltAt, now}, {MetaRebuildReason, ""}} {
			if err := setMetaTx(tx, kv[0], kv[1]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if read {
		delete(b.failed, SourceWechat)
	}
	return b.RefreshSources()
}

// ApplyWechatChanges recomputes each change's window (contract §7.8). It
// cuts with meta self_wxid, the self the index was built with: a new self
// wxid is WechatDue's to notice. The Runner calls it only while the index
// is ready.
func (b *Builder) ApplyWechatChanges(ctx context.Context, changes []wechat.Change) error {
	st := b.c.wechatState()
	if st.Store == nil || len(changes) == 0 {
		return nil
	}
	self, err := b.c.Index.Meta(MetaSelf)
	if err != nil {
		return err
	}
	loc := b.c.homeZone()
	read := false
	for _, c := range changes {
		if err := ctx.Err(); err != nil {
			return err
		}
		kind, counted := wechat.ChatKindOf(c.ChatID)
		if !counted {
			continue
		}
		stored, err := wxReadSegments(b.c.Index.DB(), `chat_id = ? ORDER BY start_at`, c.ChatID)
		if err != nil {
			return err
		}
		from, to := Window(stored, c.MinAt, c.MaxAt, loc)
		// The tally before the rows, so it can only lag them (§14.4 item 11).
		tally, err := st.Store.ChatTallyOf(c.ChatID)
		if err != nil {
			return b.wechatReadFailed(fmt.Errorf("chat tally: %w", err))
		}
		rows, err := st.Store.ChatMessageRows(c.ChatID, from, to)
		if err != nil {
			return b.wechatReadFailed(fmt.Errorf("chat rows: %w", err))
		}
		read = true
		lib, err := b.wxLibraryImages(c.ChatID)
		if err != nil {
			return err
		}
		segs := CutSegments(rows, kind, self, loc, lib.of(c.ChatID))
		span := &[2]int64{from, to}
		if err := b.replaceChat(c.ChatID, span, segs, ChatDaysOf(rows, segs, kind, self, loc), tally); err != nil {
			return err
		}
	}
	return b.wechatDone(read)
}

// ReconcileWechat compares ChatTallies with chat_marks and recomputes every
// chat that differs, whole; chats gone from wechat.db lose their rows.
// Returns how many chats it recomputed.
func (b *Builder) ReconcileWechat(ctx context.Context) (int, error) {
	st := b.c.wechatState()
	if st.Store == nil {
		return 0, nil
	}
	tallies, err := st.Store.ChatTallies()
	if err != nil {
		return 0, b.wechatReadFailed(fmt.Errorf("chat tallies: %w", err))
	}
	marks, err := wxMarks(b.c.Index.DB())
	if err != nil {
		return 0, err
	}
	var redo []string
	for chatID, t := range tallies {
		if _, counted := wechat.ChatKindOf(chatID); counted && marks[chatID] != t {
			redo = append(redo, chatID)
		}
	}
	for chatID := range marks {
		if _, ok := tallies[chatID]; !ok {
			redo = append(redo, chatID)
		}
	}
	sort.Strings(redo)
	if len(redo) > 0 {
		self, err := b.c.Index.Meta(MetaSelf)
		if err != nil {
			return 0, err
		}
		lib, err := b.wxLibraryImages("")
		if err != nil {
			return 0, err
		}
		loc := b.c.homeZone()
		for i, chatID := range redo {
			if err := ctx.Err(); err != nil {
				return i, err
			}
			rows, err := st.Store.ChatMessageRows(chatID, 0, math.MaxInt64)
			if err != nil {
				return i, b.wechatReadFailed(fmt.Errorf("chat rows: %w", err))
			}
			kind, _ := wechat.ChatKindOf(chatID)
			segs := CutSegments(rows, kind, self, loc, lib.of(chatID))
			if err := b.replaceChat(chatID, nil, segs, ChatDaysOf(rows, segs, kind, self, loc), tallies[chatID]); err != nil {
				return i, err
			}
		}
	}
	return len(redo), b.wechatDone(true)
}

// replaceChat writes one chat's recomputed rows in one transaction: its
// segments starting within span (all of them when span is nil) and its
// chat_days of span's days (all) are replaced by segs and days; days.wx_*
// of every day either touched are rewritten; its mark becomes tally (gone
// when tally has no messages). With a span, the mark moves only when the
// chat's segments then hold tally.Messages messages: rows outside the span
// that were never cut (stored while no hook was set) keep the old mark, so
// ReconcileWechat recomputes the chat whole (§14.4 item 11).
func (b *Builder) replaceChat(chatID string, span *[2]int64, segs []Segment, days []ChatDay, tally wechat.ChatTally) error {
	loc, now := b.c.homeZone(), b.c.nowTime().Unix()
	segWhere, dayWhere := `chat_id = ?`, `chat_id = ?`
	segArgs, dayArgs := []any{chatID}, []any{chatID}
	if span != nil {
		segWhere += ` AND start_at BETWEEN ? AND ?`
		segArgs = append(segArgs, span[0], span[1])
		dayWhere += ` AND day BETWEEN ? AND ?`
		dayArgs = append(dayArgs, DayOfUnix(span[0], loc), DayOfUnix(span[1], loc))
	}
	return b.c.Index.tx(func(tx *sql.Tx) error {
		w, err := newWxWriter(tx)
		if err != nil {
			return err
		}
		defer w.close()
		if err := w.touchStored(`SELECT day FROM chat_days WHERE `+dayWhere, dayArgs...); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM segments WHERE `+segWhere, segArgs...); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM chat_days WHERE `+dayWhere, dayArgs...); err != nil {
			return err
		}
		if err := w.insert(segs, days); err != nil {
			return err
		}
		if err := w.rewriteDays(now); err != nil {
			return err
		}
		if span != nil {
			var cut int
			if err := tx.QueryRow(`SELECT coalesce(sum(total), 0) FROM segments WHERE chat_id = ?`, chatID).Scan(&cut); err != nil {
				return err
			}
			if cut != tally.Messages {
				return nil
			}
		}
		return wxWriteMark(tx, chatID, tally)
	})
}

// wechatReadFailed sets the wechat failure flag after a store read failed
// in ApplyWechatChanges or ReconcileWechat: the sources row turns error and
// the index keeps its WeChat rows as they are. It returns err.
func (b *Builder) wechatReadFailed(err error) error {
	b.failed[SourceWechat] = true
	if serr := b.RefreshSources(); serr != nil {
		return errors.Join(err, serr)
	}
	return err
}

// wechatDone ends an ApplyWechatChanges or ReconcileWechat: when it read
// the store, the wechat failure flag is cleared; then every sources row is
// refreshed, so each reflects its source as it is now (the wechat row's
// state, day span and synced_at, and any other row whose source moved since
// the last refresh). Only rows that differ are written.
func (b *Builder) wechatDone(read bool) error {
	if read {
		delete(b.failed, SourceWechat)
	}
	return b.RefreshSources()
}

// ResetWechat empties segments, chat_days and chat_marks, sets every
// days.wx_* to 0 and wx_mine, wx_private_mine, wx_group_mine to NULL,
// deletes days rows left with no data and no trip, and writes
// state=building, wechat_done_from="", rebuild_reason=reason, in one tx.
func (b *Builder) ResetWechat(reason string) error {
	now := b.c.nowTime().Unix()
	return b.c.Index.tx(func(tx *sql.Tx) error {
		for _, q := range []string{`DELETE FROM segments`, `DELETE FROM chat_days`, `DELETE FROM chat_marks`} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE days SET `+wxClearedSQL+`, updated_at = ? WHERE `+wxHeldSQL, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM days WHERE ` + wxEmptyDaySQL); err != nil {
			return err
		}
		for _, kv := range [][2]string{{MetaState, StateBuilding}, {MetaWechatDoneFrom, ""}, {MetaRebuildReason, reason}} {
			if err := setMetaTx(tx, kv[0], kv[1]); err != nil {
				return err
			}
		}
		return nil
	})
}

// WechatDue says whether the WeChat side needs a rebuild: ReasonSelf when
// the store's Self() wxid differs from meta self_wxid; ReasonBackfill when
// BackfillState() ends in "=done" and differs from meta wechat_reparse;
// "" otherwise (or without a store).
func (b *Builder) WechatDue() (string, error) {
	st := b.c.wechatState()
	if st.Store == nil {
		return "", nil
	}
	meta, err := b.c.Index.MetaAll()
	if err != nil {
		return "", err
	}
	_, self, err := st.Store.Self()
	if err != nil {
		return "", fmt.Errorf("self account: %w", err)
	}
	if self != meta[MetaSelf] {
		return ReasonSelf, nil
	}
	backfill, err := st.Store.BackfillState()
	if err != nil {
		return "", fmt.Errorf("backfill state: %w", err)
	}
	if strings.HasSuffix(backfill, "=done") && backfill != meta[MetaWechatReparse] {
		return ReasonBackfill, nil
	}
	return "", nil
}

// The WeChat columns of a days row (contract §7.3 steps 5–6).
const (
	// wxClearedSQL is what a day without chat_days rows holds.
	wxClearedSQL = `wx_total = 0, wx_mine = NULL, wx_private = 0, wx_private_mine = NULL,
		wx_group = 0, wx_group_mine = NULL, wx_private_chats = 0, wx_group_chats = 0`
	// wxHeldSQL is true for a row holding any WeChat value.
	wxHeldSQL = `(wx_total != 0 OR wx_private != 0 OR wx_group != 0 OR wx_private_chats != 0 OR wx_group_chats != 0
		OR wx_mine IS NOT NULL OR wx_private_mine IS NOT NULL OR wx_group_mine IS NOT NULL)`
	// wxEmptyDaySQL is true for a row left without data and without a trip.
	wxEmptyDaySQL = `photo_items = 0 AND wx_total = 0 AND transcripts = 0 AND recordings = 0 AND events = 0 AND trip_id IS NULL`
)

// wxWriter inserts segments and chat_days rows in one transaction and
// rewrites days.wx_* of the days it touched.
type wxWriter struct {
	tx       *sql.Tx
	seg, day *sql.Stmt
	touched  map[string]bool
}

func newWxWriter(tx *sql.Tx) (*wxWriter, error) {
	seg, err := tx.Prepare(`INSERT INTO segments (chat_id, start_local_id, end_local_id, day, end_day, start_at, end_at,
		kind, total, mine, first_mine, kinds) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return nil, err
	}
	day, err := tx.Prepare(`INSERT INTO chat_days (chat_id, day, kind, total, mine, first_at, last_at, segments, big_segments)
		VALUES (?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		seg.Close()
		return nil, err
	}
	return &wxWriter{tx: tx, seg: seg, day: day, touched: map[string]bool{}}, nil
}

func (w *wxWriter) close() {
	w.seg.Close()
	w.day.Close()
}

// insert writes segs and days; days' days are touched.
func (w *wxWriter) insert(segs []Segment, days []ChatDay) error {
	for _, s := range segs {
		kinds, err := json.Marshal(s.Kinds)
		if err != nil {
			return err
		}
		var mine, first any
		if s.Mine != nil {
			mine = *s.Mine
		}
		if s.FirstMine != nil {
			first = 0
			if *s.FirstMine {
				first = 1
			}
		}
		if _, err := w.seg.Exec(s.ChatID, s.StartLocalID, s.EndLocalID, s.Day, s.EndDay, s.StartAt, s.EndAt,
			s.Kind, s.Total, mine, first, string(kinds)); err != nil {
			return err
		}
	}
	for _, d := range days {
		var mine any
		if d.Mine != nil {
			mine = *d.Mine
		}
		if _, err := w.day.Exec(d.ChatID, d.Day, d.Kind, d.Total, mine, d.FirstAt, d.LastAt, d.Segments, d.BigSegments); err != nil {
			return err
		}
		w.touched[d.Day] = true
	}
	return nil
}

// touchSpan touches every day from first to last.
func (w *wxWriter) touchSpan(first, last string) {
	for d := first; d != "" && d <= last; d = AddDays(d, 1) {
		w.touched[d] = true
	}
}

// touchStored touches the days a SELECT day query lists (the rows about to go).
func (w *wxWriter) touchStored(query string, args ...any) error {
	rows, err := w.tx.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return err
		}
		w.touched[d] = true
	}
	return rows.Err()
}

// rewriteDays sets days.wx_* of every touched day from all its chat_days
// rows (contract §7.3 step 5), creating a missing days row; a day left
// without chat_days rows gets wxClearedSQL, and its row goes when it holds
// nothing else (step 6).
func (w *wxWriter) rewriteDays(now int64) error {
	days := make([]string, 0, len(w.touched))
	for d := range w.touched {
		days = append(days, d)
	}
	sort.Strings(days)
	for _, d := range days {
		sum, err := wxSumDay(w.tx, d)
		if err != nil {
			return err
		}
		if sum.chats == 0 {
			if _, err := w.tx.Exec(`UPDATE days SET `+wxClearedSQL+`, updated_at = ? WHERE day = ? AND `+wxHeldSQL, now, d); err != nil {
				return err
			}
			if _, err := w.tx.Exec(`DELETE FROM days WHERE day = ? AND `+wxEmptyDaySQL, d); err != nil {
				return err
			}
			continue
		}
		if _, err := w.tx.Exec(`INSERT INTO days (day, wx_total, wx_mine, wx_private, wx_private_mine, wx_group, wx_group_mine,
			wx_private_chats, wx_group_chats, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(day) DO UPDATE SET wx_total=excluded.wx_total, wx_mine=excluded.wx_mine,
			wx_private=excluded.wx_private, wx_private_mine=excluded.wx_private_mine, wx_group=excluded.wx_group,
			wx_group_mine=excluded.wx_group_mine, wx_private_chats=excluded.wx_private_chats,
			wx_group_chats=excluded.wx_group_chats, updated_at=excluded.updated_at`,
			d, sum.total, sum.mine, sum.private, sum.privateMine, sum.group, sum.groupMine,
			sum.privateChats, sum.groupChats, now); err != nil {
			return err
		}
	}
	return nil
}

// wxDaySum is one day's days.wx_* (contract §7.3 step 5): private counts the
// private and self (文件传输助手) chats; a mine sum is NULL when any row it
// sums has mine NULL, and 0 over no rows.
type wxDaySum struct {
	chats                        int
	total, private, group        int
	privateChats, groupChats     int
	mine, privateMine, groupMine sql.NullInt64
}

func wxSumDay(tx *sql.Tx, day string) (wxDaySum, error) {
	s := wxDaySum{mine: sql.NullInt64{Valid: true}, privateMine: sql.NullInt64{Valid: true}, groupMine: sql.NullInt64{Valid: true}}
	rows, err := tx.Query(`SELECT kind, total, mine FROM chat_days WHERE day = ?`, day)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	add := func(sum *sql.NullInt64, mine sql.NullInt64) {
		sum.Valid = sum.Valid && mine.Valid
		sum.Int64 += mine.Int64
	}
	for rows.Next() {
		var kind string
		var total int
		var mine sql.NullInt64
		if err := rows.Scan(&kind, &total, &mine); err != nil {
			return s, err
		}
		s.chats++
		s.total += total
		add(&s.mine, mine)
		if kind == wechat.ChatGroup {
			s.group += total
			s.groupChats++
			add(&s.groupMine, mine)
		} else {
			s.private += total
			s.privateChats++
			add(&s.privateMine, mine)
		}
	}
	return s, rows.Err()
}

// wxRecount sets segments and big_segments of chatID's chat_days from first
// to last from the segments table (after a cross-month merge).
func wxRecount(tx *sql.Tx, chatID, first, last string) error {
	_, err := tx.Exec(`UPDATE chat_days SET
		segments = (SELECT count(*) FROM segments s WHERE s.chat_id = chat_days.chat_id
			AND s.day <= chat_days.day AND s.end_day >= chat_days.day),
		big_segments = (SELECT count(*) FROM segments s WHERE s.chat_id = chat_days.chat_id
			AND s.day <= chat_days.day AND s.end_day >= chat_days.day AND s.total >= ?)
		WHERE chat_id = ? AND day BETWEEN ? AND ?`, BigSegment, chatID, first, last)
	return err
}

// wxQuerier is a *sql.DB or a *sql.Tx.
type wxQuerier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// wxReadSegments reads stored segments: SELECT … FROM segments WHERE <where>.
func wxReadSegments(q wxQuerier, where string, args ...any) ([]Segment, error) {
	rows, err := q.Query(`SELECT chat_id, start_local_id, end_local_id, day, end_day, start_at, end_at, kind, total,
		mine, first_mine, kinds FROM segments WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Segment
	for rows.Next() {
		var s Segment
		var mine, first sql.NullInt64
		var kinds string
		if err := rows.Scan(&s.ChatID, &s.StartLocalID, &s.EndLocalID, &s.Day, &s.EndDay, &s.StartAt, &s.EndAt,
			&s.Kind, &s.Total, &mine, &first, &kinds); err != nil {
			return nil, err
		}
		if mine.Valid {
			n := int(mine.Int64)
			s.Mine = &n
		}
		if first.Valid {
			f := first.Int64 == 1
			s.FirstMine = &f
		}
		s.Kinds = map[string]int{}
		if err := json.Unmarshal([]byte(kinds), &s.Kinds); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// wxMarks reads chat_marks.
func wxMarks(db *sql.DB) (map[string]wechat.ChatTally, error) {
	rows, err := db.Query(`SELECT chat_id, messages, last_local_id, last_at FROM chat_marks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]wechat.ChatTally{}
	for rows.Next() {
		var chatID string
		var t wechat.ChatTally
		if err := rows.Scan(&chatID, &t.Messages, &t.LastLocalID, &t.LastAt); err != nil {
			return nil, err
		}
		out[chatID] = t
	}
	return out, rows.Err()
}

// wxWriteMark sets chatID's mark to t, or deletes it when t has no messages.
func wxWriteMark(tx *sql.Tx, chatID string, t wechat.ChatTally) error {
	if t.Messages == 0 {
		_, err := tx.Exec(`DELETE FROM chat_marks WHERE chat_id = ?`, chatID)
		return err
	}
	_, err := tx.Exec(`INSERT INTO chat_marks (chat_id, messages, last_local_id, last_at) VALUES (?,?,?,?)
		ON CONFLICT(chat_id) DO UPDATE SET messages=excluded.messages, last_local_id=excluded.last_local_id,
		last_at=excluded.last_at`, chatID, t.Messages, t.LastLocalID, t.LastAt)
	return err
}

// wxLibrary is photo_wechat: chat → local ids of messages whose image is a
// library photo.
type wxLibrary map[string]map[int64]bool

// of is CutSegments' libraryImage for one chat.
func (l wxLibrary) of(chatID string) func(localID int64) bool {
	ids := l[chatID]
	return func(localID int64) bool { return ids[localID] }
}

// wxLibraryImages reads photo_wechat, every chat's when chatID is "".
func (b *Builder) wxLibraryImages(chatID string) (wxLibrary, error) {
	query, args := `SELECT chat_id, local_id FROM photo_wechat`, []any{}
	if chatID != "" {
		query, args = query+` WHERE chat_id = ?`, append(args, chatID)
	}
	rows, err := b.c.Index.DB().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := wxLibrary{}
	for rows.Next() {
		var chat string
		var localID int64
		if err := rows.Scan(&chat, &localID); err != nil {
			return nil, err
		}
		if out[chat] == nil {
			out[chat] = map[int64]bool{}
		}
		out[chat][localID] = true
	}
	return out, rows.Err()
}
