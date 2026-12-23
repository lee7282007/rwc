package grouping

import (
	"math"
	"testing"
)

// vecRamp is a deterministic vector of n values in [-1, 1].
func vecRamp(n int, phase float64) []float32 {
	v := make([]float32, n)
	for i := range v {
		v[i] = float32(math.Sin(float64(i)*0.37 + phase))
	}
	return v
}

func TestDotMatchesAFloat64Sum(t *testing.T) {
	for _, n := range []int{0, 1, 7, 8, 13, Dim} {
		a, b := vecRamp(n, 0.1), vecRamp(n, 1.7)
		var want float64
		for i := range a {
			want += float64(a[i]) * float64(b[i])
		}
		if got := Dot(a, b); math.Abs(float64(got)-want) > 1e-4 {
			t.Errorf("n=%d: Dot = %v, want %v", n, got, want)
		}
		sum := make([]float64, n)
		for i := range b {
			sum[i] = float64(b[i]) * 3
		}
		if got := DotF64(a, sum); math.Abs(got-3*want) > 1e-9 {
			t.Errorf("n=%d: DotF64 = %v, want %v", n, got, 3*want)
		}
	}
	// Different lengths read the common prefix only.
	a, b := vecRamp(Dim, 0.1), vecRamp(10, 1.7)
	var want float64
	for i := range b {
		want += float64(a[i]) * float64(b[i])
	}
	if got := Dot(a, b); math.Abs(float64(got)-want) > 1e-5 {
		t.Errorf("Dot over a 10-value prefix = %v, want %v", got, want)
	}
	if got := Dot(b, a); got != Dot(a, b) {
		t.Errorf("Dot is not symmetric: %v vs %v", got, Dot(a, b))
	}
}

func TestAddToAndNormalize(t *testing.T) {
	sum := []float64{1, 2, 3}
	AddTo(sum, []float32{0.5, -1, 2, 99})
	if sum[0] != 1.5 || sum[1] != 1 || sum[2] != 5 {
		t.Errorf("AddTo = %v, want [1.5 1 5]", sum)
	}
	v := []float32{3, 4}
	if norm := Normalize(v); norm != 5 {
		t.Errorf("Normalize returned %v, want the old norm 5", norm)
	}
	if v[0] != 0.6 || v[1] != 0.8 {
		t.Errorf("Normalize left %v, want [0.6 0.8]", v)
	}
	zero := []float32{0, 0, 0}
	if norm := Normalize(zero); norm != 0 || zero[0] != 0 || zero[1] != 0 || zero[2] != 0 {
		t.Errorf("Normalize(zero) = %v, %v; want 0 and the vector unchanged", norm, zero)
	}
	long := vecRamp(Dim, 0.3)
	Normalize(long)
	if d := Dot(long, long); math.Abs(float64(d)-1) > 1e-5 {
		t.Errorf("a normalized vector has Dot with itself %v, want 1", d)
	}
}
