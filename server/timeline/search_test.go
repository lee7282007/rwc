package timeline

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// The search fixture: Task 6's query seed (an index written row by row,
// the family of names_test.go, home Asia/Shanghai, the Mac on New York
// time) plus what search_timeline reads beside the index. Times are
// Shanghai times.
//
//	2025-04-01～04-06  a trip.
//	2025-04-02  23:50 a photo at 清水寺 (kyTemple, 1 shot).
//	2025-04-03  09:50 a photo at 京都站 (kyStation, 5 shots that day);
//	            10:21 the first of 32 shots at 清水寺; 11:02 p_ticket, whose
//	            picture reads 京都駅 八条口 新干线 and which was sent to 测试老婆
//	            as #48300 on 04-10. 测试老婆 #48213 at 21:14 from me:
//	            明天几点去京都站？早点出发吧. gh_test_news #1 at 08:00 (an
//	            official account) 京都旅游攻略. 妈妈 in 6 photos, plus 1 under
//	            her merged member 王秀兰's id; 36 private messages with
//	            wxid_test_mom; 我 and the hidden person in photos too.
//	2025-04-04  08:00 a photo at 京都站 (3 shots); 20:00 video v_talk says
//	            我们明天去京都，记得带护照.
//	2025-04-05  12:00 p_ticket2 reads 京都駅 返程.
//	2025-04-10  12:00 #48300, the picture of p_ticket (reads 京都駅 八条口).
//	2025-05-01  12:00 p_menu at 外滩 (10 shots) reads 菜单 and is labelled food.
//	2025-06-01  4 private messages with wxid_test_mom2 (妈妈's other wxid).
//	2024-11-21  15:00 测试项目群 #10300, a picture from 测试同事 reading 京都 样品清单.
//	2024-11-20  09:30 测试项目群 #10234 from 测试同事: 京都那边的样品已经寄出，请查收.
//	2023-06-01  10:00 recording r_meet says 讨论京都项目的样品.

const (
	kyTemple  = "34.995,135.785"
	kyStation = "34.985,135.758"
	shBund    = "31.240,121.490"
)

// fakeText is a TextSource over fixed picture texts: a photo hits when its
// text holds the keyword, ignoring case.
type fakeText struct {
	texts map[string]string
	err   error
}

func (f *fakeText) TextHits(keyword string) (map[string]bool, error) {
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]bool{}
	for id, text := range f.texts {
		if strings.Contains(strings.ToLower(text), strings.ToLower(keyword)) {
			out[id] = true
		}
	}
	return out, nil
}

func (f *fakeText) PhotoText(photoID string) (string, bool, error) {
	text, ok := f.texts[photoID]
	return text, ok, nil
}

// searchFix is the search fixture; tl reads it with a Text source and the
// main database, which the seed's own Service lacks.
type searchFix struct {
	*querySeed
	db   *database.DB
	text *fakeText
	home *time.Location
	tl   *Service
}

// at is a Shanghai time, "2006-01-02 15:04".
func (f *searchFix) at(s string) time.Time {
	f.t.Helper()
	t, err := time.ParseInLocation("2006-01-02 15:04", s, f.home)
	if err != nil {
		f.t.Fatal(err)
	}
	return t
}

// photo writes one moment_photos row (the photo's moment is not read).
func (f *searchFix) photo(id, at, key string) {
	f.t.Helper()
	f.exec(`INSERT INTO moment_photos (moment_id, photo_id, at, place_key) VALUES (?, ?, ?, ?)`,
		"m:"+id, id, f.at(at).Unix(), key)
}

// message stores one WeChat message.
func (f *searchFix) message(chatID string, localID int64, sender, at, kind, text string) {
	f.t.Helper()
	if _, err := f.wc.InsertMessages([]wechat.Message{{ChatID: chatID, LocalID: localID, Sender: sender,
		Kind: kind, Text: text, SentAt: f.at(at)}}); err != nil {
		f.t.Fatal(err)
	}
}

// picture stores an image message whose picture reads ocr.
func (f *searchFix) picture(chatID string, localID int64, sender, at, sha, ocr string) {
	f.t.Helper()
	f.message(chatID, localID, sender, at, "image", "[图片]")
	if err := f.wc.UpsertMediaAsset(wechat.MediaAsset{SHA256: sha, RelPath: sha + ".jpg", MIME: "image/jpeg", Kind: "image", Size: 1}); err != nil {
		f.t.Fatal(err)
	}
	if err := f.wc.LinkMessageMedia(chatID, localID, sha, "file_key"); err != nil {
		f.t.Fatal(err)
	}
	if err := f.wc.SaveOCR(sha, ocr, nil); err != nil {
		f.t.Fatal(err)
	}
}

