package util

import (
	"regexp"
	"strconv"
	"time"
)

// filenameDatePatterns match the date layouts that photo exports and cameras
// bake into filenames, most specific first. Each yields either 6 groups
// (Y M D h m s) or 3 (Y M D).
var filenameDatePatterns = []*regexp.Regexp{
	// 2020-11-21 121120 / 2020-11-21_121120 / 2020-11-21-121120
	regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})[ _-](\d{2})(\d{2})(\d{2})`),
	// 2020-01-01_12-34-56
	regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})[ _-](\d{2})-(\d{2})-(\d{2})`),
	// IMG_20200101_123456 / 20200101_123456
	regexp.MustCompile(`(?:^|\D)(\d{4})(\d{2})(\d{2})[ _-](\d{2})(\d{2})(\d{2})(?:\D|$)`),
	// 2015-08-09 (date only)
	regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})`),
}

// FilenameWall recovers the capture date and time a filename encodes, as a
// wall clock whose zone the name does not say (carried in UTC, like
// ExifData.TakenWall; read it with WallIn). False when there is nothing
// trustworthy to read.
func FilenameWall(name string) (time.Time, bool) {
	for _, re := range filenameDatePatterns {
		m := re.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		nums := make([]int, 0, 6)
		for _, g := range m[1:] {
			v, err := strconv.Atoi(g)
			if err != nil {
				break
			}
			nums = append(nums, v)
		}
		if len(nums) != 3 && len(nums) != 6 {
			continue
		}
		year, month, day := nums[0], nums[1], nums[2]
		var hour, min, sec int
		if len(nums) == 6 {
			hour, min, sec = nums[3], nums[4], nums[5]
		}
		// Reject anything out of range rather than let time.Date normalize it
		// (it would silently turn 2020-02-31 into March 2nd).
		if year < 1900 || year > time.Now().Year()+1 ||
			month < 1 || month > 12 || day < 1 || day > 31 ||
			hour > 23 || min > 59 || sec > 59 {
			continue
		}
		t := time.Date(year, time.Month(month), day, hour, min, sec, 0, time.UTC)
		if t.Year() != year || int(t.Month()) != month || t.Day() != day {
			continue // normalized away, e.g. Feb 31
		}
		return t, true
	}
	return time.Time{}, false
}
