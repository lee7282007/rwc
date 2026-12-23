// Package faces finds the people in photos: the engine seam, the face index,
// the background worker, grouping glue and the people service.
//
// It never imports mcp, api or package main, and imports database only in
// tests: the node hands it the main database through small interfaces.
package faces

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/vision"
)

const (
	EngineAppleVision = "apple-vision-r3" // rectangles rev3 + landmarks rev3 + capture quality rev3
	ModelAuraFaceV1   = "auraface-v1"     // embedding space id
	AlignArcFace5     = "arcface5-112-r2" // 5-point similarity warp to the ArcFace 112x112 template; r2: eyes ordered by handedness, not image x
	EmbeddingDim      = 512
)

// EngineInfo names what produced a face: comparable embeddings share Model.
type EngineInfo struct{ Engine, Model, Align string }

// Pipeline is stored with every photo's detection; another pipeline makes the
// photo unsettled, so it is detected again.
func (i EngineInfo) Pipeline() string { return i.Engine + "|" + i.Model + "|" + i.Align }

// DefaultInfo is the Mac engine's pipeline.
var DefaultInfo = EngineInfo{Engine: EngineAppleVision, Model: ModelAuraFaceV1, Align: AlignArcFace5}

// Engine finds faces and describes each one. The node depends only on this.
type Engine interface {
	Info() EngineInfo
	// Check proves the engine works (model loads, alignment and embedding sane) before any photo is charged.
	Check(ctx context.Context) error
	// Detect reads every path; the map is keyed by path. A whole-run failure is the error.
	Detect(ctx context.Context, paths []string) (map[string]ImageFaces, error)
}

// ImageFaces is one image's result.
type ImageFaces struct {
	OK            bool
	Error         string
	Width, Height int // pixel size of the image read
	Faces         []Detected
}

// Detected is one face, engine-neutral.
type Detected struct {
	Box              grouping.Box // normalized, top-left origin
	Landmarks        [][2]float64 // 5 normalized points: eyes, nose, mouth corners (image left first once the face is upright); empty when none
	Confidence       float64
	Quality          float64   // capture quality 0..1; -1 unknown
	Roll, Yaw, Pitch float64   // degrees
	Norm             float64   // embedding norm before normalization; 0 without one
	Embedding        []float32 // unit, len EmbeddingDim; nil = none
}

// VisionEngine is the Mac engine: rwc-vision with the bundled AuraFace model.
type VisionEngine struct {
	Tool      vision.Tool
	ModelPath string
}

// Info is the Mac engine's pipeline.
func (e VisionEngine) Info() EngineInfo { return DefaultInfo }

// faceCheckTimeout bounds the helper's self-test (the first model load can
// compile it for the Neural Engine).
const faceCheckTimeout = 2 * time.Minute

//go:embed auraface_pattern_ref.json
var patternRefJSON []byte

// checkMinCos is how close the helper's self-test embedding must be to the
// reference; the Core ML fp16 vs ONNX Runtime fp32 parity floor is 0.9995.
const checkMinCos = 0.999

// patternRef decodes patternRefJSON's "embedding" (512 values) and re-normalises it; an error when malformed.
func patternRef() ([]float32, error) {
	var ref struct {
		Model     string    `json:"model"`
		Embedding []float64 `json:"embedding"`
	}
	if err := json.Unmarshal(patternRefJSON, &ref); err != nil {
		return nil, fmt.Errorf("faces: pattern reference: %w", err)
	}
	if ref.Model != ModelAuraFaceV1 || len(ref.Embedding) != EmbeddingDim {
		return nil, fmt.Errorf("faces: pattern reference is model %q with %d values, want %q with %d",
			ref.Model, len(ref.Embedding), ModelAuraFaceV1, EmbeddingDim)
	}
	v := make([]float32, EmbeddingDim)
	for i, f := range ref.Embedding {
		v[i] = float32(f)
	}
	if vision.Normalize(v) == 0 {
		return nil, errors.New("faces: pattern reference is a zero vector")
	}
	return v, nil
}

// Check runs the helper's self-test: the alignment check, then the embedding
// of the fixed test pattern, which must match the reference embedded in the
// node (cos >= checkMinCos).
func (e VisionEngine) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, faceCheckTimeout)
	defer cancel()
	st, err := e.Tool.FaceSelfTest(ctx, e.ModelPath)
	if err != nil {
		return err
	}
	switch {
	case !st.OK:
		return fmt.Errorf("face model self-test failed: %s", st.Error)
	case !st.AlignOK:
		return errors.New("face model self-test: the alignment check failed")
	case st.Model != ModelAuraFaceV1:
		return fmt.Errorf("face model %q, want %q", st.Model, ModelAuraFaceV1)
	case len(st.Embedding) != EmbeddingDim:
		return fmt.Errorf("face model self-test: %d values, want %d", len(st.Embedding), EmbeddingDim)
	}
	ref, err := patternRef()
	if err != nil {
		return err
	}
	var dot, nn float64
	for i := range ref {
		dot += float64(st.Embedding[i]) * float64(ref[i])
		nn += float64(st.Embedding[i]) * float64(st.Embedding[i])
	}
	if c := dot / math.Sqrt(nn); !(c >= checkMinCos) {
		return fmt.Errorf("face model self-test: cos %.4f with the reference, want >= %.3f", c, checkMinCos)
	}
	return nil
}

// Detect runs the helper over paths. A result from another model fails the
// whole run, so embeddings of two models are never stored side by side.
func (e VisionEngine) Detect(ctx context.Context, paths []string) (map[string]ImageFaces, error) {
	found, err := e.Tool.Faces(ctx, e.ModelPath, paths)
	if err != nil {
		return nil, err
	}
	out := make(map[string]ImageFaces, len(found))
	for _, p := range paths {
		f, ok := found[p]
		if !ok {
			continue
		}
		if f.Model != ModelAuraFaceV1 {
			return nil, fmt.Errorf("face model %q, want %q", f.Model, ModelAuraFaceV1)
		}
		r := ImageFaces{OK: f.OK, Error: f.Error, Width: f.Width, Height: f.Height}
		for _, vf := range f.Faces {
			d := Detected{
				Box:        grouping.Box{X: vf.X, Y: vf.Y, W: vf.W, H: vf.H},
				Landmarks:  vf.Landmarks,
				Confidence: vf.Confidence,
				Quality:    vf.Quality,
				Roll:       vf.Roll,
				Yaw:        vf.Yaw,
				Pitch:      vf.Pitch,
				Norm:       vf.Norm,
				Embedding:  vf.Embedding,
			}
			if len(d.Embedding) != EmbeddingDim {
				d.Embedding = nil
			}
			r.Faces = append(r.Faces, d)
		}
		out[p] = r
	}
	return out, nil
}
