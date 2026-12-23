package grouping

import (
	"cmp"
	"maps"
	"slices"
)

// Label verdicts (personal.LabelIs, LabelIsNot, LabelNotFace).
const (
	verdictIs      = "is"
	verdictIsNot   = "is_not"
	verdictNotFace = "not_face"
)

// Reattach thresholds (contract §12.11).
const (
	labelSameFaceIoU = 0.6 // labels of one photo this close are one physical face
	matchIoU         = 0.5 // primary label → detection match
	fallbackIoU      = 0.3 // centre-containment fallback floor
)

// Label is one user mark, keyed by photo and box. Source is "user" or
// "anchor" (personal.SourceUser/SourceAnchor); Reattach treats both alike,
// calibration Stage C uses "user" only.
type Label struct {
	ID                        int64
	PhotoID                   string
	Box                       Box
	Verdict, PersonID, Source string
	CreatedAt                 int64
}

// Det is one detected face of the current index.
type Det struct {
	FaceID  int64
	PhotoID string
	Box     Box
}

// IoU is the intersection over union of two boxes; 0 when the union is empty.
// On normalized boxes it equals the pixel IoU.
func IoU(a, b Box) float64 {
	ix := max(0, min(a.X+a.W, b.X+b.W)-max(a.X, b.X))
	iy := max(0, min(a.Y+a.H, b.Y+b.H)-max(a.Y, b.Y))
	inter := ix * iy
	u := a.W*a.H + b.W*b.H - inter
	if u <= 0 {
		return 0
	}
	return inter / u
}

// labelGroup is one physical face's labels, oldest first, and its verdict.
type labelGroup struct {
	labels  []Label
	is      string
	isNot   map[string]bool
	notFace bool
}

func (g *labelGroup) newest() Label { return g.labels[len(g.labels)-1] }

// Reattach resolves labels onto detections (contract §12.11), photo by photo.
// Labels with IoU >= 0.6 are one physical face; its labels apply oldest →
// newest (CreatedAt, then ID), the latest winning: is P sets the person and
// drops P from is_not and not_face; is_not P adds P and clears the person if
// it was P; not_face sets NotFace and clears the person. Its box is the newest
// label's. Faces match detections greedily 1:1 by (score desc, newest label
// desc, FaceID asc): IoU >= 0.5 scores IoU; 0.3 <= IoU < 0.5 with each centre
// inside the other box and an area ratio in [0.5, 2] scores IoU − 1.
//
// canon maps a person id to its canonical id; a person absent from it is
// dropped. A Pin never lists its PersonID in IsNot; IsNot is sorted and
// de-duplicated; a match that says nothing gives no Pin. An unmatched face
// (also every face of a photo with no detections) is dormant: its newest
// label id. pins are sorted by FaceID, dormant ascending.
func Reattach(labels []Label, dets []Det, canon map[string]string) (pins []Pin, dormant []int64) {
	labelsOf := map[string][]Label{}
	for _, l := range labels {
		labelsOf[l.PhotoID] = append(labelsOf[l.PhotoID], l)
	}
	detsOf := map[string][]Det{}
	for _, d := range dets {
		detsOf[d.PhotoID] = append(detsOf[d.PhotoID], d)
	}
	for _, photo := range slices.Sorted(maps.Keys(labelsOf)) {
		groups := groupLabels(labelsOf[photo])
		ds := slices.Clone(detsOf[photo])
		slices.SortFunc(ds, func(a, b Det) int { return cmp.Compare(a.FaceID, b.FaceID) })
		for _, m := range matchLabelGroups(groups, ds) {
			if m.det < 0 {
				dormant = append(dormant, groups[m.group].newest().ID)
				continue
			}
			if pin, ok := groups[m.group].pin(ds[m.det].FaceID, canon); ok {
				pins = append(pins, pin)
			}
		}
	}
	slices.SortFunc(pins, func(a, b Pin) int { return cmp.Compare(a.FaceID, b.FaceID) })
	slices.Sort(dormant)
	return pins, dormant
}

