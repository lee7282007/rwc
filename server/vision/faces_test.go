package vision

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeFaceHelper writes a shell script that stands in for rwc-vision.
func fakeFaceHelper(t *testing.T, script string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "rwc-vision")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// evenUnitVector is 512 values of ±1/√512: unit length. In half precision
// every value rounds down by the same 1.1e-4 (relative), so the wire copy
// has norm 0.99989 until the parser normalizes it again.
func evenUnitVector() []float32 {
	v := make([]float32, 512)
	for i := range v {
		v[i] = float32(1 / math.Sqrt(512))
		if i%3 == 0 {
			v[i] = -v[i]
		}
	}
	return v
}

// halfBase64 is the helper's embedding text for v.
func halfBase64(v []float32) string {
	return base64.StdEncoding.EncodeToString(EncodeHalf(v))
}

// checkUnitEmbedding fails unless got has unit length and equals want within 1e-6.
func checkUnitEmbedding(t *testing.T, what string, got, want []float32) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d values, want %d", what, len(got), len(want))
	}
	var sum float64
	for i := range got {
		sum += float64(got[i]) * float64(got[i])
		if d := math.Abs(float64(got[i]) - float64(want[i])); d > 1e-6 {
			t.Fatalf("%s: value %d = %v, want %v (normalized again after the half decode)", what, i, got[i], want[i])
		}
	}
	if n := math.Sqrt(sum); math.Abs(n-1) > 1e-6 {
		t.Fatalf("%s: norm %v, want 1", what, n)
	}
}

