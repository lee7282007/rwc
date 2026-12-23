package mcp

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/transcribe"
)

func mediaToolDefs() []toolDef {
	return []toolDef{
		{
			Name:        "list_transcripts",
			Description: "列出已转成文字的视频和录音（本机 whisper 转写）。可选 from/to 按拍摄或录音时间筛选（" + rangeArgs + "；默认最近 7 天）、kind（video 或 recording）、limit（默认 20，最多 100）。每条给出 id、时间、时长和开头几句；会议中拍了视频或照片的录音另写明含几段视频、几张照片。时间和日期按常用时区（桌面端设置里的时区，结果第一行写明）算。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"from":{"type":"string"},"to":{"type":"string"},"kind":{"type":"string","enum":["video","recording"]},"limit":{"type":"integer"}}}`),
		},
		{
			Name:        "search_transcripts",
			Description: "在视频和录音的转写文字里搜关键词。keyword 必填；可选 from/to（" + rangeArgs + "）、kind、limit（默认 20，最多 100）。返回命中的片段及其在视频里的时间点。拍摄或录音时间、from/to 按常用时区（桌面端设置里的时区，结果第一行写明）算。",
			InputSchema: json.RawMessage(`{"type":"object","required":["keyword"],"properties":{"keyword":{"type":"string"},"from":{"type":"string"},"to":{"type":"string"},"kind":{"type":"string","enum":["video","recording"]},"limit":{"type":"integer"}}}`),
		},
		{
			Name:        "get_transcript",
			Description: "取一个视频或录音的转写全文，每段前带 [分:秒] 时间戳（相对该片段自己的起点，与时区无关），并给出拍摄时间、时长和原文件路径。会议录音中途拍的视频和照片，按发生的位置插在转写里，写成〔视频 id=…〕〔照片 id=…〕，id 可用 get_photo 打开。id 必填（list/search 返回的 id）；kind 可选。每次最多返回 400 段；还有更多时用 start（默认 0，第几段开始）翻页。拍摄时间按常用时区（桌面端设置里的时区，结果第一行写明）显示。",
			InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"},"kind":{"type":"string","enum":["video","recording"]},"start":{"type":"integer"}}}`),
		},
		{
			Name:        "request_transcript",
			Description: "把一个还没转写的视频或录音排进转写队列。id 必填；kind 可选。已有结果的直接返回状态。",
			InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"},"kind":{"type":"string","enum":["video","recording"]}}}`),
		},
	}
}

// maxListLimit caps list_transcripts/search_transcripts so one call cannot
// pull an unbounded number of rows into the reply.
const maxListLimit = 100

// maxSegmentsPerCall caps how many segments get_transcript returns in one
// call; a long recording pages through with the start argument instead of
// dumping everything (and blowing the caller's context) at once.
const maxSegmentsPerCall = 400

func isMediaTool(name string) bool {
	switch name {
	case "list_transcripts", "search_transcripts", "get_transcript", "request_transcript":
		return true
	}
	return false
}

// callMediaTool runs a transcript tool; loc is the home zone its dates and
// times are in.
func callMediaTool(m Media, loc *time.Location, name string, args map[string]any) (string, bool, error) {
	if m.Transcriber == nil {
		return "本机未启用语音转写：缺少 " + strings.Join(m.Missing, "、"), true, nil
	}
	switch name {
	case "list_transcripts":
		return toolListTranscripts(m, loc, args)
	case "search_transcripts":
		return toolSearchTranscripts(m, loc, args)
	case "get_transcript":
		return toolGetTranscript(m, loc, args)
	default:
		return toolRequestTranscript(m, args)
	}
}

func toolListTranscripts(m Media, loc *time.Location, args map[string]any) (string, bool, error) {
	f, msg := mediaFilter(args, 7, loc)
	if msg != "" {
		return msg, true, nil
	}
	entries, err := m.DB.ListTranscriptEntries(f)
	if err != nil {
		return "", false, err
	}
	if len(entries) == 0 {
		return homeZoneLine(loc) + fmt.Sprintf("这段时间没有转写结果（转写队列里还有 %d 条待处理）。", m.Transcriber.QueueLen()), false, nil
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(loc))
	for _, e := range entries {
		b.WriteString(entryHeader(e, loc))
		if e.Kind == model.TranscriptRecording {
			if items, err := m.DB.MeetingItems(e.MediaID); err == nil {
				if s := meetingSummary(items); s != "" {
					b.WriteString("  " + s)
				}
			}
		}
		if e.Status == model.TranscriptDone {
			b.WriteString("\n  " + preview(e.Text, 80))
		}
		b.WriteString("\n")
	}
	return b.String(), false, nil
}

