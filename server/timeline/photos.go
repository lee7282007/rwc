package timeline

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// RefreshReport is what one photo-side refresh did.
type RefreshReport struct {
	ChangedDays   int // days rows rewritten (fingerprint changed, or touched by a changed moment)
	TripsRebuilt  bool
	MediaRebuilt  bool            // photo_wechat, photo_chat_media, undated_media rebuilt
	Windows       []wechat.Change // chats whose message images changed library status; the Runner applies them
	PeopleCleared bool            // step 2 cleared people rows the index still held; the Runner snapshots (contract §7.10)
}

// refreshTranscript is one transcript_items row.
type refreshTranscript struct {
	Kind, MediaID, Day string
	At, DurationMs     int64
	Status             string
	Chars              int
}

// refreshEvents is one day's live events: how many, and the latest update (unix).
type refreshEvents struct {
	Count int
	At    int64
}

// refreshDay is one day of the photo side as this refresh computes it.
type refreshDay struct {
	items, videos, gps, moments int
	shots                       map[string]bool            // shot keys ("连拍算一张")
	people                      map[string]map[string]bool // person → shot keys
	spots                       map[string]map[string]bool // place key → shot keys
	transcripts                 []refreshTranscript        // video and recording rows
	recordings                  int
	events                      refreshEvents
	lines                       []string // fingerprint lines (contract §7.7 step 5)
}

// refreshStored is a days row's photo-side state as the index holds it.
type refreshStored struct {
	fp     string
	away   sql.NullInt64
	awayKm sql.NullFloat64
}

// refreshSpan is a stored moment's or trip's id and days.
type refreshSpan struct {
	ID, Day, EndDay string
}

// RefreshPhotos is the photo side (contract §7.7). rehome recomputes the
// home cell and country (full build and nightly reconcile); a moved home
// rebuilds every trip. A failing source other than the photo list falls back
// to the index and is not an error; the error is returned only when the
// photo list (LibraryPhotos, BurstReps) or the index itself fails. Unless
// the index fails, it ends with the sources rows (§7.9), whether or not a
// day changed.
func (b *Builder) RefreshPhotos(ctx context.Context, rehome bool) (RefreshReport, error) {
	var rep RefreshReport
	if err := ctx.Err(); err != nil {
		return rep, err
	}
	home := b.c.homeZone()

	// Step 1: the photo list first; without it nothing here can be recomputed.
	photos, err := b.c.DB.LibraryPhotos()
	var reps map[string]string
	if err == nil {
		reps, err = b.c.DB.BurstReps()
	}
	if err != nil {
		b.failRead(SourcePhoto, err)
		if serr := b.refreshSources(true); serr != nil {
			return rep, serr
		}
		return rep, fmt.Errorf("photo list: %w", err)
	}
	b.readOK(SourcePhoto)
	b.synced[SourcePhoto] = 0
	for _, p := range photos {
		b.synced[SourcePhoto] = max(b.synced[SourcePhoto], p.CreatedAt.Unix())
	}
	// Step 1, the other sources: each falls back to the index when its read fails.
	people, peopleOn, err := b.readPeople()
	if err != nil {
		return rep, err
	}
	transcripts, err := b.readTranscripts(photos, home)
	if err != nil {
		return rep, err
	}
	events, err := b.readEvents(home)
	if err != nil {
		return rep, err
	}

	// Step 2: people unavailable → the index forgets them.
	wrote := false
	if !peopleOn {
		if wrote, err = b.clearPeopleIfAny(); err != nil {
			return rep, err
		}
		rep.PeopleCleared = wrote
	}

	// Step 3: photos also in WeChat (contract §7.6).
	rebuilt, windows, err := b.refreshWechatMedia(photos)
	if err != nil {
		log.Printf("timeline: refresh: %s: %v", SourceWechat, err)
	}
	rep.MediaRebuilt, rep.Windows = rebuilt, windows
	wrote = wrote || rebuilt
	shared, err := b.storedShared()
	if err != nil {
		return rep, err
	}

	// Steps 4–6: compute the photo side and what changed.
	items := make([]Item, 0, len(photos))
	for _, p := range photos {
		it := Item{ID: p.ID, At: PhotoTime(p).Unix(), Video: strings.HasPrefix(p.MimeType, "video/"), Rep: reps[p.ID],
			People: people[p.ID], Shared: shared[p.ID]}
		if key, ok := library.PlaceKey(p.Latitude, p.Longitude); ok {
			it.PlaceKey, it.Lat, it.Lon = key, *p.Latitude, *p.Longitude
		}
		items = append(items, it)
	}
	plan, err := b.planPhotos(items, transcripts, events, home, rehome)
	if err != nil {
		return rep, err
	}
	if len(plan.changed) == 0 && !plan.tripsDirty && plan.country == plan.oldCountry {
		// No day changed, but a source's row may have: 人物识别's progress,
		// WeChat off or failed since the last run, a calendar sync without a
		// new event, a failure flag (§7.9). Only rows that differ are written.
		return rep, b.refreshSources(!wrote)
	}
	if err := ctx.Err(); err != nil {
		return rep, err
	}

	// Step 7: one transaction.
	now := b.c.nowTime().Unix()
	if err := b.c.Index.tx(func(tx *sql.Tx) error { return plan.write(tx, now) }); err != nil {
		return rep, err
	}
	rep.ChangedDays, rep.TripsRebuilt = len(plan.changed), plan.tripsDirty
	return rep, b.RefreshSources()
}

