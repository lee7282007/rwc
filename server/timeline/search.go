package timeline

import (
	"cmp"
	"database/sql"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/wechat"
)

// The sources search_timeline reads (contract §6.7.9).
const (
	SrcChat       = "chat"
	SrcPhotoText  = "photo_text"
	SrcTranscript = "transcript"
	SrcPlace      = "place"
	SrcPerson     = "person"
)

var MaxSourceHits = 1000 // per source and query (one page), newest (Asc: oldest) first; a var so tests can shrink it
const SnippetRunes = 60

const (
	searchDayLimit   = 20 // days per page by default
	searchDayMax     = 50
	searchHitsShown  = 5 // hits listed per day
	searchHitsDetail = 20
)

// Paging: each call re-queries every source over its own effective range,
// [From, To] narrowed by After (desc: To = AddDays(After, -1); asc: From =
// AddDays(After, 1)), and applies MaxSourceHits to that narrowed range. So
// later pages reach hits beyond the first page's cap; Capped is per call.
type SearchQuery struct {
	Request
	Keyword  string
	From, To string   // "" = all time
	Sources  []string // nil = every source the Request may read
	Asc      bool
	Detail   bool   // hits per day 20 (default 5)
	Limit    int    // days, default 20, at most 50
	After    string // the previous page's last day
}

type ChatRef struct {
	ChatID, Name string
	LocalID      int64
}

type Hit struct {
	Source    string
	At        int64  // 0: a person line (no time); place: §7.12
	ChatID    string // chat
	ChatName  string
	ChatKind  string
	LocalID   int64
	Speaker   string    // "我", else the sender's remark/nick, else the wxid
	Snippet   string    // chat, photo_text, transcript: at most SnippetRunes runes around the keyword
	PhotoID   string    // photo_text
	AlsoChats []ChatRef // photo_text: the same file sent in WeChat (photo_wechat)
	MediaKind string    // transcript: "video" | "recording"
	MediaID   string
	Place     string // place: §7.12 (LabelIn(home) of the day's matching key with the most photos)
	Shots     int    // place, person: photos that day (§7.12)
	Person    string // person: label (D13)
	PersonID  string // person: canonical people.id; the handle's key is "p-" + PersonID
	Private   int    // person: private messages that day (Request.Wechat)
}

type SearchDay struct {
	Day      string
	Trip     *TripRef
	Hits     []Hit // the shown ones
	HitCount int   // all hits that day
}

type SearchResult struct {
	Status    Status
	Coverage  CoverageInfo
	Days      []SearchDay
	DayTotal  int
	Remaining int
	Capped    []string // sources whose hits reached MaxSourceHits
}

// Search finds q.Keyword in every source q asks for and may read, and
// groups the hits by home-zone day (contract §6.7.9, §7.12, §8.7). The
// coverage is over q's resolved range (§7.1); the sources are read over
// [From, To] as given, open ends left open, narrowed by After. Days are
// newest first (Asc: oldest first); within a day person lines come first,
// then the rest by time. Only the shown hits are named and given snippets.
func (s *Service) Search(q SearchQuery) (SearchResult, error) {
	if err := s.ownerErr(q.Request); err != nil {
		return SearchResult{}, err
	}
	from, to, allTime, err := s.resolveRange(q.Request, q.From, q.To)
	if err != nil {
		return SearchResult{}, err
	}
	env, err := s.newEnv(q.Request)
	if err != nil {
		return SearchResult{}, err
	}
	res := SearchResult{Status: env.st}
	if res.Coverage, err = s.coverageIn(env, from, to, allTime); err != nil {
		return SearchResult{}, err
	}
	r, ok, err := s.newSearchRun(q, env)
	if err != nil {
		return SearchResult{}, err
	}
	if !ok {
		return res, nil
	}
	wanted := searchWanted(q)
	// photo_text runs first: the chat source drops the messages whose file
	// is one of its photos (spec §3.2, "以照片为准").
	steps := []struct {
		src string
		run func() error
	}{
		{SrcPhotoText, r.photoTextHits},
		{SrcChat, r.chatHits},
		{SrcTranscript, r.transcriptHits},
		{SrcPlace, r.placeHits},
		{SrcPerson, func() error { return r.personHits(res.Coverage.People.State) }},
	}
	for _, step := range steps {
		if !wanted[step.src] {
			continue
		}
		if err := step.run(); err != nil {
			return SearchResult{}, err
		}
	}
	for _, src := range []string{SrcChat, SrcPhotoText, SrcTranscript} {
		if r.capped[src] {
			res.Capped = append(res.Capped, src)
		}
	}
	return r.page(res)
}