func newSearchFix(t *testing.T) *searchFix {
	t.Helper()
	q := newQuerySeed(t)
	q.family()
	home, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &searchFix{querySeed: q, db: db, home: home, text: &fakeText{texts: map[string]string{
		"p_ticket":  "京都駅 八条口 新干线",
		"p_ticket2": "京都駅 返程",
		"p_menu":    "菜单\n标签：food",
	}}}
	f.tl = NewService(Config{Index: q.idx, Owner: qsOwner, Home: func() *time.Location { return home }, DB: db,
		Users: q.users, Places: q.places, Wechat: func() WechatState { return q.wechat }, Text: f.text,
		Now: func() time.Time { return q.now }})

	q.place(kyTemple, library.Place{Country: "日本", Province: "京都府", City: "京都市", District: "东山区", Name: "清水寺", POI: "清水寺"})
	q.place(kyStation, library.Place{Country: "日本", Province: "京都府", City: "京都市", District: "下京区", Name: "京都站"})
	q.place(shBund, library.Place{Country: "中国", Province: "上海市", City: "上海市", District: "黄浦区", Name: "外滩"})
	trip := "t:2025-04-01"
	q.trip("2025-04-01", "2025-04-06", 6, 0, 46, 1800)
	q.day("2025-04-02", qsDay{photos: 1, gps: 1, trip: trip})
	q.day("2025-04-03", qsDay{photos: 38, gps: 37, wx: 38, private: 37, group: 0, trip: trip})
	q.day("2025-04-04", qsDay{photos: 4, gps: 3, trip: trip})
	q.day("2025-04-05", qsDay{photos: 1, trip: trip})
	q.day("2025-04-10", qsDay{wx: 1, private: 1})
	q.day("2025-05-01", qsDay{photos: 10, gps: 10})
	q.day("2025-06-01", qsDay{wx: 4, private: 4})
	q.day("2024-11-20", qsDay{wx: 1, group: 1})
	q.day("2024-11-21", qsDay{wx: 1, group: 1})
	q.day("2023-06-01", qsDay{transcripts: 1, recordings: 1})
	q.spot("2025-04-02", kyTemple, 1)
	q.spot("2025-04-03", kyTemple, 32)
	q.spot("2025-04-03", kyStation, 5)
	q.spot("2025-04-04", kyStation, 3)
	q.spot("2025-05-01", shBund, 10)
	f.photo("p_eve", "2025-04-02 23:50", kyTemple)
	f.photo("p_station", "2025-04-03 09:50", kyStation)
	f.photo("p_temple1", "2025-04-03 10:21", kyTemple)
	f.photo("p_temple2", "2025-04-03 10:40", kyTemple)
	f.photo("p_ticket", "2025-04-03 11:02", "")
	f.photo("p_station2", "2025-04-04 08:00", kyStation)
	f.photo("p_ticket2", "2025-04-05 12:00", "")
	f.photo("p_menu", "2025-05-01 12:00", shBund)
	f.exec(`INSERT INTO photo_wechat (photo_id, chat_id, local_id, sent_at) VALUES (?, ?, ?, ?)`,
		"p_ticket", "wxid_test_wife", 48300, f.at("2025-04-10 12:00").Unix())
	q.dayPerson("2025-04-03", qsMom, 6)
	q.dayPerson("2025-04-03", qsMomB, 1)
	q.dayPerson("2025-04-03", qsMe, 9)
	q.dayPerson("2025-04-03", qsHidden, 2)
	q.dayPerson("2025-04-03", qsWife, 3)
	q.chatDay("wxid_test_mom", "2025-04-03", wechat.ChatPrivate, 36, qsInt(0))
	q.chatDay("wxid_test_mom2", "2025-06-01", wechat.ChatPrivate, 4, qsInt(1))
	q.chatDay("wxid_test_wife", "2025-04-03", wechat.ChatPrivate, 1, qsInt(1))

	if err := q.wc.UpsertChats([]wechat.Chat{{ID: "wxid_test_wife", DisplayName: "测试老婆"}, {ID: "1001@chatroom", DisplayName: "测试项目群"}}); err != nil {
		t.Fatal(err)
	}
	if err := q.wc.UpsertContacts([]wechat.Contact{{WxID: "wxid_test_zhang", Remark: "测试同事"}, {WxID: "wxid_test_wife", Remark: "测试老婆"}}); err != nil {
		t.Fatal(err)
	}
	f.message("wxid_test_wife", 48213, "wxid_test_me", "2025-04-03 21:14", "text", "明天几点去京都站？早点出发吧")
	f.message("gh_test_news", 1, "gh_test_news", "2025-04-03 08:00", "text", "京都旅游攻略")
	f.message("1001@chatroom", 10234, "wxid_test_zhang", "2024-11-20 09:30", "text", "京都那边的样品已经寄出，请查收")
	f.message("wxid_test_mom", 500, "wxid_test_mom", "2025-04-03 09:00", "text", "到了吗")
	f.picture("wxid_test_wife", 48300, "wxid_test_me", "2025-04-10 12:00", "sha_ticket", "京都駅 八条口")
	f.picture("1001@chatroom", 10300, "wxid_test_zhang", "2024-11-21 15:00", "sha_list", "京都 样品清单")
	if err := q.wc.SetSelf("wxid_test_me_1f2e"); err != nil {
		t.Fatal(err)
	}

	if err := db.CreatePhoto(&model.Photo{ID: "v_talk", Filename: "v_talk.mov", MimeType: "video/quicktime", Size: 1,
		Checksum: "v_talk", DeviceID: "d1", TakenAt: searchTimePtr(f.at("2025-04-04 20:00"))}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v_talk", Status: model.TranscriptDone,
		Text: "我们明天去京都，记得带护照"}); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRecording(&model.Recording{ID: "r_meet", Title: "测试会议", RelPath: "2023/r_meet.m4a", Size: 1,
		RecordedAt: f.at("2023-06-01 10:00"), Checksum: "r_meet", DeviceID: "d1", OwnerUserID: qsOwner}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTranscript(&model.Transcript{Kind: model.TranscriptRecording, MediaID: "r_meet", Status: model.TranscriptDone,
		Text: "讨论京都项目的样品"}); err != nil {
		t.Fatal(err)
	}
	return f
}

