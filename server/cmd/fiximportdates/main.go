// Command fiximportdates repairs the capture time of photos imported from a
// local folder before filename-date parsing existed.
//
// Copying a folder off an old drive rewrites every file's mtime to the copy
// date, so those imports all landed on a single day in the timeline. The real
// date is still in the filename (e.g. "2017-08-11 130041.png"), so this
// re-derives taken_at from the name.
//
// The name holds a wall clock where the shot was taken, so it is read in the
// owner's home zone (home_time_zone, Asia/Shanghai when unset), never in the
// Mac's own: on the node's New York Mac that put every date 12-13 hours late,
// and would undo the fixtakenzone backfill. Run with -apply to write; the
// default is a dry run.
//
//	go run ./cmd/fiximportdates -data-dir "/path/to/state" -device local-import
//	go run ./cmd/fiximportdates -data-dir "/path/to/state" -only-day 2023-11-07 -apply
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/util"
)

type fixStats struct{ scanned, changed, noDate, alreadyGood int }

// fixImportDates rewrites device's photos whose filename date, read in home,
// differs from the stored capture time; with onlyDay set, only photos
// currently dated that day in home. It writes only when apply is set. It
// pages by id (database.ListPhotosAfterID), so it reads each row once
// however taken_at is stored.
func fixImportDates(db *database.DB, device, onlyDay string, home *time.Location, apply bool, out io.Writer) (fixStats, error) {
	const page = 500
	var st fixStats
	for after := ""; ; {
		batch, err := db.ListPhotosAfterID(after, page)
		if err != nil {
			return st, fmt.Errorf("list photos: %w", err)
		}
		for _, p := range batch {
			if p.DeviceID != device {
				continue
			}
			st.scanned++
			cur := p.CreatedAt
			if p.TakenAt != nil {
				cur = *p.TakenAt
			}
			if onlyDay != "" && cur.In(home).Format("2006-01-02") != onlyDay {
				st.alreadyGood++
				continue
			}
			wall, ok := util.FilenameWall(p.Filename)
			if !ok {
				st.noDate++
				continue
			}
			want := util.WallIn(wall, home)
			if want.Equal(cur) {
				st.alreadyGood++
				continue
			}
			st.changed++
			if st.changed <= 5 {
				fmt.Fprintf(out, "  %s  %s → %s\n", p.ID,
					cur.In(home).Format("2006-01-02 15:04:05"), want.Format("2006-01-02 15:04:05 MST"))
			}
			if apply {
				if err := db.UpdateTakenAt(p.ID, want); err != nil {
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

// homeZone is -home-zone when given, else the node's home_time_zone setting.
func homeZone(flagValue string) (*time.Location, error) {
	if flagValue != "" {
		loc, ok := config.LoadHomeZone(flagValue)
		if !ok {
			return nil, fmt.Errorf("unknown -home-zone %q", flagValue)
		}
		return loc, nil
	}
	cfg, err := config.Peek()
	if err != nil {
		return nil, err
	}
	return cfg.HomeLocation(), nil
}

func main() {
	dataDir := flag.String("data-dir", "", "dir holding rwc.db, the node's state dir (required)")
	device := flag.String("device", "local-import", "only touch photos from this device")
	onlyDay := flag.String("only-day", "", "only touch photos currently dated this day in the home zone, e.g. 2023-11-07 (default: any)")
	zone := flag.String("home-zone", "", "IANA zone filename dates are read in (default: the node's home_time_zone, Asia/Shanghai when unset)")
	apply := flag.Bool("apply", false, "actually write changes (default: dry run)")
	flag.Parse()

	if *dataDir == "" {
		log.Fatal("-data-dir is required")
	}
	home, err := homeZone(*zone)
	if err != nil {
		log.Fatal(err)
	}

	db, err := database.Open(*dataDir)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()

	fmt.Printf("文件名日期按 %s 解读\n", home)
	st, err := fixImportDates(db, *device, *onlyDay, home, *apply, os.Stdout)
	if err != nil {
		log.Fatal(err)
	}

	mode := "DRY RUN (nothing written)"
	if *apply {
		mode = "APPLIED"
	}
	fmt.Printf("\n%s\n扫描 %d,需修正 %d,文件名无日期 %d,无需改动 %d\n",
		mode, st.scanned, st.changed, st.noDate, st.alreadyGood)
	if !*apply && st.changed > 0 {
		fmt.Println("加 -apply 才会真正写入")
	}
}