// searchWanted is the sources q asks for (every one when it names none)
// that its Request may read.
func searchWanted(q SearchQuery) map[string]bool {
	can := map[string]bool{SrcChat: q.Wechat, SrcPhotoText: q.Media, SrcTranscript: q.Media,
		SrcPlace: q.Media, SrcPerson: q.People}
	asked := q.Sources
	if len(asked) == 0 {
		asked = []string{SrcChat, SrcPhotoText, SrcTranscript, SrcPlace, SrcPerson}
	}
	out := map[string]bool{}
	for _, src := range asked {
		if can[src] {
			out[src] = true
		}
	}
	return out
}

// searchRun is one Search call: its bounds and the hits found so far.
type searchRun struct {
	s            *Service
	env          *queryEnv
	q            SearchQuery
	keyword      string
	loc          *time.Location
	db           *sql.DB
	wc           *wechat.Store // the store the chat hits came from
	dayLo, dayHi string        // the index's day bounds (open ends: every day)
	from, to     time.Time     // the sources' bounds; zero = open
	byDay        map[string][]*searchHit
	capped       map[string]bool
	textPhotos   map[string]bool      // photo_text hits in range, before the cap
	also         map[string][]ChatRef // photo id → where it was sent (photo_wechat)
	dupes        map[string]bool      // messages whose file is a photo_text hit (searchMsgKey)
}

// searchHit is a hit and what filling it in needs.
type searchHit struct {
	Hit
	msg  *wechat.Message // chat
	text string          // transcript
}

// newSearchRun works out a call's bounds. ok is false when the call can
// have no hit: a blank keyword, a malformed After, or After past the range.
func (s *Service) newSearchRun(q SearchQuery, env *queryEnv) (*searchRun, bool, error) {
	keyword := strings.TrimSpace(q.Keyword)
	lo, hi := q.From, q.To
	if q.After != "" {
		if q.Asc {
			next := AddDays(q.After, 1)
			if next == "" {
				return nil, false, nil
			}
			if lo == "" || next > lo {
				lo = next
			}
		} else {
			prev := AddDays(q.After, -1)
			if prev == "" {
				return nil, false, nil
			}
			if hi == "" || prev < hi {
				hi = prev
			}
		}
	}
	if keyword == "" || (lo != "" && hi != "" && lo > hi) {
		return nil, false, nil
	}
	r := &searchRun{s: s, env: env, q: q, keyword: keyword, loc: s.c.homeZone(), db: s.c.Index.ReadDB(),
		dayLo: "0000-01-01", dayHi: "9999-12-31", byDay: map[string][]*searchHit{}, capped: map[string]bool{},
		textPhotos: map[string]bool{}, also: map[string][]ChatRef{}, dupes: map[string]bool{}}
	if lo != "" {
		sec, err := DayStart(lo, r.loc)
		if err != nil {
			return nil, false, err
		}
		r.dayLo, r.from = lo, time.Unix(sec, 0)
	}
	if hi != "" {
		sec, err := DayEnd(hi, r.loc)
		if err != nil {
			return nil, false, err
		}
		r.dayHi, r.to = hi, time.Unix(sec, 0)
	}
	return r, true, nil
}