// groupLabels unions one photo's labels with IoU >= 0.6 and resolves each
// group oldest → newest.
func groupLabels(ls []Label) []*labelGroup {
	ls = slices.Clone(ls)
	slices.SortFunc(ls, func(a, b Label) int {
		if a.CreatedAt != b.CreatedAt {
			return cmp.Compare(a.CreatedAt, b.CreatedAt)
		}
		return cmp.Compare(a.ID, b.ID)
	})
	parent := make([]int, len(ls))
	for i := range parent {
		parent[i] = i
	}
	find := func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	for i := range ls {
		for j := i + 1; j < len(ls); j++ {
			if IoU(ls[i].Box, ls[j].Box) >= labelSameFaceIoU {
				if a, b := find(i), find(j); a != b {
					parent[max(a, b)] = min(a, b)
				}
			}
		}
	}
	byRoot := map[int]*labelGroup{}
	var groups []*labelGroup
	for i, l := range ls {
		r := find(i)
		g := byRoot[r]
		if g == nil {
			g = &labelGroup{isNot: map[string]bool{}}
			byRoot[r] = g
			groups = append(groups, g)
		}
		g.labels = append(g.labels, l)
	}
	for _, g := range groups {
		for _, l := range g.labels {
			switch l.Verdict {
			case verdictIs:
				if l.PersonID != "" {
					g.is = l.PersonID
					delete(g.isNot, l.PersonID)
					g.notFace = false
				}
			case verdictIsNot:
				if l.PersonID != "" {
					g.isNot[l.PersonID] = true
					if g.is == l.PersonID {
						g.is = ""
					}
				}
			case verdictNotFace:
				g.notFace = true
				g.is = ""
			}
		}
	}
	return groups
}

// labelMatch pairs a label group with a detection index (-1: none).
type labelMatch struct{ group, det int }

// matchLabelGroups is the greedy 1:1 match of one photo's groups to its detections.
func matchLabelGroups(groups []*labelGroup, ds []Det) []labelMatch {
	type pair struct {
		g, d  int
		score float64
	}
	var pairs []pair
	for gi, g := range groups {
		box := g.newest().Box
		for di, d := range ds {
			iou := IoU(box, d.Box)
			switch {
			case iou >= matchIoU:
				pairs = append(pairs, pair{g: gi, d: di, score: iou})
			case iou >= fallbackIoU && centreIn(box, d.Box) && centreIn(d.Box, box) && areaRatioOK(box, d.Box):
				pairs = append(pairs, pair{g: gi, d: di, score: iou - 1})
			}
		}
	}
	slices.SortFunc(pairs, func(a, b pair) int {
		if a.score != b.score {
			return cmp.Compare(b.score, a.score)
		}
		na, nb := groups[a.g].newest(), groups[b.g].newest()
		if na.CreatedAt != nb.CreatedAt {
			return cmp.Compare(nb.CreatedAt, na.CreatedAt)
		}
		if na.ID != nb.ID {
			return cmp.Compare(nb.ID, na.ID)
		}
		return cmp.Compare(ds[a.d].FaceID, ds[b.d].FaceID)
	})
	out := make([]labelMatch, len(groups))
	for i := range out {
		out[i] = labelMatch{group: i, det: -1}
	}
	usedDet := make([]bool, len(ds))
	for _, p := range pairs {
		if out[p.g].det >= 0 || usedDet[p.d] {
			continue
		}
		out[p.g].det = p.d
		usedDet[p.d] = true
	}
	return out
}

// pin turns a matched group into the detection's Pin in canonical persons.
func (g *labelGroup) pin(faceID int64, canon map[string]string) (Pin, bool) {
	person := ""
	if g.is != "" {
		if c, ok := canon[g.is]; ok && c != "" {
			person = c
		}
	}
	var nots []string
	for p := range g.isNot {
		if c, ok := canon[p]; ok && c != "" && c != person {
			nots = append(nots, c)
		}
	}
	nots = sortedUnique(nots)
	if len(nots) == 0 {
		nots = nil
	}
	if person == "" && nots == nil && !g.notFace {
		return Pin{}, false
	}
	return Pin{FaceID: faceID, PersonID: person, IsNot: nots, NotFace: g.notFace}, true
}

// centreIn reports whether a's centre lies inside b.
func centreIn(a, b Box) bool {
	cx, cy := a.X+a.W/2, a.Y+a.H/2
	return cx >= b.X && cx <= b.X+b.W && cy >= b.Y && cy <= b.Y+b.H
}

// areaRatioOK reports whether area(a)/area(b) is in [0.5, 2].
func areaRatioOK(a, b Box) bool {
	aa, bb := a.W*a.H, b.W*b.H
	if aa <= 0 || bb <= 0 {
		return false
	}
	r := aa / bb
	return r >= 0.5 && r <= 2
}