// photoPlan is one refresh's computed photo side, and what it rewrites.
type photoPlan struct {
	days          map[string]*refreshDay
	fps           map[string]string // day → fingerprint
	moments       []Moment
	storedMoments []refreshSpan
	stored        map[string]refreshStored
	changed       map[string]bool // C' (contract §7.7 step 6)
	dist          map[string]float64
	trips         []TripSpan
	cell, country string // the home after this refresh
	oldCountry    string
	homeMoved     bool
	tripsDirty    bool
}

// planPhotos is contract §7.7 steps 4–6 and the trips decision: every day's
// photo side and fingerprint, the home (recomputed when rehome), the days
// whose fingerprint changed closed over moments, and whether trips change.
func (b *Builder) planPhotos(items []Item, transcripts []refreshTranscript, events map[string]refreshEvents,
	home *time.Location, rehome bool) (*photoPlan, error) {
	p := &photoPlan{moments: CutMoments(items, home), fps: map[string]string{}, changed: map[string]bool{}}
	var gps []GPSPhoto
	p.days, gps = refreshDays(items, p.moments, transcripts, events, home)
	for d, agg := range p.days {
		p.fps[d] = refreshFingerprint(agg.lines)
	}

	// Home: recomputed only when asked (contract §7.5 step 2).
	oldCell, err := b.c.Index.Meta(MetaHomeCell)
	if err != nil {
		return nil, err
	}
	if p.oldCountry, err = b.c.Index.Meta(MetaHomeCountry); err != nil {
		return nil, err
	}
	p.cell, p.country = oldCell, p.oldCountry
	if rehome {
		p.cell, p.country = b.homeFromPhotos(items, gps, oldCell, p.oldCountry)
	}
	if c, ok := ParseCell(p.cell); ok {
		p.dist = DayDistances(gps, c)
	}
	p.homeMoved = p.cell != oldCell

	// Steps 5–6: the days whose fingerprint changed, closed over moments.
	if p.stored, err = b.storedDays(); err != nil {
		return nil, err
	}
	for d, fp := range p.fps {
		if p.stored[d].fp != fp {
			p.changed[d] = true
		}
	}
	for d, s := range p.stored {
		if _, ok := p.fps[d]; !ok && s.fp != "" {
			p.changed[d] = true
		}
	}
	if p.storedMoments, err = b.storedSpans(`SELECT moment_id, day, end_day FROM moments`); err != nil {
		return nil, err
	}
	spans := append([]refreshSpan(nil), p.storedMoments...)
	for _, m := range p.moments {
		spans = append(spans, refreshSpan{ID: m.ID, Day: m.Day, EndDay: m.EndDay})
	}
	refreshClosure(p.changed, spans)

	// Trips (contract §7.5 step 5): rewritten when the home moved or a day's
	// away state changed, and when a changed day lies in a trip, whose photo
	// count and distance follow its days.
	p.trips = FindTrips(p.dist)
	storedTrips, err := b.storedSpans(`SELECT trip_id, start_day, end_day FROM trips`)
	if err != nil {
		return nil, err
	}
	p.tripsDirty = p.homeMoved
	for d := range p.changed {
		away, _ := p.awayOf(d)
		if away != p.stored[d].away || refreshInSpans(d, storedTrips) || refreshInTrips(d, p.trips) {
			p.tripsDirty = true
			break
		}
	}
	return p, nil
}

