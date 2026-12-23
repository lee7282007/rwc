package materials

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

const (
	thumbBatch   = 50
	thumbWorkers = 2
	shaBatch     = 50
	shaPause     = 50 * time.Millisecond
)

// Upkeep is what the node runs for the 素材区 in the background: every Every,
// materials/ is checked against the rows and the trash is emptied of what is
// old; then covers are made, and checksums worked out in what time is left.
type Upkeep struct {
	Store *Store
	Media *Media
	// Owner is the account that files put into materials/ by hand belong to.
	Owner func() string
	// First is the wait before the first round, so a starting node is not
	// slowed down.
	First, Every time.Duration
}

// Run works until ctx ends.
func (u Upkeep) Run(ctx context.Context) {
	if !rest(ctx, u.First) {
		return
	}
	u.sweep(time.Now())
	next := time.Now()
	for ctx.Err() == nil {
		if !time.Now().Before(next) {
			next = time.Now().Add(u.Every)
			u.check()
		}
		u.thumbs(ctx)
		u.checksums(ctx, next)
		select {
		case <-ctx.Done():
			return
		case <-u.Store.Wake:
		case <-time.After(time.Until(next)):
		}
	}
}

func rest(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// check is one look at materials/ and the trash.
func (u Upkeep) check() {
	if !u.Store.Available() {
		return
	}
	r, err := u.Store.Rescan(u.Owner())
	if err != nil && !errors.Is(err, ErrScanning) {
		log.Printf("materials: rescan: %v", err)
	}
	LogScan(r)
	if n, err := u.Store.EmptyTrash(time.Now()); err != nil {
		log.Printf("materials: empty trash: %v", err)
	} else if n > 0 {
		log.Printf("materials: %d material(s) emptied from the trash", n)
	}
}

// LogScan writes down what a scan changed, if anything.
func LogScan(r ScanResult) {
	if r.Added+r.Changed+r.Moved+r.Gone > 0 {
		log.Printf("materials: rescan: %d added, %d changed, %d moved, %d gone", r.Added, r.Changed, r.Moved, r.Gone)
	}
}

// thumbs makes the covers still missing, newest first, each tried once.
func (u Upkeep) thumbs(ctx context.Context) {
	var before int64
	for ctx.Err() == nil && u.Store.Available() {
		ms, err := u.Store.DB.MaterialsNeedingThumb(before, thumbBatch)
		if err != nil {
			log.Printf("materials: covers: %v", err)
			return
		}
		if len(ms) == 0 {
			return
		}
		before = ms[len(ms)-1].ID
		todo := make(chan *model.Material)
		var wg sync.WaitGroup
		for range thumbWorkers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for m := range todo {
					if err := u.Media.Prepare(m); err != nil && !errors.Is(err, ErrUnavailable) {
						log.Printf("materials: cover of #%d %s: %v", m.ID, m.RelPath, err)
					}
				}
			}()
		}
		for _, m := range ms {
			if ctx.Err() != nil {
				break
			}
			todo <- m
		}
		close(todo)
		wg.Wait()
	}
}

// checksums reads the files that have none yet, one at a time and resting as
// long as each took, until it is time for the next check or a cover waits.
func (u Upkeep) checksums(ctx context.Context, until time.Time) {
	var after int64
	for {
		ms, err := u.Store.DB.MaterialsNeedingSHA(after, shaBatch)
		if err != nil || len(ms) == 0 {
			return
		}
		for _, m := range ms {
			if ctx.Err() != nil || time.Now().After(until) || len(u.Store.Wake) > 0 || !u.Store.Available() {
				return
			}
			after = m.ID
			began := time.Now()
			if err := u.checksum(m); err != nil {
				log.Printf("materials: checksum of #%d %s: %v", m.ID, m.RelPath, err)
			}
			rest(ctx, max(shaPause, time.Since(began)))
		}
	}
}

func (u Upkeep) checksum(m *model.Material) error {
	abs, err := u.Store.Abs(m.RelPath)
	if err != nil {
		return err
	}
	same := func() bool {
		info, err := os.Stat(abs)
		return err == nil && info.Size() == m.Size && info.ModTime().UnixMilli() == m.MtimeMS
	}
	if !same() {
		return nil // moved or changed: the next check sees to it
	}
	sum, err := hashFile(abs)
	if err != nil || !same() {
		return err
	}
	return u.Store.DB.SetMaterialSHA(m.ID, sum, m.Size, m.MtimeMS)
}

// sweep removes what an earlier run left half made: uploads cut short, and
// covers and playback copies not finished.
func (u Upkeep) sweep(now time.Time) {
	data, err := u.Store.ready()
	if err != nil {
		return
	}
	for _, d := range []struct {
		dir string
		ok  func(name string) bool
	}{
		{filepath.Join(data, stagingDirName), func(string) bool { return true }},
		{filepath.Join(data, CacheDirName, "thumbs"), isTemp},
		{playDir(data), isTemp},
	} {
		entries, _ := os.ReadDir(d.dir)
		for _, e := range entries {
			info, err := e.Info()
			if err == nil && info.Mode().IsRegular() && d.ok(e.Name()) && now.Sub(info.ModTime()) > 24*time.Hour {
				os.Remove(filepath.Join(d.dir, e.Name()))
			}
		}
	}
}

func isTemp(name string) bool {
	return filepath.Ext(name[:len(name)-len(filepath.Ext(name))]) == ".tmp"
}
