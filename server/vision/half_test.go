package vision

import (
	"bytes"
	"math"
	"math/rand/v2"
	"testing"
)

// halfOf encodes one value and returns its 16 bits.
func halfOf(t *testing.T, v float32) uint16 {
	t.Helper()
	b := EncodeHalf([]float32{v})
	if len(b) != 2 {
		t.Fatalf("EncodeHalf(%g) gave %d bytes, want 2", v, len(b))
	}
	return uint16(b[0]) | uint16(b[1])<<8
}

func TestEncodeHalfRoundsToNearestEven(t *testing.T) {
	p := func(e int) float32 { return float32(math.Ldexp(1, e)) }
	cases := []struct {
		name string
		in   float32
		want uint16
	}{
		{"one", 1, 0x3c00},
		{"minus one", -1, 0xbc00},
		{"half", 0.5, 0x3800},
		{"zero", 0, 0x0000},
		{"minus zero", float32(math.Copysign(0, -1)), 0x8000},
		{"smallest subnormal", p(-24), 0x0001},
		{"largest subnormal", 1023 * p(-24), 0x03ff},
		{"smallest normal", p(-14), 0x0400},
		{"largest half", 65504, 0x7bff},
		{"below the overflow tie", 65519, 0x7bff},
		{"overflow tie becomes infinity", 65520, 0x7c00},
		{"too large", 1e6, 0x7c00},
		{"infinity", float32(math.Inf(1)), 0x7c00},
		{"minus infinity", float32(math.Inf(-1)), 0xfc00},
		{"tie with an even neighbour below stays", 1 + p(-11), 0x3c00},
		{"tie with an odd neighbour below rounds up", 1 + 3*p(-11), 0x3c02},
		{"just past a tie rounds up", 1 + p(-11) + p(-20), 0x3c01},
		{"just short of a tie rounds down", 1 + p(-11) - p(-20), 0x3c00},
		{"1/sqrt(512), a component of an even unit vector", float32(1 / math.Sqrt(512)), 0x29a8},
		{"subnormal tie rounds down to an even zero", p(-25), 0x0000},
		{"just past the subnormal tie", p(-25) + p(-40), 0x0001},
		{"subnormal tie rounds up to an even two", 3 * p(-25), 0x0002},
		{"subnormal tie rounds down to an even two", 5 * p(-25), 0x0002},
		{"tie below the smallest normal rounds up into it", p(-14) - p(-25), 0x0400},
		{"too small for a half", p(-30), 0x0000},
		{"a float32 subnormal", p(-140), 0x0000},
	}
	for _, c := range cases {
		if got := halfOf(t, c.in); got != c.want {
			t.Errorf("%s: EncodeHalf(%g) = %#04x, want %#04x", c.name, c.in, got, c.want)
		}
	}
	if got := halfOf(t, float32(math.NaN())); got&0x7c00 != 0x7c00 || got&0x03ff == 0 {
		t.Errorf("EncodeHalf(NaN) = %#04x, want a half NaN", got)
	}
}

func TestEncodeHalfIsLittleEndian(t *testing.T) {
	got := EncodeHalf([]float32{1, -2, 0.5})
	want := []byte{0x00, 0x3c, 0x00, 0xc0, 0x00, 0x38}
	if !bytes.Equal(got, want) {
		t.Fatalf("EncodeHalf(1, -2, 0.5) = % x, want % x", got, want)
	}
	if got := EncodeHalf(nil); len(got) != 0 {
		t.Fatalf("EncodeHalf(nil) = % x, want no bytes", got)
	}
}

func TestDecodeHalfReadsKnownBits(t *testing.T) {
	cases := []struct {
		bits uint16
		want float32
	}{
		{0x3c00, 1},
		{0xbc00, -1},
		{0x3800, 0.5},
		{0x0000, 0},
		{0x0001, float32(math.Ldexp(1, -24))},
		{0x03ff, float32(math.Ldexp(1023, -24))},
		{0x83ff, float32(-math.Ldexp(1023, -24))},
		{0x0400, float32(math.Ldexp(1, -14))},
		{0x29a8, float32(math.Ldexp(1448, -15))},
		{0x7bff, 65504},
		{0xc000, -2},
		{0x7c00, float32(math.Inf(1))},
		{0xfc00, float32(math.Inf(-1))},
	}
	for _, c := range cases {
		got, err := DecodeHalf([]byte{byte(c.bits), byte(c.bits >> 8)})
		if err != nil || len(got) != 1 || got[0] != c.want {
			t.Errorf("DecodeHalf(%#04x) = %v, %v; want [%g]", c.bits, got, err, c.want)
		}
	}
	if got, err := DecodeHalf([]byte{0x00, 0x80}); err != nil || len(got) != 1 || got[0] != 0 || !math.Signbit(float64(got[0])) {
		t.Errorf("DecodeHalf(0x8000) = %v, %v; want [-0]", got, err)
	}
	if got, err := DecodeHalf([]byte{0x00, 0x7e}); err != nil || len(got) != 1 || !math.IsNaN(float64(got[0])) {
		t.Errorf("DecodeHalf(0x7e00) = %v, %v; want [NaN]", got, err)
	}
}

