package personal

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SetHomeZone gives the store the node's home zone setting, asked each time
// it is needed so a change applies at once. Without one, DisplayZone falls
// back to the Mac's zone.
func (s *Store) SetHomeZone(home func() *time.Location) { s.home = home }

// HomeZone is the node's home zone setting, nil when none was given.
func (s *Store) HomeZone() *time.Location {
	if s.home == nil {
		return nil
	}
	return s.home()
}

// DisplayZone is the time zone the calendar and contacts tools count days
// and show times in for owner: the zone of the phone's calendar, which can
// differ from the node's. The owner's live timed events vote with their
// zones: most events first, ties going to the zone of the most recently
// updated one. The first zone in that order that LoadZone reads and that
// names a place wins. Failing that, the node's home zone setting (a place
// too), when there is one. GMT, UTC and Etc/* zones (a subscribed calendar
// of UTC times can outnumber the user's own events) win only when no place
// is known. With nothing at all, it is time.Local itself (the node's own
// zone), so callers can tell the cases apart.
func (s *Store) DisplayZone(owner string) (*time.Location, error) {
	rows, err := s.db.Query(`SELECT time_zone FROM phone_events
		WHERE owner_user_id = ? AND all_day = 0 AND deleted_at IS NULL AND time_zone <> ''
		GROUP BY time_zone
		ORDER BY COUNT(*) DESC, MAX(updated_at) DESC, time_zone`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var utc *time.Location
	for _, name := range names {
		loc, ok := LoadZone(name)
		switch {
		case !ok:
		case !utcLike(name):
			return loc, nil
		case utc == nil:
			utc = loc
		}
	}
	if home := s.HomeZone(); home != nil {
		return home, nil
	}
	if utc != nil {
		return utc, nil
	}
	return time.Local, nil
}

// offsetZone is a zone named by its offset alone, as iOS ("GMT+0800") and
// Android ("GMT+08:00") name one, or UTC±hh:mm; GMT and UTC alone are
// offset 0.
var offsetZone = regexp.MustCompile(`^(?:GMT|UTC)(?:([+-])(\d{1,2})(?::?(\d{2}))?)?$`)

// LoadZone reads a phone event's time zone: an IANA name, or a fixed offset
// written as GMT±hhmm, GMT±hh:mm, UTC±hh:mm or GMT±h (time.FixedZone, under
// the name given). It is false for a name this node can't read, and for ""
// and "Local", which name no zone of the phone's.
func LoadZone(name string) (*time.Location, bool) {
	if name == "" || name == "Local" {
		return nil, false
	}
	if m := offsetZone.FindStringSubmatch(name); m != nil {
		hours, _ := strconv.Atoi(m[2])
		minutes, _ := strconv.Atoi(m[3])
		if hours > 14 || minutes > 59 {
			return nil, false
		}
		offset := hours*3600 + minutes*60
		if m[1] == "-" {
			offset = -offset
		}
		return time.FixedZone(name, offset), true
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, false
	}
	return loc, true
}

// utcLike reports a zone name that says UTC rather than a place: GMT, UTC and
// their aliases, Etc/*, or a zero offset such as GMT+0000.
func utcLike(name string) bool {
	if strings.HasPrefix(name, "Etc/") {
		return true
	}
	switch name {
	case "GMT", "UTC", "UCT", "GMT0", "GMT+0", "GMT-0", "Greenwich", "Universal", "Zulu":
		return true
	}
	if m := offsetZone.FindStringSubmatch(name); m != nil {
		return strings.Trim(m[2]+m[3], "0") == ""
	}
	return false
}

// orLocal is loc, or time.Local when loc is nil.
func orLocal(loc *time.Location) *time.Location {
	if loc == nil {
		return time.Local
	}
	return loc
}
