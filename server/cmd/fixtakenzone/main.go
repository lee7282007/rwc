// Command fixtakenzone repairs capture times stored in the Mac's own zone.
//
// Until the fix, EXIF clocks and filename dates were read as time.Local, so
// on the node's New York Mac a photo shot at 14:26 in Beijing was stored as
// 14:26 EDT, 12 hours (13 in winter) late. Those rows are the ones whose
// taken_at text ends in "-0400 EDT" or "-0500 EST"; every other time the node
// stores is already an exact instant.
//
// For each such row, by id, this re-reads the stored original:
//
//   - an image whose EXIF clock is the stored one takes the EXIF instant when
//     the file pins its zone (offset tag, maker note, GPS time: a trip keeps
//     its own offset), else that clock read in the home zone;
//   - an image whose filename date is the stored clock (a folder import that
//     could not read the EXIF then) takes the EXIF instant when exact, else
//     the filename clock in the home zone;
//   - a video takes its movie header's UTC time when it is within 15 hours
//     of the stored clock read in the home zone, else that reading;
//   - anything else got its time from the file's mtime, an exact instant
//     already: it keeps it, only rewritten as UTC.
//
// Times are written in UTC, so the selection never matches a repaired row
// again. The default is a dry run that opens the database read-only and
// prints counts, shifts and ten id/time samples (no names or content).
// -apply writes, and only after -backup (a path that must not exist yet) has
// been filled by VACUUM INTO and checked. It runs in one transaction,
// retrying while the database is busy, then verifies what it wrote.
//
// Either way it refuses while another process, such as the node's
// rwc-server, has the database open (-force skips that check): the node
// opens it with no busy timeout, so even a long read can fail its writes.
// -apply checks again just before the backup, as the originals scan takes
// minutes. -apply also refuses when more than 10 of the rows' originals are
// missing (the wrong or an empty originals/ folder would read every clock in
// the home zone, wrongly for trips) unless -allow-missing-originals.
//
//	go run ./cmd/fixtakenzone
//	go run ./cmd/fixtakenzone -apply -backup ~/rwc.db.bak.takenzone.$(date +%Y%m%d-%H%M%S)
package main

import (
	"bufio"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/util"

	_ "modernc.org/sqlite"
)

// selection is every row stored in the Mac's zone, New York.
const selection = `taken_at LIKE '% -0400 EDT' OR taken_at LIKE '% -0500 EST'`

// storedLayout is how the driver writes a time.Time (its String()).
const storedLayout = "2006-01-02 15:04:05.999999999 -0700 MST"

const wallLayout = "2006-01-02 15:04:05"

// maxVideoDrift is how far a movie header may sit from the stored clock read
// in the home zone and still be believed: more than any UTC offset.
const maxVideoDrift = 15 * time.Hour

// maxMissingOriginals is how many selected rows may lack their original
// before -apply refuses (without -allow-missing-originals). A few may have
// been removed by hand; more means the wrong or an empty originals/ folder,
// and every row would read its clock in the home zone, wrongly for trips.
const maxMissingOriginals = 10

type options struct {
	DBPath  string
	DataDir string
	Home    *time.Location
	Apply   bool
	Backup  string
	Force   bool
	// AllowMissing lets -apply run with more than maxMissingOriginals
	// originals missing (their rows then read the clock in the home zone).
	AllowMissing bool
	Out          io.Writer

	// openers is who else has the database open; nil means lsof.
	openers func(dbPath string) ([]string, error)
}

// row is one selected photo, as stored.
type row struct {
	id, filename, mime, device string
	text                       string // taken_at as stored
	stored                     time.Time
	created                    time.Time
	createdOK                  bool
}

// change is the plan for one row.
type change struct {
	row
	want     time.Time
	category string // device kind | media kind | source:outcome
}

