// Package meeting puts a meeting recorded on the phone back together on the
// node: the phone records audio, hands the microphone to the camera for a
// video now and then, and takes photos along the way. It uploads the audio
// stretches joined into one file, and the videos and photos to the library.
// Here the audio of the videos is spliced back in where they were taken, so
// the stored recording plays the whole meeting, and every piece learns where
// it falls in that recording.
package meeting

import (
	"errors"
	"sort"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// Item is one piece of the meeting as the phone described it.
type Item struct {
	ID        string
	Kind      string // model.MeetingAudio, MeetingVideo or MeetingPhoto
	StartedAt time.Time
	// DurationMs is the piece's length. For an audio stretch, 0 means "until
	// the next piece began"; the last stretch always runs to the end of the
	// audio file. For a video it is the clip's audio length, 0 when it is not
	// to be spliced in.
	DurationMs int64
	// Path is a video's file; HasAudio says whether it has sound to splice.
	Path     string
	HasAudio bool
}

// Piece is one stretch of the output, in order.
type Piece struct {
	ItemID string
	// Source: an audio stretch reads the phone's audio file from StartMs; a
	// video reads Path's sound, or silence when it has none.
	Kind     string
	Path     string
	HasAudio bool
	StartMs  int64
	DurMs    int64
}

// Plan says how to build the recording and where each item lands in it.
type Plan struct {
	Pieces  []Piece
	Offsets map[string]int64
	TotalMs int64
}

// ErrNoAudio means the meeting names no audio stretch: there is nothing to
// put the videos and photos into.
var ErrNoAudio = errors.New("meeting: no audio item")

// BuildPlan lays the items out in the order they were captured. audioMs is
// the length of the phone's audio file, which holds the audio stretches back
// to back.
func BuildPlan(items []Item, audioMs int64) (Plan, error) {
	sorted := append([]Item(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].StartedAt.Before(sorted[j].StartedAt) })

	lastAudio := -1
	for i, it := range sorted {
		if it.Kind == model.MeetingAudio {
			lastAudio = i
		}
	}
	if lastAudio < 0 {
		return Plan{}, ErrNoAudio
	}

	plan := Plan{Offsets: make(map[string]int64, len(sorted))}
	var (
		audioPos int64 // read position in the phone's audio file
		out      int64 // write position in the recording
		// The piece running now: when it began, where it sits, how long.
		running  bool
		runStart time.Time
		runAt    int64
		runDur   int64
	)
	for i, it := range sorted {
		switch it.Kind {
		case model.MeetingAudio:
			dur := it.DurationMs
			if i == lastAudio || dur <= 0 {
				// The last stretch takes what is left, absorbing any drift in
				// the lengths the phone reported; an unknown one runs until
				// the next piece that interrupted it.
				dur = audioMs - audioPos
				if i != lastAudio {
					if next := nextNonPhoto(sorted, i); next >= 0 {
						if gap := sorted[next].StartedAt.Sub(it.StartedAt).Milliseconds(); gap < dur {
							dur = gap
						}
					}
				}
			}
			dur = max(0, min(dur, audioMs-audioPos))
			plan.Pieces = append(plan.Pieces, Piece{ItemID: it.ID, Kind: it.Kind, StartMs: audioPos, DurMs: dur})
			plan.Offsets[it.ID] = out
			audioPos += dur
		case model.MeetingVideo:
			dur := max(0, it.DurationMs)
			plan.Pieces = append(plan.Pieces, Piece{ItemID: it.ID, Kind: it.Kind, Path: it.Path,
				HasAudio: it.HasAudio, DurMs: dur})
			plan.Offsets[it.ID] = out
		case model.MeetingPhoto:
			// A photo is taken while the last piece runs: it lands that far
			// into it, never past its end.
			at := int64(0)
			if running {
				into := it.StartedAt.Sub(runStart).Milliseconds()
				at = runAt + max(0, min(into, runDur))
			}
			plan.Offsets[it.ID] = at
			continue
		default:
			continue
		}
		running, runStart, runAt = true, it.StartedAt, out
		runDur = plan.Pieces[len(plan.Pieces)-1].DurMs
		out += runDur
	}
	// Zero-length pieces add nothing but a filter input; drop them.
	kept := plan.Pieces[:0]
	for _, p := range plan.Pieces {
		if p.DurMs > 0 {
			kept = append(kept, p)
		}
	}
	plan.Pieces = kept
	plan.TotalMs = out
	return plan, nil
}

func nextNonPhoto(items []Item, i int) int {
	for j := i + 1; j < len(items); j++ {
		if items[j].Kind != model.MeetingPhoto {
			return j
		}
	}
	return -1
}

// NeedsSplice reports whether the plan does more than store the phone's
// audio file as it is.
func (p Plan) NeedsSplice() bool {
	for _, pc := range p.Pieces {
		if pc.Kind == model.MeetingVideo {
			return true
		}
	}
	return false
}
