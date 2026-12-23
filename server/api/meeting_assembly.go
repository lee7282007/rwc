//go:build !lite

package api

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/meeting"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/transcribe"
)

// meetingItemMeta is one entry of a meeting's item list, as the phone sends
// it with the audio upload. The audio file holds the audio items back to
// back; videos and photos were uploaded to the library beforehand and are
// found there by checksum.
type meetingItemMeta struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	StartedAt  string `json:"started_at"`
	DurationMs int64  `json:"duration_ms"`
	Checksum   string `json:"checksum"`
}

// checkMeetingItems says what is wrong with an item list, "" when nothing is.
func checkMeetingItems(items []meetingItemMeta) string {
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		switch {
		case it.ID == "" || seen[it.ID]:
			return "every item needs its own id"
		case it.Kind != model.MeetingAudio && it.Kind != model.MeetingVideo && it.Kind != model.MeetingPhoto:
			return "item kind must be audio, video or photo"
		case it.Kind != model.MeetingAudio && it.Checksum == "":
			return "video and photo items need a checksum"
		}
		if _, err := time.Parse(time.RFC3339, it.StartedAt); err != nil {
			return "item started_at must be RFC 3339"
		}
		seen[it.ID] = true
	}
	return ""
}

// meetingTools finds ffmpeg and ffprobe once; a seam for tests.
var meetingTools = sync.OnceValues(func() (ffmpeg, ffprobe string) {
	return transcribe.LookTool("ffmpeg"), transcribe.LookTool("ffprobe")
})

// errMeetingItemsMissing: some videos or photos the meeting names are not in
// the library yet. The phone uploads them and completes again.
type errMeetingItemsMissing []string

func (e errMeetingItemsMissing) Error() string {
	return "meeting items missing: " + strings.Join(e, ", ")
}

// assembledMeeting is what a completed meeting upload stores.
type assembledMeeting struct {
	// path is the file to file as the recording: the spliced meeting, or the
	// phone's audio as it is when nothing needed splicing or splicing failed.
	path       string
	durationMs int64
	items      []model.MeetingItem
}

// assembleMeeting resolves a meeting's videos and photos in the library,
// splices the videos' sound into the phone's audio at partPath, and places
// every item on the result. Splicing is best effort: without ffmpeg, or when
// it fails, the phone's audio is kept as it is and the videos take no time
// in it, so a meeting is never lost to a tool problem.
func (h *RecordingHandler) assembleMeeting(partPath string, meta recordingUploadMeta) (assembledMeeting, error) {
	ffmpeg, ffprobe := meetingTools()
	// Not the request's context: a phone that gives up waiting retries the
	// complete, which waits on the lock and then finds the stored meeting.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	items := make([]meeting.Item, 0, len(meta.Items))
	photoIDs := make(map[string]string)
	var missing errMeetingItemsMissing
	for _, m := range meta.Items {
		startedAt, _ := time.Parse(time.RFC3339, m.StartedAt)
		it := meeting.Item{ID: m.ID, Kind: m.Kind, StartedAt: startedAt.UTC(), DurationMs: m.DurationMs}
		if m.Kind != model.MeetingAudio {
			id, err := h.db.PhotoIDByChecksum(m.Checksum)
			if err != nil {
				return assembledMeeting{}, err
			}
			if id == "" {
				missing = append(missing, m.ID)
				continue
			}
			photoIDs[m.ID] = id
		}
		if m.Kind == model.MeetingVideo {
			// The video's own length, not the phone's guess; 0 (left out of
			// the audio) when it cannot be read.
			it.DurationMs = 0
			if ffmpeg != "" && ffprobe != "" {
				it.Path, it.DurationMs, it.HasAudio = h.probeVideo(ctx, ffprobe, photoIDs[m.ID])
			}
		}
		items = append(items, it)
	}
	if len(missing) > 0 {
		return assembledMeeting{}, missing
	}

	// Before any meeting had items, the whole file was one stretch.
	if !hasAudioItem(meta.Items) {
		items = append(items, meeting.Item{ID: "aud-000", Kind: model.MeetingAudio, StartedAt: recordedAtOf(meta)})
	}
	audioMs := meta.DurationMs
	if ffprobe != "" {
		if ms, _, err := meeting.Probe(ctx, ffprobe, partPath); err == nil {
			audioMs = ms
		}
	}

	plan, err := meeting.BuildPlan(items, audioMs)
	if err != nil {
		return assembledMeeting{}, err
	}
	out := assembledMeeting{path: partPath, durationMs: plan.TotalMs}
	if plan.NeedsSplice() {
		spliced := strings.TrimSuffix(partPath, filepath.Ext(partPath)) + ".meeting.m4a"
		if err := meeting.Splice(ctx, ffmpeg, partPath, plan, spliced); err != nil {
			log.Printf("meeting: %v; keeping the phone's audio without the videos' sound", err)
			os.Remove(spliced)
			if plan, err = meeting.BuildPlan(withoutVideoLengths(items), audioMs); err != nil {
				return assembledMeeting{}, err
			}
			out.durationMs = plan.TotalMs
		} else {
			out.path = spliced
		}
	}

	for _, it := range items {
		out.items = append(out.items, model.MeetingItem{
			ItemID: it.ID, Kind: it.Kind, StartedAt: it.StartedAt, DurationMs: itemLength(it, meta),
			Checksum: checksumOf(meta, it.ID), PhotoID: photoIDs[it.ID], OffsetMs: plan.Offsets[it.ID],
		})
	}
	// In play order, as MeetingItems reads them back.
	sort.SliceStable(out.items, func(i, j int) bool {
		a, b := out.items[i], out.items[j]
		if a.OffsetMs != b.OffsetMs {
			return a.OffsetMs < b.OffsetMs
		}
		return a.StartedAt.Before(b.StartedAt)
	})
	return out, nil
}

