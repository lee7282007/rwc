package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/vision"
)

// fakeLibrary is the main database as the index sees it.
type fakeLibrary struct {
	photos      []*model.Photo
	devices     map[string]string            // device id -> name
	albums      map[string][]string          // RWC album name -> photo ids
	albumIDs    map[string]string            // RWC album id -> name, for albums created through the fake
	phoneAlbums map[string][]string          // phone album name -> photo ids
	transcripts map[string]*model.Transcript // video id -> transcript
	addErr      error                        // when set, AddPhotosToAlbum fails with this (fault injection)
}

func (f *fakeLibrary) LibraryPhotos() ([]*model.Photo, error) { return f.photos, nil }

func (f *fakeLibrary) add(id, mime string, at time.Time, lat, lon *float64) *model.Photo {
	ext := ".jpg"
	if strings.HasPrefix(mime, "video/") {
		ext = ".mp4"
	}
	p := &model.Photo{ID: id, Filename: id + ext, MimeType: mime, TakenAt: &at, DeviceID: "d1", Latitude: lat, Longitude: lon}
	f.photos = append(f.photos, p)
	return p
}

func (f *fakeLibrary) GetPhoto(id string) (*model.Photo, error) {
	for _, p := range f.photos {
		if p.ID == id {
			return p, nil
		}
	}
	return nil, nil
}

func (f *fakeLibrary) GetDeviceNames(ids []string) (map[string]string, error) {
	out := map[string]string{}
	for _, id := range ids {
		if n, ok := f.devices[id]; ok {
			out[id] = n
		}
	}
	return out, nil
}

func (f *fakeLibrary) AlbumPhotoIDs(name string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, set := range []map[string][]string{f.albums, f.phoneAlbums} {
		for n, ids := range set {
			if strings.Contains(n, name) {
				for _, id := range ids {
					out[id] = true
				}
			}
		}
	}
	return out, nil
}

func (f *fakeLibrary) PhotoAlbumNames(photoID string) ([]string, error) {
	var out []string
	for _, set := range []map[string][]string{f.albums, f.phoneAlbums} {
		for n, ids := range set {
			for _, id := range ids {
				if id == photoID {
					out = append(out, n)
				}
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// albumID is a RWC album's id in the fake.
func (f *fakeLibrary) albumID(name string) string {
	for id, n := range f.albumIDs {
		if n == name {
			return id
		}
	}
	return "album-" + name
}

// albumName is the name behind a RWC album id in the fake.
func (f *fakeLibrary) albumName(id string) string {
	if n, ok := f.albumIDs[id]; ok {
		return n
	}
	return strings.TrimPrefix(id, "album-")
}

func (f *fakeLibrary) LibraryAlbums() ([]database.LibraryAlbum, error) {
	var out []database.LibraryAlbum
	for n, ids := range f.phoneAlbums {
		out = append(out, database.LibraryAlbum{ID: "d1/" + n, Name: n, Phone: true, Count: len(ids)})
	}
	for n, ids := range f.albums {
		out = append(out, database.LibraryAlbum{ID: f.albumID(n), Name: n, Count: len(ids)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *fakeLibrary) GetTranscript(kind, mediaID string) (*model.Transcript, error) {
	return f.transcripts[mediaID], nil
}

func (f *fakeLibrary) TranscriptProgress() (done, total int, err error) {
	for _, p := range f.photos {
		if isVideo(p) {
			total++
			if t := f.transcripts[p.ID]; t != nil && t.Status != model.TranscriptFailed {
				done++
			}
		}
	}
	return done, total, nil
}

func (f *fakeLibrary) CreateAlbum(a *model.SharedAlbum) error {
	if f.albums == nil {
		f.albums = map[string][]string{}
	}
	if f.albumIDs == nil {
		f.albumIDs = map[string]string{}
	}
	if _, dup := f.albums[a.Name]; dup {
		return fmt.Errorf("duplicate album %q in fake", a.Name)
	}
	f.albums[a.Name] = nil
	f.albumIDs[a.ID] = a.Name
	return nil
}

func (f *fakeLibrary) AddPhotosToAlbum(albumID string, photoIDs []string, addedBy string) error {
	if f.addErr != nil {
		return f.addErr
	}
	name := f.albumName(albumID)
	f.albums[name] = append(f.albums[name], photoIDs...)
	return nil
}

func (f *fakeLibrary) RemovePhotoFromAlbum(albumID, photoID string) error {
	name := f.albumName(albumID)
	kept := f.albums[name][:0]
	for _, id := range f.albums[name] {
		if id != photoID {
			kept = append(kept, id)
		}
	}
	f.albums[name] = kept
	return nil
}

// fakeFiles lays originals and previews out under a temp dir. Like the real
// store, Available() is only a flag: unplug removes the originals folder, as
// pulling out the external drive while the node runs does, and leaves it true.
type fakeFiles struct {
	root        string
	unavailable bool
	missing     map[string]bool
	onLookup    func() // when set, runs before each OriginalPath or ThumbnailPath lookup
}

func newFakeFiles(t *testing.T) *fakeFiles {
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

// addPreview writes a video's 1080 preview, as the thumbnail worker does.
func (f *fakeFiles) addPreview(t *testing.T, id string) {
	t.Helper()
	p := f.ThumbnailPath(id, "preview")
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("jpeg"), 0644); err != nil {
		t.Fatal(err)
	}
}

// fakeAnalyzer answers by file base name and records each batch.
type fakeAnalyzer struct {
	findings  map[string]vision.Findings
	defaultOK bool            // files not in findings are read, with no text
	err       error           // every run fails with this
	crash     map[string]bool // a run that includes one of these files fails as a whole
	// hook, when set, runs first; a non-nil result fails the run.
	hook  func(ctx context.Context, paths []string) error
	calls [][]string
}

func (a *fakeAnalyzer) Analyze(ctx context.Context, paths []string) (map[string]vision.Findings, error) {
	a.calls = append(a.calls, paths)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a.hook != nil {
		if err := a.hook(ctx, paths); err != nil {
			return nil, err
		}
	}
	if a.err != nil {
		return nil, a.err
	}
	for _, p := range paths {
		if a.crash[filepath.Base(p)] {
			return nil, fmt.Errorf("rwc-vision: signal: segmentation fault (on %s)", filepath.Base(p))
		}
	}
	out := map[string]vision.Findings{}
	for _, p := range paths {
		if r, ok := a.findings[filepath.Base(p)]; ok {
			out[p] = r
		} else if a.defaultOK {
			out[p] = vision.Findings{OK: true}
		}
	}
	return out, nil
}

// attempts is how many failed attempts a photo has been charged.
func attempts(t *testing.T, x *Index, id string) int {
	t.Helper()
	var n int
	if err := x.db.QueryRow(`SELECT COALESCE(max(attempts), 0) FROM photo_analysis WHERE photo_id=?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// reason is why a photo's last attempt failed.
func reason(t *testing.T, x *Index, id string) string {
	t.Helper()
	var r string
	if err := x.db.QueryRow(`SELECT COALESCE(max(reason), '') FROM photo_analysis WHERE photo_id=?`, id).Scan(&r); err != nil {
		t.Fatal(err)
	}
	return r
}

// charged is how many photos have been charged a failed attempt.
func charged(t *testing.T, x *Index) int {
	t.Helper()
	var n int
	if err := x.db.QueryRow(`SELECT count(*) FROM photo_analysis WHERE attempts > 0`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