// inRange reports a time (unix seconds) inside the run's bounds.
func (r *searchRun) inRange(sec int64) bool {
	return (r.from.IsZero() || sec >= r.from.Unix()) && (r.to.IsZero() || sec <= r.to.Unix())
}

// addOn files a hit under its day.
func (r *searchRun) addOn(day string, h *searchHit) {
	r.byDay[day] = append(r.byDay[day], h)
}

// order sorts one source's hits newest first (Asc: oldest first); tie
// breaks a shared second the same way.
func (r *searchRun) order(hits []*searchHit, tie func(a, b *searchHit) int) {
	slices.SortFunc(hits, func(a, b *searchHit) int {
		c := cmp.Or(cmp.Compare(a.At, b.At), tie(a, b))
		if !r.q.Asc {
			c = -c
		}
		return c
	})
}

// keepFirst keeps a sorted source's first MaxSourceHits hits and notes a
// source that had more.
func (r *searchRun) keepFirst(src string, hits []*searchHit) []*searchHit {
	if len(hits) > MaxSourceHits {
		r.capped[src] = true
		return hits[:MaxSourceHits]
	}
	return hits
}

// photoTextHits finds the library photos whose text or labels hold the
// keyword (Config.Text), timed by their moment_photos rows: a photo the
// timeline holds no item for (a Live clip, one not refreshed yet) has none.
func (r *searchRun) photoTextHits() error {
	if r.s.c.Text == nil {
		return nil
	}
	ids, err := r.s.c.Text.TextHits(r.keyword)
	if err != nil || len(ids) == 0 {
		return err
	}
	times, err := searchPhotoTimes(r.db, ids)
	if err != nil {
		return err
	}
	var hits []*searchHit
	for id, at := range times {
		if r.inRange(at) {
			r.textPhotos[id] = true
			hits = append(hits, &searchHit{Hit: Hit{Source: SrcPhotoText, At: at, PhotoID: id}})
		}
	}
	r.order(hits, func(a, b *searchHit) int { return strings.Compare(a.PhotoID, b.PhotoID) })
	for _, h := range r.keepFirst(SrcPhotoText, hits) {
		r.addOn(DayOfUnix(h.At, r.loc), h)
	}
	return r.readAlso()
}

// searchPhotoTimes is the moment_photos time of each photo in ids.
func searchPhotoTimes(db *sql.DB, ids map[string]bool) (map[string]int64, error) {
	rows, err := db.Query(`SELECT photo_id, at FROM moment_photos`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		if ids[id] {
			out[id] = at
		}
	}
	return out, rows.Err()
}

