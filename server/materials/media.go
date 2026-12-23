package materials

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/disintegration/imaging"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/thumbnail"
	"github.com/lee7282007/rwc/server/transcode"
	_ "golang.org/x/image/webp" // decoded here, for computers without sips
)

const (
	thumbSize    = 640 // the long side
	thumbQuality = 82
	// thumbTimeout and playTimeout keep one odd file from holding up the rest.
	thumbTimeout = time.Minute
	playTimeout  = 2 * time.Hour
)

// Media makes what is shown of the materials: covers, their size and length,
// and copies a phone can play. The originals are only read.
type Media struct {
	Store *Store
	// FFmpeg and FFprobe are the tools' paths, "" when not installed.
	FFmpeg, FFprobe string

	mu    sync.Mutex
	plays map[string]*play // by playback copy: being made, or failed
	turn  chan struct{}    // one playback copy at a time
}

type play struct {
	percent int
	err     error // it failed, and is not tried again until the file changes
}

// NewMedia finds the tools on this computer.
func NewMedia(s *Store) *Media {
	m := &Media{Store: s, plays: map[string]*play{}, turn: make(chan struct{}, 1)}
	m.FFmpeg, _ = exec.LookPath("ffmpeg")
	m.FFprobe, _ = exec.LookPath("ffprobe")
	return m
}

func thumbPath(data string, id int64) string {
	return filepath.Join(data, CacheDirName, "thumbs", strconv.FormatInt(id, 10)+".jpg")
}

func playDir(data string) string { return filepath.Join(data, CacheDirName, "play") }

// removePlay removes a material's playback copies, except the one at keep.
func removePlay(data string, id int64, keep string) {
	entries, _ := os.ReadDir(playDir(data))
	for _, e := range entries {
		p := filepath.Join(playDir(data), e.Name())
		if strings.HasPrefix(e.Name(), strconv.FormatInt(id, 10)+"-") && p != keep {
			os.Remove(p)
		}
	}
}

// ThumbPath is where a material's cover is, once it is made.
func (m *Media) ThumbPath(id int64) string { return thumbPath(m.Store.DataDir(), id) }

// PlayPath is where a material's playback copy is, once it is made. A file
// that changes gets another one.
func (m *Media) PlayPath(mt *model.Material) string {
	ext := ".mp4"
	if mt.Kind == model.MaterialAudio {
		ext = ".m4a"
	}
	return filepath.Join(playDir(m.Store.DataDir()), fmt.Sprintf("%d-%d%s", mt.ID, mt.MtimeMS, ext))
}

// probed is what ffprobe says about a file.
type probed struct {
	width, height int
	durationMS    int64
	codec         string
	hasVideo      bool
}

