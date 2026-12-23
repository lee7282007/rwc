package meeting

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"github.com/lee7282007/rwc/server/model"
)

// Probe reads a media file's length and whether it has a sound track.
func Probe(ctx context.Context, ffprobe, path string) (durMs int64, hasAudio bool, err error) {
	out, err := exec.CommandContext(ctx, ffprobe, "-v", "error",
		"-show_entries", "format=duration:stream=codec_type", "-of", "json", path).Output()
	if err != nil {
		return 0, false, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	var info struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return 0, false, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	sec, err := strconv.ParseFloat(info.Format.Duration, 64)
	if err != nil {
		return 0, false, fmt.Errorf("ffprobe %s: no duration", path)
	}
	for _, s := range info.Streams {
		if s.CodecType == "audio" {
			hasAudio = true
		}
	}
	return int64(sec * 1000), hasAudio, nil
}

// spliceRate and spliceLayout are what every piece is brought to before they
// are joined: speech needs no more, and concat needs them all alike.
const (
	spliceRate   = 48000
	spliceLayout = "mono"
)

// SpliceArgs is the ffmpeg command line that joins plan's pieces into one AAC
// file at out: stretches of audioPath, the sound of each video, and silence
// for a video without any. Every piece is cut or padded to its planned length
// so the offsets in the plan hold in the result.
func SpliceArgs(audioPath string, plan Plan, out string) []string {
	args := []string{"-nostdin", "-y", "-v", "error", "-i", audioPath}
	var graph, labels strings.Builder
	input := 1
	for n, p := range plan.Pieces {
		label := fmt.Sprintf("[p%d]", n)
		norm := fmt.Sprintf("aresample=%d,aformat=sample_rates=%d:channel_layouts=%s,asetpts=PTS-STARTPTS",
			spliceRate, spliceRate, spliceLayout)
		length := fmt.Sprintf("apad,atrim=duration=%s", seconds(p.DurMs))
		switch {
		case p.Kind == model.MeetingAudio:
			fmt.Fprintf(&graph, "[0:a]atrim=start=%s:duration=%s,%s,%s%s;",
				seconds(p.StartMs), seconds(p.DurMs), norm, length, label)
		case p.HasAudio:
			args = append(args, "-i", p.Path)
			fmt.Fprintf(&graph, "[%d:a]%s,%s%s;", input, norm, length, label)
			input++
		default:
			fmt.Fprintf(&graph, "anullsrc=r=%d:cl=%s,atrim=duration=%s%s;",
				spliceRate, spliceLayout, seconds(p.DurMs), label)
		}
		labels.WriteString(label)
	}
	fmt.Fprintf(&graph, "%sconcat=n=%d:v=0:a=1[out]", labels.String(), len(plan.Pieces))
	return append(args, "-filter_complex", graph.String(), "-map", "[out]",
		"-c:a", "aac", "-b:a", "96k", "-movflags", "+faststart", out)
}

// Splice runs SpliceArgs. Only stderr is kept, to explain a failure.
func Splice(ctx context.Context, ffmpeg, audioPath string, plan Plan, out string) error {
	cmd := exec.CommandContext(ctx, ffmpeg, SpliceArgs(audioPath, plan, out)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 500 {
			msg = msg[:500]
		}
		return fmt.Errorf("ffmpeg splice: %w: %s", err, msg)
	}
	return nil
}

func seconds(ms int64) string { return strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64) }