func searchTimePtr(t time.Time) *time.Time { return &t }

// search runs one query of the owner with today 2026-10-09.
func (f *searchFix) search(req Request, keyword string, edit func(*SearchQuery)) SearchResult {
	f.t.Helper()
	q := SearchQuery{Request: req, Keyword: keyword}
	if edit != nil {
		edit(&q)
	}
	res, err := f.tl.Search(q)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

// searchLines writes a result one line per day and per hit (times in
// Shanghai), so each test states the whole answer.
func searchLines(res SearchResult, loc *time.Location) []string {
	var out []string
	for _, d := range res.Days {
		line := fmt.Sprintf("%s (%d)", d.Day, d.HitCount)
		if d.Trip != nil {
			line += " trip " + d.Trip.Start + "～" + d.Trip.End
		}
		out = append(out, line)
		for _, h := range d.Hits {
			clock := time.Unix(h.At, 0).In(loc).Format("15:04")
			switch h.Source {
			case SrcChat:
				out = append(out, fmt.Sprintf("  chat %s %s %s #%d %s：%s", clock, h.ChatKind, h.ChatName, h.LocalID, h.Speaker, h.Snippet))
			case SrcPhotoText:
				line := fmt.Sprintf("  photo_text %s %s：%s", clock, h.PhotoID, h.Snippet)
				for _, c := range h.AlsoChats {
					line += fmt.Sprintf(" also %s %s#%d", c.ChatID, c.Name, c.LocalID)
				}
				out = append(out, line)
			case SrcTranscript:
				out = append(out, fmt.Sprintf("  transcript %s %s %s：%s", clock, h.MediaKind, h.MediaID, h.Snippet))
			case SrcPlace:
				out = append(out, fmt.Sprintf("  place %s %s %d", clock, h.Place, h.Shots))
			case SrcPerson:
				out = append(out, fmt.Sprintf("  person %s %s shots %d private %d at %d", h.Person, h.PersonID, h.Shots, h.Private, h.At))
			}
		}
	}
	return out
}

func wantLines(t *testing.T, name string, res SearchResult, loc *time.Location, want ...string) {
	t.Helper()
	if got := searchLines(res, loc); !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Every source hits, grouped by day newest first; within a day by time.
// The official account's message never hits; message #48300 carries the
// same file as library photo p_ticket, so only the photo hit is listed,
// saying where it was also sent.
func TestSearchFindsEverySource(t *testing.T) {
	f := newSearchFix(t)
	res := f.search(qsAll, "京都", nil)
	wantLines(t, "京都", res, f.home,
		"2025-04-05 (1) trip 2025-04-01～2025-04-06",
		"  photo_text 12:00 p_ticket2：京都駅 返程",
		"2025-04-04 (2) trip 2025-04-01～2025-04-06",
		"  place 08:00 日本·京都府·京都市·下京区·京都站 3",
		"  transcript 20:00 video v_talk：我们明天去京都，记得带护照",
		"2025-04-03 (3) trip 2025-04-01～2025-04-06",
		"  place 09:50 日本·京都府·京都市·东山区·清水寺 37",
		"  photo_text 11:02 p_ticket：京都駅 八条口 新干线 also wxid_test_wife 测试老婆#48300",
		"  chat 21:14 private 测试老婆 #48213 我：明天几点去京都站？早点出发吧",
		"2025-04-02 (1) trip 2025-04-01～2025-04-06",
		"  place 23:50 日本·京都府·京都市·东山区·清水寺 1",
		"2024-11-21 (1)",
		"  chat 15:00 group 测试项目群 #10300 测试同事：京都 样品清单",
		"2024-11-20 (1)",
		"  chat 09:30 group 测试项目群 #10234 测试同事：京都那边的样品已经寄出，请查收",
		"2023-06-01 (1)",
		"  transcript 10:00 recording r_meet：讨论京都项目的样品",
	)
	if res.DayTotal != 7 || res.Remaining != 0 || len(res.Capped) != 0 || !res.Coverage.AllTime {
		t.Errorf("DayTotal %d, Remaining %d, Capped %v, AllTime %v", res.DayTotal, res.Remaining, res.Capped, res.Coverage.AllTime)
	}

	page := f.search(qsAll, "京都", func(q *SearchQuery) { q.Limit = 2 })
	if page.DayTotal != 7 || page.Remaining != 5 || len(page.Days) != 2 || page.Days[1].Day != "2025-04-04" {
		t.Errorf("limit 2: DayTotal %d, Remaining %d, days %v", page.DayTotal, page.Remaining, searchLines(page, f.home))
	}
	next := f.search(qsAll, "京都", func(q *SearchQuery) { q.Limit, q.After = 2, "2025-04-04" })
	if next.DayTotal != 5 || next.Remaining != 3 || next.Days[0].Day != "2025-04-03" || next.Days[1].Day != "2025-04-02" {
		t.Errorf("after 2025-04-04: DayTotal %d, Remaining %d, days %v", next.DayTotal, next.Remaining, searchLines(next, f.home))
	}

	ranged := f.search(qsAll, "京都", func(q *SearchQuery) { q.From, q.To = "2024-11-21", "2025-04-02" })
	wantLines(t, "2024-11-21～2025-04-02", ranged, f.home,
		"2025-04-02 (1) trip 2025-04-01～2025-04-06",
		"  place 23:50 日本·京都府·京都市·东山区·清水寺 1",
		"2024-11-21 (1)",
		"  chat 15:00 group 测试项目群 #10300 测试同事：京都 样品清单",
	)
}

// order=asc lists the oldest day first; a day's hits stay in time order.
func TestSearchOldestFirst(t *testing.T) {
	f := newSearchFix(t)
	res := f.search(qsAll, "京都", func(q *SearchQuery) { q.Asc, q.Limit = true, 3 })
	wantLines(t, "asc", res, f.home,
		"2023-06-01 (1)",
		"  transcript 10:00 recording r_meet：讨论京都项目的样品",
		"2024-11-20 (1)",
		"  chat 09:30 group 测试项目群 #10234 测试同事：京都那边的样品已经寄出，请查收",
		"2024-11-21 (1)",
		"  chat 15:00 group 测试项目群 #10300 测试同事：京都 样品清单",
	)
	next := f.search(qsAll, "京都", func(q *SearchQuery) { q.Asc, q.Limit, q.After = true, 1, "2024-11-21" })
	wantLines(t, "asc after 2024-11-21", next, f.home,
		"2025-04-02 (1) trip 2025-04-01～2025-04-06",
		"  place 23:50 日本·京都府·京都市·东山区·清水寺 1",
	)
	if next.DayTotal != 4 || next.Remaining != 3 {
		t.Errorf("asc after 2024-11-21: DayTotal %d, Remaining %d", next.DayTotal, next.Remaining)
	}
}

// Five hits a day are listed, twenty with detail; HitCount counts them all.
func TestSearchHitsPerDay(t *testing.T) {
	f := newSearchFix(t)
	for i := int64(0); i < 4; i++ {
		f.message("1001@chatroom", 20001+i, "wxid_test_zhang", fmt.Sprintf("2025-04-03 12:0%d", i), "text", "京都集合")
	}
	one := func(q *SearchQuery) { q.From, q.To = "2025-04-03", "2025-04-03" }
	res := f.search(qsAll, "京都", one)
	if len(res.Days) != 1 || res.Days[0].HitCount != 7 || len(res.Days[0].Hits) != 5 {
		t.Fatalf("default: %v", searchLines(res, f.home))
	}
	if last := res.Days[0].Hits[4]; last.Source != SrcChat || last.LocalID != 20003 {
		t.Errorf("the fifth hit is %+v, want #20003 (time order)", last)
	}
	detail := f.search(qsAll, "京都", func(q *SearchQuery) { one(q); q.Detail = true })
	if len(detail.Days[0].Hits) != 7 {
		t.Errorf("detail lists %d hits, want 7", len(detail.Days[0].Hits))
	}
}

// A capped source says so, and each page re-queries its own narrowed
// range, so paging with after reaches the hits the first page's cap left out.
func TestSearchCapsEachSourceAndPagesPastTheCap(t *testing.T) {
	f := newSearchFix(t)
	saved := MaxSourceHits
	MaxSourceHits = 1
	t.Cleanup(func() { MaxSourceHits = saved })
	chat := func(after string, asc bool) func(*SearchQuery) {
		return func(q *SearchQuery) { q.Sources, q.After, q.Asc = []string{SrcChat}, after, asc }
	}
	for _, c := range []struct {
		after  string
		want   string
		capped bool
	}{
		// photo_text is not searched, so #48300 is a chat hit of its own here.
		{"", "2025-04-10", true},
		{"2025-04-10", "2025-04-03", true},
		{"2025-04-03", "2024-11-21", true},
		{"2024-11-21", "2024-11-20", true},
		{"2024-11-20", "", false},
	} {
		res := f.search(qsAll, "京都", chat(c.after, false))
		got := ""
		if len(res.Days) > 0 {
			got = res.Days[0].Day
		}
		if got != c.want || (len(res.Capped) > 0) != c.capped || res.DayTotal != len(res.Days) {
			t.Errorf("after %q: day %q, Capped %v, DayTotal %d; want %q, capped %v", c.after, got, res.Capped, res.DayTotal, c.want, c.capped)
		}
	}
	if res := f.search(qsAll, "京都", chat("", true)); len(res.Days) != 1 || res.Days[0].Day != "2024-11-20" ||
		!reflect.DeepEqual(res.Capped, []string{SrcChat}) {
		t.Errorf("asc: %v, Capped %v", searchLines(res, f.home), res.Capped)
	}
	photos := f.search(qsAll, "京都駅", func(q *SearchQuery) { q.Sources = []string{SrcPhotoText} })
	wantLines(t, "photo_text capped", photos, f.home,
		"2025-04-05 (1) trip 2025-04-01～2025-04-06",
		"  photo_text 12:00 p_ticket2：京都駅 返程",
	)
	if !reflect.DeepEqual(photos.Capped, []string{SrcPhotoText}) {
		t.Errorf("photo_text Capped = %v", photos.Capped)
	}
	words := f.search(qsAll, "京都", func(q *SearchQuery) { q.Sources = []string{SrcTranscript} })
	if !reflect.DeepEqual(words.Capped, []string{SrcTranscript}) || len(words.Days) != 1 || words.Days[0].Day != "2025-04-04" {
		t.Errorf("transcript: %v, Capped %v", searchLines(words, f.home), words.Capped)
	}

	// Neither store search reaches the cap (3 text hits, 2 picture hits),
	// but their union does: the oldest message drops out, and chat says so.
	MaxSourceHits = 4
	union := f.search(qsAll, "京都", chat("", false))
	if len(union.Days) != 3 || union.Days[2].Day != "2024-11-21" || !reflect.DeepEqual(union.Capped, []string{SrcChat}) {
		t.Errorf("union over the cap: %v, Capped %v", searchLines(union, f.home), union.Capped)
	}
}

// Without photo_text in the search, the picture message stands for itself;
// a media-only token sees the photo hit without where it was sent.
func TestSearchLibraryPhotoAlsoInWechat(t *testing.T) {
	f := newSearchFix(t)
	chatOnly := f.search(qsAll, "八条口", func(q *SearchQuery) { q.Sources = []string{SrcChat} })
	wantLines(t, "chat only", chatOnly, f.home,
		"2025-04-10 (1)",
		"  chat 12:00 private 测试老婆 #48300 我：京都駅 八条口",
	)
	mediaOnly := f.search(qsReq(true, false, false, false), "八条口", nil)
	wantLines(t, "media only", mediaOnly, f.home,
		"2025-04-03 (1) trip 2025-04-01～2025-04-06",
		"  photo_text 11:02 p_ticket：京都駅 八条口 新干线",
	)
	both := f.search(qsAll, "八条口", nil)
	wantLines(t, "both", both, f.home,
		"2025-04-03 (1) trip 2025-04-01～2025-04-06",
		"  photo_text 11:02 p_ticket：京都駅 八条口 新干线 also wxid_test_wife 测试老婆#48300",
	)
}

// Place words match any of the six name fields, case-sensitively (contract
// §7.12); a day gives one line: its matching spots' shots, the spot with
// the most photos, the day's first photo at any of them.
func TestSearchPlaces(t *testing.T) {
	f := newSearchFix(t)
	places := func(q *SearchQuery) { q.Sources = []string{SrcPlace} }
	wantLines(t, "a POI", f.search(qsAll, "清水寺", places), f.home,
		"2025-04-03 (1) trip 2025-04-01～2025-04-06",
		"  place 10:21 日本·京都府·京都市·东山区·清水寺 32",
		"2025-04-02 (1) trip 2025-04-01～2025-04-06",
		"  place 23:50 日本·京都府·京都市·东山区·清水寺 1",
	)
	wantLines(t, "a district", f.search(qsAll, "下京区", places), f.home,
		"2025-04-04 (1) trip 2025-04-01～2025-04-06",
		"  place 08:00 日本·京都府·京都市·下京区·京都站 3",
		"2025-04-03 (1) trip 2025-04-01～2025-04-06",
		"  place 09:50 日本·京都府·京都市·下京区·京都站 5",
	)
	wantLines(t, "a city over two spots", f.search(qsAll, "京都市", func(q *SearchQuery) { places(q); q.From = "2025-04-03"; q.To = "2025-04-03" }), f.home,
		"2025-04-03 (1) trip 2025-04-01～2025-04-06",
		"  place 09:50 日本·京都府·京都市·东山区·清水寺 37",
	)
	wantLines(t, "the home country is left out", f.search(qsAll, "外滩", places), f.home,
		"2025-05-01 (1)",
		"  place 12:00 上海市·黄浦区·外滩 10",
	)
	if res := f.search(qsReq(false, true, true, false), "清水寺", places); len(res.Days) != 0 {
		t.Errorf("without media.read: %v", searchLines(res, f.home))
	}
}

// Person words match a named person's effective name or 称呼 exactly,
// ignoring case; containment never matches; hidden people and 我 never hit.
func TestSearchPeople(t *testing.T) {
	f := newSearchFix(t)
	people := func(q *SearchQuery) { q.Sources = []string{SrcPerson} }
	mom := []string{
		"2025-06-01 (1)",
		"  person 妈妈 " + qsMom + " shots 0 private 4 at 0",
		"2025-04-03 (1) trip 2025-04-01～2025-04-06",
		"  person 妈妈 " + qsMom + " shots 7 private 36 at 0",
	}
	for _, word := range []string{"妈妈", "测试妈妈", "王秀兰", "老妈"} {
		wantLines(t, word, f.search(qsAll, word, people), f.home, mom...)
	}
	for _, word := range []string{"秀兰", "测试", "测试隐藏", "测试我"} {
		if res := f.search(qsAll, word, people); len(res.Days) != 0 {
			t.Errorf("%s: %v", word, searchLines(res, f.home))
		}
	}
	wantLines(t, "without wechat.read", f.search(qsReq(true, false, true, false), "妈妈", people), f.home,
		"2025-04-03 (1) trip 2025-04-01～2025-04-06",
		"  person 妈妈 "+qsMom+" shots 7 private 0 at 0",
	)
	// day_people is a media.read source (R5): without it, no shots and no trip.
	wantLines(t, "without media.read", f.search(qsReq(false, true, true, false), "妈妈", people), f.home,
		"2025-06-01 (1)",
		"  person 妈妈 "+qsMom+" shots 0 private 4 at 0",
		"2025-04-03 (1)",
		"  person 妈妈 "+qsMom+" shots 0 private 36 at 0",
	)
	if res := f.search(qsReq(true, true, false, false), "妈妈", people); len(res.Days) != 0 {
		t.Errorf("without people.read: %v", searchLines(res, f.home))
	}

	const aunt, lily = "f1111111-1111-4111-8111-111111111111", "f2222222-2222-4222-8222-222222222222"
	f.people(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), personal.PeopleChange{Upsert: []personal.Person{
		{ID: aunt, Name: "测试姨妈", Aliases: []string{"妈妈"}},
		{ID: lily, Name: "Lily"},
	}})
	f.dayPerson("2025-04-03", aunt, 2)
	f.dayPerson("2025-05-01", lily, 1)
	wantLines(t, "two people share a 称呼", f.search(qsAll, "妈妈", func(q *SearchQuery) { people(q); q.From, q.To = "2025-04-03", "2025-04-03" }), f.home,
		"2025-04-03 (2) trip 2025-04-01～2025-04-06",
		"  person 妈妈 "+qsMom+" shots 7 private 36 at 0",
		"  person 妈妈 "+aunt+" shots 2 private 0 at 0",
	)
	wantLines(t, "case", f.search(qsAll, "lily", people), f.home,
		"2025-05-01 (1)",
		"  person Lily "+lily+" shots 1 private 0 at 0",
	)

	f.source(SourcePeople, SourceOff, 0, "人物识别已关闭")
	if res := f.search(qsAll, "妈妈", people); len(res.Days) != 0 {
		t.Errorf("people off: %v", searchLines(res, f.home))
	}
}

// Person lines come first in a day, then the rest by time.
func TestSearchPersonLinesFirst(t *testing.T) {
	f := newSearchFix(t)
	f.message("wxid_test_mom", 501, "wxid_test_me", "2025-04-03 07:00", "text", "妈妈早")
	res := f.search(qsAll, "妈妈", func(q *SearchQuery) { q.From, q.To = "2025-04-03", "2025-04-03" })
	wantLines(t, "妈妈 on 04-03", res, f.home,
		"2025-04-03 (2) trip 2025-04-01～2025-04-06",
		"  person 妈妈 "+qsMom+" shots 7 private 36 at 0",
		"  chat 07:00 private wxid_test_mom #501 我：妈妈早",
	)
}

// A token reads only the sources it may: media.read gives photos, places
// and transcripts; wechat.read gives messages.
func TestSearchFollowsPermissions(t *testing.T) {
	f := newSearchFix(t)
	wx := f.search(qsReq(false, true, false, false), "京都", nil)
	for _, d := range wx.Days {
		for _, h := range d.Hits {
			if h.Source != SrcChat {
				t.Errorf("wechat-only token got %s on %s", h.Source, d.Day)
			}
		}
		if d.Trip != nil {
			t.Errorf("wechat-only token got a trip on %s", d.Day)
		}
	}
	if wx.DayTotal != 4 {
		t.Errorf("wechat-only DayTotal %d, want 4 (#48300 stands for itself: photo_text is not searched)", wx.DayTotal)
	}
	media := f.search(qsReq(true, false, false, false), "京都", nil)
	for _, d := range media.Days {
		for _, h := range d.Hits {
			if h.Source == SrcChat {
				t.Errorf("media-only token got a message on %s", d.Day)
			}
		}
	}
	if media.DayTotal != 5 {
		t.Errorf("media-only DayTotal %d, want 5", media.DayTotal)
	}
	if _, err := f.tl.Search(SearchQuery{Request: Request{Owner: "u2", Today: "2026-10-09", Media: true}, Keyword: "京都"}); !errors.Is(err, ErrOtherAccount) {
		t.Errorf("another account: %v", err)
	}
	for name, q := range map[string]SearchQuery{
		"blank keyword":   {Request: qsAll, Keyword: "  "},
		"malformed after": {Request: qsAll, Keyword: "京都", After: "2025-4-3"},
		"after past from": {Request: qsAll, Keyword: "京都", From: "2025-04-04", After: "2025-04-04"},
	} {
		res, err := f.tl.Search(q)
		if err != nil || len(res.Days) != 0 || res.DayTotal != 0 {
			t.Errorf("%s: %v, %v", name, searchLines(res, f.home), err)
		}
	}
}

// Open ends stay open (R1): an unset from reads the sources from their
// start, not from the coverage's resolved range (here the first WeChat day,
// 2024-11-20), so a message older than every built day still hits.
func TestSearchOpenEndsStayOpen(t *testing.T) {
	f := newSearchFix(t)
	f.message("1001@chatroom", 9001, "wxid_test_zhang", "2022-05-01 10:00", "text", "京都很远")
	wx := qsReq(false, true, false, false)
	wantLines(t, "all time", f.search(wx, "京都", nil), f.home,
		"2025-04-10 (1)",
		"  chat 12:00 private 测试老婆 #48300 我：京都駅 八条口",
		"2025-04-03 (1)",
		"  chat 21:14 private 测试老婆 #48213 我：明天几点去京都站？早点出发吧",
		"2024-11-21 (1)",
		"  chat 15:00 group 测试项目群 #10300 测试同事：京都 样品清单",
		"2024-11-20 (1)",
		"  chat 09:30 group 测试项目群 #10234 测试同事：京都那边的样品已经寄出，请查收",
		"2022-05-01 (1)",
		"  chat 10:00 group 测试项目群 #9001 测试同事：京都很远",
	)
	wantLines(t, "to only", f.search(wx, "京都", func(q *SearchQuery) { q.To = "2024-11-20" }), f.home,
		"2024-11-20 (1)",
		"  chat 09:30 group 测试项目群 #10234 测试同事：京都那边的样品已经寄出，请查收",
		"2022-05-01 (1)",
		"  chat 10:00 group 测试项目群 #9001 测试同事：京都很远",
	)
}

// The speaker (R7): once the self wxid is known, 我 is that wxid only, so a
// sender whose wxid is a shorter "_" prefix of the account folder name is
// someone else; while it is unknown, the folder name's rule
// (wechat.IsSelf) stands in for it.
func TestSearchSpeakerIsSelf(t *testing.T) {
	wx := qsReq(false, true, false, false)
	day := func(q *SearchQuery) { q.From, q.To = "2025-03-02", "2025-03-02" }

	known := newSearchFix(t)
	if account, self, err := known.wc.Self(); err != nil || account != "wxid_test_me_1f2e" || self != "wxid_test_me" {
		t.Fatalf("self known: Self() = %q, %q, %v", account, self, err)
	}
	if err := known.wc.UpsertContacts([]wechat.Contact{{WxID: "wxid_test", Remark: "测试表哥"}}); err != nil {
		t.Fatal(err)
	}
	known.message("1001@chatroom", 30001, "wxid_test", "2025-03-02 10:00", "text", "京都见")
	known.message("1001@chatroom", 30002, "wxid_test_me", "2025-03-02 10:05", "text", "京都见吧")
	wantLines(t, "self known", known.search(wx, "京都", day), known.home,
		"2025-03-02 (2)",
		"  chat 10:00 group 测试项目群 #30001 测试表哥：京都见",
		"  chat 10:05 group 测试项目群 #30002 我：京都见吧",
	)

	// Another account, none of whose own messages is stored yet.
	unknown := newSearchFix(t)
	if err := unknown.wc.SetSelf("wxid_solo_9a8b"); err != nil {
		t.Fatal(err)
	}
	if account, self, err := unknown.wc.Self(); err != nil || account != "wxid_solo_9a8b" || self != "" {
		t.Fatalf("self unknown: Self() = %q, %q, %v", account, self, err)
	}
	unknown.message("1001@chatroom", 30001, "wxid_solo", "2025-03-02 10:00", "text", "京都见")
	unknown.message("1001@chatroom", 30002, "wxid_test_zhang", "2025-03-02 10:05", "text", "京都见吧")
	wantLines(t, "self unknown", unknown.search(wx, "京都", day), unknown.home,
		"2025-03-02 (2)",
		"  chat 10:00 group 测试项目群 #30001 我：京都见",
		"  chat 10:05 group 测试项目群 #30002 测试同事：京都见吧",
	)
}

// Hits of one source at the same second (R9) sort by (ChatID, LocalID), by
// PhotoID, or by (MediaKind, MediaID): in a day's listing, whichever way
// the days run, and when a capped source keeps its first hits.
func TestSearchSameSecondTies(t *testing.T) {
	f := newSearchFix(t)
	// Everything at 2025-03-05 10:00, each pair stored in reverse. The
	// picture's chat id sorts after the group's, though its local id is the
	// smallest; the recording's id sorts after the videos'.
	f.message("1001@chatroom", 40003, "wxid_test_zhang", "2025-03-05 10:00", "text", "京都 乙")
	f.message("1001@chatroom", 40002, "wxid_test_zhang", "2025-03-05 10:00", "text", "京都 甲")
	f.picture("wxid_test_wife", 40001, "wxid_test_me", "2025-03-05 10:00", "sha_tie", "京都 丙")
	f.photo("p_tie2", "2025-03-05 10:00", "")
	f.photo("p_tie1", "2025-03-05 10:00", "")
	f.text.texts["p_tie2"], f.text.texts["p_tie1"] = "京都 戊", "京都 丁"
	for _, id := range []string{"v_tie2", "v_tie1"} {
		if err := f.db.CreatePhoto(&model.Photo{ID: id, Filename: id + ".mov", MimeType: "video/quicktime", Size: 1,
			Checksum: id, DeviceID: "d1", TakenAt: searchTimePtr(f.at("2025-03-05 10:00"))}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.CreateRecording(&model.Recording{ID: "w_tie", Title: "测试例会", RelPath: "2025/w_tie.m4a", Size: 1,
		RecordedAt: f.at("2025-03-05 10:00"), Checksum: "w_tie", DeviceID: "d1", OwnerUserID: qsOwner}); err != nil {
		t.Fatal(err)
	}
	for _, tr := range []model.Transcript{
		{Kind: model.TranscriptVideo, MediaID: "v_tie2", Text: "京都 庚"},
		{Kind: model.TranscriptVideo, MediaID: "v_tie1", Text: "京都 己"},
		{Kind: model.TranscriptRecording, MediaID: "w_tie", Text: "京都 辛"},
	} {
		tr.Status = model.TranscriptDone
		if err := f.db.SaveTranscript(&tr); err != nil {
			t.Fatal(err)
		}
	}
	day := func(q *SearchQuery) { q.From, q.To = "2025-03-05", "2025-03-05" }

	for _, asc := range []bool{false, true} {
		res := f.search(qsAll, "京都", func(q *SearchQuery) { day(q); q.Asc, q.Detail = asc, true })
		wantLines(t, fmt.Sprintf("the day, asc %v", asc), res, f.home,
			"2025-03-05 (8)",
			"  chat 10:00 group 测试项目群 #40002 测试同事：京都 甲",
			"  chat 10:00 group 测试项目群 #40003 测试同事：京都 乙",
			"  chat 10:00 private 测试老婆 #40001 我：京都 丙",
			"  photo_text 10:00 p_tie1：京都 丁",
			"  photo_text 10:00 p_tie2：京都 戊",
			"  transcript 10:00 recording w_tie：京都 辛",
			"  transcript 10:00 video v_tie1：京都 己",
			"  transcript 10:00 video v_tie2：京都 庚",
		)
	}

	// Capped at one hit, a source keeps the last of its tie order newest
	// first and the first oldest first. Chat's two store searches give
	// #40003 (or #40002 oldest first) and the picture #40001.
	saved := MaxSourceHits
	MaxSourceHits = 1
	t.Cleanup(func() { MaxSourceHits = saved })
	for _, c := range []struct {
		src  string
		asc  bool
		want string
	}{
		{SrcChat, false, "  chat 10:00 private 测试老婆 #40001 我：京都 丙"},
		{SrcChat, true, "  chat 10:00 group 测试项目群 #40002 测试同事：京都 甲"},
		{SrcPhotoText, false, "  photo_text 10:00 p_tie2：京都 戊"},
		{SrcPhotoText, true, "  photo_text 10:00 p_tie1：京都 丁"},
		{SrcTranscript, false, "  transcript 10:00 video v_tie2：京都 庚"},
		{SrcTranscript, true, "  transcript 10:00 recording w_tie：京都 辛"},
	} {
		name := fmt.Sprintf("%s capped, asc %v", c.src, c.asc)
		res := f.search(qsAll, "京都", func(q *SearchQuery) { day(q); q.Sources, q.Asc = []string{c.src}, c.asc })
		wantLines(t, name, res, f.home, "2025-03-05 (1)", c.want)
		if !reflect.DeepEqual(res.Capped, []string{c.src}) {
			t.Errorf("%s: Capped %v", name, res.Capped)
		}
	}
}

func TestSearchSnippets(t *testing.T) {
	a, b := strings.Repeat("甲", 70), strings.Repeat("乙", 70)
	for _, c := range []struct{ name, text, keyword, want string }{
		{"middle", a + "京都" + b, "京都", "……" + strings.Repeat("甲", 29) + "京都" + strings.Repeat("乙", 29) + "……"},
		{"start", "京都" + strings.Repeat("乙", 100), "京都", "京都" + strings.Repeat("乙", 58) + "……"},
		{"end", strings.Repeat("甲", 100) + "京都", "京都", "……" + strings.Repeat("甲", 58) + "京都"},
		{"no match", strings.Repeat("甲", 100), "京都", strings.Repeat("甲", 60) + "……"},
		{"short", "去京都站", "京都", "去京都站"},
		{"one line", "明天\n去京都\r\n站", "京都", "明天 去京都 站"},
		{"latin compared lowercase", strings.Repeat("a", 80) + "KYOTO" + strings.Repeat("b", 80), "kyoto",
			"……" + strings.Repeat("a", 28) + "KYOTO" + strings.Repeat("b", 27) + "……"},
	} {
		if got := searchSnippet(c.text, c.keyword); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The search logs no name, wxid, chat id, keyword or text (contract §0):
// its only log line here is the failing place read's.
func TestSearchLogsNoMarkers(t *testing.T) {
	f := newSearchFix(t)
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	f.places.err = errors.New("places down")
	f.message("marker@chatroom", 7, "wxid_test_marker", "2025-03-01 10:00", "text", "标记关键词 在这里")
	if err := f.wc.UpsertContacts([]wechat.Contact{{WxID: "wxid_test_marker", Remark: "测试妈妈"}}); err != nil {
		t.Fatal(err)
	}
	if res := f.search(qsAll, "标记关键词", nil); res.DayTotal != 1 || res.Days[0].Hits[0].Speaker != "测试妈妈" {
		t.Fatalf("the marker message was not found: %v", searchLines(res, f.home))
	}
	if res := f.search(qsAll, "测试妈妈", nil); res.DayTotal == 0 {
		t.Fatal("the marker person was not found")
	}
	out := buf.String()
	if !strings.Contains(out, "timeline: places: places down") {
		t.Fatalf("the log was not captured: %q", out)
	}
	for _, marker := range []string{"测试妈妈", "wxid_test_marker", "marker@chatroom", "标记关键词"} {
		if strings.Contains(out, marker) {
			t.Errorf("the log holds %q:\n%s", marker, out)
		}
	}
}
