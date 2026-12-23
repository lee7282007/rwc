package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
	_ "time/tzdata" // a node or tool without system zoneinfo can still read Asia/Shanghai
)

// DefaultHomeTimeZone is the home zone when home_time_zone is unset: where
// this product's owners and their phones are.
const DefaultHomeTimeZone = "Asia/Shanghai"

var defaultHome = sync.OnceValue(func() *time.Location {
	if loc, ok := LoadHomeZone(DefaultHomeTimeZone); ok {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
})

// DefaultHomeLocation is DefaultHomeTimeZone, loaded once.
func DefaultHomeLocation() *time.Location { return defaultHome() }

// LoadHomeZone reads an IANA zone name for use as a home zone. It is false
// for a name this node cannot read, for "" and for "Local": the Mac's own
// zone is exactly what a home zone exists to override.
func LoadHomeZone(name string) (*time.Location, bool) {
	if name == "" || name == "Local" {
		return nil, false
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, false
	}
	return loc, true
}

// HomeLocation is the owner's home zone: home_time_zone when this node can
// read it, else DefaultHomeTimeZone. Never time.Local. The same *Location
// comes back until the setting changes.
func (c *Config) HomeLocation() *time.Location {
	c.homeMu.RLock()
	name, loc, cachedFor := c.HomeTimeZone, c.homeLoc, c.homeFor
	c.homeMu.RUnlock()
	if loc != nil && cachedFor == name {
		return loc
	}
	loc, ok := LoadHomeZone(name)
	if !ok {
		loc = DefaultHomeLocation()
	}
	c.homeMu.Lock()
	if c.HomeTimeZone == name {
		c.homeLoc, c.homeFor = loc, name
	}
	c.homeMu.Unlock()
	return loc
}

// SetHomeTimeZone changes the home zone. "" goes back to the default; any
// other name must be one LoadHomeZone reads. The caller saves the config.
func (c *Config) SetHomeTimeZone(name string) error {
	if name != "" {
		if _, ok := LoadHomeZone(name); !ok {
			return fmt.Errorf("unknown time zone %q", name)
		}
	}
	c.homeMu.Lock()
	c.HomeTimeZone = name
	c.homeMu.Unlock()
	return nil
}

// Peek reads the node's config file without creating, migrating or saving
// anything, for offline tools that must leave the node's state alone. A
// missing file gives the defaults; RWC_DATA_DIR overrides as in Load.
func Peek() (*Config, error) {
	cfg := &Config{DataDir: defaultDataDir(), Port: DefaultPort}
	data, err := os.ReadFile(configPath())
	switch {
	case err == nil:
		if err := json.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("read %s: %w", configPath(), err)
		}
	case !os.IsNotExist(err):
		return nil, err
	}
	if v := os.Getenv("RWC_DATA_DIR"); v != "" {
		cfg.DataDir = v
	}
	return cfg, nil
}

// DBPath is where the node keeps its main database: rwc.db in the
// state dir (database.Open(cfg.StateDir())).
func (c *Config) DBPath() string {
	return filepath.Join(c.StateDir(), "rwc.db")
}

// ZoneOffsets tabulates loc's UTC offset over [from, to) for a client that
// has no zone database: [start, offset] pairs in Unix seconds, starts
// increasing. An instant's offset is that of the last entry starting at or
// before it; the first entry starts at from and stands for earlier instants.
func ZoneOffsets(loc *time.Location, from, to time.Time) [][2]int64 {
	var out [][2]int64
	for t := from; t.Before(to); {
		in := t.In(loc)
		_, off := in.Zone()
		if len(out) == 0 || out[len(out)-1][1] != int64(off) {
			out = append(out, [2]int64{t.Unix(), int64(off)})
		}
		_, end := in.ZoneBounds()
		switch {
		case end.IsZero():
			return out // the zone goes on forever
		case end.After(t):
			t = end
		default:
			// ZoneBounds stalls at the year-end it makes up for a zone's
			// rule-based years (Dec 31 of a leap year, for Europe/London in
			// 2040): step past it.
			t = t.Add(time.Hour)
		}
	}
	return out
}
