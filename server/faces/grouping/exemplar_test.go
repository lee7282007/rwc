package grouping

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

// exemplarFixture is one cluster of 11 core faces of one identity: faces
// 1–9 at ρ 0.90 down to 0.58 and two outliers (10 and 11, ρ 0.30 and 0.40,
// with the best quality). Faces 1 and 2 are near-duplicates (cosine 0.93).
// Faces 1–2 are from 2025, 3–6 from 2024 and 7–11 from 2023 (home zone).
func exemplarFixture() (members []Face, sum []float64) {
	var s synthSpace
	c := s.identity(nil, 0)
	dup := s.axis()
	rho := []float64{0.90, 0.86, 0.82, 0.78, 0.74, 0.70, 0.66, 0.62, 0.58, 0.30, 0.40}
	quality := []float64{0.30, 0.80, 0.50, 0.70, 0.90, 0.60, 0.95, 0.95, 0.95, 1.00, 1.00}
	years := []int{2025, 2025, 2024, 2024, 2024, 2024, 2023, 2023, 2023, 2023, 2023}
	for i := range rho {
		var v []float32
		if i < 2 {
			v = s.crafted(c, rho[i], dup, 0.05)
		} else {
			v = s.face(c, rho[i])
		}
		f := synthCore(int64(i+1), "e", v)
		f.Quality = quality[i]
		f.TakenAt = time.Date(years[i], 6, 1, 4, 0, 0, 0, time.UTC).Unix()
		members = append(members, f)
	}
	sum = make([]float64, Dim)
	for _, f := range members {
		AddTo(sum, f.Vec)
	}
	return members, sum
}

// exemplarYear is the year in the home zone (UTC+8), as the grouper passes it.
func exemplarYear(unix int64) int {
	return time.Unix(unix, 0).In(time.FixedZone("CST", 8*3600)).Year()
}

// Item 14: eligible are the faces with loo >= the median (1–6; the other 5,
// among them the two best-quality outliers, never appear). By q·loo the
// order is 2, 5, 4, 3, 6, 1: face 6 is skipped as the 4th 2024 face and
// face 1 as a near-duplicate of 2 (0.93 >= 0.90).
func TestExemplarsPickCentralSharpDiverseFaces(t *testing.T) {
	members, sum := exemplarFixture()
	year := exemplarYear
	got := Exemplars(members, sum, 12, year)
	if want := []int64{2, 5, 4, 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Exemplars = %v, want %v", got, want)
	}
	perYear := map[int]int{}
	for i, id := range got {
		f := members[id-1]
		perYear[year(f.TakenAt)]++
		for _, prev := range got[:i] {
			if d := Dot(f.Vec, members[prev-1].Vec); d >= 0.90 {
				t.Errorf("picks %d and %d have cosine %v >= 0.90", prev, id, d)
			}
		}
	}
	for y, n := range perYear {
		if n > 3 {
			t.Errorf("%d picks from %d, want <= 3", n, y)
		}
	}
	rev := slices.Clone(members)
	slices.Reverse(rev)
	if again := Exemplars(rev, sum, 12, year); !reflect.DeepEqual(again, got) {
		t.Errorf("reversed members give %v, want %v", again, got)
	}
	if two := Exemplars(members, sum, 2, year); !reflect.DeepEqual(two, []int64{2, 5}) {
		t.Errorf("k = 2 gives %v, want [2 5]", two)
	}
	if none := Exemplars(members, sum, 12, nil); !reflect.DeepEqual(none, []int64{2, 5, 4, 3, 6}) {
		t.Errorf("without the year rule: %v, want [2 5 4 3 6]", none)
	}
}

func TestExemplarsOfTinyClusters(t *testing.T) {
	var s synthSpace
	one := []Face{synthCore(7, "a", s.face(s.identity(nil, 0), 0.8))}
	sum := make([]float64, Dim)
	AddTo(sum, one[0].Vec)
	if got := Exemplars(one, sum, 12, nil); !reflect.DeepEqual(got, []int64{7}) {
		t.Errorf("a single member gives %v, want [7]", got)
	}
	if got := Exemplars(nil, nil, 12, nil); got != nil {
		t.Errorf("no members give %v, want nil", got)
	}
	if got := Exemplars(one, sum, 0, nil); got != nil {
		t.Errorf("k = 0 gives %v, want nil", got)
	}
}

// The median of an even count is the lower middle value: of four faces with
// leave-one-out similarities ≈ 0.79, 0.76, 0.73 and 0.69, faces 1–3 are
// eligible; both faces of a two-member cluster are.
func TestExemplarsTakeTheLowerMiddleValueAsTheMedian(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	var four []Face
	for i, rho := range []float64{0.9, 0.8, 0.7, 0.6} {
		four = append(four, synthCore(int64(i+1), "f", s.face(c, rho)))
	}
	sum := make([]float64, Dim)
	for _, f := range four {
		AddTo(sum, f.Vec)
	}
	if got := Exemplars(four, sum, 12, nil); !reflect.DeepEqual(got, []int64{1, 2, 3}) {
		t.Errorf("four members give %v, want [1 2 3]", got)
	}
	two := []Face{synthCore(1, "g", s.face(c, 0.6)), synthCore(2, "g", s.face(c, 0.7))}
	two[0].Quality = 0.9 // q·loo then orders them 1, 2
	sum = make([]float64, Dim)
	for _, f := range two {
		AddTo(sum, f.Vec)
	}
	if got := Exemplars(two, sum, 12, nil); !reflect.DeepEqual(got, []int64{1, 2}) {
		t.Errorf("two members give %v, want [1 2]", got)
	}
}

// q(f) weighs width, yaw and pitch, not quality alone. Four core faces of one
// centre at ρ 0.8 (equal leave-one-out, so all are eligible) with quality 0.8
// and (width, yaw, pitch) of (112, 0, 20), (70, 0, 0), (120, 30, 0) and
// (112, 0, 0) have q ≈ 0.902, 0.808, 0.880 and 0.920. Without the width term
// face 2 ties face 4, without yaw face 3 does, and without pitch face 1 does;
// each tie then goes to the lower id.
func TestExemplarsWeighWidthAndAngle(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	shapes := []struct {
		photo             string
		width, yaw, pitch float64
	}{{"w1", 112, 0, 20}, {"w2", 70, 0, 0}, {"w3", 120, 30, 0}, {"w4", 112, 0, 0}}
	var members []Face
	sum := make([]float64, Dim)
	for i, sh := range shapes {
		f := synthCore(int64(i+1), sh.photo, s.face(c, 0.8))
		f.WidthPx, f.YawDeg, f.PitchDeg = sh.width, sh.yaw, sh.pitch
		members = append(members, f)
		AddTo(sum, f.Vec)
	}
	if got := Exemplars(members, sum, 12, nil); !reflect.DeepEqual(got, []int64{4, 1, 3, 2}) {
		t.Errorf("Exemplars = %v, want [4 1 3 2]", got)
	}
}
