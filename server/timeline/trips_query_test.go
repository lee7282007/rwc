package timeline

import (
	"errors"
	"reflect"
	"testing"

	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/wechat"
)

// tripsSeed: three trips (浙江 2024, 日本 2025, 北京 2026) and photos at home
// in Shanghai.
func tripsSeed(t *testing.T) *querySeed {
	q := newQuerySeed(t)
	q.family()
	for key, p := range map[string]library.Place{
		"30.250,120.150": {Country: "中国", Province: "浙江省", City: "杭州市"},
		"30.000,120.580": {Country: "中国", Province: "浙江省", City: "绍兴市"},
		"34.995,135.785": {Country: "日本", Province: "京都府", City: "京都市"},
		"34.690,135.500": {Country: "日本", Province: "大阪府", City: "大阪市"},
		"34.680,135.830": {Country: "日本", Province: "奈良县", City: "奈良市"},
		"39.900,116.400": {Country: "中国", Province: "北京市", City: "北京"},
		"31.230,121.470": {Country: "中国", Province: "上海市", City: "上海市"},
		"31.240,121.480": {Country: "中国", Province: "上海市", City: "上海市", District: "黄浦区"},
	} {
		q.place(key, p)
	}
	// Home: the named key with the most photos in cell 31.2,121.5; the
	// unnamed one with more photos never wins.
	q.spot("2025-03-01", "31.230,121.470", 100)
	q.spot("2025-03-02", "31.240,121.480", 50)
	q.spot("2025-03-03", "31.200,121.500", 500)

	q.trip("2024-10-02", "2024-10-05", 4, 1, 100, 160)
	q.day("2024-10-02", qsDay{photos: 50, gps: 50, wx: 7, private: 7, mine: qsInt(1), trip: "t:2024-10-02"})
	q.day("2024-10-03", qsDay{photos: 30, gps: 30, trip: "t:2024-10-02"})
	q.day("2024-10-05", qsDay{photos: 20, gps: 20, wx: 3, private: 3, mine: qsInt(0), trip: "t:2024-10-02"})
	q.spot("2024-10-02", "30.250,120.150", 50)
	q.spot("2024-10-03", "30.000,120.580", 30)
	q.spot("2024-10-05", "30.250,120.150", 20)
	q.dayPerson("2024-10-02", qsMom, 4)

	q.trip("2025-04-01", "2025-04-06", 6, 0, 412, 1500)
	q.spot("2025-04-01", "34.995,135.785", 80)
	q.spot("2025-04-02", "34.690,135.500", 50)
	q.spot("2025-04-03", "34.680,135.830", 30)
	q.spot("2025-04-04", "34.995,135.785", 10)
	for _, d := range []string{"2025-04-01", "2025-04-02", "2025-04-03"} {
		q.dayPerson(d, qsDaughter, 5)
	}
	q.dayPerson("2025-04-01", qsWife, 2)
	q.dayPerson("2025-04-02", qsWife, 2)
	q.dayPerson("2025-04-01", qsMe, 9)
	q.chatDay("wxid_test_mom", "2025-04-02", wechat.ChatPrivate, 15, qsInt(5))
	q.chatDay("wxid_test_mom", "2025-04-03", wechat.ChatPrivate, 8, qsInt(3))
	q.chatDay("wxid_test_mom2", "2025-04-03", wechat.ChatPrivate, 2, qsInt(1))
	q.chatDay("wxid_test_mom", "2025-04-09", wechat.ChatPrivate, 99, qsInt(9)) // after the trip
	q.chatDay("1001@chatroom", "2025-04-02", wechat.ChatGroup, 40, qsInt(4))

	q.trip("2026-05-01", "2026-05-02", 2, 0, 10, 1070)
	q.spot("2026-05-01", "39.900,116.400", 10)
	return q
}

// tripStarts lists the trips' start days in order.
func tripStarts(r TripsResult) []string {
	var out []string
	for _, t := range r.Trips {
		out = append(out, t.Start)
	}
	return out
}

func TestTripsListNewestFirstWithTheirPlaces(t *testing.T) {
	q := tripsSeed(t)
	res, err := q.svc.Trips(TripQuery{Request: qsAll})
	if err != nil {
		t.Fatal(err)
	}
	if res.Home != "上海市" || res.Total != 3 || res.Remaining != 0 {
		t.Fatalf("home %q, total %d, remaining %d", res.Home, res.Total, res.Remaining)
	}
	want := []Trip{
		{TripRef: TripRef{Start: "2026-05-01", End: "2026-05-02", Place: "北京市"}, Days: 2, Photos: 10, MaxKm: 1070, CityTotal: 1},
		{TripRef: TripRef{Start: "2025-04-01", End: "2025-04-06", Place: "日本·京都市、大阪市、奈良市", Abroad: true},
			Days: 6, Photos: 412, MaxKm: 1500, CityTotal: 3, Companions: []NameCount{{"女儿", 3}, {"测试老婆", 2}}},
		{TripRef: TripRef{Start: "2024-10-02", End: "2024-10-05", Place: "浙江省·杭州市、绍兴市"},
			Days: 4, Bridged: 1, Photos: 100, MaxKm: 160, CityTotal: 2, Companions: []NameCount{{"妈妈", 1}}},
	}
	if !reflect.DeepEqual(res.Trips, want) {
		t.Errorf("trips =\n%+v\nwant\n%+v", res.Trips, want)
	}
	if !res.Coverage.AllTime || res.Coverage.From != "2024-10-02" {
		t.Errorf("coverage = %+v", res.Coverage)
	}
}