// probeVideo finds a library video's file, its length and whether it has
// sound; zero values when it cannot be read.
func (h *RecordingHandler) probeVideo(ctx context.Context, ffprobe, photoID string) (path string, ms int64, sound bool) {
	p, err := h.db.GetPhoto(photoID)
	if err != nil || p == nil {
		return "", 0, false
	}
	path, err = h.store.OriginalPath(p.ID, filepath.Ext(p.Filename))
	if err != nil {
		log.Printf("meeting: video %s: %v", photoID, err)
		return "", 0, false
	}
	ms, sound, err = meeting.Probe(ctx, ffprobe, path)
	if err != nil {
		log.Printf("meeting: %v", err)
		return "", 0, false
	}
	return path, ms, sound
}

func hasAudioItem(items []meetingItemMeta) bool {
	for _, it := range items {
		if it.Kind == model.MeetingAudio {
			return true
		}
	}
	return false
}

func recordedAtOf(meta recordingUploadMeta) time.Time {
	t, _ := time.Parse(time.RFC3339, meta.RecordedAt)
	return t.UTC()
}

func withoutVideoLengths(items []meeting.Item) []meeting.Item {
	out := append([]meeting.Item(nil), items...)
	for i := range out {
		if out[i].Kind == model.MeetingVideo {
			out[i].DurationMs = 0
		}
	}
	return out
}

// itemLength is what to remember as an item's length: a video's real one
// when it was read, otherwise what the phone said.
func itemLength(it meeting.Item, meta recordingUploadMeta) int64 {
	if it.Kind == model.MeetingVideo && it.DurationMs > 0 {
		return it.DurationMs
	}
	for _, m := range meta.Items {
		if m.ID == it.ID {
			return m.DurationMs
		}
	}
	return 0
}

func checksumOf(meta recordingUploadMeta, id string) string {
	for _, m := range meta.Items {
		if m.ID == id {
			return m.Checksum
		}
	}
	return ""
}

// asMissing reports the item ids when err says the library lacks some.
func asMissing(err error) ([]string, bool) {
	var m errMeetingItemsMissing
	if errors.As(err, &m) {
		return m, true
	}
	return nil, false
}
