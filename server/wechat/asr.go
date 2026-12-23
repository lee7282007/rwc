package wechat

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	silk "github.com/wdvxdr1123/go-silk"

	"github.com/lee7282007/rwc/server/transcribe"
)

const (
	// voiceSampleRate is the PCM rate WeChat voice (SILK) is decoded to.
	voiceSampleRate = 16000
	// transcribeTimeout keeps one pathological file from wedging the worker.
	transcribeTimeout = 30 * time.Minute
)

// TranscribeWorker turns WeChat voice messages and videos into text with the
// node's whisper, newest first, so AI tools can find what was said. It shares
// whisper with the photo library and gives way while the library has work.
type TranscribeWorker struct {
	store   *Store
	dataDir string
	tools   transcribe.Tools
	niceBin string
	busy    func() int // the library's transcription queue length; nil when absent
	poll    time.Duration
}

func NewTranscribeWorker(store *Store, dataDir string, tools transcribe.Tools, libraryBusy func() int) *TranscribeWorker {
	return &TranscribeWorker{store: store, dataDir: dataDir, tools: tools,
		niceBin: transcribe.NiceBin(), busy: libraryBusy, poll: 5 * time.Second}
}

// RunOnce transcribes the newest file still waiting and reports how many it
// finished (0 or 1). It never runs while the media volume is unplugged.
func (w *TranscribeWorker) RunOnce(ctx context.Context) (int, error) {
	if !transcribe.Enabled() {
		return 0, nil // the 录音转写 plugin is off
	}
	if info, err := os.Stat(w.dataDir); err != nil || !info.IsDir() {
		return 0, ErrMediaVolumeUnavailable
	}
	items, err := w.store.PendingTranscripts(1)
	if err != nil || len(items) == 0 {
		return 0, err
	}
	it := items[0]
	for w.busy != nil && w.busy() > 0 {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(w.poll):
		}
	}
	src := filepath.Join(w.dataDir, "wechat-media", it.RelPath)
	if it.Kind == "voice" {
		wav, err := silkToWAV(src)
		if err != nil {
			return 1, w.store.FailTranscript(it.SHA256, err.Error())
		}
		defer os.Remove(wav)
		src = wav
	}
	jobCtx, cancel := context.WithTimeout(ctx, transcribeTimeout)
	defer cancel()
	out, err := transcribe.Transcribe(jobCtx, w.tools, w.niceBin, src)
	if ctx.Err() != nil {
		return 0, ctx.Err() // shutting down: leave it for next time
	}
	if err != nil {
		return 1, w.store.FailTranscript(it.SHA256, err.Error())
	}
	return 1, w.store.SaveTranscript(it.SHA256, out.Status, out.Segments, out.DurationMs)
}

// Run keeps transcribing while files are waiting, then checks again every
// idle interval, until ctx is cancelled.
func (w *TranscribeWorker) Run(ctx context.Context, idle time.Duration) {
	for {
		n, err := w.RunOnce(ctx)
		if err != nil && !errors.Is(err, ErrMediaVolumeUnavailable) && ctx.Err() == nil {
			log.Printf("wechat: transcription: %v", err)
		}
		if n > 0 && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(idle):
		}
	}
}

// silkToWAV decodes a WeChat voice file into a temporary 16 kHz mono WAV and
// returns its path; the caller removes it.
func silkToWAV(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	pcm, err := silk.DecodeSilkBuffToPcm(data, voiceSampleRate)
	if err != nil {
		return "", fmt.Errorf("语音解码失败: %w", err)
	}
	f, err := os.CreateTemp("", "rwc-voice-*.wav")
	if err != nil {
		return "", err
	}
	_, werr := f.Write(wavHeader(len(pcm), voiceSampleRate))
	if werr == nil {
		_, werr = f.Write(pcm)
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(f.Name())
		return "", werr
	}
	return f.Name(), nil
}

// wavHeader is the 44-byte header of a mono 16-bit PCM WAV file.
func wavHeader(dataLen, rate int) []byte {
	h := make([]byte, 44)
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+dataLen))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16) // fmt chunk size
	binary.LittleEndian.PutUint16(h[20:], 1)  // PCM
	binary.LittleEndian.PutUint16(h[22:], 1)  // mono
	binary.LittleEndian.PutUint32(h[24:], uint32(rate))
	binary.LittleEndian.PutUint32(h[28:], uint32(rate*2)) // bytes per second
	binary.LittleEndian.PutUint16(h[32:], 2)              // block align
	binary.LittleEndian.PutUint16(h[34:], 16)             // bits per sample
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(dataLen))
	return h
}
