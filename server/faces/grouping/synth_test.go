package grouping

import (
	"crypto/sha256"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
)

// Synthetic embeddings (contract §13.1). No real face is used anywhere.

// synthSpace hands out disjoint axes of R^Dim (cluster facts §10.1): one per
// family, identity, face and crafted direction. Vectors are built in float64
// on those axes, so every cosine is exact before the float32 conversion.
type synthSpace struct{ next int }

// axis reserves one unused basis axis.
func (s *synthSpace) axis() int {
	if s.next >= Dim {
		panic("synth: no basis axis left")
	}
	s.next++
	return s.next - 1
}

// family is a family axis e_F.
func (s *synthSpace) family() []float64 {
	v := make([]float64, Dim)
	v[s.axis()] = 1
	return v
}

// identity is C = √β·fam + √(1−β)·e_I; with fam nil it is e_I. Two
// identities of one family have cos(C_I, C_J) = β; otherwise 0.
func (s *synthSpace) identity(fam []float64, beta float64) []float64 {
	v := make([]float64, Dim)
	for i := range fam {
		v[i] = math.Sqrt(beta) * fam[i]
	}
	v[s.axis()] = math.Sqrt(1 - beta)
	return v
}

// blend is Σ w_i·dirs_i + √(1−Σw_i²)·e_new: a unit vector whose cosine to
// each of the orthonormal dirs is exactly w_i.
func (s *synthSpace) blend(w []float64, dirs ...[]float64) []float64 {
	v := make([]float64, Dim)
	rest := 1.0
	for k, d := range dirs {
		for i := range d {
			v[i] += w[k] * d[i]
		}
		rest -= w[k] * w[k]
	}
	if rest < 0 {
		panic("synth: blend weights exceed 1")
	}
	v[s.axis()] = math.Sqrt(rest)
	return v
}

// face is √ρ·c + √(1−ρ)·e_u with a private axis e_u: two faces of one centre
// have cosine √(ρx·ρy), and cos(face, c) = √ρ.
func (s *synthSpace) face(c []float64, rho float64) []float32 {
	v := make([]float64, Dim)
	for i := range c {
		v[i] = math.Sqrt(rho) * c[i]
	}
	v[s.axis()] = math.Sqrt(1 - rho)
	return synthF32(v)
}

// crafted is √ρ·c + √γ·e_shared + √(1−ρ−γ)·e_u: two crafted faces on one
// shared axis gain exactly γ in cosine.
func (s *synthSpace) crafted(c []float64, rho float64, shared int, gamma float64) []float32 {
	v := make([]float64, Dim)
	for i := range c {
		v[i] = math.Sqrt(rho) * c[i]
	}
	v[shared] = math.Sqrt(gamma)
	v[s.axis()] = math.Sqrt(1 - rho - gamma)
	return synthF32(v)
}

// synthF32 converts a float64 vector to float32.
func synthF32(v []float64) []float32 {
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = float32(x)
	}
	return out
}

// Person ids are uuids in the node (people.id, D20), in this sort order.
const (
	synthP = "5b0c7a1e-8f3d-4c2a-9e61-0d4f7b2c9a18"
	synthQ = "c41d2e7f-0a9b-4e3c-8d16-7f2a5b9e0c34"
	synthZ = "f8e2a1b0-3c4d-4e5f-9a6b-7c8d9e0f1a2b"
)

// synthPhotoID is a photo id in the node's format (a lowercase uuid),
// derived from a readable tag.
func synthPhotoID(tag string) string {
	h := sha256.Sum256([]byte(tag))
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// synthCore is a frontal, sharp, 120 px face alone in the photo tagged photo
// (its own moment): core under p1 and under every Params Gate A may ship.
func synthCore(id int64, photo string, vec []float32) Face {
	pid := synthPhotoID(photo)
	return Face{ID: id, PhotoID: pid, Moment: pid, WidthPx: 120, Quality: 0.8, Vec: vec}
}

// synthAttach is synthCore turned 45° to the side: attach tier under every
// Params Gate A may ship (MaxYawCore 35 < 45 <= MaxYawIgnore 60).
func synthAttach(id int64, photo string, vec []float32) Face {
	f := synthCore(id, photo, vec)
	f.YawDeg = 45
	return f
}

// faces makes n core faces of centre c at ρ, ids from first,
// each in its own photo tagged "<prefix>-<k>".
func (s *synthSpace) faces(c []float64, rho float64, first int64, n int, prefix string) []Face {
	var out []Face
	for k := 0; k < n; k++ {
		out = append(out, synthCore(first+int64(k), fmt.Sprintf("%s-%d", prefix, k), s.face(c, rho)))
	}
	return out
}

// synthRand is the seeded generator of cluster facts §10.2: PCG with its own
// uniform and Box–Muller, so the stream does not depend on how math/rand/v2
// derives floats.
type synthRand struct{ r *rand.Rand }

func newSynthRand(seed uint64) *synthRand {
	return &synthRand{r: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))}
}

// uniform is in (0, 1).
func (g *synthRand) uniform() float64 { return (float64(g.r.Uint64()>>11) + 0.5) / (1 << 53) }

// gauss is a standard normal value.
func (g *synthRand) gauss() float64 {
	return math.Sqrt(-2*math.Log(g.uniform())) * math.Cos(2*math.Pi*g.uniform())
}