func TestFacesParsesTheHelperOutput(t *testing.T) {
	const model = "/Applications/Photo Box.app/Contents/Resources/AuraFace-v1.mlmodelc"
	want := evenUnitVector()
	bin := fakeFaceHelper(t, `[ "$1" = "faces" ] && [ "$2" = "--model" ] && [ "$3" = "`+model+`" ] && [ "$4" = "/p/a.jpg" ] && [ "$5" = "/p/b.jpg" ] && [ "$#" = 5 ] || exit 2
echo 'not json'
echo '{"path":"/p/a.jpg","ok":true,"error":null,"width":1080,"height":810,"engine":"apple-vision-r3","model":"auraface-v1","faces":[{"x":0.41,"y":0.22,"w":0.12,"h":0.16,"confidence":0.99,"quality":0.52,"roll":-3.1,"yaw":8.4,"pitch":-2,"landmarks":[[0.44,0.27],[0.5,0.27],[0.47,0.31],[0.45,0.34],[0.49,0.34]],"norm":20.1,"embedding":"`+halfBase64(want)+`"},{"x":0,"y":0.9,"w":0.03,"h":0.04,"confidence":0.61,"quality":-1,"roll":0,"yaw":0,"pitch":0,"landmarks":[],"norm":0,"embedding":""}]}'
echo '{"path":"/p/b.jpg","ok":false,"error":"cannot read image","width":0,"height":0,"engine":"apple-vision-r3","model":"auraface-v1","faces":[]}'
echo '{"ok":true,"error":null,"faces":[]}'
`)
	got, err := Tool{Bin: bin}.Faces(context.Background(), model, []string{"/p/a.jpg", "/p/b.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("Faces gave %d results, want 2 (the line without a path is ignored)", len(got))
	}

	a := got["/p/a.jpg"]
	if !a.OK || a.Error != "" || a.Width != 1080 || a.Height != 810 || a.Engine != "apple-vision-r3" || a.Model != "auraface-v1" || len(a.Faces) != 2 {
		t.Fatalf("a.jpg = ok %v, error %q, %dx%d, engine %q, model %q, %d faces", a.OK, a.Error, a.Width, a.Height, a.Engine, a.Model, len(a.Faces))
	}
	f := a.Faces[0]
	if f.X != 0.41 || f.Y != 0.22 || f.W != 0.12 || f.H != 0.16 || f.Confidence != 0.99 || f.Quality != 0.52 ||
		f.Roll != -3.1 || f.Yaw != 8.4 || f.Pitch != -2 || f.Norm != 20.1 {
		t.Fatalf("first face = box (%v %v %v %v), confidence %v, quality %v, roll %v, yaw %v, pitch %v, norm %v",
			f.X, f.Y, f.W, f.H, f.Confidence, f.Quality, f.Roll, f.Yaw, f.Pitch, f.Norm)
	}
	if len(f.Landmarks) != 5 || f.Landmarks[0] != [2]float64{0.44, 0.27} || f.Landmarks[2] != [2]float64{0.47, 0.31} || f.Landmarks[4] != [2]float64{0.49, 0.34} {
		t.Fatalf("first face landmarks = %v", f.Landmarks)
	}
	checkUnitEmbedding(t, "first face embedding", f.Embedding, want)
	if g := a.Faces[1]; g.X != 0 || g.Y != 0.9 || g.Confidence != 0.61 || g.Quality != -1 || len(g.Landmarks) != 0 || g.Norm != 0 || g.Embedding != nil {
		t.Fatalf("face without landmarks = %+v, want quality -1, no landmarks, norm 0, no embedding", g)
	}

	if b := got["/p/b.jpg"]; b.OK || b.Error != "cannot read image" || b.Width != 0 || len(b.Faces) != 0 {
		t.Fatalf("b.jpg = %+v, want a failed read", b)
	}
}

// An embedding that is not 512 finite half floats of non-zero length is
// dropped: the face stays, with no embedding and norm 0.
func TestFacesDropsEmbeddingsThatAreNot512HalfFloats(t *testing.T) {
	zero := make([]float32, 512)
	withNaN := evenUnitVector()
	withNaN[7] = float32(math.NaN())
	withInf := evenUnitVector()
	withInf[7] = float32(math.Inf(1))
	bad := []struct{ name, text string }{
		{"4 values", halfBase64([]float32{1, 0, 0, 0})},
		{"not base64", "not base64!"},
		{"3 bytes", base64.StdEncoding.EncodeToString([]byte{0, 0x3c, 0})},
		{"all zero", halfBase64(zero)},
		{"a NaN", halfBase64(withNaN)},
		{"an infinity", halfBase64(withInf)},
	}
	var faces []string
	for _, e := range bad {
		faces = append(faces, `{"x":0.1,"y":0.1,"w":0.2,"h":0.2,"confidence":0.9,"quality":0.4,"roll":1,"yaw":2,"pitch":3,"landmarks":[[0.15,0.15],[0.25,0.15],[0.2,0.2],[0.16,0.25],[0.24,0.25]],"norm":19.5,"embedding":"`+e.text+`"}`)
	}
	bin := fakeFaceHelper(t, `echo '{"path":"/p/c.jpg","ok":true,"error":null,"width":1080,"height":1440,"engine":"apple-vision-r3","model":"auraface-v1","faces":[`+strings.Join(faces, ",")+`]}'
`)
	got, err := Tool{Bin: bin}.Faces(context.Background(), "/m/AuraFace-v1.mlmodelc", []string{"/p/c.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	c := got["/p/c.jpg"]
	if !c.OK || len(c.Faces) != len(bad) {
		t.Fatalf("c.jpg = ok %v, error %q, %d faces; want ok with %d faces", c.OK, c.Error, len(c.Faces), len(bad))
	}
	for i, f := range c.Faces {
		if f.Embedding != nil || f.Norm != 0 || f.W != 0.2 || f.Quality != 0.4 || len(f.Landmarks) != 5 {
			t.Errorf("embedding of %s = %d values, norm %v, w %v, quality %v, %d landmarks; want no embedding, norm 0, the rest kept",
				bad[i].name, len(f.Embedding), f.Norm, f.W, f.Quality, len(f.Landmarks))
		}
	}
}

func TestFacesRunsNothingWithoutAModelOrPaths(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	tool := Tool{Bin: fakeFaceHelper(t, "touch '"+marker+"'\n")}
	if got, err := tool.Faces(context.Background(), "", []string{"/p/a.jpg"}); err == nil {
		t.Fatalf("Faces without a model = %v, want an error", got)
	}
	got, err := tool.Faces(context.Background(), "/m/AuraFace-v1.mlmodelc", nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("Faces over no paths = %v, %v; want an empty map", got, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the helper ran (marker: %v)", err)
	}
}

func TestFacesReportsAHelperThatCannotLoadTheModel(t *testing.T) {
	bin := fakeFaceHelper(t, `echo 'rwc-vision: cannot load face model: The model is not found' >&2
exit 3
`)
	got, err := Tool{Bin: bin}.Faces(context.Background(), "/m/AuraFace-v1.mlmodelc", []string{"/p/a.jpg"})
	if err == nil || !strings.Contains(err.Error(), "exit status 3") || !strings.Contains(err.Error(), "cannot load face model: The model is not found") {
		t.Fatalf("Faces = %v, %v; want the exit status and the helper's message", got, err)
	}
}

func TestFaceSelfTestParsesTheResult(t *testing.T) {
	const model = "/m/AuraFace-v1.mlmodelc"
	want := evenUnitVector()
	bin := fakeFaceHelper(t, `[ "$1" = "faces-selftest" ] && [ "$2" = "--model" ] && [ "$3" = "`+model+`" ] && [ "$#" = 3 ] || exit 2
echo 'not json'
echo '{"path":"elsewhere","ok":false}'
echo '{"ok":true,"error":null,"model":"auraface-v1","align_ok":true,"norm":12.34,"embedding":"`+halfBase64(want)+`"}'
`)
	st, err := Tool{Bin: bin}.FaceSelfTest(context.Background(), model)
	if err != nil {
		t.Fatal(err)
	}
	if !st.OK || st.Error != "" || st.Model != "auraface-v1" || !st.AlignOK || st.Norm != 12.34 {
		t.Fatalf("self-test = ok %v, error %q, model %q, align %v, norm %v", st.OK, st.Error, st.Model, st.AlignOK, st.Norm)
	}
	checkUnitEmbedding(t, "self-test embedding", st.Embedding, want)
}

// A failed check is a result, not an error: the caller decides (Task 3's
// VisionEngine.Check needs OK, AlignOK, the model id and 512 values).
func TestFaceSelfTestReturnsAFailedCheck(t *testing.T) {
	bin := fakeFaceHelper(t, `echo '{"ok":false,"error":"alignment self-test failed","model":"auraface-v1","align_ok":false,"norm":12.34,"embedding":"`+halfBase64(evenUnitVector())+`"}'
`)
	st, err := Tool{Bin: bin}.FaceSelfTest(context.Background(), "/m/AuraFace-v1.mlmodelc")
	if err != nil {
		t.Fatal(err)
	}
	if st.OK || st.AlignOK || st.Error != "alignment self-test failed" || len(st.Embedding) != 512 {
		t.Fatalf("self-test = ok %v, align %v, error %q, %d values; want the failed check as printed", st.OK, st.AlignOK, st.Error, len(st.Embedding))
	}

	bin = fakeFaceHelper(t, `echo '{"ok":true,"error":null,"model":"auraface-v1","align_ok":true,"norm":12.34,"embedding":"`+halfBase64([]float32{1, 0, 0, 0})+`"}'
`)
	st, err = Tool{Bin: bin}.FaceSelfTest(context.Background(), "/m/AuraFace-v1.mlmodelc")
	if err != nil || st.Embedding != nil || st.Norm != 0 {
		t.Fatalf("self-test with a 4-value embedding = %d values, norm %v, %v; want no embedding, norm 0, no error", len(st.Embedding), st.Norm, err)
	}
}

func TestFaceSelfTestNeedsAResultLine(t *testing.T) {
	cases := map[string]string{
		// A helper without the subcommand runs text recognition on its arguments.
		"an older helper": `echo '{"path":"faces-selftest","ok":false,"error":"cannot read image","text":[],"labels":[],"width":0,"height":0}'
echo '{"path":"--model","ok":false,"error":"cannot read image","text":[],"labels":[],"width":0,"height":0}'
echo '{"path":"/m/AuraFace-v1.mlmodelc","ok":false,"error":"cannot read image","text":[],"labels":[],"width":0,"height":0}'
`,
		"no output": "true\n",
	}
	for name, script := range cases {
		st, err := Tool{Bin: fakeFaceHelper(t, script)}.FaceSelfTest(context.Background(), "/m/AuraFace-v1.mlmodelc")
		if err == nil || !strings.Contains(err.Error(), "printed no result") {
			t.Errorf("%s: FaceSelfTest = %+v, %v; want the no-result error", name, st, err)
		}
	}
	marker := filepath.Join(t.TempDir(), "ran")
	if _, err := (Tool{Bin: fakeFaceHelper(t, "touch '"+marker+"'\n")}).FaceSelfTest(context.Background(), ""); err == nil {
		t.Error("FaceSelfTest without a model: want an error")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the helper ran without a model (marker: %v)", err)
	}
}

func TestFaceModelPathLooksBesideTheHelperThenInResources(t *testing.T) {
	file := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0755); err != nil {
			t.Fatal(err)
		}
	}
	dir := func(p string) {
		t.Helper()
		if err := os.MkdirAll(p, 0755); err != nil {
			t.Fatal(err)
		}
	}

	dev := t.TempDir() // app/server_binaries
	file(filepath.Join(dev, "rwc-vision"))
	dir(filepath.Join(dev, "AuraFace-v1.mlmodelc", "weights"))
	if got, want := FaceModelPath(filepath.Join(dev, "rwc-vision")), filepath.Join(dev, "AuraFace-v1.mlmodelc"); got != want {
		t.Fatalf("development layout: FaceModelPath = %q, want %q", got, want)
	}

	contents := filepath.Join(t.TempDir(), "X.app", "Contents")
	helper := filepath.Join(contents, "MacOS", "rwc-vision")
	file(helper)
	dir(filepath.Join(contents, "Resources", "AuraFace-v1.mlmodelc"))
	if got, want := FaceModelPath(helper), filepath.Join(contents, "Resources", "AuraFace-v1.mlmodelc"); got != want {
		t.Fatalf("app bundle: FaceModelPath = %q, want %q", got, want)
	}
	dir(filepath.Join(contents, "MacOS", "AuraFace-v1.mlmodelc"))
	if got, want := FaceModelPath(helper), filepath.Join(contents, "MacOS", "AuraFace-v1.mlmodelc"); got != want {
		t.Fatalf("a model in both places: FaceModelPath = %q, want the one beside the helper, %q", got, want)
	}

	none := t.TempDir()
	file(filepath.Join(none, "rwc-vision"))
	if got := FaceModelPath(filepath.Join(none, "rwc-vision")); got != "" {
		t.Fatalf("no model: FaceModelPath = %q, want \"\"", got)
	}
	file(filepath.Join(none, "AuraFace-v1.mlmodelc"))
	if got := FaceModelPath(filepath.Join(none, "rwc-vision")); got != "" {
		t.Fatalf("a file named like the model: FaceModelPath = %q, want \"\"", got)
	}
	t.Chdir(dev) // holds AuraFace-v1.mlmodelc: without the guard, "" would find it in the working directory
	if got := FaceModelPath(""); got != "" {
		t.Fatalf("no helper: FaceModelPath = %q, want \"\"", got)
	}
}

// realHelper is the built rwc-vision; the test skips where it is not built.
func realHelper(t *testing.T) Tool {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("rwc-vision runs on macOS only")
	}
	bin, _ := filepath.Abs("../../app/server_binaries/rwc-vision")
	if _, err := os.Stat(bin); err != nil {
		t.Skip("rwc-vision not built (server/cmd/rwc-vision/build.sh)")
	}
	return Tool{Bin: bin}
}

// realFaceModel is the face model beside the built helper; the test skips where it is not built.
func realFaceModel(t *testing.T, tool Tool) string {
	t.Helper()
	model := FaceModelPath(tool.Bin)
	if model == "" {
		t.Skip("face model not built (server/cmd/rwc-vision/model/build-auraface-coreml.sh)")
	}
	return model
}

func TestRealHelperFindsNoFaceInText(t *testing.T) {
	tool := realHelper(t)
	model := realFaceModel(t, tool)
	img, _ := filepath.Abs("../cmd/rwc-vision/testdata/ocr_zh.png")
	notImage := filepath.Join(t.TempDir(), "notes.jpg")
	if err := os.WriteFile(notImage, []byte("not a picture"), 0644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	got, err := tool.Faces(ctx, model, []string{img, notImage})
	if err != nil {
		t.Fatal(err)
	}
	if f := got[img]; !f.OK || len(f.Faces) != 0 || f.Width != 900 || f.Height != 200 || f.Engine != "apple-vision-r3" || f.Model != "auraface-v1" {
		t.Fatalf("text fixture = %+v; want ok, 900x200, engine apple-vision-r3, model auraface-v1, no faces", f)
	}
	if f := got[notImage]; f.OK || f.Error != "cannot read image" || len(f.Faces) != 0 {
		t.Fatalf("a file that is not an image = %+v; want cannot read image", f)
	}
}

func TestRealHelperSelfTestMatchesTheReference(t *testing.T) {
	tool := realHelper(t)
	model := realFaceModel(t, tool)
	refPath, _ := filepath.Abs("../faces/auraface_pattern_ref.json")
	raw, err := os.ReadFile(refPath)
	if err != nil {
		t.Fatalf("pattern reference (committed by the model build task): %v", err)
	}
	var ref struct {
		Model     string    `json:"model"`
		Pattern   string    `json:"pattern"`
		Embedding []float64 `json:"embedding"`
	}
	if err := json.Unmarshal(raw, &ref); err != nil || ref.Model != "auraface-v1" || ref.Pattern != "rwc-v1" || len(ref.Embedding) != 512 {
		t.Fatalf("pattern reference = model %q, pattern %q, %d values, %v", ref.Model, ref.Pattern, len(ref.Embedding), err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	st, err := tool.FaceSelfTest(ctx, model)
	if err != nil {
		t.Fatal(err)
	}
	if !st.OK || st.Error != "" || !st.AlignOK || st.Model != "auraface-v1" || st.Norm <= 0 || len(st.Embedding) != 512 {
		t.Fatalf("self-test = ok %v, error %q, align %v, model %q, norm %v, %d values", st.OK, st.Error, st.AlignOK, st.Model, st.Norm, len(st.Embedding))
	}
	var dot, rr float64
	for i, r := range ref.Embedding {
		dot += float64(st.Embedding[i]) * r
		rr += r * r
	}
	if cos := dot / math.Sqrt(rr); cos < 0.9995 {
		t.Fatalf("cos(self-test embedding, ONNX Runtime reference) = %.6f, want ≥ 0.9995", cos)
	}
}

// The whole preprocessing (decode, colour, channel order, warp, scaling) on a
// drawn face at known points, against the insightface way of reading it
// (server/cmd/rwc-vision/model/align_fixture.py: PIL, cv2.warpAffine,
// ONNX Runtime). A half-pixel warp shift already drops cos to about 0.90 and
// BGR to about 0.70; the reference's min_cos is 0.995.
func TestRealHelperAlignsTheFixtureLikeTheReference(t *testing.T) {
	tool := realHelper(t)
	model := realFaceModel(t, tool)
	raw, err := os.ReadFile("../cmd/rwc-vision/testdata/align_fixture_ref.json")
	if err != nil {
		t.Fatal(err)
	}
	var ref struct {
		Model     string       `json:"model"`
		Fixture   string       `json:"fixture"`
		Landmarks [][2]float64 `json:"landmarks"`
		MinCos    float64      `json:"min_cos"`
		Norm      float64      `json:"norm"`
		Embedding []float64    `json:"embedding"`
	}
	if err := json.Unmarshal(raw, &ref); err != nil || ref.Model != "auraface-v1" || len(ref.Landmarks) != 5 || len(ref.Embedding) != faceDims || ref.MinCos < 0.99 {
		t.Fatalf("fixture reference = model %q, %d points, %d values, min_cos %v, %v", ref.Model, len(ref.Landmarks), len(ref.Embedding), ref.MinCos, err)
	}
	img, _ := filepath.Abs(filepath.Join("../cmd/rwc-vision/testdata", ref.Fixture))
	args := []string{"faces-align", "--model", model, img}
	for _, p := range ref.Landmarks {
		args = append(args, strconv.FormatFloat(p[0], 'f', -1, 64), strconv.FormatFloat(p[1], 'f', -1, 64))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, tool.Bin, args...).Output()
	if err != nil {
		t.Fatalf("faces-align: %v", err)
	}
	var got struct {
		OK        bool    `json:"ok"`
		Error     *string `json:"error"`
		Model     string  `json:"model"`
		Width     int     `json:"width"`
		Height    int     `json:"height"`
		Norm      float64 `json:"norm"`
		Embedding string  `json:"embedding"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("faces-align printed %q: %v", out, err)
	}
	e := faceEmbedding(got.Embedding)
	if !got.OK || got.Error != nil || got.Model != "auraface-v1" || got.Width != 320 || got.Height != 240 || e == nil {
		t.Fatalf("faces-align = %+v; want ok, auraface-v1, 320x240 and an embedding", got)
	}
	var dot, rr float64
	for i, r := range ref.Embedding {
		dot += float64(e[i]) * r
		rr += r * r
	}
	if cos := dot / math.Sqrt(rr); cos < ref.MinCos {
		t.Fatalf("cos(helper, reference) = %.4f, want >= %.3f: the helper reads or warps the image differently", cos, ref.MinCos)
	} else {
		t.Logf("cos(helper, reference) = %.5f; norm %.3f, reference %.3f", cos, got.Norm, ref.Norm)
	}
	if math.Abs(got.Norm-ref.Norm) > 0.05*ref.Norm {
		t.Fatalf("norm = %.3f, reference %.3f", got.Norm, ref.Norm)
	}
}

func TestRealHelperRefusesAMissingModel(t *testing.T) {
	tool := realHelper(t)
	empty := filepath.Join(t.TempDir(), "AuraFace-v1.mlmodelc")
	if err := os.Mkdir(empty, 0755); err != nil {
		t.Fatal(err)
	}
	img, _ := filepath.Abs("../cmd/rwc-vision/testdata/ocr_zh.png")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	got, err := tool.Faces(ctx, empty, []string{img})
	if err == nil || !strings.Contains(err.Error(), "exit status 3") || !strings.Contains(err.Error(), "cannot load face model") {
		t.Fatalf("faces with an empty model dir = %d results, %v; want exit status 3 and cannot load face model", len(got), err)
	}
	st, err := tool.FaceSelfTest(ctx, empty)
	if err == nil || !strings.Contains(err.Error(), "exit status 3") || !strings.Contains(err.Error(), "cannot load face model") {
		t.Fatalf("faces-selftest with an empty model dir = %+v, %v; want exit status 3 and cannot load face model", st, err)
	}
}
