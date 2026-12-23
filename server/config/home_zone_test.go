package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// macInNewYork sets the process zone to the node's real one: the Mac runs
// New York time while its owner and their phone are on Beijing time.
func macInNewYork(t *testing.T) {
	t.Helper()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Local
	time.Local = ny
	t.Cleanup(func() { time.Local = old })
}

func TestHomeLocationDefaultsToShanghai(t *testing.T) {
	macInNewYork(t)
	if got := (&Config{}).HomeLocation().String(); got != "Asia/Shanghai" {
		t.Errorf("unset home zone = %q, want Asia/Shanghai (never the Mac's own zone)", got)
	}
	if DefaultHomeTimeZone != "Asia/Shanghai" {
		t.Errorf("DefaultHomeTimeZone = %q", DefaultHomeTimeZone)
	}
}

func TestHomeLocationUsesTheSetting(t *testing.T) {
	macInNewYork(t)
	c := &Config{HomeTimeZone: "Asia/Tokyo"}
	if got := c.HomeLocation().String(); got != "Asia/Tokyo" {
		t.Errorf("home zone = %q, want Asia/Tokyo", got)
	}
	// The same location until the setting changes, so callers can compare.
	if c.HomeLocation() != c.HomeLocation() {
		t.Error("HomeLocation returned a different *Location for the same setting")
	}
	if err := c.SetHomeTimeZone("Europe/London"); err != nil {
		t.Fatalf("SetHomeTimeZone: %v", err)
	}
	if got := c.HomeLocation().String(); got != "Europe/London" {
		t.Errorf("after change = %q, want Europe/London", got)
	}
}

// A name this node cannot read, and "Local" (the Mac's zone), fall back to
// the default rather than to the Mac's zone.
func TestHomeLocationIgnoresAnUnusableSetting(t *testing.T) {
	macInNewYork(t)
	for _, name := range []string{"Mars/Olympus_Mons", "Local"} {
		if got := (&Config{HomeTimeZone: name}).HomeLocation().String(); got != "Asia/Shanghai" {
			t.Errorf("home_time_zone %q = %q, want Asia/Shanghai", name, got)
		}
	}
}

func TestSetHomeTimeZoneValidates(t *testing.T) {
	c := &Config{HomeTimeZone: "Asia/Tokyo"}
	for _, bad := range []string{"Mars/Olympus_Mons", "Local", "../etc/passwd"} {
		if err := c.SetHomeTimeZone(bad); err == nil {
			t.Errorf("SetHomeTimeZone(%q) accepted", bad)
		}
	}
	if c.HomeTimeZone != "Asia/Tokyo" {
		t.Errorf("a rejected name changed the setting to %q", c.HomeTimeZone)
	}
	if err := c.SetHomeTimeZone(""); err != nil || c.HomeTimeZone != "" {
		t.Errorf(`SetHomeTimeZone("") = %v, setting %q; want it cleared to the default`, err, c.HomeTimeZone)
	}
	if got := c.HomeLocation().String(); got != "Asia/Shanghai" {
		t.Errorf("cleared setting = %q, want the default", got)
	}
}

func TestHomeTimeZoneIsSavedAndLoaded(t *testing.T) {
	state := t.TempDir()
	t.Setenv("RWC_STATE_DIR", state)

	unset := &Config{Port: DefaultPort}
	if err := unset.Save(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(state, configFileName))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["home_time_zone"]; ok {
		t.Errorf("an unset home zone was written out: %s", raw)
	}

	c := &Config{Port: DefaultPort}
	if err := c.SetHomeTimeZone("America/Los_Angeles"); err != nil {
		t.Fatal(err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if got := Load().HomeLocation().String(); got != "America/Los_Angeles" {
		t.Errorf("loaded home zone = %q, want America/Los_Angeles", got)
	}
}

// Offline repair tools read the node's settings without touching its state:
// no state dir created, no config written, no secrets generated.
func TestPeekReadsWithoutWriting(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	t.Setenv("RWC_STATE_DIR", state)
	t.Setenv("RWC_DATA_DIR", "")

	c, err := Peek()
	if err != nil {
		t.Fatalf("Peek with no config: %v", err)
	}
	if c.HomeLocation().String() != "Asia/Shanghai" {
		t.Errorf("no config: home zone %v, want the default", c.HomeLocation())
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("Peek created the state dir (err=%v)", err)
	}

	if err := os.MkdirAll(state, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, configFileName)
	const file = `{"data_dir":"/Volumes/Drive/rwc","home_time_zone":"Asia/Hong_Kong"}`
	if err := os.WriteFile(path, []byte(file), 0644); err != nil {
		t.Fatal(err)
	}
	c, err = Peek()
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != "/Volumes/Drive/rwc" || c.HomeLocation().String() != "Asia/Hong_Kong" {
		t.Errorf("Peek = data_dir %q, zone %v", c.DataDir, c.HomeLocation())
	}
	if got, want := c.DBPath(), filepath.Join(state, "rwc.db"); got != want {
		t.Errorf("DBPath = %q, want %q", got, want)
	}
	if raw, _ := os.ReadFile(path); string(raw) != file {
		t.Errorf("Peek rewrote the config: %s", raw)
	}

	if err := os.WriteFile(path, []byte("{not json"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Peek(); err == nil {
		t.Error("Peek of a corrupt config: want an error")
	}
}

// offsetAt looks an instant up in a ZoneOffsets table the way the desktop
// app does.
func offsetAt(table [][2]int64, t time.Time) (int64, bool) {
	off, found := int64(0), false
	for _, e := range table {
		if e[0] > t.Unix() {
			break
		}
		off, found = e[1], true
	}
	return off, found
}

// The desktop app has no zone database; it gets the home zone's offsets as
// a table of [start, offset] and looks each photo's instant up in it.
func TestZoneOffsetsTableMatchesTheZone(t *testing.T) {
	from := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, name := range []string{"Asia/Shanghai", "Europe/London", "America/New_York", "UTC", "Asia/Kolkata"} {
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		table := ZoneOffsets(loc, from, to)
		if len(table) == 0 || table[0][0] > from.Unix() {
			t.Fatalf("%s: table %v does not start by %v", name, table, from)
		}
		for i := 1; i < len(table); i++ {
			if table[i][0] <= table[i-1][0] {
				t.Fatalf("%s: starts not increasing at %d", name, i)
			}
		}
		// Every half day from 1950 to 2050, including both sides of each
		// DST change.
		for at := time.Date(1950, 1, 1, 0, 0, 0, 0, time.UTC); at.Year() < 2050; at = at.Add(12 * time.Hour) {
			_, want := at.In(loc).Zone()
			got, ok := offsetAt(table, at)
			if !ok || got != int64(want) {
				t.Fatalf("%s at %v: table gives %d, zone %d", name, at, got, want)
			}
		}
	}
	if n := len(ZoneOffsets(time.UTC, from, to)); n != 1 {
		t.Errorf("UTC table has %d entries, want 1", n)
	}
}
