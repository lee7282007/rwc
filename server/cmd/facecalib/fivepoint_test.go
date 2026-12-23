package main

import (
	"math"
	"testing"
)

// turned is the ArcFace template turned by deg about its centre, scaled by
// s, moved to (cx, cy) in a w×h preview and normalized, in the given point
// order (0–4: eye, eye, nose, mouth corner, mouth corner).
func turned(deg, s, cx, cy float64, w, h int, order [5]int) [][2]float64 {
	var mx, my float64
	for _, p := range arcface {
		mx, my = mx+p[0]/5, my+p[1]/5
	}
	sin, cos := math.Sincos(deg * math.Pi / 180)
	out := make([][2]float64, 5)
	for i, k := range order {
		x, y := arcface[k][0]-mx, arcface[k][1]-my
		out[i] = [2]float64{(cx + s*(cos*x-sin*y)) / float64(w), (cy + s*(sin*x+cos*y)) / float64(h)}
	}
	return out
}

var (
	handed = [5]int{0, 1, 2, 3, 4} // the template's own order
	flip   = [5]int{1, 0, 2, 4, 3} // eyes and corners swapped: its mirror image
)

// The template itself, in a 112-px preview, fits with no residual and is not
// mirrored; the same points with eyes and corners swapped are the mirror
// image: 20.251 template px (mean of the five distances, as the Gate A
// investigators measured it; computed independently).
func TestFivePointsOfTheTemplate(t *testing.T) {
	lm := turned(0, 1, 56.02, 71.90, 112, 112, handed)
	if m, ok := mirroredFive(lm); !ok || m {
		t.Fatalf("template: mirrored %v ok %v; want not mirrored", m, ok)
	}
	if r, ok := fiveResidual(lm, 112, 112); !ok || r > 1e-9 {
		t.Fatalf("template residual %v ok %v; want 0", r, ok)
	}
	lm = turned(0, 1, 56.02, 71.90, 112, 112, flip)
	if m, ok := mirroredFive(lm); !ok || !m {
		t.Fatalf("swapped template: mirrored %v ok %v; want mirrored", m, ok)
	}
	if r, ok := fiveResidual(lm, 112, 112); !ok || math.Abs(r-20.251) > 0.001 {
		t.Fatalf("swapped template residual %.4f ok %v; want 20.251", r, ok)
	}
}

// A rotation keeps the handedness and the fit: the template turned by 95°,
// 180° and 265°, three times as big, on a 1080×810 (or 810×1080) preview
// fits with no residual. The residual is measured in preview pixels, so the
// normalized points must be scaled back by the preview's own width and
// height first. The image-x eye order of the first helper hands the fit the
// mirror image from 95° on.
func TestFivePointsTurnedOnAWidePreview(t *testing.T) {
	for _, size := range [][2]int{{1080, 810}, {810, 1080}} {
		for _, deg := range []float64{0, 95, 180, 265} {
			lm := turned(deg, 3, 400, 380, size[0], size[1], handed)
			if m, ok := mirroredFive(lm); !ok || m {
				t.Fatalf("%v at %v°: mirrored %v ok %v", size, deg, m, ok)
			}
			if r, ok := fiveResidual(lm, size[0], size[1]); !ok || r > 1e-9 {
				t.Fatalf("%v at %v°: residual %v ok %v; want 0", size, deg, r, ok)
			}
			// The first helper: eyes by image x, then the corners by their
			// projection on the new eye axis.
			xs := handed
			if lm[0][0] > lm[1][0] {
				xs = flip
			}
			old := turned(deg, 3, 400, 380, size[0], size[1], xs)
			m, _ := mirroredFive(old)
			r, _ := fiveResidual(old, size[0], size[1])
			if wantMirror := deg > 90; m != wantMirror || (m && math.Abs(r-20.251) > 0.001) || (!m && r > 1e-9) {
				t.Fatalf("%v at %v°, image-x order: mirrored %v residual %.4f", size, deg, m, r)
			}
		}
	}
}

// Without five points, or (for the residual) a preview size, there is no
// answer.
func TestFivePointsNeedFivePointsAndASize(t *testing.T) {
	lm := turned(0, 1, 56.02, 71.90, 112, 112, handed)
	if _, ok := mirroredFive(lm[:4]); ok {
		t.Fatal("four points gave a handedness")
	}
	if _, ok := mirroredFive(nil); ok {
		t.Fatal("no points gave a handedness")
	}
	if _, ok := fiveResidual(lm, 0, 810); ok {
		t.Fatal("no preview width gave a residual")
	}
	same := [][2]float64{{0.5, 0.5}, {0.5, 0.5}, {0.5, 0.5}, {0.5, 0.5}, {0.5, 0.5}}
	if _, ok := fiveResidual(same, 1080, 810); ok {
		t.Fatal("five equal points gave a residual")
	}
}