// readAlso reads where each photo_text hit was also sent in WeChat
// (photo_wechat), and marks those messages as duplicates of the photo.
func (r *searchRun) readAlso() error {
	rows, err := r.db.Query(`SELECT photo_id, chat_id, local_id FROM photo_wechat ORDER BY sent_at, chat_id, local_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var photo string
		var ref ChatRef
		if err := rows.Scan(&photo, &ref.ChatID, &ref.LocalID); err != nil {
			return err
		}
		if r.textPhotos[photo] {
			r.also[photo] = append(r.also[photo], ref)
			r.dupes[searchMsgKey(ref.ChatID, ref.LocalID)] = true
		}
	}
	return rows.Err()
}

// searchMsgKey names one message.
func searchMsgKey(chatID string, localID int64) string {
	return chatID + "\x00" + strconv.FormatInt(localID, 10)
}

// chatHits finds the messages whose text, or whose picture's text or
// voice's words, hold the keyword. Each of the two store searches is
// capped at MaxSourceHits; their merge, in the page's order, keeps the
// first MaxSourceHits; then messages of chats the timeline leaves out
// (§7.2) and messages whose file is a photo_text hit (spec §3.2) drop out.
// Chat is capped when either search or their merge reached the cap.
func (r *searchRun) chatHits() error {
	r.wc = r.s.queryWechat().Store
	if r.wc == nil {
		return nil
	}
	o := wechat.SearchOptions{Keyword: r.keyword, From: r.from, To: r.to, Limit: MaxSourceHits, OldestFirst: r.q.Asc}
	text, err := r.wc.SearchWith(o)
	if err != nil {
		return err
	}
	media, err := r.wc.SearchMediaTextWith(o)
	if err != nil {
		return err
	}
	if len(text) >= MaxSourceHits || len(media) >= MaxSourceHits {
		r.capped[SrcChat] = true
	}
	seen := map[string]bool{}
	var hits []*searchHit
	for _, list := range [][]wechat.Message{text, media} {
		for i := range list {
			m := &list[i]
			if key := searchMsgKey(m.ChatID, m.LocalID); !seen[key] {
				seen[key] = true
				hits = append(hits, &searchHit{Hit: Hit{Source: SrcChat, At: m.SentAt.Unix(), ChatID: m.ChatID,
					LocalID: m.LocalID}, msg: m})
			}
		}
	}
	r.order(hits, func(a, b *searchHit) int {
		return cmp.Or(strings.Compare(a.ChatID, b.ChatID), cmp.Compare(a.LocalID, b.LocalID))
	})
	if len(hits) > MaxSourceHits {
		r.capped[SrcChat] = true
		hits = hits[:MaxSourceHits]
	}
	for _, h := range hits {
		kind, counted := wechat.ChatKindOf(h.ChatID)
		if !counted || r.dupes[searchMsgKey(h.ChatID, h.LocalID)] {
			continue
		}
		h.ChatKind = kind
		r.addOn(DayOfUnix(h.At, r.loc), h)
	}
	return nil
}

// transcriptHits finds the video and recording transcripts holding the
// keyword, as search_transcripts reads them (ListTranscriptEntries).
func (r *searchRun) transcriptHits() error {
	if r.s.c.DB == nil {
		return nil
	}
	f := database.TranscriptFilter{From: r.from, Keyword: r.keyword, Limit: math.MaxInt32}
	if !r.to.IsZero() {
		f.To = r.to.Add(time.Second) // TranscriptFilter.To is exclusive
	}
	entries, err := r.s.c.DB.ListTranscriptEntries(f)
	if err != nil {
		return err
	}
	var hits []*searchHit
	for _, e := range entries {
		if at := e.MediaTime.Unix(); r.inRange(at) {
			hits = append(hits, &searchHit{Hit: Hit{Source: SrcTranscript, At: at, MediaKind: e.Kind,
				MediaID: e.MediaID}, text: e.Text})
		}
	}
	r.order(hits, func(a, b *searchHit) int {
		return cmp.Or(strings.Compare(a.MediaKind, b.MediaKind), strings.Compare(a.MediaID, b.MediaID))
	})
	for _, h := range r.keepFirst(SrcTranscript, hits) {
		r.addOn(DayOfUnix(h.At, r.loc), h)
	}
	return nil
}

// placeHits gives one hit per day with day_spots at a place whose names
// hold the keyword (contract §7.12): Shots sums those spots, Place names
// the one with the most photos (ties: the smaller key), At is the day's
// first photo at any of them.
func (r *searchRun) placeHits() error {
	keys := placeKeysMatching(r.env.places, r.keyword)
	if len(keys) == 0 {
		return nil
	}
	spots, err := spotsBetween(r.db, r.dayLo, r.dayHi)
	if err != nil {
		return err
	}
	shots, best := map[string]int{}, map[string]spotTally{}
	for _, sp := range spots {
		if !keys[sp.key] {
			continue
		}
		b, seen := best[sp.day]
		if !seen || sp.photos > b.photos || (sp.photos == b.photos && sp.key < b.key) {
			best[sp.day] = sp
		}
		shots[sp.day] += sp.photos
	}
	if len(best) == 0 {
		return nil
	}
	first, err := searchFirstAt(r.db, keys, r.loc)
	if err != nil {
		return err
	}
	for day, b := range best {
		r.addOn(day, &searchHit{Hit: Hit{Source: SrcPlace, At: first[day],
			Place: r.env.places[b.key].LabelIn(r.env.country), Shots: shots[day]}})
	}
	return nil
}

// searchFirstAt is, per day, the earliest moment_photos time of a photo at
// one of keys taken that day.
func searchFirstAt(db *sql.DB, keys map[string]bool, loc *time.Location) (map[string]int64, error) {
	rows, err := db.Query(`SELECT place_key, at FROM moment_photos WHERE place_key <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var key string
		var at int64
		if err := rows.Scan(&key, &at); err != nil {
			return nil, err
		}
		if !keys[key] {
			continue
		}
		day := DayOfUnix(at, loc)
		if cur, ok := out[day]; !ok || at < cur {
			out[day] = at
		}
	}
	return out, rows.Err()
}