func (m *Media) probe(ctx context.Context, abs, kind string) (probed, error) {
	var r probed
	out, err := exec.CommandContext(ctx, m.FFprobe, "-v", "error", "-show_entries",
		"stream=codec_type,codec_name,width,height:stream_disposition=attached_pic:stream_side_data=rotation:format=duration",
		"-of", "json", abs).Output()
	if err != nil {
		return r, fmt.Errorf("ffprobe: %w", err)
	}
	var p struct {
		Streams []struct {
			Type        string `json:"codec_type"`
			Codec       string `json:"codec_name"`
			Width       int    `json:"width"`
			Height      int    `json:"height"`
			Disposition struct {
				AttachedPic int `json:"attached_pic"`
			} `json:"disposition"`
			SideData []struct {
				Rotation float64 `json:"rotation"`
			} `json:"side_data_list"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return r, fmt.Errorf("ffprobe: %w", err)
	}
	if f, err := strconv.ParseFloat(p.Format.Duration, 64); err == nil && f > 0 {
		r.durationMS = int64(f * 1000)
	}
	for _, st := range p.Streams {
		switch {
		case st.Type == "video" && kind == model.MaterialVideo && st.Disposition.AttachedPic == 0 && !r.hasVideo:
			r.hasVideo, r.codec = true, st.Codec
			r.width, r.height = st.Width, st.Height
			for _, sd := range st.SideData { // a phone's portrait video is stored lying down
				if math.Mod(math.Abs(sd.Rotation), 180) == 90 {
					r.width, r.height = st.Height, st.Width
				}
			}
		case st.Type == "audio" && r.codec == "":
			r.codec = st.Codec
		}
	}
	return r, nil
}

// identify fills in mt's size, length and codec.
func (m *Media) identify(ctx context.Context, mt *model.Material, abs string) (probed, error) {
	if m.FFprobe == "" {
		return probed{hasVideo: mt.Kind == model.MaterialVideo}, nil
	}
	p, err := m.probe(ctx, abs, mt.Kind)
	if err == nil {
		mt.Width, mt.Height, mt.DurationMS, mt.Codec = p.width, p.height, p.durationMS, p.codec
	}
	return p, err
}

// frame writes a still of a video: at one second, or the first frame when the
// clip is shorter.
func (m *Media) frame(ctx context.Context, src, dst string) error {
	var last error
	for _, at := range []string{"1", "0"} {
		os.Remove(dst)
		out, err := exec.CommandContext(ctx, m.FFmpeg, "-nostdin", "-y", "-v", "error", "-ss", at, "-i", src,
			"-frames:v", "1", "-vf", fmt.Sprintf("scale='min(%d,iw)':'min(%d,ih)':force_original_aspect_ratio=decrease", thumbSize, thumbSize),
			"-q:v", "4", dst).CombinedOutput()
		if fi, serr := os.Stat(dst); err == nil && serr == nil && fi.Size() > 0 {
			return nil
		}
		last = fmt.Errorf("ffmpeg: %v: %s", err, tail(out))
	}
	return last
}

// tail is the end of a tool's output, where the error is.
func tail(out []byte) string {
	out = bytes.TrimSpace(out)
	if len(out) > 300 {
		out = out[len(out)-300:]
	}
	return strings.ToValidUTF8(string(out), "")
}

// still draws a picture's cover (or, by Quick Look, a video's) and reports
// the picture's full size.
func still(src, dst string) (w, h int, err error) {
	img, err := thumbnail.Load(src)
	if err != nil {
		return 0, 0, err
	}
	b := img.Bounds()
	small := imaging.Fit(img, thumbSize, thumbSize, imaging.Lanczos) // never makes it bigger
	// A see-through picture on white, not on the black a JPEG would give it.
	canvas := imaging.New(small.Bounds().Dx(), small.Bounds().Dy(), whiteBackground)
	return b.Dx(), b.Dy(), imaging.Save(imaging.Overlay(canvas, small, small.Bounds().Min, 1), dst, imaging.JPEGQuality(thumbQuality))
}

var whiteBackground = color.White

// errNotNow: the cover could not be made, but not because of the file; it
// stays pending.
var errNotNow = errors.New("not now")

// Prepare reads mt's size, length and codec, makes its cover, and records
// both. A file that cannot be shown is recorded as failed and not tried
// again until it changes; but while the drive is away nothing is recorded,
// or one unplugging would leave a whole folder without covers for good.
func (m *Media) Prepare(mt *model.Material) error {
	data, err := m.Store.ready()
	if err != nil {
		return err
	}
	abs, err := absIn(data, mt.RelPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), thumbTimeout)
	defer cancel()
	did := *mt
	did.ThumbStatus, err = m.prepare(ctx, &did, data, abs)
	if err != nil {
		if !m.Store.Available() {
			return ErrUnavailable
		}
		// The same file must still be there and readable for this to be
		// its own fault.
		if f, oerr := os.Open(abs); oerr != nil {
			return fmt.Errorf("%w: %v", errNotNow, oerr)
		} else {
			_, rerr := f.Read(make([]byte, 1))
			f.Close()
			if rerr != nil && rerr != io.EOF {
				return fmt.Errorf("%w: %v", errNotNow, rerr)
			}
		}
		did.ThumbStatus = model.ThumbFailed
	}
	if derr := m.Store.DB.SetMaterialMedia(&did); derr != nil {
		return fmt.Errorf("%w: %v", errNotNow, derr)
	}
	return err
}

func (m *Media) prepare(ctx context.Context, mt *model.Material, data, abs string) (string, error) {
	dst := thumbPath(data, mt.ID)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", fmt.Errorf("%w: %v", errNotNow, err)
	}
	tmp := strings.TrimSuffix(dst, ".jpg") + ".tmp.jpg"
	defer os.Remove(tmp)
	if mt.Kind == model.MaterialImage {
		w, h, err := still(abs, tmp)
		if err != nil {
			return "", err
		}
		mt.Width, mt.Height = w, h
		return model.ThumbReady, os.Rename(tmp, dst)
	}
	p, err := m.identify(ctx, mt, abs)
	if mt.Kind == model.MaterialAudio {
		return model.ThumbNone, err
	}
	if err == nil && !p.hasVideo {
		return model.ThumbNone, nil // only sound in a video file
	}
	if m.FFmpeg != "" {
		err = m.frame(ctx, abs, tmp)
	} else {
		_, _, err = still(abs, tmp) // Quick Look, on a Mac
	}
	if err != nil {
		return "", err
	}
	return model.ThumbReady, os.Rename(tmp, dst)
}

// Playable reports whether mt can be played (or shown) as it is.
func (m *Media) Playable(mt *model.Material) bool {
	switch mt.Ext {
	case "mp4", "m4v", "mov":
		return mt.Codec == "h264"
	case "mp3", "m4a", "aac", "wav", "flac":
		return true
	}
	return mt.Kind == model.MaterialImage
}

// PlayState is where the playback copy of a material stands.
type PlayState struct {
	Path    string // the file to play, "" while it is being made
	Percent int
}

// Play is what to play for mt: the original when it plays as it is (or when
// this computer cannot make another), else its playback copy, which the first
// call starts making. One that could not be made keeps its error.
func (m *Media) Play(mt *model.Material) (PlayState, error) {
	data, err := m.Store.ready()
	if err != nil {
		return PlayState{}, err
	}
	src, err := m.Store.File(mt)
	if err != nil {
		return PlayState{}, err
	}
	if mt.Codec == "" && mt.Kind != model.MaterialImage && mt.ThumbStatus == model.ThumbPending {
		// Just listed: look now, or an MP4 would be converted for nothing.
		ctx, cancel := context.WithTimeout(context.Background(), thumbTimeout)
		cp := *mt
		if _, err := m.identify(ctx, &cp, src); err == nil {
			mt = &cp
		}
		cancel()
	}
	if m.Playable(mt) || m.FFmpeg == "" {
		return PlayState{Path: src}, nil
	}
	dst := m.PlayPath(mt)
	if fi, err := os.Stat(dst); err == nil && fi.Size() > 0 {
		return PlayState{Path: dst}, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.plays[dst]; p != nil {
		return PlayState{Percent: p.percent}, p.err
	}
	p := &play{}
	m.plays[dst] = p
	go m.convert(*mt, data, src, dst, p)
	return PlayState{}, nil
}

func (m *Media) convert(mt model.Material, data, src, dst string, p *play) {
	m.turn <- struct{}{}
	defer func() { <-m.turn }()
	err := m.runConvert(mt, src, dst, p)
	if err == nil {
		removePlay(data, mt.ID, dst) // of the file before it changed
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil || !m.Store.Available() {
		delete(m.plays, dst) // made; or the drive went away, and the next call tries again
		return
	}
	p.err = fmt.Errorf("转换失败：%w", err)
}

func (m *Media) runConvert(mt model.Material, src, dst string, p *play) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := strings.TrimSuffix(dst, filepath.Ext(dst)) + ".tmp" + filepath.Ext(dst)
	defer os.Remove(tmp)
	args := transcode.BuildArgs(src, tmp)
	if mt.Kind == model.MaterialAudio {
		args = []string{"-nostdin", "-y", "-i", src, "-vn", "-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", tmp}
	}
	ctx, cancel := context.WithTimeout(context.Background(), playTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, m.FFmpeg, append([]string{"-v", "error", "-progress", "pipe:1", "-nostats"}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	for lines := bufio.NewScanner(stdout); lines.Scan(); {
		us, ok := strings.CutPrefix(lines.Text(), "out_time_us=")
		if n, err := strconv.ParseInt(us, 10, 64); ok && err == nil && n > 0 && mt.DurationMS > 0 {
			m.mu.Lock()
			p.percent = int(min(99, n/10/mt.DurationMS))
			m.mu.Unlock()
		}
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("%w: %s", err, tail(stderr.Bytes()))
	}
	if fi, err := os.Stat(tmp); err != nil || fi.Size() == 0 {
		return errors.New("没有输出")
	}
	return os.Rename(tmp, dst) // last: a half-made copy must never look ready
}