// §7.12: a word matches through Country, Province or City; with both
// given, both must match.
func TestTripsByCountryAndCity(t *testing.T) {
	q := tripsSeed(t)
	for _, c := range []struct {
		country, city string
		want          []string
	}{
		{"日本", "", []string{"2025-04-01"}},
		{"京都", "", []string{"2025-04-01"}}, // country= also matches through Province and City
		{"", "杭州", []string{"2024-10-02"}},
		{"", "浙江", []string{"2024-10-02"}},
		{"", "京都府", []string{"2025-04-01"}},
		{"中国", "", []string{"2026-05-01", "2024-10-02"}},
		{"日本", "杭州", nil},
		{"中国", "北京", []string{"2026-05-01"}},
		{"", "上海", nil},
	} {
		res, err := q.svc.Trips(TripQuery{Request: qsAll, Country: c.country, City: c.city})
		if err != nil {
			t.Fatal(err)
		}
		if got := tripStarts(res); !reflect.DeepEqual(got, c.want) || res.Total != len(c.want) {
			t.Errorf("country %q city %q: %v (total %d), want %v", c.country, c.city, got, res.Total, c.want)
		}
	}
	res, _ := q.svc.Trips(TripQuery{Request: qsAll, Abroad: true})
	if got := tripStarts(res); !reflect.DeepEqual(got, []string{"2025-04-01"}) {
		t.Errorf("abroad: %v", got)
	}
}

// D14: a person filter takes the trips he is in the photos of, and, with
// wechat.read, the trips during which his linked wxids (also a merged
// member's) had private messages.
func TestTripsWithAPerson(t *testing.T) {
	q := tripsSeed(t)
	res, err := q.svc.Trips(TripQuery{Request: qsAll, PersonID: qsMom})
	if err != nil {
		t.Fatal(err)
	}
	if got := tripStarts(res); !reflect.DeepEqual(got, []string{"2025-04-01", "2024-10-02"}) || res.Total != 2 {
		t.Fatalf("妈妈: %v", got)
	}
	if res.Person != "妈妈" || !res.PersonLinked {
		t.Errorf("person %q linked %v", res.Person, res.PersonLinked)
	}
	jp, zj := res.Trips[0], res.Trips[1]
	if jp.PersonDays != 0 || jp.PersonChat != 25 || jp.PersonChatDays != 2 {
		t.Errorf("日本: days %d chat %d on %d days, want 0, 25, 2", jp.PersonDays, jp.PersonChat, jp.PersonChatDays)
	}
	if zj.PersonDays != 1 || zj.PersonChat != 0 {
		t.Errorf("浙江: days %d chat %d, want 1, 0", zj.PersonDays, zj.PersonChat)
	}

	photosOnly, _ := q.svc.Trips(TripQuery{Request: qsReq(true, false, true, false), PersonID: qsMom})
	if got := tripStarts(photosOnly); !reflect.DeepEqual(got, []string{"2024-10-02"}) || photosOnly.PersonLinked {
		t.Errorf("without wechat.read: %v linked %v", got, photosOnly.PersonLinked)
	}
	me, _ := q.svc.Trips(TripQuery{Request: qsAll, PersonID: qsMe})
	if got := tripStarts(me); !reflect.DeepEqual(got, []string{"2025-04-01"}) || me.PersonLinked || me.Trips[0].PersonDays != 1 {
		t.Errorf("我: %v linked %v", got, me.PersonLinked)
	}
	for name, r := range map[string]TripQuery{
		"hidden":         {Request: qsAll, PersonID: qsHidden},
		"no people.read": {Request: qsReq(true, true, false, false), PersonID: qsMom},
		"unknown":        {Request: qsAll, PersonID: "f1111111-1111-4111-8111-111111111111"},
	} {
		if res, _ := q.svc.Trips(r); len(res.Trips) != 0 || res.Total != 0 {
			t.Errorf("%s: %v", name, tripStarts(res))
		}
	}
}