// awayOf is a day's away state (1 away, 0 home) and median distance; both
// NULL for a day without GPS photos or without a home.
func (p *photoPlan) awayOf(d string) (sql.NullInt64, sql.NullFloat64) {
	km, ok := p.dist[d]
	if !ok {
		return sql.NullInt64{}, sql.NullFloat64{}
	}
	away := int64(0)
	if km > AwayKm {
		away = 1
	}
	return sql.NullInt64{Int64: away, Valid: true}, sql.NullFloat64{Float64: km, Valid: true}
}

// write is contract §7.7 step 7: moments touching the changed days, each
// changed day's rows, every day's away state when the home moved, trips,
// days left without data, and meta.
func (p *photoPlan) write(tx *sql.Tx, now int64) error {
	for _, s := range p.storedMoments {
		if refreshTouches(s.Day, s.EndDay, p.changed) {
			if err := refreshExec(tx, s.ID, `DELETE FROM moments WHERE moment_id = ?`,
				`DELETE FROM moment_photos WHERE moment_id = ?`, `DELETE FROM moment_people WHERE moment_id = ?`); err != nil {
				return err
			}
		}
	}
	for d := range p.changed {
		if err := refreshExec(tx, d, `DELETE FROM day_people WHERE day = ?`, `DELETE FROM day_spots WHERE day = ?`,
			`DELETE FROM transcript_items WHERE day = ?`); err != nil {
			return err
		}
	}
	for _, m := range p.moments {
		if refreshTouches(m.Day, m.EndDay, p.changed) {
			if err := refreshInsertMoment(tx, m); err != nil {
				return err
			}
		}
	}
	for d := range p.changed {
		away, awayKm := p.awayOf(d)
		if err := refreshWriteDay(tx, d, p.days[d], p.fps[d], away, awayKm, now); err != nil {
			return err
		}
	}
	if p.homeMoved {
		// Every day's away state depends on the home.
		for d, s := range p.stored {
			if away, awayKm := p.awayOf(d); !p.changed[d] && (away != s.away || awayKm != s.awayKm) {
				if _, err := tx.Exec(`UPDATE days SET away = ?, away_km = ? WHERE day = ?`, away, awayKm, d); err != nil {
					return err
				}
			}
		}
	}
	if p.tripsDirty {
		if err := refreshWriteTrips(tx, p.trips, p.days, now); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM days WHERE photo_items = 0 AND wx_total = 0 AND transcripts = 0
		AND recordings = 0 AND events = 0 AND trip_id IS NULL`); err != nil {
		return err
	}
	if err := setMetaTx(tx, MetaHomeCell, p.cell); err != nil {
		return err
	}
	if err := setMetaTx(tx, MetaHomeCountry, p.country); err != nil {
		return err
	}
	return setMetaTx(tx, MetaRefreshedAt, strconv.FormatInt(now, 10))
}

// failRead logs a failed source read and sets its failure flag.
func (b *Builder) failRead(source string, err error) {
	log.Printf("timeline: refresh: %s: %v", source, err)
	b.failed[source] = true
}

// readOK clears a source's failure flag after a read that worked.
func (b *Builder) readOK(source string) { delete(b.failed, source) }

// readPeople is who is in each photo (canonical people ids, sorted). on is
// false while 人物识别 is unavailable: then nobody is read. A failed read
// falls back to moment_photos.people.
func (b *Builder) readPeople() (people map[string][]string, on bool, err error) {
	if b.c.People == nil || !b.c.People.PeopleProgress().Available {
		b.readOK(SourcePeople)
		return nil, false, nil
	}
	people, rerr := b.c.People.NamedPeopleByPhoto(b.c.Owner)
	if rerr == nil {
		b.readOK(SourcePeople)
		return people, true, nil
	}
	b.failRead(SourcePeople, rerr)
	rows, err := b.c.Index.DB().Query(`SELECT photo_id, people FROM moment_photos WHERE people != ''`)
	if err != nil {
		return nil, true, err
	}
	defer rows.Close()
	people = map[string][]string{}
	for rows.Next() {
		var id, list string
		if err := rows.Scan(&id, &list); err != nil {
			return nil, true, err
		}
		people[id] = strings.Split(list, ",")
	}
	return people, true, rows.Err()
}

// readTranscripts is the transcript_items rows: every video transcript with
// speech, and every recording (contract §7.7 step 4). A failed
// TranscriptStats keeps the stored video rows and each recording's stored
// status; a failed ListRecordings keeps the stored recording rows.
func (b *Builder) readTranscripts(photos []*model.Photo, home *time.Location) ([]refreshTranscript, error) {
	stored, err := b.storedTranscripts()
	if err != nil {
		return nil, err
	}
	storedRec := map[string]refreshTranscript{}
	var out []refreshTranscript
	stats, terr := b.c.DB.TranscriptStats()
	recs, rerr := b.c.DB.ListRecordings(b.c.Owner)
	for _, t := range stored {
		switch {
		case t.Kind == model.TranscriptRecording:
			storedRec[t.MediaID] = t
			if rerr != nil {
				out = append(out, t)
			}
		case terr != nil:
			out = append(out, t)
		}
	}
	recStat := map[string]refreshRecStatus{}
	if terr != nil {
		b.failRead(SourceTranscript, terr)
	} else {
		b.readOK(SourceTranscript)
		byID := make(map[string]*model.Photo, len(photos))
		for _, p := range photos {
			byID[p.ID] = p
		}
		b.synced[SourceTranscript] = 0
		for _, s := range stats {
			if s.Status == model.TranscriptDone {
				b.synced[SourceTranscript] = max(b.synced[SourceTranscript], s.UpdatedAt.Unix())
			}
			switch s.Kind {
			case model.TranscriptRecording:
				recStat[s.MediaID] = refreshRecStatus{s.Status, s.Chars}
			case model.TranscriptVideo:
				p := byID[s.MediaID]
				if p == nil || s.Status != model.TranscriptDone || s.Chars == 0 {
					continue
				}
				at := PhotoTime(p)
				out = append(out, refreshTranscript{Kind: model.TranscriptVideo, MediaID: s.MediaID, Day: DayOf(at, home),
					At: at.Unix(), DurationMs: s.DurationMs, Status: model.TranscriptDone, Chars: s.Chars})
			}
		}
	}
	if rerr != nil {
		b.failRead(SourceRecording, rerr)
		return out, nil
	}
	b.readOK(SourceRecording)
	b.synced[SourceRecording] = 0
	for _, r := range recs {
		b.synced[SourceRecording] = max(b.synced[SourceRecording], r.CreatedAt.Unix())
		row := refreshTranscript{Kind: model.TranscriptRecording, MediaID: r.ID, Day: DayOf(r.RecordedAt, home),
			At: r.RecordedAt.Unix(), DurationMs: r.DurationMs, Status: "none"}
		if terr != nil {
			if s, ok := storedRec[r.ID]; ok {
				row.Status, row.Chars = s.Status, s.Chars
			}
		} else if s, ok := recStat[r.ID]; ok {
			switch s.status {
			case model.TranscriptDone:
				row.Status, row.Chars = model.TranscriptDone, s.chars
			case model.TranscriptNoSpeech, model.TranscriptNoAudio:
				row.Status = model.TranscriptDone
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// refreshRecStatus is a recording transcript's status and length.
type refreshRecStatus struct {
	status string
	chars  int
}

// readEvents is each day's live events (contract §7.1): a timed one on its
// start's home-zone day, an all-day one on every date it covers. A failed
// read keeps each day's stored count and update time.
func (b *Builder) readEvents(home *time.Location) (map[string]refreshEvents, error) {
	out := map[string]refreshEvents{}
	if b.c.Users == nil {
		b.readOK(SourceCalendar)
		delete(b.synced, SourceCalendar)
		return out, nil
	}
	evs, _, err := b.c.Users.ListEvents(personal.EventFilter{Owner: b.c.Owner,
		From: time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC),
		Limit: 1 << 20, Location: home})
	var states []personal.SyncState
	if err == nil {
		states, err = b.c.Users.SyncStates(b.c.Owner, personal.KindCalendar)
	}
	if err != nil {
		b.failRead(SourceCalendar, err)
		rows, err := b.c.Index.DB().Query(`SELECT day, events, events_at FROM days WHERE events > 0`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var d string
			var e refreshEvents
			if err := rows.Scan(&d, &e.Count, &e.At); err != nil {
				return nil, err
			}
			out[d] = e
		}
		return out, rows.Err()
	}
	b.readOK(SourceCalendar)
	b.synced[SourceCalendar] = 0
	for _, st := range states {
		if !st.LastManifestAt.IsZero() {
			b.synced[SourceCalendar] = max(b.synced[SourceCalendar], st.LastManifestAt.Unix())
		}
	}
	add := func(d string, e personal.Event) {
		cur := out[d]
		cur.Count++
		cur.At = max(cur.At, e.UpdatedAt.Unix())
		out[d] = cur
	}
	for _, e := range evs {
		if !e.AllDay {
			if !e.Start.IsZero() {
				add(DayOf(e.Start, home), e)
			}
			continue
		}
		last := e.EndDate
		if last < e.StartDate {
			last = e.StartDate
		}
		for d, n := e.StartDate, 0; d != "" && d <= last && n < 3660; d, n = AddDays(d, 1), n+1 {
			add(d, e)
		}
	}
	return out, nil
}

// homeFromPhotos is contract §7.5 step 2: the home cell over every GPS photo and
// the most frequent named country among the photos in it. When the place
// names cannot be read, the stored home stays.
func (b *Builder) homeFromPhotos(items []Item, gps []GPSPhoto, oldCell, oldCountry string) (cell, country string) {
	var places map[string]library.Place
	if b.c.Places != nil {
		var err error
		if places, err = b.c.Places.PlaceIndex(); err != nil {
			log.Printf("timeline: refresh: places: %v", err)
			return oldCell, oldCountry
		}
	}
	home, ok := FindHome(gps)
	if !ok {
		return "", ""
	}
	cell = home.Key()
	n := map[string]int{}
	for _, it := range items {
		if it.PlaceKey == "" || CellOf(it.Lat, it.Lon).Key() != cell {
			continue
		}
		if p, ok := places[it.PlaceKey]; ok && p.Country != "" {
			n[p.Country]++
		}
	}
	for c, k := range n {
		if country == "" || k > n[country] || (k == n[country] && c < country) {
			country = c
		}
	}
	return cell, country
}

// clearPeopleIfAny runs ClearPeople when the index holds anything about who
// is in a photo; it reports whether it wrote.
func (b *Builder) clearPeopleIfAny() (bool, error) {
	var held bool
	if err := b.c.Index.DB().QueryRow(`SELECT EXISTS (SELECT 1 FROM day_people) OR EXISTS (SELECT 1 FROM moment_people)
		OR EXISTS (SELECT 1 FROM moment_photos WHERE people != '')`).Scan(&held); err != nil || !held {
		return false, err
	}
	return true, b.ClearPeople()
}

// refreshDays computes every day's photo side, and the GPS photos.
func refreshDays(items []Item, moments []Moment, transcripts []refreshTranscript, events map[string]refreshEvents,
	home *time.Location) (map[string]*refreshDay, []GPSPhoto) {
	days := map[string]*refreshDay{}
	day := func(d string) *refreshDay {
		if days[d] == nil {
			days[d] = &refreshDay{shots: map[string]bool{}, people: map[string]map[string]bool{}, spots: map[string]map[string]bool{}}
		}
		return days[d]
	}
	addShot := func(m map[string]map[string]bool, key, shot string) {
		if m[key] == nil {
			m[key] = map[string]bool{}
		}
		m[key][shot] = true
	}
	var gps []GPSPhoto
	for _, it := range items {
		dd := DayOfUnix(it.At, home)
		d, shot := day(dd), ShotKey(it)
		d.items++
		d.shots[shot] = true
		if it.Video {
			d.videos++
		}
		if it.PlaceKey != "" {
			d.gps++
			addShot(d.spots, it.PlaceKey, shot)
			gps = append(gps, GPSPhoto{Day: dd, Lat: it.Lat, Lon: it.Lon})
		}
		for _, person := range it.People {
			addShot(d.people, person, shot)
		}
		d.lines = append(d.lines, fmt.Sprintf("p|%s|%d|%s|%s|%s|%d|%d", it.ID, it.At, it.PlaceKey, it.Rep,
			strings.Join(it.People, ","), refreshBit(it.Video), refreshBit(it.Shared)))
	}
	for _, m := range moments {
		for d := m.Day; d != "" && d <= m.EndDay; d = AddDays(d, 1) {
			day(d).moments++
		}
	}
	for _, t := range transcripts {
		d := day(t.Day)
		d.transcripts = append(d.transcripts, t)
		d.lines = append(d.lines, fmt.Sprintf("t|%s|%s|%s|%d|%d", t.Kind, t.MediaID, t.Status, t.Chars, t.At))
		if t.Kind == model.TranscriptRecording {
			d.recordings++
			d.lines = append(d.lines, fmt.Sprintf("r|%s|%d|%d", t.MediaID, t.At, t.DurationMs))
		}
	}
	for dd, e := range events {
		if e.Count > 0 {
			d := day(dd)
			d.events = e
			d.lines = append(d.lines, fmt.Sprintf("e|%d|%d", e.Count, e.At))
		}
	}
	return days, gps
}

// refreshFingerprint is the hex sha256 of the lines sorted and joined by
// "\n"; "" without lines.
func refreshFingerprint(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	sorted := append([]string(nil), lines...)
	sort.Strings(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, "\n")))
	return hex.EncodeToString(sum[:])
}

func refreshBit(b bool) int {
	if b {
		return 1
	}
	return 0
}

// refreshClosure adds to changed every day of each moment that touches a
// changed day, until a pass adds none (contract §7.7 step 6).
func refreshClosure(changed map[string]bool, spans []refreshSpan) {
	for grew := true; grew; {
		grew = false
		for _, s := range spans {
			if !refreshTouches(s.Day, s.EndDay, changed) {
				continue
			}
			for d := s.Day; d != "" && d <= s.EndDay; d = AddDays(d, 1) {
				if !changed[d] {
					changed[d], grew = true, true
				}
			}
		}
	}
}

// refreshTouches reports whether a day from day to end is in set.
func refreshTouches(day, end string, set map[string]bool) bool {
	for d := day; d != "" && d <= end; d = AddDays(d, 1) {
		if set[d] {
			return true
		}
	}
	return false
}

func refreshInSpans(d string, spans []refreshSpan) bool {
	for _, s := range spans {
		if s.Day <= d && d <= s.EndDay {
			return true
		}
	}
	return false
}

func refreshInTrips(d string, trips []TripSpan) bool {
	for _, t := range trips {
		if t.Start <= d && d <= t.End {
			return true
		}
	}
	return false
}

// refreshExec runs each statement with the one argument.
func refreshExec(tx *sql.Tx, arg string, queries ...string) error {
	for _, q := range queries {
		if _, err := tx.Exec(q, arg); err != nil {
			return err
		}
	}
	return nil
}

// refreshInsertMoment writes a moment with its photos and people.
func refreshInsertMoment(tx *sql.Tx, m Moment) error {
	if _, err := tx.Exec(`INSERT INTO moments (moment_id, day, end_day, start_at, end_at, items, shots, videos, cover_id, place_key, shared)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`, m.ID, m.Day, m.EndDay, m.StartAt, m.EndAt, m.Items, m.Shots, m.Videos,
		m.CoverID, m.PlaceKey, m.Shared); err != nil {
		return err
	}
	for _, it := range m.Photos {
		if _, err := tx.Exec(`INSERT INTO moment_photos (moment_id, photo_id, at, place_key, people) VALUES (?,?,?,?,?)`,
			m.ID, it.ID, it.At, it.PlaceKey, strings.Join(it.People, ",")); err != nil {
			return err
		}
	}
	for person, n := range m.People {
		if _, err := tx.Exec(`INSERT INTO moment_people (moment_id, person_id, photos) VALUES (?,?,?)`, m.ID, person, n); err != nil {
			return err
		}
	}
	return nil
}

// refreshWriteDay rewrites one day's photo side: its days row (the WeChat
// columns and trip_id untouched), day_people, day_spots and transcript_items.
// The caller deleted the day's day_people, day_spots and transcript_items.
func refreshWriteDay(tx *sql.Tx, d string, agg *refreshDay, fp string, away sql.NullInt64, awayKm sql.NullFloat64, now int64) error {
	if agg == nil {
		agg = &refreshDay{}
	}
	withChars := 0
	for _, t := range agg.transcripts {
		if t.Chars > 0 {
			withChars++
		}
	}
	if _, err := tx.Exec(`INSERT INTO days (day, photo_items, photo_shots, videos, moments, gps_items, away, away_km,
		transcripts, recordings, events, events_at, photo_fp, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(day) DO UPDATE SET photo_items=excluded.photo_items, photo_shots=excluded.photo_shots,
		videos=excluded.videos, moments=excluded.moments, gps_items=excluded.gps_items, away=excluded.away,
		away_km=excluded.away_km, transcripts=excluded.transcripts, recordings=excluded.recordings,
		events=excluded.events, events_at=excluded.events_at, photo_fp=excluded.photo_fp, updated_at=excluded.updated_at`,
		d, agg.items, len(agg.shots), agg.videos, agg.moments, agg.gps, away, awayKm,
		withChars, agg.recordings, agg.events.Count, agg.events.At, fp, now); err != nil {
		return err
	}
	for person, shots := range agg.people {
		if _, err := tx.Exec(`INSERT INTO day_people (day, person_id, photos) VALUES (?,?,?)`, d, person, len(shots)); err != nil {
			return err
		}
	}
	for key, shots := range agg.spots {
		if _, err := tx.Exec(`INSERT INTO day_spots (day, place_key, photos) VALUES (?,?,?)`, d, key, len(shots)); err != nil {
			return err
		}
	}
	for _, t := range agg.transcripts {
		if _, err := tx.Exec(`INSERT INTO transcript_items (kind, media_id, day, at, duration_ms, status, chars) VALUES (?,?,?,?,?,?,?)`,
			t.Kind, t.MediaID, t.Day, t.At, t.DurationMs, t.Status, t.Chars); err != nil {
			return err
		}
	}
	return nil
}

// refreshWriteTrips rewrites every trip and days.trip_id (contract §7.5 step
// 5); a bridged day without a row gets one.
func refreshWriteTrips(tx *sql.Tx, trips []TripSpan, days map[string]*refreshDay, now int64) error {
	if _, err := tx.Exec(`DELETE FROM trips`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE days SET trip_id = NULL WHERE trip_id IS NOT NULL`); err != nil {
		return err
	}
	for _, t := range trips {
		id, photos := "t:"+t.Start, 0
		for d := t.Start; d != "" && d <= t.End; d = AddDays(d, 1) {
			if agg := days[d]; agg != nil {
				photos += len(agg.shots)
			}
			if _, err := tx.Exec(`INSERT INTO days (day, updated_at) VALUES (?, ?) ON CONFLICT(day) DO NOTHING`, d, now); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE days SET trip_id = ? WHERE day = ?`, id, d); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO trips (trip_id, start_day, end_day, days, bridged_days, max_km, photos) VALUES (?,?,?,?,?,?,?)`,
			id, t.Start, t.End, t.Days, t.Bridged, t.MaxKm, photos); err != nil {
			return err
		}
	}
	return nil
}

// storedDays reads every days row's fingerprint and away state.
func (b *Builder) storedDays() (map[string]refreshStored, error) {
	rows, err := b.c.Index.DB().Query(`SELECT day, photo_fp, away, away_km FROM days`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]refreshStored{}
	for rows.Next() {
		var d string
		var s refreshStored
		if err := rows.Scan(&d, &s.fp, &s.away, &s.awayKm); err != nil {
			return nil, err
		}
		out[d] = s
	}
	return out, rows.Err()
}

// storedSpans reads (id, first day, last day) rows.
func (b *Builder) storedSpans(query string) ([]refreshSpan, error) {
	rows, err := b.c.Index.DB().Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refreshSpan
	for rows.Next() {
		var s refreshSpan
		if err := rows.Scan(&s.ID, &s.Day, &s.EndDay); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// storedTranscripts reads every transcript_items row.
func (b *Builder) storedTranscripts() ([]refreshTranscript, error) {
	rows, err := b.c.Index.DB().Query(`SELECT kind, media_id, day, at, duration_ms, status, chars FROM transcript_items`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refreshTranscript
	for rows.Next() {
		var t refreshTranscript
		if err := rows.Scan(&t.Kind, &t.MediaID, &t.Day, &t.At, &t.DurationMs, &t.Status, &t.Chars); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// storedShared is the library photos the index holds as also in WeChat.
func (b *Builder) storedShared() (map[string]bool, error) {
	rows, err := b.c.Index.DB().Query(`SELECT photo_id FROM photo_wechat UNION SELECT photo_id FROM photo_chat_media`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