// personHits gives one hit per person and day (contract §7.12) for the
// named, listed persons whose effective name or a 称呼 equals the keyword
// ignoring case: the days of their photos (media.read) and of their linked
// private chats (wechat.read). None while 人物识别 is off.
func (r *searchRun) personHits(peopleState string) error {
	if peopleState == SourceOff {
		return nil
	}
	match := map[string]*person{}
	for id, p := range r.env.people.byID {
		same := func(s string) bool { return strings.EqualFold(s, r.keyword) }
		if p.listed() && (same(p.Name) || slices.ContainsFunc(p.Aliases, same)) {
			match[id] = p
		}
	}
	if len(match) == 0 {
		return nil
	}
	type tally struct{ shots, private int }
	per := map[string]map[string]*tally{} // person id → day → tally
	at := func(id, day string) *tally {
		if per[id] == nil {
			per[id] = map[string]*tally{}
		}
		if per[id][day] == nil {
			per[id][day] = &tally{}
		}
		return per[id][day]
	}
	if r.q.Media {
		rows, err := searchTallies(r.db, `SELECT day, person_id, photos FROM day_people WHERE day BETWEEN ? AND ?`,
			r.dayLo, r.dayHi)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if p := r.env.people.get(row.id); p != nil && match[p.ID] != nil {
				at(p.ID, row.day).shots += row.n
			}
		}
	}
	if r.q.Wechat {
		for id, p := range match {
			for _, wxid := range p.Wxids {
				rows, err := searchTallies(r.db, `SELECT day, chat_id, total FROM chat_days
					WHERE chat_id = ? AND kind = ? AND day BETWEEN ? AND ?`, wxid, wechat.ChatPrivate, r.dayLo, r.dayHi)
				if err != nil {
					return err
				}
				for _, row := range rows {
					at(id, row.day).private += row.n
				}
			}
		}
	}
	for id, days := range per {
		for day, t := range days {
			r.addOn(day, &searchHit{Hit: Hit{Source: SrcPerson, Person: match[id].Label, PersonID: id,
				Shots: t.shots, Private: t.private}})
		}
	}
	return nil
}

// searchTally is one (day, id, count) row.
type searchTally struct {
	day, id string
	n       int
}

