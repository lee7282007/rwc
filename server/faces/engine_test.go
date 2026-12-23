package faces

import (
	"context"
	"encoding/base64"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/vision"
)

// testModelPath is where the fake helpers expect the face model.
const testModelPath = "/Applications/RWC.app/Contents/Resources/AuraFace-v1.mlmodelc"

// fakeVisionHelper writes a shell script that stands in for rwc-vision.
func fakeVisionHelper(t *testing.T, script string) vision.Tool {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "rwc-vision")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0755); err != nil {
		t.Fatal(err)
	}
	return vision.Tool{Bin: bin}
}

// halfBase64 is an embedding as the helper prints it.
func halfBase64(v []float32) string {
	return base64.StdEncoding.EncodeToString(vision.EncodeHalf(v))
}

// selfTestEngine is a VisionEngine whose helper answers faces-selftest
// with line, and fails unless it is asked exactly that.
func selfTestEngine(t *testing.T, line string) VisionEngine {
	t.Helper()
	tool := fakeVisionHelper(t, `[ "$1" = "faces-selftest" ] && [ "$2" = "--model" ] && [ "$3" = "`+testModelPath+`" ] && [ "$#" = 3 ] || exit 2
echo 'FBBA: creating VNFaceBBoxAligner from VNFaceDetectorRevision2' >&2
echo '`+line+`'
`)
	return VisionEngine{Tool: tool, ModelPath: testModelPath}
}

// atCosine is a unit vector whose cosine with the unit vector ref is c.
func atCosine(ref []float32, c float64) []float32 {
	k := 0
	for i := range ref {
		if math.Abs(float64(ref[i])) < math.Abs(float64(ref[k])) {
			k = i
		}
	}
	u := make([]float64, len(ref)) // the k-th basis vector minus its part along ref
	var n float64
	for i := range ref {
		u[i] = -float64(ref[k]) * float64(ref[i])
		if i == k {
			u[i]++
		}
		n += u[i] * u[i]
	}
	out := make([]float32, len(ref))
	s := math.Sqrt(1 - c*c)
	for i := range ref {
		out[i] = float32(c*float64(ref[i]) + s*u[i]/math.Sqrt(n))
	}
	return out
}

func TestEngineInfoNamesThePipeline(t *testing.T) {
	if got := DefaultInfo.Pipeline(); got != "apple-vision-r3|auraface-v1|arcface5-112-r2" {
		t.Fatalf("DefaultInfo.Pipeline() = %q", got)
	}
	if got := (VisionEngine{}).Info(); got != DefaultInfo {
		t.Fatalf("VisionEngine.Info() = %+v, want DefaultInfo", got)
	}
}

// The reference is the ONNX Runtime embedding of the self-test pattern,
// embedded in the node.
func TestPatternRefIsAUnitEmbedding(t *testing.T) {
	ref, err := patternRef()
	if err != nil {
		t.Fatal(err)
	}
	var n float64
	for _, v := range ref {
		n += float64(v) * float64(v)
	}
	if len(ref) != EmbeddingDim || math.Abs(math.Sqrt(n)-1) > 1e-6 {
		t.Fatalf("patternRef = %d values of norm %v, want %d of norm 1", len(ref), math.Sqrt(n), EmbeddingDim)
	}
}

func TestPatternRefRejectsAMalformedReference(t *testing.T) {
	saved := patternRefJSON
	t.Cleanup(func() { patternRefJSON = saved })
	values := func(v string, n int) string { return "[" + strings.TrimSuffix(strings.Repeat(v+", ", n), ", ") + "]" }
	for name, doc := range map[string]string{
		"not JSON":            `{"model": "auraface-v1", "embedding": [0.1,`,
		"too few values":      `{"model": "auraface-v1", "embedding": ` + values("0.5", 4) + `}`,
		"another model":       `{"model": "auraface-v2", "embedding": ` + values("0.5", 512) + `}`,
		"a zero vector":       `{"model": "auraface-v1", "embedding": ` + values("0", 512) + `}`,
		"no embedding at all": `{"model": "auraface-v1"}`,
	} {
		patternRefJSON = []byte(doc)
		if ref, err := patternRef(); err == nil {
			t.Errorf("%s: patternRef = %d values, want an error", name, len(ref))
		}
	}
	patternRefJSON = []byte(`{"model": "auraface-v1", "embedding": ` + values("2", 512) + `}`)
	ref, err := patternRef()
	if err != nil || len(ref) != EmbeddingDim {
		t.Fatalf("patternRef of 512 twos = %d values, %v; want %d values", len(ref), err, EmbeddingDim)
	}
	if math.Abs(float64(ref[0])-1/math.Sqrt(512)) > 1e-7 {
		t.Fatalf("patternRef of 512 twos starts %v; want them normalized to 1/sqrt(512)", ref[0])
	}
}

// Before any photo is charged, the helper's self-test embedding must match
// the reference: a model that loads but is damaged, or an old helper, stops here.
func TestVisionEngineCheckComparesTheSelfTestWithTheReference(t *testing.T) {
	ref, err := patternRef()
	if err != nil {
		t.Fatal(err)
	}
	line := func(emb []float32) string {
		return `{"ok":true,"error":null,"model":"auraface-v1","align_ok":true,"norm":9.32,"embedding":"` + halfBase64(emb) + `"}`
	}
	if err := selfTestEngine(t, line(ref)).Check(context.Background()); err != nil {
		t.Fatalf("Check with the reference itself = %v, want nil", err)
	}
	if err := selfTestEngine(t, line(atCosine(ref, 0.9995))).Check(context.Background()); err != nil {
		t.Fatalf("Check at cos 0.9995 = %v, want nil (the floor is 0.999)", err)
	}
	err = selfTestEngine(t, line(atCosine(ref, 0.998))).Check(context.Background())
	if err == nil || err.Error() != "face model self-test: cos 0.9980 with the reference, want >= 0.999" {
		t.Fatalf("Check at cos 0.998 = %v, want the cos error", err)
	}
}

