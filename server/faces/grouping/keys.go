package grouping

import (
	"strconv"
	"strings"
)

// PersonKey is a person's identity key: "p-" + the person id.
func PersonKey(personID string) string { return "p-" + personID }

// GroupKey is an unnamed group's identity key: "g-" + its decimal number.
func GroupKey(group int64) string { return "g-" + strconv.FormatInt(group, 10) }

// ParseKey reads a PersonKey or a GroupKey. ok is false for anything else:
// "p-" with no id, a group number below 1, or a number not written the way
// GroupKey writes it (such as "g-007" or "g-+7").
func ParseKey(key string) (personID string, group int64, ok bool) {
	switch {
	case strings.HasPrefix(key, "p-") && len(key) > len("p-"):
		return key[len("p-"):], 0, true
	case strings.HasPrefix(key, "g-"):
		n, err := strconv.ParseInt(key[len("g-"):], 10, 64)
		if err != nil || n < 1 || GroupKey(n) != key {
			return "", 0, false
		}
		return "", n, true
	}
	return "", 0, false
}
