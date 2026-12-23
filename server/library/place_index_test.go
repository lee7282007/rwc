package library

import "testing"

func TestPlaceIndexListsEveryNamedPosition(t *testing.T) {
	s, _, x, _ := serviceFixture(t)
	if err := x.FailPlace("1.000,2.000", "timeout"); err != nil {
		t.Fatal(err)
	}
	got, err := s.PlaceIndex()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("PlaceIndex = %+v, want the two named positions (a failed lookup left out)", got)
	}
	kyoto := got["34.995,135.785"]
	if kyoto.Key != "34.995,135.785" || kyoto.Country != "日本" || kyoto.City != "京都市" || kyoto.POI != "清水寺" {
		t.Errorf("Kyoto = %+v", kyoto)
	}
	if got["39.943,116.326"].Province != "北京市" {
		t.Errorf("Beijing = %+v", got["39.943,116.326"])
	}
}
