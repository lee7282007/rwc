package transcribe

import (
	"testing"

	"github.com/lee7282007/rwc/server/model"
)

// Trimmed from a real whisper-cli 1.9.1 -oj run on the 2026-09-28 sample.
const sampleJSON = `{"systeminfo":"x","model":{"type":"large"},"result":{"language":"zh"},"transcription":[
 {"timestamps":{"from":"00:00:00,070","to":"00:00:04,880"},"offsets":{"from":70,"to":4880},"text":"就是能溯源到文献。"},
 {"timestamps":{"from":"00:00:15,000","to":"00:00:17,000"},"offsets":{"from":15000,"to":17000},"text":" 对,就在这儿溯源就行。"}]}`

func TestParseWhisperJSON(t *testing.T) {
	segs, err := ParseWhisperJSON([]byte(sampleJSON))
	if err != nil {
		t.Fatalf("ParseWhisperJSON: %v", err)
	}
	if len(segs) != 2 || segs[0].StartMs != 70 || segs[0].EndMs != 4880 || segs[0].Text != "就是能溯源到文献。" ||
		segs[1].StartMs != 15000 {
		t.Errorf("segs = %+v", segs)
	}
}

func TestParseWhisperJSONRejectsGarbage(t *testing.T) {
	if _, err := ParseWhisperJSON([]byte("not json")); err == nil {
		t.Error("garbage parsed without error")
	}
}

func seg(start int64, text string) model.TranscriptSegment {
	return model.TranscriptSegment{StartMs: start, EndMs: start + 1000, Text: text}
}

func TestCleanDropsNonSpeechAndStockPhrases(t *testing.T) {
	in := []model.TranscriptSegment{
		seg(0, " 大家好 "), seg(1000, "[音乐]"), seg(2000, "(掌声)"), seg(3000, "【笑声】"),
		seg(4000, "字幕由Amara.org社区提供"), seg(5000, Prompt), seg(6000, ""), seg(7000, "开始开会"),
	}
	out := Clean(in)
	if len(out) != 2 || out[0].Text != "大家好" || out[1].Text != "开始开会" {
		t.Errorf("Clean = %+v", out)
	}
}

// The prompt can echo back without its trailing period too.
func TestCleanDropsPromptEchoWithoutTrailingPeriod(t *testing.T) {
	in := []model.TranscriptSegment{seg(0, "以下是普通话的句子"), seg(1000, "开始了")}
	out := Clean(in)
	if len(out) != 1 || out[0].Text != "开始了" {
		t.Errorf("Clean = %+v", out)
	}
}

// whisper stands in music with note symbols; a segment made of nothing else
// is not speech and must be dropped, but a line that also has real words stays.
func TestCleanDropsMusicNoteOnlySegments(t *testing.T) {
	in := []model.TranscriptSegment{seg(0, "♪ ♪"), seg(1000, "🎵"), seg(2000, "有人在唱歌 ♪")}
	out := Clean(in)
	if len(out) != 1 || out[0].Text != "有人在唱歌 ♪" {
		t.Errorf("Clean = %+v", out)
	}
}

// A full-width-parenthesis noise annotation must be dropped just like the
// ASCII-paren case already covered above.
func TestCleanDropsFullWidthParenNoiseLine(t *testing.T) {
	in := []model.TranscriptSegment{seg(0, "（掌声）"), seg(1000, "谢谢大家")}
	out := Clean(in)
	if len(out) != 1 || out[0].Text != "谢谢大家" {
		t.Errorf("Clean = %+v", out)
	}
}

// The repeat-collapse boundary: exactly maxRepeat (3) identical lines are
// still believable and stay as three separate segments; one more collapses.
func TestCleanKeepsExactlyThreeRepeatsButCollapsesFour(t *testing.T) {
	three := []model.TranscriptSegment{seg(0, "谢谢"), seg(1000, "谢谢"), seg(2000, "谢谢")}
	if out := Clean(three); len(out) != 3 {
		t.Errorf("3 repeats: Clean = %+v, want 3 kept", out)
	}
	four := []model.TranscriptSegment{seg(0, "谢谢"), seg(1000, "谢谢"), seg(2000, "谢谢"), seg(3000, "谢谢")}
	if out := Clean(four); len(out) != 1 {
		t.Errorf("4 repeats: Clean = %+v, want collapsed to 1", out)
	}
}

// whisper loops on silence, emitting the same line over and over.
func TestCleanCollapsesLongRepeats(t *testing.T) {
	var in []model.TranscriptSegment
	for i := int64(0); i < 5; i++ {
		in = append(in, seg(i*1000, "谢谢大家"))
	}
	in = append(in, seg(9000, "好"), seg(10000, "好"))
	out := Clean(in)
	if len(out) != 3 {
		t.Fatalf("Clean = %+v", out)
	}
	if out[0].Text != "谢谢大家" || out[0].StartMs != 0 || out[0].EndMs != 5000 {
		t.Errorf("collapsed run = %+v", out[0])
	}
	if out[1].Text != "好" || out[2].Text != "好" {
		t.Errorf("short repeats must stay: %+v", out[1:])
	}
}
