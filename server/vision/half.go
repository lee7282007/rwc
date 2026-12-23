package vision

import (
	"fmt"
	"math"
)

// EncodeHalf writes v as IEEE-754 binary16, little-endian, rounding to nearest even (2 bytes per value).
func EncodeHalf(v []float32) []byte {
	out := make([]byte, 2*len(v))
	for i, f := range v {
		h := halfBits(f)
		out[2*i] = byte(h)
		out[2*i+1] = byte(h >> 8)
	}
	return out
}

// DecodeHalf reads EncodeHalf's format; an odd length is an error.
func DecodeHalf(b []byte) ([]float32, error) {
	if len(b)%2 != 0 {
		return nil, fmt.Errorf("vision: %d bytes of half floats, want an even number", len(b))
	}
	out := make([]float32, len(b)/2)
	for i := range out {
		out[i] = halfValue(uint16(b[2*i]) | uint16(b[2*i+1])<<8)
	}
	return out, nil
}

// Normalize scales v to unit length in place and returns its norm before scaling (0 leaves v unchanged).
func Normalize(v []float32) float64 {
	var sum float64
	for _, f := range v {
		sum += float64(f) * float64(f)
	}
	n := math.Sqrt(sum)
	if n == 0 {
		return 0
	}
	for i, f := range v {
		v[i] = float32(float64(f) / n)
	}
	return n
}

// halfBits is f as binary16 bits, rounded to nearest even: values too large
// for a half become infinity, values too small become zero, and a NaN stays a
// NaN. halfBits in server/cmd/rwc-vision/faces.swift is the same
// conversion.
func halfBits(f float32) uint16 {
	x := math.Float32bits(f)
	sign := uint16(x>>16) & 0x8000
	exp := int(x>>23) & 0xff // biased by 127
	mant := x & 0x7fffff
	switch {
	case exp == 0xff && mant != 0:
		return sign | 0x7e00 // NaN
	case exp >= 127+16:
		return sign | 0x7c00 // |f| ≥ 2^16 or infinity
	case exp >= 127-14:
		// A normal half: keep 10 of the 23 mantissa bits. Rounding up may
		// carry into the exponent, and from the largest half to infinity.
		h := uint32(exp-127+15)<<10 | mant>>13
		return sign | uint16(roundEven(h, mant&0x1fff, 13))
	case exp >= 127-25:
		// A half subnormal: whole units of 2^-24, rounding up may reach the
		// smallest normal half (0x0400).
		full := mant | 0x800000 // f = full · 2^(exp-150)
		shift := uint(126 - exp)
		return sign | uint16(roundEven(full>>shift, full&(1<<shift-1), shift))
	default:
		return sign // below half of 2^-24, or a float32 subnormal
	}
}

// roundEven rounds kept up when the dropped low bits (rest, out of n bits)
// are more than half, or exactly half and kept is odd.
func roundEven(kept, rest uint32, n uint) uint32 {
	half := uint32(1) << (n - 1)
	if rest > half || (rest == half && kept&1 == 1) {
		kept++
	}
	return kept
}

// halfValue is the float32 value of the binary16 bits h (exact).
func halfValue(h uint16) float32 {
	sign := uint32(h&0x8000) << 16
	exp := uint32(h>>10) & 0x1f
	mant := uint32(h & 0x3ff)
	switch exp {
	case 0x1f: // infinity or NaN
		return math.Float32frombits(sign | 0x7f800000 | mant<<13)
	case 0: // zero or subnormal: mant · 2^-24
		v := float32(mant) / (1 << 24)
		if sign != 0 {
			v = -v
		}
		return v
	default:
		return math.Float32frombits(sign | (exp-15+127)<<23 | mant<<13)
	}
}