func toolSearchTranscripts(m Media, loc *time.Location, args map[string]any) (string, bool, error) {
	kw := argStr(args, "keyword")
	if kw == "" {
		return "keyword 必填", true, nil
	}
	f, msg := mediaFilter(args, 0, loc)
	if msg != "" {
		return msg, true, nil
	}
	f.Keyword = kw
	entries, err := m.DB.ListTranscriptEntries(f)
	if err != nil {
		return "", false, err
	}
	if len(entries) == 0 {
		return homeZoneLine(loc) + fmt.Sprintf("没有找到包含「%s」的转写。", kw), false, nil
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(loc))
	for _, e := range entries {
		b.WriteString(entryHeader(e, loc) + "\n")
		shown := 0
		for _, s := range e.Segments {
			if strings.Contains(s.Text, kw) {
				b.WriteString("  " + timedLine(s) + "\n")
				if shown++; shown == 3 {
					break
				}
			}
		}
		if shown == 0 {
			// The match spans a segment boundary: no single segment contains
			// the keyword, even though the DB matched the full text.
			b.WriteString("  " + preview(e.Text, 80) + "\n")
		}
	}
	return b.String(), false, nil
}

func toolGetTranscript(m Media, loc *time.Location, args map[string]any) (string, bool, error) {
	id := argStr(args, "id")
	if id == "" {
		return "id 必填", true, nil
	}
	info, ok := lookupMedia(m, id, argStr(args, "kind"))
	if !ok {
		return fmt.Sprintf("找不到 id=%s 的视频或录音", id), true, nil
	}
	t, err := m.DB.GetTranscript(info.kind, id)
	if err != nil {
		return "", false, err
	}
	if t == nil {
		return fmt.Sprintf("id=%s 还没有转写结果，可以用 request_transcript 排队。", id), true, nil
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(loc))
	meta := fmt.Sprintf("%s「%s」 %s  时长 %s  状态：%s", kindLabel(info.kind), info.name,
		info.at.In(loc).Format("2006-01-02 15:04"), clock(t.DurationMs), statusLabel(t.Status))
	if t.Model != "" {
		meta += "  模型：" + t.Model
	}
	var captured []model.MeetingItem
	if info.kind == model.TranscriptRecording {
		items, err := m.DB.MeetingItems(id)
		if err != nil {
			return "", false, err
		}
		captured = visualItems(items)
		if s := meetingSummary(items); s != "" {
			meta += "  " + s
		}
	}
	fmt.Fprintf(&b, "%s\n文件：%s\n", meta, info.path)
	if t.Status == model.TranscriptFailed {
		b.WriteString("失败原因：" + t.Error + "\n")
	}
	start := argInt(args, "start", 0)
	if len(t.Segments) > 0 && (start < 0 || start >= len(t.Segments)) {
		return fmt.Sprintf("start 超出范围（共 %d 段）", len(t.Segments)), true, nil
	}
	end := start + maxSegmentsPerCall
	if end > len(t.Segments) {
		end = len(t.Segments)
	}
	// Videos and photos go in among the segments where they happened. A page
	// shows those from its first segment up to the next page's first; the
	// first page also those before any speech, the last those after it.
	lo, hi := int64(math.MinInt64), int64(math.MaxInt64)
	if start > 0 {
		lo = t.Segments[start].StartMs
	}
	if end < len(t.Segments) {
		hi = t.Segments[end].StartMs
	}
	k := 0
	markersBefore := func(limit int64) {
		for ; k < len(captured) && captured[k].OffsetMs < limit; k++ {
			if captured[k].OffsetMs >= lo {
				b.WriteString(itemMarker(captured[k]) + "\n")
			}
		}
	}
	for _, s := range t.Segments[start:end] {
		markersBefore(s.StartMs)
		b.WriteString(timedLine(s) + "\n")
	}
	markersBefore(hi)
	if end < len(t.Segments) {
		fmt.Fprintf(&b, "（还有 %d 段，用 start=%d 继续）\n", len(t.Segments)-end, end)
	}
	return b.String(), false, nil
}

func toolRequestTranscript(m Media, args map[string]any) (string, bool, error) {
	id := argStr(args, "id")
	if id == "" {
		return "id 必填", true, nil
	}
	info, ok := lookupMedia(m, id, argStr(args, "kind"))
	if !ok {
		return fmt.Sprintf("找不到 id=%s 的视频或录音", id), true, nil
	}
	t, err := m.DB.GetTranscript(info.kind, id)
	if err != nil {
		return "", false, err
	}
	if t != nil && t.Status != model.TranscriptFailed {
		return fmt.Sprintf("id=%s 已有转写，状态：%s，用 get_transcript 查看。", id, statusLabel(t.Status)), false, nil
	}
	if !transcribe.Enabled() {
		return "录音转写插件已关闭：到桌面端「设置 › 插件」里打开后才能转写。", true, nil
	}
	if !m.Transcriber.Enqueue(transcribe.Job{Kind: info.kind, ID: id}) {
		return "转写队列已满，请稍后再试。", true, nil
	}
	return fmt.Sprintf("已排队，前面还有 %d 条。", m.Transcriber.QueueLen()-1), false, nil
}

type mediaInfo struct {
	kind, name, path string
	at               time.Time
}

