package thumbnail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// OrientationRepairKey is the node_meta key holding the orientation repair's
// progress, and {"done":true,...} once it has finished.
const OrientationRepairKey = "thumbnail.orientation_repair"

// RepairDB is what the orientation repair reads from and records in the main
// database (*database.DB).
type RepairDB interface {
	ListPhotosAfterID(after string, limit int) ([]*model.Photo, error)
	Meta(key string) (string, error)
	SetMeta(key, value string) error
}

// RepairFiles is where the originals and previews are (*storage.Storage).
type RepairFiles interface {
	Available() bool
	OriginalsDir() string
	ThumbnailPath(id, size string) string
}

// OrientationRepair remakes, once, every preview that does not show its
// original the right way up. Until 7c7761b3 the pipeline decoded originals
// without their orientation, and nothing remakes a preview that exists, so
// photos tagged to be turned (most portrait iPhone shots, as HEIC or JPEG)
// kept previews lying on their side or upside down: in the app, and as the
// face worker's input.
//
// It pages through the library by id and reads only headers: the original's
// orientation and size, the preview's size. A photo whose original needs no
// turn is never touched: the old and the current code made the same preview.
// A quarter turn (5–8) shows in the preview's aspect, so the preview is
// remade when the aspect disagrees with the upright original's. A half turn
// or a mirror (2–4), or a square photo, leaves the aspect alone, so those
// previews are remade whatever their aspect (see needsRemake).
//
// A preview is remade by queueing all its tiers on the thumbnail worker,
// one photo at a time; AfterProcess then signs it for bursts again. Once the
// whole library is checked and the face worker can no longer be part-way
// through reading an old preview (Grace after the last remake), every
// remade photo goes to Redetect, so its faces are found again upright.
//
// The pass never blocks startup, rests after each header read, waits for a
// missing data drive, and resumes where it stopped: the cursor is recorded
// after each page, and a photo is listed for re-detection before its preview
// is remade. It logs one summary line when it finishes.
type OrientationRepair struct {
	DB    RepairDB
	Files RepairFiles
	// Enqueue queues a job on the thumbnail worker (Worker.EnqueueWait).
	Enqueue func(Job)
	// Redetect makes the face worker read these photos again; nil = no face
	// index on this node. An error leaves the repair to try it again later.
	Redetect func(photoIDs []string) (int, error)

	Delay    time.Duration // wait this long after startup before starting
	Pause    time.Duration // rest at least this long after each header read, and at least as long as the read took
	Retry    time.Duration // how often to look again for a missing data drive or after an error
	Grace    time.Duration // the face worker's longest read of one batch
	PageSize int           // photos per page; 0 = 200
}

// repairState is the progress kept under OrientationRepairKey.
type repairState struct {
	Done       bool     `json:"done,omitempty"`
	ScanDone   bool     `json:"scan_done,omitempty"`
	After      string   `json:"after,omitempty"` // the last photo id of the last page finished
	Redo       []string `json:"redo,omitempty"`  // photos whose preview was (or is being) remade: their faces are read again at the end
	Checked    int      `json:"checked"`         // images whose original was found and read
	Remade     int      `json:"remade"`
	Failed     int      `json:"failed"`     // remakes the worker could not do
	Unreadable int      `json:"unreadable"` // originals whose header could not be read
	Redetected int      `json:"redetected"` // photos that had a face analysis to redo
}

// errDriveGone stops a pass when the data drive went away.
var errDriveGone = errors.New("data drive unavailable")

// Run runs the repair to the end, unless it finished before; it returns
// early only when ctx ends. Start it with go.
func (r *OrientationRepair) Run(ctx context.Context) {
	st, err := r.load()
	if err != nil {
		log.Printf("thumbnail: orientation repair: %v", err)
		return
	}
	if st.Done || !rest(ctx, r.Delay) {
		return
	}
	began := time.Now()
	var lastRemade time.Time
	for !st.ScanDone {
		err := r.scan(ctx, &st, &lastRemade)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if !errors.Is(err, errDriveGone) {
				log.Printf("thumbnail: orientation repair: %v", err)
			}
			if !rest(ctx, r.Retry) {
				return
			}
		}
	}
	// A face batch that read an old preview may still save what it found;
	// wait it out, so re-detection comes after it.
	if !lastRemade.IsZero() && !rest(ctx, time.Until(lastRemade.Add(r.Grace))) {
		return
	}
	for len(st.Redo) > 0 && r.Redetect != nil {
		n, err := r.Redetect(st.Redo)
		if err == nil {
			st.Redetected += n
			break
		}
		log.Printf("thumbnail: orientation repair: face re-detection: %v", err)
		if !rest(ctx, r.Retry) {
			return
		}
	}
	st.Done, st.Redo, st.After = true, nil, ""
	if err := r.save(st); err != nil {
		log.Printf("thumbnail: orientation repair: %v", err)
		return
	}
	log.Printf("thumbnail: orientation repair done: %d photo(s) checked, %d preview(s) remade (%d failed), %d unreadable, %d sent to face re-detection; %s in this run",
		st.Checked, st.Remade, st.Failed, st.Unreadable, st.Redetected, time.Since(began).Round(time.Second))
}