func TestVisionEngineCheckRefusesAFailedSelfTest(t *testing.T) {
	ref, err := patternRef()
	if err != nil {
		t.Fatal(err)
	}
	emb := halfBase64(ref)
	for name, line := range map[string]string{
		"self-test failed":    `{"ok":false,"error":"alignment self-test failed","model":"auraface-v1","align_ok":false,"norm":9.32,"embedding":"` + emb + `"}`,
		"alignment off":       `{"ok":true,"error":null,"model":"auraface-v1","align_ok":false,"norm":9.32,"embedding":"` + emb + `"}`,
		"another model":       `{"ok":true,"error":null,"model":"auraface-v2","align_ok":true,"norm":9.32,"embedding":"` + emb + `"}`,
		"an old helper (OCR)": `{"path":"faces-selftest","ok":false,"error":"cannot read image","text":[],"labels":[],"width":0,"height":0}`,
	} {
		if err := selfTestEngine(t, line).Check(context.Background()); err == nil {
			t.Errorf("%s: Check = nil, want an error", name)
		}
	}
	broken := VisionEngine{Tool: fakeVisionHelper(t, "echo 'rwc-vision: cannot load face model: no such model' >&2\nexit 3\n"), ModelPath: testModelPath}
	if err := broken.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "cannot load face model") {
		t.Fatalf("Check with a model that does not load = %v, want the helper's error", err)
	}
}

func TestVisionEngineDetectReturnsEngineNeutralFaces(t *testing.T) {
	want := vecOf(7)
	tool := fakeVisionHelper(t, `[ "$1" = "faces" ] && [ "$2" = "--model" ] && [ "$3" = "`+testModelPath+`" ] && [ "$#" = 5 ] || exit 2
echo '{"path":"/data/thumbnails/preview/p1.jpg","ok":true,"error":null,"width":1080,"height":810,"engine":"apple-vision-r3","model":"auraface-v1","faces":[{"x":0.41,"y":0.22,"w":0.12,"h":0.16,"confidence":0.99,"quality":0.52,"roll":-3.1,"yaw":8.4,"pitch":-2,"landmarks":[[0.44,0.27],[0.5,0.27],[0.47,0.31],[0.45,0.34],[0.49,0.34]],"norm":20.1,"embedding":"`+halfBase64(want)+`"},{"x":0,"y":0.9,"w":0.03,"h":0.04,"confidence":0.61,"quality":-1,"roll":0,"yaw":0,"pitch":0,"landmarks":[],"norm":0,"embedding":""}]}'
echo '{"path":"/data/thumbnails/preview/p2.jpg","ok":false,"error":"cannot read image","width":0,"height":0,"engine":"apple-vision-r3","model":"auraface-v1","faces":[]}'
`)
	got, err := VisionEngine{Tool: tool, ModelPath: testModelPath}.Detect(context.Background(),
		[]string{"/data/thumbnails/preview/p1.jpg", "/data/thumbnails/preview/p2.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	a := got["/data/thumbnails/preview/p1.jpg"]
	if !a.OK || a.Width != 1080 || a.Height != 810 || len(a.Faces) != 2 {
		t.Fatalf("p1 = ok %v, %dx%d, %d faces", a.OK, a.Width, a.Height, len(a.Faces))
	}
	f := a.Faces[0]
	if f.Box != (grouping.Box{X: 0.41, Y: 0.22, W: 0.12, H: 0.16}) || f.Confidence != 0.99 || f.Quality != 0.52 ||
		f.Roll != -3.1 || f.Yaw != 8.4 || f.Pitch != -2 || f.Norm != 20.1 || len(f.Landmarks) != 5 || f.Landmarks[2] != [2]float64{0.47, 0.31} {
		t.Fatalf("first face = %+v", f)
	}
	if len(f.Embedding) != EmbeddingDim || f.Embedding[7] != 1 || f.Embedding[8] != 0 {
		t.Fatalf("first face embedding = %d values, [7]=%v; want vecOf(7)", len(f.Embedding), f.Embedding[7])
	}
	if g := a.Faces[1]; g.Embedding != nil || len(g.Landmarks) != 0 || g.Quality != -1 || g.Box != (grouping.Box{X: 0, Y: 0.9, W: 0.03, H: 0.04}) {
		t.Fatalf("face without landmarks = %+v", g)
	}
	if b := got["/data/thumbnails/preview/p2.jpg"]; b.OK || b.Error != "cannot read image" || len(b.Faces) != 0 {
		t.Fatalf("p2 = %+v, want cannot read image", b)
	}
}

// Embeddings of another model must never be stored beside AuraFace's.
func TestVisionEngineDetectRefusesAnotherModel(t *testing.T) {
	tool := fakeVisionHelper(t, `echo '{"path":"/data/thumbnails/preview/p1.jpg","ok":true,"error":null,"width":1080,"height":810,"engine":"apple-vision-r3","model":"auraface-v2","faces":[]}'
`)
	got, err := VisionEngine{Tool: tool, ModelPath: testModelPath}.Detect(context.Background(), []string{"/data/thumbnails/preview/p1.jpg"})
	if err == nil || err.Error() != `face model "auraface-v2", want "auraface-v1"` {
		t.Fatalf("Detect = %v, %v; want the model error", got, err)
	}
}
