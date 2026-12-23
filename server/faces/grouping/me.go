package grouping

import (
	"cmp"
	"maps"
	"math"
	"slices"
)

// "Me" inference (contract §12.8).
const (
	meMinShots    = 8    // a device needs this many front/selfie photos with a keyed face
	meMinCount    = 5    // the candidate is in at least this many of them…
	meMinShare    = 0.25 // …and in at least this share of them
	meWidestBonus = 0.5  // score = photos + 0.5·photos where the identity has the widest face
	meDominance   = 1.5  // the best score must be 1.5× the runner-up's
)

// MeFace is one face of a MePhoto: its identity key ("" none) and width.
type MeFace struct {
	Key     string
	WidthPx float64
}

// MePhoto is one photo as "me" inference sees it.
type MePhoto struct {
	PhotoID, DeviceID string
	Front, Selfie     bool
	Faces             []MeFace
}

// MeCandidate is an identity that may be the user: Count photos over Shots
// front/selfie photos of Devices devices.
type MeCandidate struct {
	Key                   string
	Count, Shots, Devices int
}

// InferMe proposes who "me" is (contract §12.8). Per device it takes the
// photos that are Front or Selfie with >= 1 keyed face (skipping a device with
// fewer than 8); c[I] counts those photos with I, L[I] those where I has the
// widest face (an unkeyed face wins a width tie, so it takes the bonus from
// no one), and score = c + 0.5·L. The best identity by (score desc, key asc)
// is the device's candidate when c >= max(5, 0.25·shots) and its score is at
// least 1.5× the runner-up's. Devices are combined by key (Count and Shots
// summed, Devices counted) and ordered by Count desc, then Key asc.
func InferMe(photos []MePhoto) []MeCandidate {
	byDevice := map[string][]MePhoto{}
	for _, ph := range photos {
		if !(ph.Front || ph.Selfie) || !slices.ContainsFunc(ph.Faces, func(f MeFace) bool { return f.Key != "" }) {
			continue
		}
		byDevice[ph.DeviceID] = append(byDevice[ph.DeviceID], ph)
	}
	total := map[string]*MeCandidate{}
	for _, dev := range slices.Sorted(maps.Keys(byDevice)) {
		shots := byDevice[dev]
		if len(shots) < meMinShots {
			continue
		}
		c, l := map[string]int{}, map[string]int{}
		for _, ph := range shots {
			seen := map[string]bool{}
			widest := -1
			for i, f := range ph.Faces {
				if f.Key != "" && !seen[f.Key] {
					seen[f.Key] = true
					c[f.Key]++
				}
				if w := ph.Faces; widest < 0 || f.WidthPx > w[widest].WidthPx || (f.WidthPx == w[widest].WidthPx && f.Key < w[widest].Key) {
					widest = i
				}
			}
			if k := ph.Faces[widest].Key; k != "" {
				l[k]++
			}
		}
		score := func(k string) float64 { return float64(c[k]) + meWidestBonus*float64(l[k]) }
		keys := slices.Sorted(maps.Keys(c))
		slices.SortStableFunc(keys, func(a, b string) int { return cmp.Compare(score(b), score(a)) })
		best := keys[0]
		if float64(c[best]) < math.Max(meMinCount, meMinShare*float64(len(shots))) {
			continue
		}
		if len(keys) > 1 && score(best) < meDominance*score(keys[1]) {
			continue
		}
		cand := total[best]
		if cand == nil {
			cand = &MeCandidate{Key: best}
			total[best] = cand
		}
		cand.Count += c[best]
		cand.Shots += len(shots)
		cand.Devices++
	}
	var out []MeCandidate
	for _, k := range slices.Sorted(maps.Keys(total)) {
		out = append(out, *total[k])
	}
	slices.SortStableFunc(out, func(a, b MeCandidate) int { return cmp.Compare(b.Count, a.Count) })
	return out
}