// unitGauss is a random unit vector.
func (g *synthRand) unitGauss() []float64 {
	v := make([]float64, Dim)
	for i := range v {
		v[i] = g.gauss()
	}
	return synthUnit(v)
}

// synthUnit scales v to unit length in place.
func synthUnit(v []float64) []float64 {
	var ss float64
	for _, x := range v {
		ss += x * x
	}
	n := math.Sqrt(ss)
	for i := range v {
		v[i] /= n
	}
	return v
}

// synthMix is unit(a·x + b·y).
func synthMix(a float64, x []float64, b float64, y []float64) []float64 {
	v := make([]float64, Dim)
	for i := range v {
		v[i] = a*x[i] + b*y[i]
	}
	return synthUnit(v)
}

// synthWorldSpec describes a seeded synthetic library.
type synthWorldSpec struct {
	Seed        uint64
	Faces       int // at least this many faces
	Identities  int
	Families    int
	Beta        float64 // family share of an identity centre
	ALo, AHi    float64 // cos(face, its mode) ~ U[ALo, AHi]
	AttachShare float64 // share of faces turned 45° (attach tier)
}

// synthWorld is a seeded library with its ground truth.
type synthWorld struct {
	Faces    []Face
	Identity map[int64]int // face → identity
	Mode     map[int64]int // face → age mode (0, or 1 for the second mode)
}

// newSynthWorld builds cluster facts §10.2: families around a global mean,
// identity centres in families, a second age mode for 30% of identities,
// Zipf(1.1) identity weights, photos of 1–3 distinct identities (5%: 4–7),
// and 6% bursts of 2–7 frames sharing one moment.
func newSynthWorld(spec synthWorldSpec) synthWorld {
	g := newSynthRand(spec.Seed)
	m := g.unitGauss()
	fams := make([][]float64, spec.Families)
	for k := range fams {
		fams[k] = synthMix(math.Sqrt(0.1), m, math.Sqrt(0.9), g.unitGauss())
	}
	modes := make([][][]float64, spec.Identities)
	weights := make([]float64, spec.Identities)
	var total float64
	for i := range modes {
		c := synthMix(math.Sqrt(spec.Beta), fams[i%spec.Families], math.Sqrt(1-spec.Beta), g.unitGauss())
		modes[i] = [][]float64{c}
		if g.uniform() < 0.3 {
			modes[i] = append(modes[i], synthMix(math.Sqrt(0.55), c, math.Sqrt(0.45), g.unitGauss()))
		}
		weights[i] = 1 / math.Pow(float64(i+1), 1.1)
		total += weights[i]
	}
	pick := func() int {
		u := g.uniform() * total
		for i, w := range weights {
			if u < w {
				return i
			}
			u -= w
		}
		return len(weights) - 1
	}
	w := synthWorld{Identity: map[int64]int{}, Mode: map[int64]int{}}
	var nextID int64 = 1
	photo := 0
	for len(w.Faces) < spec.Faces {
		n := 1 + int(g.uniform()*3)
		if g.uniform() < 0.05 {
			n = 4 + int(g.uniform()*4)
		}
		n = min(n, spec.Identities)
		var ids []int
		for len(ids) < n {
			if i := pick(); !slices.Contains(ids, i) {
				ids = append(ids, i)
			}
		}
		type base struct {
			id, mode int
			x        []float64
		}
		var bases []base
		for _, i := range ids {
			mode := 0
			if len(modes[i]) == 2 && g.uniform() < 0.5 {
				mode = 1
			}
			a := spec.ALo + (spec.AHi-spec.ALo)*g.uniform()
			bases = append(bases, base{id: i, mode: mode, x: synthMix(a, modes[i][mode], math.Sqrt(1-a*a), g.unitGauss())})
		}
		frames := 1
		if g.uniform() < 0.06 {
			frames = 2 + int(g.uniform()*6)
		}
		moment := synthPhotoID(fmt.Sprintf("ph-%05d", photo))
		for fr := 0; fr < frames; fr++ {
			tag := fmt.Sprintf("ph-%05d", photo)
			photo++
			for _, b := range bases {
				x := b.x
				if fr > 0 {
					x = synthMix(0.99, b.x, math.Sqrt(1-0.99*0.99), g.unitGauss())
				}
				f := synthCore(nextID, tag, synthF32(x))
				f.Moment = moment
				if g.uniform() < spec.AttachShare {
					f.YawDeg = 45
				}
				w.Faces = append(w.Faces, f)
				w.Identity[nextID], w.Mode[nextID] = b.id, b.mode
				nextID++
			}
		}
	}
	return w
}

// synthLibrary is a seeded library of identities/3 families at β = 0.5 with
// genuine cosines around 0.52 (a in [0.55, 0.90]) and 15% attach-tier faces.
// Pass 1 alone reaches a pairwise recall of about 0.35–0.40 on it; pass 2
// lifts it above 0.90.
func synthLibrary(seed uint64, faces, identities int) synthWorld {
	return newSynthWorld(synthWorldSpec{
		Seed: seed, Faces: faces, Identities: identities, Families: identities / 3,
		Beta: 0.5, ALo: 0.55, AHi: 0.90, AttachShare: 0.15,
	})
}
