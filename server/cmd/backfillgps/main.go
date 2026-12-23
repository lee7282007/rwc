// Command backfillgps indexes the GPS coordinates already sitting inside
// stored originals into the photos table.
//
// The coordinates were never lost — originals are stored byte-for-byte, so the
// EXIF fix travelled with them. They just weren't queryable. This reads each
// original once and fills in latitude/longitude.
//
//	go run ./cmd/backfillgps -data-dir "/path/to/db" -originals "/path/to/originals"
//	go run ./cmd/backfillgps -data-dir ... -originals ... -apply
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/util"
)

// updateWithRetry rides out SQLITE_BUSY. The node keeps writing while this
// runs, and losing a multi-minute pass to one transient lock — as happened on
// the first attempt — is worse than waiting a moment.
func updateWithRetry(db *database.DB, id string, lat, lon *float64) error {
	var err error
	for attempt := 0; attempt < 8; attempt++ {
		if err = db.UpdateLocation(id, lat, lon); err == nil {
			return nil
		}
		if !strings.Contains(strings.ToLower(err.Error()), "locked") &&
			!strings.Contains(strings.ToLower(err.Error()), "busy") {
			return err
		}
		time.Sleep(time.Duration(1<<attempt) * 100 * time.Millisecond)
	}
	return err
}

func main() {
	dataDir := flag.String("data-dir", "", "dir holding rwc.db (required)")
	originals := flag.String("originals", "", "originals dir (required)")
	apply := flag.Bool("apply", false, "write changes (default: dry run)")
	force := flag.Bool("force", false, "also re-read photos that already have a fix")
	flag.Parse()

	if *dataDir == "" || *originals == "" {
		log.Fatal("-data-dir and -originals are required")
	}

	// Index the originals tree once; walking it per photo would be O(n²).
	disk := map[string]string{}
	if err := filepath.Walk(*originals, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		base := filepath.Base(p)
		if strings.HasPrefix(base, "._") {
			return nil // macOS AppleDouble sidecar
		}
		disk[strings.TrimSuffix(base, filepath.Ext(base))] = p
		return nil
	}); err != nil {
		log.Fatalf("walk originals: %v", err)
	}
	fmt.Printf("磁盘原图 %d 个\n", len(disk))

	db, err := database.Open(*dataDir)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()

	start := time.Now()
	st, err := backfillGPS(db, disk, *apply, *force, os.Stdout)
	if err != nil {
		log.Fatal(err)
	}

	mode := "DRY RUN(未写入)"
	if *apply {
		mode = "已写入"
	}
	fmt.Printf("\n%s  用时 %s\n", mode, time.Since(start).Round(time.Second))
	fmt.Printf("扫描 %d,取到坐标 %d,无坐标 %d,文件缺失 %d,已有跳过 %d\n",
		st.scanned, st.found, st.noFix, st.missing, st.skipped)
	if !*apply && st.found > 0 {
		fmt.Println("加 -apply 才会真正写入")
	}
}

type gpsStats struct{ scanned, found, noFix, missing, skipped int }

// backfillGPS reads each image's GPS fix from its original (disk maps photo
// id to path) and, with apply, stores it; with force it re-reads photos
// that already have one. The first five fixes found are printed to out. It
// pages by id (database.ListPhotosAfterID), so it reads each row once
// however taken_at is stored.
func backfillGPS(db *database.DB, disk map[string]string, apply, force bool, out io.Writer) (gpsStats, error) {
	const page = 500
	var st gpsStats
	for after := ""; ; {
		batch, err := db.ListPhotosAfterID(after, page)
		if err != nil {
			return st, fmt.Errorf("list photos: %w", err)
		}
		for _, p := range batch {
			st.scanned++
			if p.Latitude != nil && !force {
				st.skipped++
				continue
			}
			// Videos here carry no location metadata; don't waste reads on them.
			if !strings.HasPrefix(p.MimeType, "image/") {
				st.noFix++
				continue
			}
			path, ok := disk[p.ID]
			if !ok {
				st.missing++
				continue
			}
			f, err := os.Open(path)
			if err != nil {
				st.missing++
				continue
			}
			ex := util.ExtractExif(f)
			f.Close()
			if ex.Latitude == nil {
				st.noFix++
				continue
			}
			st.found++
			if st.found <= 5 {
				fmt.Fprintf(out, "  %s  %.5f, %.5f\n", p.Filename, *ex.Latitude, *ex.Longitude)
			}
			if apply {
				if err := updateWithRetry(db, p.ID, ex.Latitude, ex.Longitude); err != nil {
					return st, fmt.Errorf("update %s: %w", p.ID, err)
				}
			}
		}
		if len(batch) < page {
			break
		}
		after = batch[len(batch)-1].ID
	}
	return st, nil
}