func searchTallies(db *sql.DB, query string, args ...any) ([]searchTally, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []searchTally
	for rows.Next() {
		var t searchTally
		if err := rows.Scan(&t.day, &t.id, &t.n); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// searchRank orders the hits of one day that share a time (contract §8.7).
var searchRank = map[string]int{SrcChat: 0, SrcPhotoText: 1, SrcPlace: 2, SrcTranscript: 3}

// searchInDay orders one day's hits: person lines by label, then id; then
// the rest by time, source and id.
func searchInDay(a, b *searchHit) int {
	ap, bp := a.Source == SrcPerson, b.Source == SrcPerson
	switch {
	case ap && bp:
		return cmp.Or(strings.Compare(a.Person, b.Person), strings.Compare(a.PersonID, b.PersonID))
	case ap:
		return -1
	case bp:
		return 1
	}
	return cmp.Or(cmp.Compare(a.At, b.At), cmp.Compare(searchRank[a.Source], searchRank[b.Source]),
		strings.Compare(a.ChatID, b.ChatID), cmp.Compare(a.LocalID, b.LocalID), strings.Compare(a.PhotoID, b.PhotoID),
		strings.Compare(a.MediaKind, b.MediaKind), strings.Compare(a.MediaID, b.MediaID))
}

// page orders the days, keeps one page of them, orders each day's hits,
// fills in the shown ones and names each day's trip.
func (r *searchRun) page(res SearchResult) (SearchResult, error) {
	days := make([]string, 0, len(r.byDay))
	for day := range r.byDay {
		days = append(days, day)
	}
	slices.Sort(days)
	if !r.q.Asc {
		slices.Reverse(days)
	}
	limit := r.q.Limit
	if limit <= 0 {
		limit = searchDayLimit
	}
	days = days[:min(len(days), limit, searchDayMax)]
	res.DayTotal = len(r.byDay)
	res.Remaining = res.DayTotal - len(days)
	perDay := searchHitsShown
	if r.q.Detail {
		perDay = searchHitsDetail
	}
	var shown []*searchHit
	for _, day := range days {
		hits := r.byDay[day]
		slices.SortFunc(hits, searchInDay)
		shown = append(shown, hits[:min(len(hits), perDay)]...)
	}
	if err := r.fill(shown); err != nil {
		return SearchResult{}, err
	}
	var trips []TripRef
	if len(days) > 0 {
		lo, hi := days[0], days[len(days)-1]
		if lo > hi {
			lo, hi = hi, lo
		}
		var err error
		if trips, err = r.s.tripsTouching(r.env, lo, hi); err != nil {
			return SearchResult{}, err
		}
	}
	for _, day := range days {
		hits := r.byDay[day]
		sd := SearchDay{Day: day, Trip: tripOn(trips, day), HitCount: len(hits)}
		for _, h := range hits[:min(len(hits), perDay)] {
			sd.Hits = append(sd.Hits, h.Hit)
		}
		res.Days = append(res.Days, sd)
	}
	return res, nil
}

// fill names the shown hits and cuts their snippets, reading the sources
// for them only.
func (r *searchRun) fill(shown []*searchHit) error {
	var chats, senders []string
	for _, h := range shown {
		switch h.Source {
		case SrcChat:
			chats = append(chats, h.ChatID)
			senders = append(senders, h.msg.Sender)
		case SrcPhotoText:
			if r.q.Wechat {
				for _, ref := range r.also[h.PhotoID] {
					chats = append(chats, ref.ChatID)
				}
			}
		}
	}
	names, err := r.s.chatNames(chats)
	if err != nil {
		return err
	}
	var account, self string
	who := map[string]string{}
	if r.wc != nil && len(senders) > 0 {
		if account, self, err = r.wc.Self(); err != nil {
			return err
		}
		if who, err = r.wc.ContactNames(senders); err != nil {
			return err
		}
	}
	for _, h := range shown {
		switch h.Source {
		case SrcChat:
			h.ChatName = names[h.ChatID]
			h.Speaker = searchSpeaker(h.msg.Sender, account, self, who)
			text, err := searchMessageText(r.wc, h.msg, r.keyword)
			if err != nil {
				return err
			}
			h.Snippet = searchSnippet(text, r.keyword)
		case SrcPhotoText:
			text, _, err := r.s.c.Text.PhotoText(h.PhotoID)
			if err != nil {
				return err
			}
			h.Snippet = searchSnippet(text, r.keyword)
			if r.q.Wechat {
				for _, ref := range r.also[h.PhotoID] {
					ref.Name = names[ref.ChatID]
					h.AlsoChats = append(h.AlsoChats, ref)
				}
			}
		case SrcTranscript:
			h.Snippet = searchSnippet(h.text, r.keyword)
		}
	}
	return nil
}

// searchSpeaker is who sent a message (R7): 我 for the account's own (the
// self wxid; only while it is unknown, the account folder name's rule,
// which also takes shorter "_" prefixes of the name), else the contact's
// remark or nick, else the wxid; "" without a sender.
func searchSpeaker(sender, account, self string, who map[string]string) string {
	switch {
	case sender == "":
		return ""
	case self != "" && sender == self, self == "" && wechat.IsSelf(sender, account):
		return "我"
	case who[sender] != "":
		return who[sender]
	}
	return sender
}

// searchMessageText is the text of a chat hit that holds the keyword: the
// message's own text, else what was read from a linked picture (its labels
// as "标签：a, b"), else what was said in a linked voice or video; the
// message's text when none holds it.
func searchMessageText(wc *wechat.Store, m *wechat.Message, keyword string) (string, error) {
	texts := []string{m.Text}
	for _, link := range m.Media {
		text, labels, read, err := wc.ImageText(link.SHA256)
		if err != nil {
			return "", err
		}
		if read {
			texts = append(texts, text)
			if len(labels) > 0 {
				ids := make([]string, 0, len(labels))
				for _, l := range labels {
					ids = append(ids, l.ID)
				}
				texts = append(texts, "标签："+strings.Join(ids, ", "))
			}
		}
		tr, heard, err := wc.Transcript(link.SHA256)
		if err != nil {
			return "", err
		}
		if heard {
			texts = append(texts, tr.Text)
		}
	}
	for _, text := range texts {
		if searchIndex(searchFold(text), searchFold(keyword)) >= 0 {
			return text, nil
		}
	}
	return m.Text, nil
}

// searchFold lowercases rune by rune, so an index into the result is an
// index into the text (Latin is compared lowercase, contract §8.7).
func searchFold(s string) []rune {
	out := []rune(s)
	for i, c := range out {
		out[i] = unicode.ToLower(c)
	}
	return out
}

// searchIndex is the rune index of kw's first match in text, or -1.
func searchIndex(text, kw []rune) int {
	if len(kw) == 0 {
		return -1
	}
	for i := 0; i+len(kw) <= len(text); i++ {
		if slices.Equal(text[i:i+len(kw)], kw) {
			return i
		}
	}
	return -1
}

// searchSnippet is text on one line, cut to SnippetRunes runes placed so
// the keyword's first match sits in the middle (contract §8.7); …… marks
// a cut end. Without a match it is the start; a short text is whole.
func searchSnippet(text, keyword string) string {
	runes := []rune(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(text))
	if len(runes) <= SnippetRunes {
		return string(runes)
	}
	start := 0
	kw := searchFold(keyword)
	if i := searchIndex(searchFold(string(runes)), kw); i >= 0 {
		start = min(max(i+len(kw)/2-SnippetRunes/2, 0), len(runes)-SnippetRunes)
	}
	out := string(runes[start : start+SnippetRunes])
	if start > 0 {
		out = "……" + out
	}
	if start+SnippetRunes < len(runes) {
		out += "……"
	}
	return out
}

// tripsTouching is the trips overlapping [from, to], oldest first, each
// placed the way list_days places it (tripPlace over the trip's day_spots);
// nil without media.read (contract §14.0 item 4).
func (s *Service) tripsTouching(env *queryEnv, from, to string) ([]TripRef, error) {
	if !env.req.Media {
		return nil, nil
	}
	db := s.c.Index.ReadDB()
	trips, err := tripsOverlapping(db, from, to)
	if err != nil {
		return nil, err
	}
	var out []TripRef
	for _, t := range trips {
		spots, err := spotsBetween(db, t.start, t.end)
		if err != nil {
			return nil, err
		}
		place, _, abroad := tripPlace(spots, env.places, env.country)
		out = append(out, TripRef{Start: t.start, End: t.end, Place: place, Abroad: abroad})
	}
	return out, nil
}

// tripOn is the trip of trips that holds day, or nil.
func tripOn(trips []TripRef, day string) *TripRef {
	for _, t := range trips {
		if t.Start <= day && day <= t.End {
			ref := t
			return &ref
		}
	}
	return nil
}