func TestDecodeHalfRejectsAnOddLength(t *testing.T) {
	if got, err := DecodeHalf([]byte{0x00, 0x3c, 0x00}); err == nil {
		t.Fatalf("DecodeHalf of 3 bytes = %v, want an error", got)
	}
	if got, err := DecodeHalf(nil); err != nil || len(got) != 0 {
		t.Fatalf("DecodeHalf(nil) = %v, %v; want no values and no error", got, err)
	}
}

// Every half that is not a NaN decodes to a float32 that encodes back to the
// same bits.
func TestHalfRoundTripKeepsEveryHalf(t *testing.T) {
	bad := 0
	for h := 0; h <= 0xffff; h++ {
		if h&0x7c00 == 0x7c00 && h&0x03ff != 0 {
			continue // NaN
		}
		v, err := DecodeHalf([]byte{byte(h), byte(h >> 8)})
		if err != nil {
			t.Fatal(err)
		}
		if back := halfOf(t, v[0]); back != uint16(h) {
			if bad++; bad <= 5 {
				t.Errorf("%#04x decodes to %g, which encodes to %#04x", h, v[0], back)
			}
		}
	}
	if bad > 0 {
		t.Fatalf("%d halves did not survive the round trip", bad)
	}
}

// 512 values in [-1, 1] come back within half a unit in the last place:
// |v|·2⁻¹¹, or 2⁻²⁵ below the smallest normal half. Truncation instead of
// rounding breaks this bound, though not the contract's 4.9e-4.
func TestHalfRoundTripOf512RandomValues(t *testing.T) {
	r := rand.New(rand.NewPCG(20261004, 20261004^0x9e3779b97f4a7c15))
	in := make([]float32, 512)
	for i := range in {
		in[i] = float32(r.Float64()*2 - 1)
	}
	b := EncodeHalf(in)
	if len(b) != 1024 {
		t.Fatalf("EncodeHalf of 512 values gave %d bytes, want 1024", len(b))
	}
	out, err := DecodeHalf(b)
	if err != nil || len(out) != len(in) {
		t.Fatalf("DecodeHalf gave %d values, %v", len(out), err)
	}
	worst := 0.0
	for i := range in {
		d := math.Abs(float64(out[i]) - float64(in[i]))
		worst = math.Max(worst, d)
		if limit := math.Max(math.Abs(float64(in[i]))*math.Ldexp(1, -11), math.Ldexp(1, -25)); d > limit {
			t.Errorf("value %d: %g came back as %g (error %g > %g)", i, in[i], out[i], d, limit)
		}
	}
	if worst > 4.9e-4 {
		t.Fatalf("max round-trip error %g, want ≤ 4.9e-4", worst)
	}
}

func TestNormalizeScalesToUnitLengthAndReturnsTheNorm(t *testing.T) {
	v := []float32{3, 4}
	if n := Normalize(v); n != 5 {
		t.Fatalf("Normalize(3, 4) = %v, want 5", n)
	}
	if math.Abs(float64(v[0])-0.6) > 1e-7 || math.Abs(float64(v[1])-0.8) > 1e-7 {
		t.Fatalf("normalized (3, 4) = %v, want [0.6 0.8]", v)
	}
	zero := []float32{0, 0, 0}
	if n := Normalize(zero); n != 0 || zero[0] != 0 || zero[1] != 0 || zero[2] != 0 {
		t.Fatalf("Normalize(0, 0, 0) = %v leaving %v, want 0 and the vector unchanged", n, zero)
	}
	if n := Normalize(nil); n != 0 {
		t.Fatalf("Normalize(nil) = %v, want 0", n)
	}
}
