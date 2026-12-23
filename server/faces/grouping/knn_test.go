package grouping

import (
	"reflect"
	"testing"
)

func TestKNNSkipsSamePhotoAndOrdersBySimThenIndex(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	// Faces 0 and 1 share photo "a"; 2 and 3 are copies of one vector (a tie).
	near := s.face(c, 0.9)
	faces := []Face{
		synthCore(10, "a", s.face(c, 0.9)),
		synthCore(11, "a", near),
		synthCore(12, "b", s.face(c, 0.4)),
		synthCore(13, "c", s.face(c, 0.4)),
		synthCore(14, "d", s.face(s.identity(nil, 0), 0.9)), // another identity: cosine 0
	}
	faces[3].Vec = faces[2].Vec
	nb := KNN(faces, 3, 1)
	if len(nb) != len(faces) {
		t.Fatalf("KNN gave %d rows, want %d", len(nb), len(faces))
	}
	for _, n := range nb[0] {
		if n.Index == 1 {
			t.Fatalf("face 0 lists face 1 of the same photo: %v", nb[0])
		}
	}
	// Row 0: faces 2 and 3 tie (cos 0.6), so 2 comes first; then face 4 (0).
	got := []int32{nb[0][0].Index, nb[0][1].Index, nb[0][2].Index}
	if !reflect.DeepEqual(got, []int32{2, 3, 4}) {
		t.Fatalf("row 0 order %v, want [2 3 4] (sim desc, then index asc)", got)
	}
	if nb[0][0].Sim != nb[0][1].Sim || nb[0][0].Sim < 0.59 || nb[0][0].Sim > 0.61 {
		t.Errorf("row 0 sims %v, want two equal values of 0.6", nb[0])
	}
	// Row 2: face 3 (cos 0.4, same vector → 1) first, then 0 and 1 (0.6).
	if nb[2][0].Index != 3 || nb[2][1].Index != 0 || nb[2][2].Index != 1 {
		t.Errorf("row 2 = %v, want indexes 3, 0, 1", nb[2])
	}
	if rows := KNN(faces, 0, 4); len(rows) != len(faces) || rows[0] != nil {
		t.Errorf("k = 0 gave %v, want empty rows", rows)
	}
}

func TestKNNIsTheSameForAnyWorkerCount(t *testing.T) {
	w := synthLibrary(11, 400, 20)
	var core []Face
	for _, f := range w.Faces {
		if ClassifyTier(f, ParamsAuraFaceV1) == TierCore {
			core = append(core, f)
		}
	}
	one := KNN(core, 20, 1)
	for _, workers := range []int{0, 3, 8, 64} {
		if got := KNN(core, 20, workers); !reflect.DeepEqual(got, one) {
			t.Fatalf("KNN with %d workers differs from 1 worker", workers)
		}
	}
	if len(one[0]) != 20 {
		t.Errorf("row 0 has %d neighbours, want 20", len(one[0]))
	}
}
