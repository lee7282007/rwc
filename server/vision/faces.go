package vision

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
)

// FaceModelName is the compiled face model's directory name.
const FaceModelName = "AuraFace-v1.mlmodelc"

// faceDims is the length of an AuraFace-v1 embedding.
const faceDims = 512

// errNoFaceModel refuses a face run without a model: Go always passes --model.
var errNoFaceModel = errors.New("vision: no face model")

// FaceModelPath finds the face model for the helper at bin: beside it
// (development: app/server_binaries), then in the app bundle's Resources
// (bin in Contents/MacOS). "" when absent or bin is "".
func FaceModelPath(bin string) string {
	if bin == "" {
		return ""
	}
	dir := filepath.Dir(bin)
	for _, p := range []string{
		filepath.Join(dir, FaceModelName),
		filepath.Join(dir, "..", "Resources", FaceModelName),
	} {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			return p
		}
	}
	return ""
}

// Face is one face the helper found, in the frame of the image it read.
type Face struct {
	X, Y, W, H       float64      // normalized [0,1], top-left origin
	Confidence       float64      // detector confidence 0..1
	Quality          float64      // capture quality 0..1; -1 unknown
	Roll, Yaw, Pitch float64      // degrees
	Landmarks        [][2]float64 // 5 normalized points, or empty when the face had no landmarks
	Norm             float64      // embedding norm before normalization; 0 without one
	Embedding        []float32    // unit length, len 512; nil when the face had no landmarks (or see Faces)
}

// FaceFindings is what the helper read from one image.
type FaceFindings struct {
	OK            bool
	Error         string
	Width, Height int    // pixel size of the image read
	Engine        string // helper's engine id, "apple-vision-r3"
	Model         string // model id from the model's metadata, "auraface-v1"
	Faces         []Face
}

// facesLine is one line of `rwc-vision faces`.
type facesLine struct {
	Path   string `json:"path"`
	OK     bool   `json:"ok"`
	Error  string `json:"error"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Engine string `json:"engine"`
	Model  string `json:"model"`
	Faces  []struct {
		X          float64      `json:"x"`
		Y          float64      `json:"y"`
		W          float64      `json:"w"`
		H          float64      `json:"h"`
		Confidence float64      `json:"confidence"`
		Quality    float64      `json:"quality"`
		Roll       float64      `json:"roll"`
		Yaw        float64      `json:"yaw"`
		Pitch      float64      `json:"pitch"`
		Landmarks  [][2]float64 `json:"landmarks"`
		Norm       float64      `json:"norm"`
		Embedding  string       `json:"embedding"`
	} `json:"faces"`
}

// Faces runs `rwc-vision faces --model <model> <paths...>` and parses
// one JSON object per line. The embedding is DecodeHalf of the base64 text,
// re-normalized. Lines that are not JSON, or have no path, are ignored.
//
// An embedding that is not 512 finite half floats of non-zero length is
// dropped (Embedding nil, Norm 0); the face stays. Without a model it is an
// error and without paths an empty result: neither runs the helper.
func (t Tool) Faces(ctx context.Context, model string, paths []string) (map[string]FaceFindings, error) {
	if model == "" {
		return nil, errNoFaceModel
	}
	found := map[string]FaceFindings{}
	if len(paths) == 0 {
		return found, nil
	}
	out, err := t.run(ctx, append([]string{"faces", "--model", model}, paths...)...)
	if err != nil {
		return nil, err
	}
	err = eachLine(out, func(line []byte) {
		var r facesLine
		if json.Unmarshal(line, &r) != nil || r.Path == "" {
			return
		}
		f := FaceFindings{OK: r.OK, Error: r.Error, Width: r.Width, Height: r.Height, Engine: r.Engine, Model: r.Model}
		for _, w := range r.Faces {
			face := Face{X: w.X, Y: w.Y, W: w.W, H: w.H, Confidence: w.Confidence, Quality: w.Quality,
				Roll: w.Roll, Yaw: w.Yaw, Pitch: w.Pitch, Landmarks: w.Landmarks, Norm: w.Norm,
				Embedding: faceEmbedding(w.Embedding)}
			if face.Embedding == nil {
				face.Norm = 0
			}
			f.Faces = append(f.Faces, face)
		}
		found[r.Path] = f
	})
	return found, err
}

// FaceSelfTest is `rwc-vision faces-selftest`: the helper's check of
// its alignment maths, and its embedding of the fixed pattern whose ONNX
// Runtime embedding is server/faces/auraface_pattern_ref.json.
type FaceSelfTest struct {
	OK        bool
	Error     string
	Model     string
	AlignOK   bool
	Norm      float64
	Embedding []float32 // unit length
}

// FaceSelfTest runs `rwc-vision faces-selftest --model <model>` and
// parses its result, the first JSON line with an "align_ok" key. A failed
// check is returned as printed; the embedding follows the rules of Faces.
// It is an error when the helper fails, or prints no result (a helper
// without the subcommand reads it as an image path).
func (t Tool) FaceSelfTest(ctx context.Context, model string) (FaceSelfTest, error) {
	if model == "" {
		return FaceSelfTest{}, errNoFaceModel
	}
	out, err := t.run(ctx, "faces-selftest", "--model", model)
	if err != nil {
		return FaceSelfTest{}, err
	}
	var st FaceSelfTest
	found := false
	err = eachLine(out, func(line []byte) {
		var r struct {
			OK        bool    `json:"ok"`
			Error     string  `json:"error"`
			Model     string  `json:"model"`
			AlignOK   *bool   `json:"align_ok"`
			Norm      float64 `json:"norm"`
			Embedding string  `json:"embedding"`
		}
		if found || json.Unmarshal(line, &r) != nil || r.AlignOK == nil {
			return
		}
		found = true
		st = FaceSelfTest{OK: r.OK, Error: r.Error, Model: r.Model, AlignOK: *r.AlignOK, Norm: r.Norm,
			Embedding: faceEmbedding(r.Embedding)}
		if st.Embedding == nil {
			st.Norm = 0
		}
	})
	if err != nil {
		return FaceSelfTest{}, err
	}
	if !found {
		return FaceSelfTest{}, errors.New("vision: faces-selftest printed no result")
	}
	return st, nil
}

// faceEmbedding decodes the helper's embedding text and normalizes it again:
// half rounding leaves its length slightly off 1. nil when the text is empty
// or is not faceDims finite half floats of non-zero length.
func faceEmbedding(text string) []float32 {
	if text == "" {
		return nil
	}
	b, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil
	}
	v, err := DecodeHalf(b)
	if err != nil || len(v) != faceDims {
		return nil
	}
	for _, f := range v {
		if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
			return nil
		}
	}
	if Normalize(v) == 0 {
		return nil
	}
	return v
}