func main() {
	defaults, err := config.Peek()
	if err != nil {
		log.Fatalf("read node config: %v", err)
	}
	dbPath := flag.String("db", defaults.DBPath(), "the node's main database")
	dataDir := flag.String("data-dir", defaults.DataDir, "the node's data dir, holding originals/")
	zone := flag.String("home-zone", "", "IANA zone a clock with no zone is read in (default: the node's home_time_zone, "+config.DefaultHomeTimeZone+" when unset)")
	apply := flag.Bool("apply", false, "write the changes (default: dry run, read-only)")
	backup := flag.String("backup", "", "with -apply: a new file to VACUUM INTO before any change (required)")
	force := flag.Bool("force", false, "run even while another process (the node) has the database open")
	allowMissing := flag.Bool("allow-missing-originals", false, fmt.Sprintf("with -apply: run even when more than %d originals are missing", maxMissingOriginals))
	flag.Parse()

	home := defaults.HomeLocation()
	if *zone != "" {
		loc, ok := config.LoadHomeZone(*zone)
		if !ok {
			log.Fatalf("unknown -home-zone %q", *zone)
		}
		home = loc
	}
	if err := run(options{DBPath: *dbPath, DataDir: *dataDir, Home: home, Apply: *apply,
		Backup: *backup, Force: *force, AllowMissing: *allowMissing, Out: os.Stdout}); err != nil {
		log.Fatal(err)
	}
}

func run(o options) error {
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.Home == nil {
		return errors.New("no home zone")
	}
	if _, err := os.Stat(o.DBPath); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	originals := filepath.Join(o.DataDir, "originals")
	if fi, err := os.Stat(originals); err != nil || !fi.IsDir() {
		return fmt.Errorf("originals not found under %s (is the data drive mounted?)", o.DataDir)
	}
	if o.Apply {
		if err := checkBackupPath(o.Backup); err != nil {
			return err
		}
	}
	if !o.Force {
		if err := checkNobodyElse(o); err != nil {
			return err
		}
	}

	db, err := openDB(o.DBPath, !o.Apply)
	if err != nil {
		return err
	}
	defer db.Close()

	rows, err := loadRows(db)
	if err != nil {
		return err
	}
	index, err := indexOriginals(originals)
	if err != nil {
		return err
	}
	plan := make([]change, 0, len(rows))
	missing := 0
	for _, r := range rows {
		if index[r.id] == "" {
			missing++
		}
		plan = append(plan, planRow(r, index[r.id], o.Home))
	}

	mode := "DRY RUN（只读，未写入）"
	if o.Apply {
		mode = "APPLY"
	}
	fmt.Fprintf(o.Out, "%s  数据库 %s\n无时区的时间按 %s 解读\n", mode, o.DBPath, o.Home)
	summarize(o.Out, plan)
	if missing > maxMissingOriginals {
		fmt.Fprintf(o.Out, "\n原件缺失 %d 条（超过 %d 条）：这些记录只能按常用时区解读，出行照片会差几个小时。请确认 %s 是正确的数据盘；"+
			"-apply 会拒绝执行，确认无误后才加 -allow-missing-originals\n", missing, maxMissingOriginals, originals)
	}
	if !o.Apply {
		if len(plan) > 0 {
			fmt.Fprintln(o.Out, "\n加 -apply -backup <新文件路径> 才会写入")
		}
		return nil
	}
	if len(plan) == 0 {
		return nil
	}
	if missing > maxMissingOriginals && !o.AllowMissing {
		return fmt.Errorf("%d originals of the %d rows are missing under %s; check the data drive, or pass -allow-missing-originals (nothing written)",
			missing, len(plan), originals)
	}
	// The scan above takes minutes on the real drive: the node may have been
	// started again meanwhile.
	if !o.Force {
		if err := checkNobodyElse(o); err != nil {
			return fmt.Errorf("%w (nothing written)", err)
		}
	}

	if err := writeBackup(db, o.Backup); err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "\n备份已写入并校验：%s\n", o.Backup)
	if err := writeUndo(o.Backup+".undo.tsv", plan); err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "撤销清单：%s.undo.tsv\n", o.Backup)
	if err := withBusyRetry(func() error { return applyPlan(db, plan) }); err != nil {
		return fmt.Errorf("apply (nothing written): %w", err)
	}
	return verify(db, o.Out, plan)
}

