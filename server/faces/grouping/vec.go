package grouping

import "math"

// Dot is the dot product of a and b over their common length, summed in
// float32 with 8 accumulators. For unit vectors it is the cosine.
func Dot(a, b []float32) float32 {
	n := min(len(a), len(b))
	a, b = a[:n], b[:n]
	var s0, s1, s2, s3, s4, s5, s6, s7 float32
	i := 0
	for ; i+8 <= n; i += 8 {
		x, y := a[i:i+8:i+8], b[i:i+8:i+8]
		s0 += x[0] * y[0]
		s1 += x[1] * y[1]
		s2 += x[2] * y[2]
		s3 += x[3] * y[3]
		s4 += x[4] * y[4]
		s5 += x[5] * y[5]
		s6 += x[6] * y[6]
		s7 += x[7] * y[7]
	}
	for ; i < n; i++ {
		s0 += a[i] * b[i]
	}
	return ((s0 + s1) + (s2 + s3)) + ((s4 + s5) + (s6 + s7))
}

// DotF64 is the dot product of a vector and a float64 sum vector over their
// common length.
func DotF64(a []float32, s []float64) float64 {
	n := min(len(a), len(s))
	a, s = a[:n], s[:n]
	var s0, s1, s2, s3 float64
	i := 0
	for ; i+4 <= n; i += 4 {
		x, y := a[i:i+4:i+4], s[i:i+4:i+4]
		s0 += float64(x[0]) * y[0]
		s1 += float64(x[1]) * y[1]
		s2 += float64(x[2]) * y[2]
		s3 += float64(x[3]) * y[3]
	}
	for ; i < n; i++ {
		s0 += float64(a[i]) * s[i]
	}
	return (s0 + s1) + (s2 + s3)
}

// AddTo adds v to sum, element by element, over their common length.
func AddTo(sum []float64, v []float32) {
	n := min(len(sum), len(v))
	for i := 0; i < n; i++ {
		sum[i] += float64(v[i])
	}
}

// Normalize scales v to unit length in place and returns its norm before
// scaling. A zero (or non-finite) norm leaves v unchanged.
func Normalize(v []float32) float32 {
	var ss float64
	for _, x := range v {
		ss += float64(x) * float64(x)
	}
	norm := math.Sqrt(ss)
	if norm == 0 || math.IsInf(norm, 0) || math.IsNaN(norm) {
		return float32(norm)
	}
	for i, x := range v {
		v[i] = float32(float64(x) / norm)
	}
	return float32(norm)
}

// dotSums is the dot product of two float64 sum vectors.
func dotSums(a, b []float64) float64 {
	n := min(len(a), len(b))
	a, b = a[:n], b[:n]
	var s0, s1, s2, s3 float64
	i := 0
	for ; i+4 <= n; i += 4 {
		x, y := a[i:i+4:i+4], b[i:i+4:i+4]
		s0 += x[0] * y[0]
		s1 += x[1] * y[1]
		s2 += x[2] * y[2]
		s3 += x[3] * y[3]
	}
	for ; i < n; i++ {
		s0 += a[i] * b[i]
	}
	return (s0 + s1) + (s2 + s3)
}
