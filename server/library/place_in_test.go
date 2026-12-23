package library

import "testing"

// The 时间线 names places without the owner's own country (spec §4.1
// "常住国家省掉国家一级"); every other country stays.
func TestPlaceLabelsInAHomeCountry(t *testing.T) {
	shanghai := Place{Country: "中国", Province: "上海市", City: "上海市", District: "黄浦区", Name: "南京东路", POI: "外滩、外白渡桥"}
	beijing := Place{Country: "中国", Province: "北京市", City: "北京", District: "海淀区", Name: "国家图书馆"}
	kyoto := Place{Country: "日本", Province: "京都府", City: "京都市", District: "东山区", Name: "清水寺", POI: "清水寺"}
	noCountry := Place{Province: "浙江省", City: "杭州市", District: "西湖区", Name: "断桥"}
	for _, c := range []struct {
		name                  string
		p                     Place
		home                  string
		city, district, label string
	}{
		{"home country dropped", shanghai, "中国", "上海市", "上海市·黄浦区", "上海市·黄浦区·外滩"},
		{"a city the province already says", beijing, "中国", "北京市", "北京市·海淀区", "北京市·海淀区·国家图书馆"},
		{"abroad keeps its country", kyoto, "中国", "日本·京都府·京都市", "日本·京都府·京都市·东山区", "日本·京都府·京都市·东山区·清水寺"},
		{"home unknown keeps the country", shanghai, "", "中国·上海市", "中国·上海市·黄浦区", "中国·上海市·黄浦区·外滩"},
		{"another home", shanghai, "日本", "中国·上海市", "中国·上海市·黄浦区", "中国·上海市·黄浦区·外滩"},
		{"no country", noCountry, "中国", "浙江省·杭州市", "浙江省·杭州市·西湖区", "浙江省·杭州市·西湖区·断桥"},
		{"empty place", Place{}, "中国", "", "", ""},
	} {
		if got := c.p.CityLabelIn(c.home); got != c.city {
			t.Errorf("%s: CityLabelIn = %q, want %q", c.name, got, c.city)
		}
		if got := c.p.DistrictLabelIn(c.home); got != c.district {
			t.Errorf("%s: DistrictLabelIn = %q, want %q", c.name, got, c.district)
		}
		if got := c.p.LabelIn(c.home); got != c.label {
			t.Errorf("%s: LabelIn = %q, want %q", c.name, got, c.label)
		}
	}
	// Home empty: the same as the country-keeping labels.
	if kyoto.CityLabelIn("") != kyoto.CityLabel() || kyoto.LabelIn("") != kyoto.Label() {
		t.Errorf("home \"\" differs from CityLabel/Label: %q %q", kyoto.CityLabelIn(""), kyoto.LabelIn(""))
	}
}