// lookupMedia finds a video (photo row with a video/* type) or a recording.
func lookupMedia(m Media, id, kind string) (mediaInfo, bool) {
	if kind == "" || kind == model.TranscriptVideo {
		if p, err := m.DB.GetPhoto(id); err == nil && p != nil && strings.HasPrefix(p.MimeType, "video/") {
			at := p.CreatedAt
			if p.TakenAt != nil {
				at = *p.TakenAt
			}
			path, err := m.Store.OriginalPath(p.ID, filepath.Ext(p.Filename))
			if err != nil {
				path = "（未找到原文件）"
			}
			return mediaInfo{kind: model.TranscriptVideo, name: p.Filename, path: path, at: at}, true
		}
	}
	if kind == "" || kind == model.TranscriptRecording {
		if r, err := m.DB.GetRecording(id); err == nil && r != nil {
			return mediaInfo{kind: model.TranscriptRecording, name: r.Title,
				path: m.Store.RecordingPath(r.RelPath), at: r.RecordedAt}, true
		}
	}
	return mediaInfo{}, false
}

// mediaFilter reads from/to/kind/limit, from/to through parseRange in loc.
// With both from and to empty and defaultDays > 0 the window is the last
// defaultDays days. TranscriptFilter.To is exclusive, so the filter ends one
// second after parseRange's inclusive "to": a date-only "to" includes that
// whole day, an RFC 3339 "to" its own second.
func mediaFilter(args map[string]any, defaultDays int, loc *time.Location) (database.TranscriptFilter, string) {
	f := database.TranscriptFilter{Kind: argStr(args, "kind"), Limit: argInt(args, "limit", 20)}
	if f.Limit > maxListLimit {
		f.Limit = maxListLimit
	}
	if f.Kind != "" && f.Kind != model.TranscriptVideo && f.Kind != model.TranscriptRecording {
		return f, "kind 只能是 video 或 recording"
	}
	from, to, msg := parseRange(argStr(args, "from"), argStr(args, "to"), loc)
	if msg != "" {
		return f, msg
	}
	if !to.IsZero() {
		to = to.Add(time.Second)
	}
	if from.IsZero() && to.IsZero() && defaultDays > 0 {
		from = time.Now().AddDate(0, 0, -defaultDays)
	}
	f.From, f.To = from, to
	return f, ""
}

func entryHeader(e model.TranscriptEntry, loc *time.Location) string {
	return fmt.Sprintf("%s id=%s 「%s」 %s  时长 %s  %s", kindLabel(e.Kind), e.MediaID, e.Name,
		e.MediaTime.In(loc).Format("2006-01-02 15:04"), clock(e.DurationMs), statusLabel(e.Status))
}

func timedLine(s model.TranscriptSegment) string { return "[" + clock(s.StartMs) + "] " + s.Text }

// visualItems are a meeting's videos and photos, in play order.
func visualItems(items []model.MeetingItem) []model.MeetingItem {
	var out []model.MeetingItem
	for _, it := range items {
		if it.Kind == model.MeetingVideo || it.Kind == model.MeetingPhoto {
			out = append(out, it)
		}
	}
	return out
}

// meetingSummary is "含视频 2 段、照片 5 张"; "" for a plain recording.
func meetingSummary(items []model.MeetingItem) string {
	var videos, photos int
	for _, it := range items {
		switch it.Kind {
		case model.MeetingVideo:
			videos++
		case model.MeetingPhoto:
			photos++
		}
	}
	var parts []string
	if videos > 0 {
		parts = append(parts, fmt.Sprintf("视频 %d 段", videos))
	}
	if photos > 0 {
		parts = append(parts, fmt.Sprintf("照片 %d 张", photos))
	}
	if len(parts) == 0 {
		return ""
	}
	return "含" + strings.Join(parts, "、")
}

// itemMarker is a video's or photo's line in a meeting's transcript.
func itemMarker(it model.MeetingItem) string {
	if it.Kind == model.MeetingVideo {
		return fmt.Sprintf("[%s] 〔视频 id=%s 时长 %s〕", clock(it.OffsetMs), it.PhotoID, clock(it.DurationMs))
	}
	return fmt.Sprintf("[%s] 〔照片 id=%s〕", clock(it.OffsetMs), it.PhotoID)
}

// clock formats milliseconds as mm:ss, or h:mm:ss past an hour.
func clock(ms int64) string {
	sec := ms / 1000
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec%3600/60, sec%60)
	}
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}

func preview(text string, n int) string {
	r := []rune(strings.ReplaceAll(text, "\n", " "))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

func kindLabel(kind string) string {
	if kind == model.TranscriptRecording {
		return "录音"
	}
	return "视频"
}

func statusLabel(status string) string {
	switch status {
	case model.TranscriptDone:
		return "已转写"
	case model.TranscriptNoAudio:
		return "无音轨"
	case model.TranscriptNoSpeech:
		return "无语音"
	case model.TranscriptFailed:
		return "转写失败"
	}
	return status
}