// checkBackupPath requires -apply's backup to go to a new file.
func checkBackupPath(path string) error {
	if path == "" {
		return errors.New("-apply needs -backup <path>: a fresh copy of the database is written there first")
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("-backup %s already exists; give a new path", path)
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

// checkNobodyElse refuses while another process has the database open.
func checkNobodyElse(o options) error {
	openers := o.openers
	if openers == nil {
		openers = lsofOpeners
	}
	who, err := openers(o.DBPath)
	if err != nil {
		return fmt.Errorf("cannot tell whether the node is running (%v); quit RWC, or pass -force", err)
	}
	if len(who) > 0 {
		return fmt.Errorf("the database is open in %s; quit RWC first (it stops rwc-server), or pass -force", strings.Join(who, ", "))
	}
	return nil
}

// lsofOpeners lists the other processes holding the database or its WAL
// files open, as "rwc-server (pid 123)".
func lsofOpeners(dbPath string) ([]string, error) {
	files := []string{}
	for _, f := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if _, err := os.Stat(f); err == nil {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return nil, nil // lsof with no file arguments would list every process
	}
	bin, err := exec.LookPath("lsof")
	if err != nil {
		return nil, err
	}
	out, err := exec.Command(bin, append([]string{"-F", "pc", "--"}, files...)...).Output()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1 && len(out) == 0) {
		return nil, fmt.Errorf("lsof: %w", err)
	}
	seen := map[string]bool{}
	var who []string
	pid := ""
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "p"):
			pid = line[1:]
		case strings.HasPrefix(line, "c") && pid != "" && pid != strconv.Itoa(os.Getpid()):
			name := fmt.Sprintf("%s (pid %s)", line[1:], pid)
			if !seen[name] {
				seen[name] = true
				who = append(who, name)
			}
		}
	}
	return who, nil
}

// openDB opens the database without the node's migrations: read-only for a
// dry run, read-write (never creating it) with a busy timeout to apply.
func openDB(path string, readOnly bool) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	q := "mode=rw&_pragma=busy_timeout(10000)&_txlock=immediate"
	if readOnly {
		q = "mode=ro&_pragma=busy_timeout(10000)"
	}
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: q}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return db, nil
}

