package transcribe

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/lee7282007/rwc/server/model"
)

type whisperJSON struct {
	Transcription []struct {
		Offsets struct {
			From int64 `json:"from"`
			To   int64 `json:"to"`
		} `json:"offsets"`
		Text string `json:"text"`
	} `json:"transcription"`
}

// ParseWhisperJSON reads the segments of a `whisper-cli -oj` output file.
func ParseWhisperJSON(raw []byte) ([]model.TranscriptSegment, error) {
	var doc whisperJSON
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("whisper json: %w", err)
	}
	segs := make([]model.TranscriptSegment, 0, len(doc.Transcription))
	for _, s := range doc.Transcription {
		segs = append(segs, model.TranscriptSegment{
			StartMs: s.Offsets.From, EndMs: s.Offsets.To, Text: strings.TrimSpace(s.Text),
		})
	}
	return segs, nil
}

// maxRepeat is how many identical consecutive lines are believable; past it,
// whisper is looping on silence and the run collapses to one line.
const maxRepeat = 3

// noiseLine is a whole segment in brackets: whisper's labels for music,
// applause and laughter, not speech.
var noiseLine = regexp.MustCompile(`^[\[\(（【].*[\]\)）】]$`)

// musicOnlyLine is a segment made only of music-note symbols and whitespace —
// whisper's stand-in for background music, not a transcribed word.
var musicOnlyLine = regexp.MustCompile(`^[\s♪♫🎵]+$`)

// stockPhrases are credits whisper learned from subtitled video and emits over
// silence; they never come from the recording. The prompt can echo back too,
// with or without its trailing 。.
var stockPhrases = []string{"字幕由", "字幕by", "Amara.org", "明镜与点点", "请不吝点赞", "订阅我的频道",
	Prompt, strings.TrimSuffix(Prompt, "。")}

// Clean drops non-speech segments and collapses runaway repeats.
func Clean(segs []model.TranscriptSegment) []model.TranscriptSegment {
	var kept []model.TranscriptSegment
	for _, s := range segs {
		s.Text = strings.TrimSpace(s.Text)
		if s.Text == "" || noiseLine.MatchString(s.Text) || isStock(s.Text) || musicOnlyLine.MatchString(s.Text) {
			continue
		}
		kept = append(kept, s)
	}
	var out []model.TranscriptSegment
	for i := 0; i < len(kept); {
		j := i
		for j+1 < len(kept) && kept[j+1].Text == kept[i].Text {
			j++
		}
		if j-i+1 > maxRepeat {
			s := kept[i]
			s.EndMs = kept[j].EndMs
			out = append(out, s)
		} else {
			out = append(out, kept[i:j+1]...)
		}
		i = j + 1
	}
	return out
}

func isStock(text string) bool {
	for _, p := range stockPhrases {
		if strings.Contains(text, p) {
			return true
		}
	}
	return false
}
