package grouping

import "sync"

// Neighbor is one kNN entry: an index into the faces given to KNN, and the
// cosine to that face.
type Neighbor struct {
	Index int32
	Sim   float32
}

// KNN: for each face (by slice index), the k most similar faces of other
// photos, sim desc then index asc. Faces of the same photo are never
// neighbours. Rows are computed in parallel on max(1, workers) goroutines;
// each row is computed alone in a fixed order, so the result is the same for
// any workers >= 1.
func KNN(faces []Face, k, workers int) [][]Neighbor {
	out := make([][]Neighbor, len(faces))
	if k <= 0 || len(faces) == 0 {
		return out
	}
	workers = max(1, min(workers, len(faces)))
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := w; i < len(faces); i += workers {
				out[i] = knnRow(faces, i, k)
			}
		}(w)
	}
	wg.Wait()
	return out
}

// knnRow is face i's top k: j ascending, so an equal similarity keeps the
// lower index first.
func knnRow(faces []Face, i, k int) []Neighbor {
	top := make([]Neighbor, 0, k)
	v, photo := faces[i].Vec, faces[i].PhotoID
	for j := range faces {
		if j == i || faces[j].PhotoID == photo {
			continue
		}
		s := Dot(v, faces[j].Vec)
		if len(top) == k && !(s > top[k-1].Sim) {
			continue
		}
		pos := len(top)
		for pos > 0 && s > top[pos-1].Sim {
			pos--
		}
		if len(top) < k {
			top = append(top, Neighbor{})
		}
		copy(top[pos+1:], top[pos:len(top)-1])
		top[pos] = Neighbor{Index: int32(j), Sim: s}
	}
	return top
}
