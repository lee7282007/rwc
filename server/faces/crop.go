package faces

import (
	"bytes"
	"container/list"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"math"
	"os"
	"strings"
	"sync"

	"github.com/disintegration/imaging"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/library"
)

// Face crops for the desktop 人物 page (contract §6.10.6, D26): cut from the
// 1080 preview on request and kept in memory only, never written to disk
// (the data drive is exFAT with 256 KiB clusters).
const (
	cropDefaultSize  = 160
	cropMinSize      = 48
	cropMaxSize      = 320
	cropCacheEntries = 512
	cropSideFactor   = 1.6 // square side = 1.6 × max(face w, h) in pixels, clamped to the image and shifted inside it
	cropConcurrency  = 4
)

// cropBoxSlack is how far a requested box may reach past the frame. Stored
// boxes are clamped (D36) and travel as 4 decimals, as the store's labels do.
const cropBoxSlack = 1e-4

// Cropper cuts square face crops out of photos' 1080 previews and keeps the
// cropCacheEntries most recently used ones in memory.
type Cropper struct {
	files library.Files
	sem   chan struct{} // at most cropConcurrency previews decoded at once

	mu    sync.Mutex
	order *list.List // front = most recently used; values are *cropEntry
	byKey map[string]*list.Element
}

// cropEntry is one cached crop.
type cropEntry struct {
	key  string
	jpeg []byte
}

// NewCropper makes a Cropper over files (the node's storage).
func NewCropper(files library.Files) *Cropper {
	return &Cropper{
		files: files,
		sem:   make(chan struct{}, cropConcurrency),
		order: list.New(),
		byKey: map[string]*list.Element{},
	}
}

// Crop returns a size×size JPEG (quality 85) of box in photoID's 1080 preview.
// box is checked with the store's tolerance (x, y ≥ −0.0001; w, h > 0;
// x+w, y+h ≤ 1.0001; else ErrBadBox), then Box.Clamp'ed. size ≤ 0 means
// cropDefaultSize; others are clamped to cropMinSize..cropMaxSize. Errors:
// ErrBadBox, ErrNoPreview (missing preview, or an id that is not a file
// name), library.ErrStorageUnavailable (drive gone).
func (c *Cropper) Crop(photoID string, box grouping.Box, size int) ([]byte, error) {
	// Written so that NaN fails every comparison and is refused.
	if !(box.X >= -cropBoxSlack && box.Y >= -cropBoxSlack && box.W > 0 && box.H > 0 &&
		box.X+box.W <= 1+cropBoxSlack && box.Y+box.H <= 1+cropBoxSlack) {
		return nil, ErrBadBox
	}
	clamped, ok := box.Clamp()
	if !ok {
		return nil, ErrBadBox
	}
	// The id becomes a file name under thumbnails/preview: never a path.
	if photoID == "" || strings.ContainsAny(photoID, "/\\\x00") {
		return nil, ErrNoPreview
	}
	if c == nil || c.files == nil {
		return nil, library.ErrStorageUnavailable
	}
	switch {
	case size <= 0:
		size = cropDefaultSize
	case size < cropMinSize:
		size = cropMinSize
	case size > cropMaxSize:
		size = cropMaxSize
	}
	key := fmt.Sprintf("%s|%.4f,%.4f,%.4f,%.4f|%d", photoID, clamped.X, clamped.Y, clamped.W, clamped.H, size)
	if b, ok := c.cached(key); ok {
		return b, nil
	}
	c.sem <- struct{}{}
	defer func() { <-c.sem }()
	if b, ok := c.cached(key); ok { // cut by another caller while this one waited
		return b, nil
	}
	b, err := c.cut(photoID, clamped, size)
	if err != nil {
		return nil, err
	}
	c.remember(key, b)
	return b, nil
}

// cut decodes the preview and cuts the crop. Errors never name the file: a
// 500 is logged, and a log line never carries a photo id or path.
func (c *Cropper) cut(photoID string, box grouping.Box, size int) ([]byte, error) {
	f, err := os.Open(c.files.ThumbnailPath(photoID, "preview"))
	if err != nil {
		if !usable(c.files) {
			return nil, library.ErrStorageUnavailable
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNoPreview
		}
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, fmt.Errorf("faces: crop: open preview: %w", err)
	}
	defer f.Close()
	// Previews are already upright and carry no EXIF (thumbnail.go).
	img, err := imaging.Decode(f)
	if err != nil {
		if !usable(c.files) {
			return nil, library.ErrStorageUnavailable
		}
		return nil, fmt.Errorf("faces: crop: decode preview: %w", err)
	}
	square := imaging.Crop(img, cropRect(img.Bounds(), box))
	out := imaging.Resize(square, size, size, imaging.Lanczos)
	var buf bytes.Buffer
	if err := imaging.Encode(&buf, out, imaging.JPEG, imaging.JPEGQuality(85)); err != nil {
		return nil, fmt.Errorf("faces: crop: encode: %w", err)
	}
	return buf.Bytes(), nil
}

// cropRect is the square around box in an image with bounds b: its side is
// cropSideFactor × the face's larger side in pixels, at most the image's
// shorter side; it is centred on the face, then shifted to lie inside.
func cropRect(b image.Rectangle, box grouping.Box) image.Rectangle {
	w, h := float64(b.Dx()), float64(b.Dy())
	side := math.Min(cropSideFactor*math.Max(box.W*w, box.H*h), math.Min(w, h))
	s := max(1, int(math.Round(side)))
	cx, cy := (box.X+box.W/2)*w, (box.Y+box.H/2)*h
	x0 := max(0, min(int(math.Round(cx-side/2)), b.Dx()-s))
	y0 := max(0, min(int(math.Round(cy-side/2)), b.Dy()-s))
	return image.Rect(b.Min.X+x0, b.Min.Y+y0, b.Min.X+x0+s, b.Min.Y+y0+s)
}

// cached returns a cached crop and marks it most recently used.
func (c *Cropper) cached(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.byKey[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(e)
	return e.Value.(*cropEntry).jpeg, true
}

// remember caches a crop, dropping the least recently used beyond
// cropCacheEntries.
func (c *Cropper) remember(key string, b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.byKey[key]; ok {
		c.order.MoveToFront(e)
		return
	}
	c.byKey[key] = c.order.PushFront(&cropEntry{key: key, jpeg: b})
	for c.order.Len() > cropCacheEntries {
		last := c.order.Back()
		c.order.Remove(last)
		delete(c.byKey, last.Value.(*cropEntry).key)
	}
}

// Crop is the desktop's face crop (GET /people/crop): Cropper.Crop over the
// node's storage.
func (s *Service) Crop(photoID string, box grouping.Box, size int) ([]byte, error) {
	return s.cropper.Crop(photoID, box, size)
}
