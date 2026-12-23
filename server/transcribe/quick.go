package transcribe

import (
	"context"
	"errors"
	"strings"
	"unicode"
)

// ErrOff is a transcription asked for while the 录音转写 plugin is off.
var ErrOff = errors.New("录音转写已关闭")

// Quick turns a short clip someone is waiting on into text: voice input in a
// conversation. It does not wait for the node-wide slot, where a long video
// may hold it for minutes; a few seconds of speech next to it costs little.
// The text is empty when nothing was said.
func Quick(ctx context.Context, t Tools, src string) (string, error) {
	if !Enabled() {
		return "", ErrOff
	}
	out, err := run(ctx, t, "", src)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, s := range out.Segments {
		text := strings.TrimSpace(s.Text)
		if text == "" {
			continue
		}
		if b.Len() > 0 && wordy(lastRune(b.String())) && wordy([]rune(text)[0]) {
			b.WriteByte(' ')
		}
		b.WriteString(text)
	}
	return fullWidth(b.String()), nil
}

// halfToFull are the marks whisper writes half-width after Chinese.
var halfToFull = map[rune]rune{',': '，', '?': '？', '!': '！', ':': '：', ';': '；'}

// fullWidth writes a half-width mark that follows Chinese full-width, as a
// person typing Chinese would.
func fullWidth(s string) string {
	r := []rune(s)
	for i := 1; i < len(r); i++ {
		if f, ok := halfToFull[r[i]]; ok && unicode.Is(unicode.Han, r[i-1]) {
			r[i] = f
		}
	}
	return string(r)
}

// wordy is a letter or digit of a script that puts spaces between words.
func wordy(r rune) bool {
	return r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

func lastRune(s string) rune {
	r := []rune(s)
	return r[len(r)-1]
}
