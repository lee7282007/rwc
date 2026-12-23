// Package burst finds runs of near-identical photos taken seconds apart, the
// way the phone app does, so photos stored before the app learned to collapse
// bursts get the same treatment.
//
// The rules are the phone's exactly (app/lib/services/burst_detector.dart):
// a 9×8 difference hash of luminance, a sharpness score from the mean
// luminance gradient, and chained grouping by capture time and hash distance.
// Keeping the two implementations identical means a burst looks the same
// whichever side worked it out.
package burst

import (
	"image"
	"math/bits"
	"sort"
	"time"
)

// Signature is what a photo looks like, reduced to two numbers.
type Signature struct {
	// Hash is a 64-bit difference hash: one bit per horizontal neighbour pair
	// on a 9×8 luminance grid. Same shot: a few bits differ. Unrelated: ~32.
	Hash uint64
	// Sharpness is the mean luminance gradient; higher is more detail and
	// less motion blur. Decides which shot of a burst is kept.
	Sharpness float64
}

// Distance is the number of differing bits between two hashes.
func Distance(a, b uint64) int { return bits.OnesCount64(a ^ b) }

// SignatureOf computes the signature of a decoded image. Meant for the 64px
// "tiny" thumbnail: at that size every pixel is sampled and it is still cheap.
func SignatureOf(img image.Image) Signature {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return Signature{}
	}
	lum := make([]float64, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			// RGBA() is 16-bit; scale to the 8-bit range the phone uses so
			// the sharpness numbers are comparable.
			lum[y*w+x] = (0.299*float64(r) + 0.587*float64(g) + 0.114*float64(bl)) / 257
		}
	}

	const gw, gh = 9, 8
	var cells [gw * gh]float64
	for gy := 0; gy < gh; gy++ {
		y0, y1 := gy*h/gh, max((gy+1)*h/gh, gy*h/gh+1)
		for gx := 0; gx < gw; gx++ {
			x0, x1 := gx*w/gw, max((gx+1)*w/gw, gx*w/gw+1)
			sum, n := 0.0, 0
			for y := y0; y < y1 && y < h; y++ {
				for x := x0; x < x1 && x < w; x++ {
					sum += lum[y*w+x]
					n++
				}
			}
			if n > 0 {
				cells[gy*gw+gx] = sum / float64(n)
			}
		}
	}
	var hash uint64
	for y := 0; y < gh; y++ {
		for x := 0; x < gw-1; x++ {
			if cells[y*gw+x] < cells[y*gw+x+1] {
				hash |= 1 << uint(y*8+x)
			}
		}
	}

	grad, count := 0.0, 0
	for y := 0; y < h; y++ {
		for x := 0; x+1 < w; x++ {
			d := lum[y*w+x] - lum[y*w+x+1]
			if d < 0 {
				d = -d
			}
			grad += d
			count++
		}
	}
	sharp := 0.0
	if count > 0 {
		sharp = grad / float64(count)
	}
	return Signature{Hash: hash, Sharpness: sharp}
}

// Candidate is one photo as the grouper sees it.
type Candidate struct {
	ID      string
	TakenAt time.Time
	Signature
}

// Group is a run of near-identical photos taken seconds apart.
type Group struct {
	// Representative is the one worth keeping: sharpest, last taken on a tie.
	Representative string
	Members        []Candidate
}

// Thresholds measured on the owner's library; see the Dart detector for the
// numbers behind them.
const (
	DefaultMaxGap      = 5 * time.Second
	DefaultMaxDistance = 8
)

// GroupPhotos chains photos into bursts: each photo joins the run before it
// when taken within maxGap of the previous one and within maxDistance bits of
// it. Single photos are not returned.
func GroupPhotos(photos []Candidate, maxGap time.Duration, maxDistance int) []Group {
	sorted := append([]Candidate(nil), photos...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].TakenAt.Before(sorted[j].TakenAt) })

	var groups []Group
	var current []Candidate
	flush := func() {
		if len(current) > 1 {
			best := current[0]
			for _, c := range current[1:] {
				if c.Sharpness >= best.Sharpness {
					best = c
				}
			}
			groups = append(groups, Group{Representative: best.ID, Members: current})
		}
		current = nil
	}
	for _, p := range sorted {
		if len(current) > 0 {
			prev := current[len(current)-1]
			close := p.TakenAt.Sub(prev.TakenAt) <= maxGap &&
				Distance(prev.Hash, p.Hash) <= maxDistance
			if !close {
				flush()
			}
		}
		current = append(current, p)
	}
	flush()
	return groups
}