func TestTripsOrderPagingAndOverlap(t *testing.T) {
	q := tripsSeed(t)
	for _, c := range []struct {
		name      string
		q         TripQuery
		want      []string
		remaining int
	}{
		{"asc", TripQuery{Request: qsAll, Asc: true}, []string{"2024-10-02", "2025-04-01", "2026-05-01"}, 0},
		{"limit 1", TripQuery{Request: qsAll, Limit: 1}, []string{"2026-05-01"}, 2},
		{"after, newest first", TripQuery{Request: qsAll, After: "2026-05-01"}, []string{"2025-04-01", "2024-10-02"}, 0},
		{"after, oldest first", TripQuery{Request: qsAll, Asc: true, After: "2024-10-02", Limit: 1}, []string{"2025-04-01"}, 1},
		{"overlap from", TripQuery{Request: qsAll, From: "2025-04-06"}, []string{"2026-05-01", "2025-04-01"}, 0},
		{"overlap to", TripQuery{Request: qsAll, To: "2024-10-02"}, []string{"2024-10-02"}, 0},
	} {
		res, err := q.svc.Trips(c.q)
		if err != nil {
			t.Fatal(err)
		}
		if got := tripStarts(res); !reflect.DeepEqual(got, c.want) || res.Remaining != c.remaining {
			t.Errorf("%s: %v remaining %d, want %v remaining %d", c.name, got, res.Remaining, c.want, c.remaining)
		}
	}
	if res, _ := q.svc.Trips(TripQuery{Request: qsAll, Limit: 1, After: "2026-05-01"}); res.Total != 3 {
		t.Errorf("Total counts every page: %d", res.Total)
	}
}

func TestTripsDetailRows(t *testing.T) {
	q := tripsSeed(t)
	res, _ := q.svc.Trips(TripQuery{Request: qsAll, City: "杭州", Detail: true})
	want := []TripDay{
		{Day: "2024-10-02", City: "杭州市", Photos: 50, Wx: 7},
		{Day: "2024-10-03", City: "绍兴市", Photos: 30},
		{Day: "2024-10-04"},
		{Day: "2024-10-05", City: "杭州市", Photos: 20, Wx: 3},
	}
	if len(res.Trips) != 1 || !reflect.DeepEqual(res.Trips[0].DayRows, want) {
		t.Fatalf("detail rows = %+v", res.Trips)
	}
	media, _ := q.svc.Trips(TripQuery{Request: qsReq(true, false, false, false), City: "杭州", Detail: true})
	for _, d := range media.Trips[0].DayRows {
		if d.Wx != 0 {
			t.Errorf("media-only detail row has WeChat: %+v", d)
		}
	}
	if plain, _ := q.svc.Trips(TripQuery{Request: qsAll, City: "杭州"}); plain.Trips[0].DayRows != nil {
		t.Error("rows without detail")
	}
}

func TestTripsNeedMediaRead(t *testing.T) {
	q := tripsSeed(t)
	res, err := q.svc.Trips(TripQuery{Request: qsReq(false, true, true, false)})
	if err != nil || res.Trips != nil || res.Total != 0 || res.Home != "" {
		t.Errorf("wechat-only: %+v %v", res, err)
	}
	other := qsAll
	other.Owner = "u2"
	if _, err := q.svc.Trips(TripQuery{Request: other}); !errors.Is(err, ErrOtherAccount) {
		t.Errorf("another account: %v", err)
	}
}

func TestTripPlaceText(t *testing.T) {
	places := map[string]library.Place{
		"sh": {Country: "中国", Province: "上海市", City: "上海市"},
		"ky": {Country: "日本", Province: "京都府", City: "京都市"},
		"os": {Country: "日本", Province: "大阪府", City: "大阪市"},
		"hz": {Country: "中国", Province: "浙江省", City: "杭州市"},
		"nb": {Country: "中国", Province: "浙江省", City: "宁波市"},
		"wz": {Country: "中国", Province: "浙江省", City: "温州市"},
		"js": {Country: "中国", Province: "江苏省", City: "苏州市"},
		"nj": {Country: "中国", Province: "江苏省", City: "南京市"},
		"nc": {Country: "中国", Province: "浙江省"}, // no city: never a city
	}
	for _, c := range []struct {
		name   string
		spots  []spotTally
		text   string
		cities int
		abroad bool
	}{
		{"上海 then 京都", []spotTally{{"d", "sh", 9}, {"d", "ky", 5}, {"d", "os", 1}}, "上海市、日本·京都市、大阪市", 3, true},
		{"six cities, five written", []spotTally{{"d", "hz", 9}, {"d", "nb", 8}, {"d", "js", 7}, {"d", "nj", 6}, {"d", "wz", 5}, {"d", "sh", 4}, {"d", "nc", 99}},
			"浙江省·杭州市、宁波市、江苏省·苏州市、南京市、浙江省·温州市", 6, false},
		{"ties by city label", []spotTally{{"d", "nb", 3}, {"d", "hz", 3}}, "浙江省·宁波市、杭州市", 2, false},
	} {
		text, cities, abroad := tripPlace(c.spots, places, "中国")
		if text != c.text || cities != c.cities || abroad != c.abroad {
			t.Errorf("%s: %q %d %v, want %q %d %v", c.name, text, cities, abroad, c.text, c.cities, c.abroad)
		}
	}
	if text, _, abroad := tripPlace([]spotTally{{"d", "ky", 1}}, places, ""); text != "京都府·京都市" || abroad {
		t.Errorf("home country unknown: %q abroad %v", text, abroad)
	}
}
