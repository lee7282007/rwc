package util

import (
	"encoding/binary"
	"io"
	"os"
	"time"
)

// quickTimeEpochUnix is where QuickTime/MP4 times count from, 1904-01-01
// UTC, in Unix seconds.
const quickTimeEpochUnix = -2082844800

// VideoCreationTime reads a QuickTime/MP4 file's movie header (moov/mvhd)
// creation time, which the format defines as UTC. False when the file has no
// movie header or records 0, "unknown".
func VideoCreationTime(path string) (time.Time, bool) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return time.Time{}, false
	}
	return mvhdCreation(f, 0, fi.Size(), false)
}

// mvhdCreation walks the boxes in [start, end): the top level looking for
// moov, then inside moov for mvhd. Media data can come first and be
// gigabytes long; only box headers are read.
func mvhdCreation(r io.ReaderAt, start, end int64, inMoov bool) (time.Time, bool) {
	var hdr [16]byte
	for pos := start; pos+8 <= end; {
		if _, err := r.ReadAt(hdr[:8], pos); err != nil {
			return time.Time{}, false
		}
		size := int64(binary.BigEndian.Uint32(hdr[:4]))
		typ := string(hdr[4:8])
		hlen := int64(8)
		switch size {
		case 1: // 64-bit size follows the type
			if _, err := r.ReadAt(hdr[8:16], pos+8); err != nil {
				return time.Time{}, false
			}
			size = int64(binary.BigEndian.Uint64(hdr[8:16]))
			hlen = 16
		case 0: // runs to the end of the file
			size = end - pos
		}
		if size < hlen || pos+size > end {
			return time.Time{}, false
		}
		switch {
		case typ == "moov" && !inMoov:
			return mvhdCreation(r, pos+hlen, pos+size, true)
		case typ == "mvhd" && inMoov:
			return readMvhd(r, pos+hlen, size-hlen)
		}
		pos += size
	}
	return time.Time{}, false
}

func readMvhd(r io.ReaderAt, at, n int64) (time.Time, bool) {
	var b [12]byte
	if n < int64(len(b)) {
		return time.Time{}, false
	}
	if _, err := r.ReadAt(b[:], at); err != nil {
		return time.Time{}, false
	}
	var secs uint64
	if b[0] == 1 { // version 1: 64-bit times after version and flags
		secs = binary.BigEndian.Uint64(b[4:12])
	} else {
		secs = uint64(binary.BigEndian.Uint32(b[4:8]))
	}
	if secs == 0 || secs > 1<<40 {
		return time.Time{}, false
	}
	return time.Unix(int64(secs)+quickTimeEpochUnix, 0).UTC(), true
}
