package timeline

import (
	"database/sql"
	"strconv"
)

// sourceRow is one sources row.
type sourceRow struct {
	Source, State, FirstDay, LastDay string
	SyncedAt                         int64
	Note                             string
}

// RefreshSources rewrites the sources rows (contract §7.9), the wechat row
// included (wechatSourceRow). A source whose latest read failed (the
// Builder's failure flag) is written as error. Counts and day spans come
// from the index; synced_at comes from the source's latest successful read
// in this process, else the stored row keeps it. Only rows whose values
// differ are written, so a call that changes nothing writes nothing.
func (b *Builder) RefreshSources() error { return b.refreshSources(false) }

// refreshSources is RefreshSources. idle says the caller wrote nothing else
// (a photo refresh that changed no day): the wechat row is then not
// rewritten for its synced_at alone. While a store is up the Service reads
// LastRunAt live (§7.9) and the syncer passes every few minutes, so an idle
// refresh writes nothing: Gen does not move and the snapshot does not copy.
func (b *Builder) refreshSources(idle bool) error {
	db := b.c.Index.DB()
	stored, err := readSourceRows(db)
	if err != nil {
		return err
	}
	var rows []sourceRow
	for _, spec := range []struct {
		source string
		from   string // the FROM … WHERE … of the rows that count as data
	}{
		{SourcePhoto, `FROM days WHERE photo_items > 0`},
		{SourceTranscript, `FROM transcript_items WHERE chars > 0`},
		{SourceRecording, `FROM transcript_items WHERE kind = 'recording'`},
		{SourceCalendar, `FROM days WHERE events > 0`},
	} {
		n, first, last, err := sourceSpan(db, spec.from)
		if err != nil {
			return err
		}
		r := sourceRow{Source: spec.source, State: SourceEmpty, FirstDay: first, LastDay: last,
			SyncedAt: b.syncedOr(spec.source, stored)}
		if n > 0 {
			r.State = SourceOK
		}
		if spec.source == SourceCalendar && b.c.Users == nil {
			r.State = SourceOff
		}
		rows = append(rows, r)
	}
	rows = append(rows, b.peopleSourceRow())
	for i, r := range rows {
		if b.failed[r.Source] {
			old, ok := stored[r.Source]
			if !ok {
				old = sourceRow{Source: r.Source}
			}
			old.State = SourceError
			rows[i] = old
		}
	}
	wx, ok, err := b.wechatSourceRow(db, stored)
	if err != nil {
		return err
	}
	if ok {
		old, had := stored[SourceWechat]
		same := wx
		same.SyncedAt = old.SyncedAt
		if idle && had && same == old {
			wx = old
		}
		rows = append(rows, wx)
	}
	return writeSourceRows(b.c.Index, stored, rows)
}

// wechatSourceRow is the wechat row as it should read now (contract §7.9),
// and false when there is none to write. WeChat off or its start failed
// (no store, not starting): off, keeping the stored day span and synced_at,
// whatever the failure flag says. Still starting: the stored row as it is,
// none when none is stored, so the first seconds after a boot do not read
// as "not running". With a store it is error while the wechat failure flag
// is set (the stored fields kept); else ok when some day has WeChat
// messages, empty when none does, with synced_at the syncer's last pass
// (the stored value before the first pass of this process).
func (b *Builder) wechatSourceRow(db *sql.DB, stored map[string]sourceRow) (sourceRow, bool, error) {
	old, ok := stored[SourceWechat]
	st := b.c.wechatState()
	if st.Store == nil && st.On && st.Starting {
		return old, ok, nil
	}
	if !ok {
		old = sourceRow{Source: SourceWechat}
	}
	if st.Store == nil {
		old.State, old.Note = SourceOff, ""
		return old, true, nil
	}
	if b.failed[SourceWechat] {
		old.State = SourceError
		return old, true, nil
	}
	n, first, last, err := sourceSpan(db, `FROM days WHERE wx_total > 0`)
	if err != nil {
		return sourceRow{}, false, err
	}
	r := sourceRow{Source: SourceWechat, State: SourceEmpty, FirstDay: first, LastDay: last, SyncedAt: old.SyncedAt}
	if n > 0 {
		r.State = SourceOK
	}
	if !st.LastRunAt.IsZero() {
		r.SyncedAt = st.LastRunAt.Unix()
	}
	return r, true, nil
}

// peopleSourceRow is the people row as 人物识别 reports itself now.
func (b *Builder) peopleSourceRow() sourceRow {
	var p PeopleProgress
	if b.c.People != nil {
		p = b.c.People.PeopleProgress()
	}
	if !p.Available {
		return sourceRow{Source: SourcePeople, State: SourceOff, Note: "人物识别已关闭"}
	}
	r := sourceRow{Source: SourcePeople, State: SourceOK}
	if !p.Ready {
		r.Note = "人物识别进行中（" + sourceThousands(p.Done) + "/" + sourceThousands(p.Total) + "）"
	}
	return r
}

// syncedOr is the synced_at the source's latest successful read saw, else
// the stored row's.
func (b *Builder) syncedOr(source string, stored map[string]sourceRow) int64 {
	if at, ok := b.synced[source]; ok {
		return at
	}
	return stored[source].SyncedAt
}

// sourceSpan counts the rows of from and their first and last day.
func sourceSpan(db *sql.DB, from string) (n int, first, last string, err error) {
	err = db.QueryRow(`SELECT count(*), coalesce(min(day),''), coalesce(max(day),'') `+from).Scan(&n, &first, &last)
	return n, first, last, err
}

// readSourceRows reads every sources row by source.
func readSourceRows(db *sql.DB) (map[string]sourceRow, error) {
	rows, err := db.Query(`SELECT source, state, first_day, last_day, synced_at, note FROM sources`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]sourceRow{}
	for rows.Next() {
		var r sourceRow
		if err := rows.Scan(&r.Source, &r.State, &r.FirstDay, &r.LastDay, &r.SyncedAt, &r.Note); err != nil {
			return nil, err
		}
		out[r.Source] = r
	}
	return out, rows.Err()
}

// writeSourceRows writes the rows of want that differ from stored, in one
// tx; nothing when none differs.
func writeSourceRows(x *Index, stored map[string]sourceRow, want []sourceRow) error {
	var changed []sourceRow
	for _, r := range want {
		if old, ok := stored[r.Source]; !ok || old != r {
			changed = append(changed, r)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	return x.tx(func(tx *sql.Tx) error {
		for _, r := range changed {
			if _, err := tx.Exec(`INSERT INTO sources (source, state, first_day, last_day, synced_at, note) VALUES (?,?,?,?,?,?)
				ON CONFLICT(source) DO UPDATE SET state=excluded.state, first_day=excluded.first_day,
				last_day=excluded.last_day, synced_at=excluded.synced_at, note=excluded.note`,
				r.Source, r.State, r.FirstDay, r.LastDay, r.SyncedAt, r.Note); err != nil {
				return err
			}
		}
		return nil
	})
}

// sourceThousands writes n with "," every three digits from 1,000 up.
func sourceThousands(n int) string {
	s := strconv.Itoa(n)
	if n < 0 {
		return "-" + sourceThousands(-n)
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