func loadRows(db *sql.DB) ([]row, error) {
	rs, err := db.Query(`SELECT id, filename, mime_type, COALESCE(device_id, ''),
		CAST(taken_at AS TEXT), COALESCE(CAST(created_at AS TEXT), '')
		FROM photos WHERE ` + selection + ` ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		var r row
		var created string
		if err := rs.Scan(&r.id, &r.filename, &r.mime, &r.device, &r.text, &created); err != nil {
			return nil, err
		}
		if r.stored, err = time.Parse(storedLayout, r.text); err != nil {
			return nil, fmt.Errorf("photo %s: unreadable taken_at %q", r.id, r.text)
		}
		r.created, err = time.ParseInLocation(wallLayout, created, time.UTC)
		r.createdOK = err == nil
		out = append(out, r)
	}
	return out, rs.Err()
}

// indexOriginals maps photo id to its original under originals/YYYY/MM/.
func indexOriginals(dir string) (map[string]string, error) {
	years, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	index := map[string]string{}
	for _, y := range years {
		if !y.IsDir() {
			continue
		}
		months, err := os.ReadDir(filepath.Join(dir, y.Name()))
		if err != nil {
			return nil, err
		}
		for _, m := range months {
			if !m.IsDir() {
				continue
			}
			files, err := os.ReadDir(filepath.Join(dir, y.Name(), m.Name()))
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				name := f.Name()
				if f.IsDir() || strings.HasPrefix(name, "._") { // AppleDouble sidecars
					continue
				}
				index[strings.TrimSuffix(name, filepath.Ext(name))] = filepath.Join(dir, y.Name(), m.Name(), name)
			}
		}
	}
	return index, nil
}

// wallOf is the clock reading in t's own zone, carried in UTC.
func wallOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
}

func sameSecond(a, b time.Time) bool { return a.Format(wallLayout) == b.Format(wallLayout) }

// planRow decides one row's capture instant from its original at path ("" if
// missing).
func planRow(r row, path string, home *time.Location) change {
	wall := wallOf(r.stored)
	inHome := util.WallIn(wall, home)
	device := "phone"
	if r.device == "local-import" {
		device = "local-import"
	}
	kind := "image"
	if strings.HasPrefix(r.mime, "video/") {
		kind = "video"
	}
	named := false
	if fw, ok := util.FilenameWall(r.filename); ok && sameSecond(fw, wall) {
		named = true
	}
	c := change{row: r}
	set := func(want time.Time, how string) change {
		c.want, c.category = want, device+" | "+kind+" | "+how
		return c
	}

	if path == "" {
		return set(inHome, "original-missing:home-zone")
	}
	if kind == "video" {
		if mv, ok := util.VideoCreationTime(path); ok && mv.Sub(inHome).Abs() <= maxVideoDrift {
			return set(mv, "movie-header:utc")
		}
		if named {
			return set(inHome, "filename:home-zone")
		}
		return set(r.stored, "mtime:kept")
	}

	ex := &util.ExifData{}
	if f, err := os.Open(path); err == nil {
		ex = util.ExtractExif(f)
		f.Close()
	}
	switch {
	case ex.TakenWall != nil && sameSecond(*ex.TakenWall, wall):
		if ex.TakenAt != nil {
			return set(*ex.TakenAt, "exif:"+ex.ZoneSource)
		}
		return set(inHome, "exif:home-zone")
	case named:
		if ex.TakenAt != nil {
			return set(*ex.TakenAt, "filename:exif-"+ex.ZoneSource)
		}
		return set(inHome, "filename:home-zone")
	default:
		return set(r.stored, "mtime:kept")
	}
}

// shiftLabel is how far a row moves, stored minus new: "12h", "5.5h", "0h".
func shiftLabel(c change) string {
	h := c.stored.Sub(c.want).Hours()
	return strconv.FormatFloat(math.Round(h*4)/4, 'f', -1, 64) + "h"
}

func printCounts(out io.Writer, title string, counts map[string]int) {
	fmt.Fprintf(out, "\n%s\n", title)
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(out, "  %6d  %s\n", counts[k], k)
	}
}

// summarize prints counts and ten id/time samples: no names, no content.
func summarize(out io.Writer, plan []change) {
	fmt.Fprintf(out, "\n纽约时区（EDT/EST）记录：%d 条\n", len(plan))
	if len(plan) == 0 {
		return
	}
	cats, shifts := map[string]int{}, map[string]int{}
	late := 0
	for _, c := range plan {
		cats[c.category]++
		shifts[shiftLabel(c)]++
		if c.createdOK && c.want.Sub(c.created) > 2*time.Minute {
			late++
		}
	}
	printCounts(out, "按类别（设备 | 类型 | 来源:结果）", cats)
	printCounts(out, "按改动幅度（原值减新值）", shifts)
	fmt.Fprintf(out, "\n改后仍比上传时间晚 2 分钟以上：%d 条\n", late)
	fmt.Fprintln(out, "\n样例（id，原值 → 新值）")
	for i, c := range plan {
		if i == 10 {
			break
		}
		fmt.Fprintf(out, "  %s  %s → %s\n", c.id, c.text, c.want.UTC().String())
	}
}

// writeBackup copies the database to path with VACUUM INTO and checks the
// copy before anything is changed.
func writeBackup(db *sql.DB, path string) error {
	if _, err := db.Exec(`VACUUM INTO ?`, path); err != nil {
		return fmt.Errorf("backup to %s: %w", path, err)
	}
	copyDB, err := openDB(path, true)
	if err != nil {
		return fmt.Errorf("backup check: %w", err)
	}
	defer copyDB.Close()
	var check string
	if err := copyDB.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
		return fmt.Errorf("backup %s failed its integrity check: %q %v", path, check, err)
	}
	var want, got int
	if err := db.QueryRow(`SELECT COUNT(*) FROM photos`).Scan(&want); err != nil {
		return err
	}
	if err := copyDB.QueryRow(`SELECT COUNT(*) FROM photos`).Scan(&got); err != nil || got != want {
		return fmt.Errorf("backup %s holds %d photos, the database %d (%v)", path, got, want, err)
	}
	return nil
}

// writeUndo records every row's old taken_at, id and time only.
func writeUndo(path string, plan []change) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return fmt.Errorf("undo file: %w", err)
	}
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "id\told_taken_at")
	for _, c := range plan {
		fmt.Fprintf(w, "%s\t%s\n", c.id, c.text)
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// errChanged means a row's taken_at changed after it was read.
var errChanged = errors.New("a row changed while the plan was made; nothing written, run again")

// applyPlan writes every row in one transaction, each only if its taken_at
// is still the text the plan was made from.
func applyPlan(db *sql.DB, plan []change) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`UPDATE photos SET taken_at = ? WHERE id = ? AND CAST(taken_at AS TEXT) = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range plan {
		res, err := stmt.Exec(c.want.UTC(), c.id, c.text)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("photo %s: %w", c.id, errChanged)
		}
	}
	return tx.Commit()
}

