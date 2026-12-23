package grouping

import (
	"math"
	"testing"
)

// Vision reports boxes that reach past the frame; Clamp keeps the part inside
// it, and says when nothing is left.
func TestBoxClampCutsToTheUnitSquare(t *testing.T) {
	cases := []struct {
		name string
		in   Box
		want Box
		ok   bool
	}{
		{"inside", Box{0.41, 0.22, 0.12, 0.16}, Box{0.41, 0.22, 0.12, 0.16}, true},
		{"touching every edge", Box{0, 0, 1, 1}, Box{0, 0, 1, 1}, true},
		{"past the left edge", Box{-0.02, 0.40, 0.10, 0.10}, Box{0, 0.40, 0.08, 0.10}, true},
		{"past the top edge", Box{0.30, -0.05, 0.10, 0.20}, Box{0.30, 0, 0.10, 0.15}, true},
		{"past the right edge", Box{0.95, 0.40, 0.10, 0.10}, Box{0.95, 0.40, 0.05, 0.10}, true},
		{"past the bottom edge", Box{0.30, 0.95, 0.10, 0.10}, Box{0.30, 0.95, 0.10, 0.05}, true},
		{"past the left and bottom edges", Box{-0.02, 0.95, 0.10, 0.10}, Box{0, 0.95, 0.08, 0.05}, true},
		{"larger than the frame", Box{-0.1, -0.2, 1.3, 1.4}, Box{0, 0, 1, 1}, true},
		{"left of the frame", Box{-0.2, 0.4, 0.1, 0.1}, Box{}, false},
		{"right of the frame", Box{1.0, 0.4, 0.1, 0.1}, Box{}, false},
		{"below the frame", Box{0.4, 1.02, 0.1, 0.1}, Box{}, false},
		{"no width", Box{0.4, 0.4, 0, 0.1}, Box{}, false},
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-12 }
	for _, c := range cases {
		got, ok := c.in.Clamp()
		if ok != c.ok || !near(got.X, c.want.X) || !near(got.Y, c.want.Y) || !near(got.W, c.want.W) || !near(got.H, c.want.H) {
			t.Errorf("%s: %+v.Clamp() = %+v, %v; want %+v, %v", c.name, c.in, got, ok, c.want, c.ok)
		}
	}
}