// scan checks the photos after st.After, page by page, and remakes the
// previews that need it; it sets st.ScanDone after the last page. It
// returns errDriveGone when the data drive is or goes away; the page it was
// on is then checked again next time.
func (r *OrientationRepair) scan(ctx context.Context, st *repairState, lastRemade *time.Time) error {
	if !r.usable() {
		return errDriveGone
	}
	originals, err := r.originals()
	if err != nil {
		if !r.usable() {
			return errDriveGone
		}
		return err
	}
	pageSize := r.PageSize
	if pageSize <= 0 {
		pageSize = 200
	}
	for {
		page, err := r.DB.ListPhotosAfterID(st.After, pageSize)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			st.ScanDone = true
			return r.save(*st)
		}
		var jobs []Job
		checked, unreadable := 0, 0
		for _, p := range page {
			if !strings.HasPrefix(p.MimeType, "image/") {
				continue
			}
			// Missing: a row without its file, or a photo saved since the
			// walk, whose preview the current code made.
			path, ok := originals[p.ID+filepath.Ext(p.Filename)]
			if !ok {
				// Not one original, with images listed: the drive is not
				// mounted, though an empty originals folder is there (on
				// Linux the node makes it again on the bare mountpoint).
				if len(originals) == 0 {
					return errDriveGone
				}
				continue
			}
			start := time.Now()
			remake, err := r.check(p.ID, path)
			if !rest(ctx, max(r.Pause, time.Since(start))) {
				return ctx.Err()
			}
			if err != nil {
				if !r.usable() {
					return errDriveGone
				}
				unreadable++
				continue
			}
			checked++
			if remake {
				jobs = append(jobs, Job{PhotoID: p.ID, OriginalPath: path})
			}
		}
		remade, failed := 0, 0
		if len(jobs) > 0 {
			listed := make(map[string]bool, len(st.Redo))
			for _, id := range st.Redo {
				listed[id] = true
			}
			for _, j := range jobs {
				if !listed[j.PhotoID] {
					st.Redo = append(st.Redo, j.PhotoID)
				}
			}
			if err := r.save(*st); err != nil {
				return err
			}
			for _, j := range jobs {
				err := r.remake(ctx, j)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil {
					if !r.usable() {
						return errDriveGone
					}
					failed++
					continue
				}
				remade++
				*lastRemade = time.Now()
			}
		}
		st.After = page[len(page)-1].ID
		st.Checked += checked
		st.Unreadable += unreadable
		st.Remade += remade
		st.Failed += failed
		if err := r.save(*st); err != nil {
			return err
		}
	}
}

// check reads the headers of a photo's original and preview and says
// whether the preview must be remade.
func (r *OrientationRepair) check(id, originalPath string) (bool, error) {
	f, err := os.Open(originalPath)
	if err != nil {
		return false, err
	}
	h, err := readSourceHeader(f)
	f.Close()
	if err != nil {
		return false, err
	}
	if h.Orientation <= 1 {
		return false, nil
	}
	// A preview that is missing or unreadable cannot show the photo upright.
	f, err = os.Open(r.Files.ThumbnailPath(id, "preview"))
	if err != nil {
		return true, nil
	}
	defer f.Close()
	cfg, err := jpeg.DecodeConfig(f)
	if err != nil {
		return true, nil
	}
	return needsRemake(h, cfg.Width, cfg.Height), nil
}

// needsRemake says whether a preview of the given size can be the current
// pipeline's from an original with header h. Only an original that needs a
// turn comes here. A quarter turn shows in the aspect: the preview is right
// when its long side lies the way the upright original's does. A half turn
// or a mirror, or a square image, looks the same either way in a header, so
// the preview cannot be proven upright and is remade. (The preview's file
// date is no proof either: a copy of the data folder resets it, and some
// previews older than the fix are upright. Such photos are few, about one
// in forty, so remaking them all costs little.)
func needsRemake(h SourceHeader, previewW, previewH int) bool {
	if h.Orientation <= 1 {
		return false
	}
	w, ht := h.Oriented()
	if h.Orientation >= 5 && !nearSquare(w, ht) && !nearSquare(previewW, previewH) {
		return (w > ht) != (previewW > previewH)
	}
	return true
}

// nearSquare: the sides differ by at most 2%.
func nearSquare(w, h int) bool {
	d := w - h
	if d < 0 {
		d = -d
	}
	return d*50 <= max(w, h)
}

// remake queues the job and waits for the worker to finish it.
func (r *OrientationRepair) remake(ctx context.Context, j Job) error {
	done := make(chan error, 1)
	j.Done = func(err error) { done <- err }
	r.Enqueue(j)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// usable: the data drive is there (Available stays true when the drive is
// unplugged while the node runs; the originals folder then is gone).
func (r *OrientationRepair) usable() bool {
	if !r.Files.Available() {
		return false
	}
	info, err := os.Stat(r.Files.OriginalsDir())
	return err == nil && info.IsDir()
}

// originals maps each original's file name to its path, from one listing
// of each originals/<year>/<month> folder.
func (r *OrientationRepair) originals() (map[string]string, error) {
	root := r.Files.OriginalsDir()
	years, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, y := range years {
		if !y.IsDir() {
			continue
		}
		months, err := os.ReadDir(filepath.Join(root, y.Name()))
		if err != nil {
			return nil, err
		}
		for _, m := range months {
			if !m.IsDir() {
				continue
			}
			dir := filepath.Join(root, y.Name(), m.Name())
			files, err := os.ReadDir(dir)
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				if !f.IsDir() {
					out[f.Name()] = filepath.Join(dir, f.Name())
				}
			}
		}
	}
	return out, nil
}

func (r *OrientationRepair) load() (repairState, error) {
	var st repairState
	v, err := r.DB.Meta(OrientationRepairKey)
	if err != nil || v == "" {
		return st, err
	}
	if err := json.Unmarshal([]byte(v), &st); err != nil {
		return repairState{}, fmt.Errorf("progress %s: %w", OrientationRepairKey, err)
	}
	return st, nil
}

func (r *OrientationRepair) save(st repairState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return r.DB.SetMeta(OrientationRepairKey, string(b))
}

// rest waits d, or less if ctx ends first; it reports whether ctx is still live.
func rest(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