// withBusyRetry reruns fn while SQLite reports the database busy or locked.
func withBusyRetry(fn func() error) error {
	var err error
	for attempt := 0; attempt < 8; attempt++ {
		if err = fn(); err == nil {
			return nil
		}
		msg := strings.ToLower(err.Error())
		if !strings.Contains(msg, "busy") && !strings.Contains(msg, "locked") {
			return err
		}
		time.Sleep(time.Duration(1<<attempt) * 100 * time.Millisecond)
	}
	return err
}

// verify reads back what was written and reports on the whole table.
func verify(db *sql.DB, out io.Writer, plan []change) error {
	stmt, err := db.Prepare(`SELECT CAST(taken_at AS TEXT) FROM photos WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	mismatched := 0
	for _, c := range plan {
		var text string
		if err := stmt.QueryRow(c.id).Scan(&text); err != nil || text != c.want.UTC().String() {
			mismatched++
		}
	}
	var left, notUTC, late int
	if err := db.QueryRow(`SELECT COUNT(*) FROM photos WHERE ` + selection).Scan(&left); err != nil {
		return err
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM photos WHERE taken_at IS NOT NULL AND CAST(taken_at AS TEXT) NOT LIKE '% +0000 UTC'`).Scan(&notUTC); err != nil {
		return err
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM photos WHERE substr(CAST(taken_at AS TEXT), 1, 19) > datetime(created_at, '+2 minutes')`).Scan(&late); err != nil {
		return err
	}
	fmt.Fprintf(out, "\n校验：已写入 %d 条，与计划不符 %d 条；仍为纽约时区 %d 条；非 UTC 的 taken_at %d 条；比上传晚 2 分钟以上 %d 条\n",
		len(plan)-mismatched, mismatched, left, notUTC, late)
	if mismatched > 0 || left > 0 {
		return fmt.Errorf("verification failed: %d rows differ from the plan, %d New York rows left", mismatched, left)
	}
	return nil
}
