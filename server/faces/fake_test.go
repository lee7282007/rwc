package faces

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// fakeLibrary is the main database as the face code reads it.
type fakeLibrary struct {
	photos []*model.Photo
	bursts map[string]string            // burst member → representative
	albums map[string]map[string]string // phone album name → photo id → device id
}

func (f *fakeLibrary) LibraryPhotos() ([]*model.Photo, error) { return f.photos, nil }

func (f *fakeLibrary) BurstReps() (map[string]string, error) {
	out := map[string]string{}
	for id, rep := range f.bursts {
		out[id] = rep
	}
	return out, nil
}

func (f *fakeLibrary) SmartAlbumPhotoIDs(names []string) (map[string]string, error) {
	out := map[string]string{}
	for _, name := range names {
		for id, device := range f.albums[name] {
			out[id] = device
		}
	}
	return out, nil
}

// add puts a photo (image/heic, image/jpeg) or video in the library, taken
// at at. CreatedAt stays zero, backed up long ago, unless the test sets it.
func (f *fakeLibrary) add(id, mime string, at time.Time) *model.Photo {
	ext := ".jpg"
	switch {
	case mime == "image/heic":
		ext = ".HEIC"
	case strings.HasPrefix(mime, "video/"):
		ext = ".MOV"
	}
	p := &model.Photo{ID: id, Filename: id + ext, MimeType: mime, Size: 2_481_152, TakenAt: &at, DeviceID: "d1"}
	f.photos = append(f.photos, p)
	return p
}

// fakeFiles lays originals and previews out under a temp dir. Like the real
// store, Available() is only a flag: unplug removes the originals folder, as
// pulling out the external drive while the node runs does, and leaves it true.
type fakeFiles struct {
	root        string
	unavailable bool
	missing     map[string]bool // originals OriginalPath does not find
	onLookup    func()          // when set, runs before each OriginalPath or ThumbnailPath lookup
}

func newFakeFiles(t *testing.T) *fakeFiles {
	t.Helper()
	f := &fakeFiles{root: t.TempDir(), missing: map[string]bool{}}
	if err := os.MkdirAll(f.OriginalsDir(), 0755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fakeFiles) OriginalsDir() string { return filepath.Join(f.root, "originals") }

// OriginalPath fails when the originals folder is gone, as the real store's
// glob does.
func (f *fakeFiles) OriginalPath(id, ext string) (string, error) {
	if f.onLookup != nil {
		f.onLookup()
	}
	if _, err := os.Stat(f.OriginalsDir()); err != nil || f.missing[id] {
		return "", fmt.Errorf("original not found: %s", id)
	}
	return filepath.Join(f.OriginalsDir(), id+ext), nil
}

func (f *fakeFiles) ThumbnailPath(id, size string) string {
	if f.onLookup != nil {
		f.onLookup()
	}
	return filepath.Join(f.root, "thumbnails", size, id+".jpg")
}

func (f *fakeFiles) Available() bool { return !f.unavailable }

// unplug takes the originals folder away, as unplugging the drive does.
func (f *fakeFiles) unplug(t *testing.T) {
	t.Helper()
	if err := os.RemoveAll(f.OriginalsDir()); err != nil {
		t.Fatal(err)
	}
}

// addPreview writes an item's 1080 preview, as the thumbnail worker does.
func (f *fakeFiles) addPreview(t *testing.T, id string) {
	t.Helper()
	p := filepath.Join(f.root, "thumbnails", "preview", id+".jpg")
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("\xff\xd8\xff\xe0preview"), 0644); err != nil {
		t.Fatal(err)
	}
}

// addOriginal writes an original file as backup stores it.
func (f *fakeFiles) addOriginal(t *testing.T, id, ext string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.OriginalsDir(), id+ext), data, 0644); err != nil {
		t.Fatal(err)
	}
}

// fakeEngine answers by file base name and records each run.
type fakeEngine struct {
	info     EngineInfo            // zero = DefaultInfo
	results  map[string]ImageFaces // by file base name ("p1.jpg")
	err      error                 // every Detect fails with this
	checkErr error                 // Check fails with this
	hook     func(paths []string)  // when set, runs first in every Detect
	calls    int                   // Detect calls

	defaultOK bool            // files not in results are read: OK, 1080x810, no faces
	crash     map[string]bool // a run that includes one of these base names fails as a whole
	hang      map[string]bool // a run that includes one of these base names waits for its context to end
	mu        sync.Mutex
	runs      [][]string      // the paths of every Detect, in order
	left      []time.Duration // time left before each Detect's deadline (0: none)
}

func (e *fakeEngine) Info() EngineInfo {
	if e.info == (EngineInfo{}) {
		return DefaultInfo
	}
	return e.info
}

func (e *fakeEngine) Check(ctx context.Context) error { return e.checkErr }

func (e *fakeEngine) Detect(ctx context.Context, paths []string) (map[string]ImageFaces, error) {
	e.mu.Lock()
	e.calls++
	e.runs = append(e.runs, append([]string(nil), paths...))
	var left time.Duration
	if d, ok := ctx.Deadline(); ok {
		left = time.Until(d)
	}
	e.left = append(e.left, left)
	e.mu.Unlock()
	if e.hook != nil {
		e.hook(paths)
	}
	for _, p := range paths {
		if e.hang[filepath.Base(p)] {
			<-ctx.Done()
			return nil, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if e.err != nil {
		return nil, e.err
	}
	for _, p := range paths {
		if e.crash[filepath.Base(p)] {
			return nil, fmt.Errorf("rwc-vision: signal: segmentation fault (on %s)", filepath.Base(p))
		}
	}
	out := map[string]ImageFaces{}
	for _, p := range paths {
		if r, ok := e.results[filepath.Base(p)]; ok {
			out[p] = r
		} else if e.defaultOK {
			out[p] = ImageFaces{OK: true, Width: 1080, Height: 810}
		}
	}
	return out, nil
}

// detectCalls is how many times Detect ran; safe while a worker runs.
func (e *fakeEngine) detectCalls() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

// vecOf is the i-th basis vector of the embedding space: unit length, and
// orthogonal to vecOf(j) for every j != i (mod EmbeddingDim).
func vecOf(i int) []float32 {
	v := make([]float32, EmbeddingDim)
	v[i%EmbeddingDim] = 1
	return v
}
