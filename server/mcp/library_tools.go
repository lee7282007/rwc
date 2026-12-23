package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/library"
)

func libraryToolDefs() []toolDef {
	return []toolDef{
		{
			Name: "search_photos",
			Description: "在照片库里找照片和视频（按拍摄时间从新到旧），条件可组合：from/to（" + rangeArgs + "）、" +
				"place（地名关键字，如 京都、颐和园、北京）、text（图中文字或场景标签，如 发票、beach）、album（相册名）、device（设备名）、" +
				"person（照片里认出的人：名字、称呼、“我”或“未命名 #编号”；多人用逗号分隔表示同框，如 我,妈妈；需要 people.read）、" +
				"kind（photo 或 video）、limit（默认 50，最多 200）、after（翻页：传上一页末尾给出的值）。每项给出 id、时间、地点、设备和 1080 预览图路径，" +
				"可直接打开看图；有图中文字、标签、视频转写时一并列出。每项列出照片里认出的人（需要 people.read）。" +
				"时间按常用时区（桌面端设置里的时区，结果第一行写明）显示，from/to 的日期也按它算。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"from":{"type":"string"},"to":{"type":"string"},"place":{"type":"string"},"text":{"type":"string"},"album":{"type":"string"},"device":{"type":"string"},"person":{"type":"string"},"kind":{"type":"string","enum":["photo","video"]},"limit":{"type":"integer"},"after":{"type":"string"}}}`),
		},
		{
			Name: "get_photo",
			Description: "看一张照片或一个视频的全部信息：拍摄时间、设备、完整地址与坐标、所在相册、分辨率、完整的图中文字、全部场景标签（带可信度）、预览与原图路径；视频另有时长与转写。id 必填（search_photos 给出的 id）。" +
				"时间按常用时区（桌面端设置里的时区，结果第一行写明）显示。",
			InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		},
		{
			Name: "list_places",
			Description: "汇总照片是在哪些地方拍的：每个地方的张数和起止日期，张数多的在前。level 为 city（按城市，默认）或 spot（细到景点或街道）；可选 from/to（" + rangeArgs + "）、limit（默认 50）。" +
				"日期按常用时区（桌面端设置里的时区，结果第一行写明）算。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"level":{"type":"string","enum":["city","spot"]},"from":{"type":"string"},"to":{"type":"string"},"limit":{"type":"integer"}}}`),
		},
		{
			Name:        "list_albums",
			Description: "列出相册及张数：手机同步来的相册、任我存相册，并标出哪些是 AI 建的（只有这些 AI 能改）。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		},
	}
}

func libraryOrganizeToolDefs() []toolDef {
	ids := `"photo_ids":{"type":"array","items":{"type":"string"}}`
	return []toolDef{
		{
			Name:        "create_album",
			Description: "新建一个任我存相册并放入照片（App 里可见）。name 必填；photo_ids 为 search_photos 给出的 id。AI 建的相册之后可用 add_to_album / remove_from_album 修改。",
			InputSchema: json.RawMessage(`{"type":"object","required":["name"],"properties":{"name":{"type":"string"},` + ids + `}}`),
		},
		{
			Name:        "add_to_album",
			Description: "往 AI 建的相册里加照片。album 为相册 id 或名字；photo_ids 必填。手机同步的相册和用户自己建的相册不能改。",
			InputSchema: json.RawMessage(`{"type":"object","required":["album","photo_ids"],"properties":{"album":{"type":"string"},` + ids + `}}`),
		},
		{
			Name:        "remove_from_album",
			Description: "把照片移出 AI 建的相册（照片本身留在照片库里）。album 为相册 id 或名字；photo_ids 必填。",
			InputSchema: json.RawMessage(`{"type":"object","required":["album","photo_ids"],"properties":{"album":{"type":"string"},` + ids + `}}`),
		},
	}
}

func isOrganizeTool(name string) bool {
	switch name {
	case "create_album", "add_to_album", "remove_from_album":
		return true
	}
	return false
}

// argStrings reads a JSON array of strings.
func argStrings(args map[string]any, key string) []string {
	raw, _ := args[key].([]any)
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

// organizeResult turns an organize call's error into a tool reply: a
// refusal (a sentinel from server/library/organize.go) comes back as
// ordinary tool text the caller can react to, same as the read tools; any
// other error is a system fault and propagates like the read tools' errors
// do, as a JSON-RPC error rather than text.
func organizeResult(err error) (string, bool, error) {
	if library.IsRefusal(err) {
		return err.Error(), true, nil
	}
	return "", false, err
}

func callOrganizeTool(lib *library.Service, name string, args map[string]any) (string, bool, error) {
	ids := argStrings(args, "photo_ids")
	switch name {
	case "create_album":
		id, err := lib.CreateAlbum(argStr(args, "name"), ids)
		if err != nil {
			return organizeResult(err)
		}
		return fmt.Sprintf("已建相册「%s」（id %s），放入 %d 张。", argStr(args, "name"), id, len(ids)), false, nil
	case "add_to_album":
		n, err := lib.AddToAlbum(argStr(args, "album"), ids)
		if err != nil {
			return organizeResult(err)
		}
		return fmt.Sprintf("已加入 %d 张。", n), false, nil
	default:
		n, err := lib.RemoveFromAlbum(argStr(args, "album"), ids)
		if err != nil {
			return organizeResult(err)
		}
		return fmt.Sprintf("已移出 %d 张（照片仍在照片库里）。", n), false, nil
	}
}

func isLibraryTool(name string) bool {
	switch name {
	case "search_photos", "get_photo", "list_places", "list_albums":
		return true
	}
	return false
}

// peopleCtx is what the photo tools need to filter by person and name the people in a photo.
type peopleCtx struct {
	svc   People // nil when 人物识别 is not running
	owner string // the token's account
	read  bool   // the token has people.read
}

// names reports the people in each of these photos, as 人物 lines show them:
// none without the people service or people.read. A refusal (another
// account's token) also shows none: the photos are still answered.
func (pc peopleCtx) names(ids []string) (map[string][]string, error) {
	if pc.svc == nil || !pc.read || len(ids) == 0 {
		return nil, nil
	}
	names, err := pc.svc.NamesIn(pc.owner, ids)
	if err != nil && faces.IsRefusal(err) {
		return nil, nil
	}
	return names, err
}

// only turns search_photos' person argument into the photos that hold every
// person named in it (nil: no filter). Names are separated by , ， 、 or ;.
// msg != "" is the tool's answer instead (isErr).
func (pc peopleCtx) only(raw string) (only map[string]bool, msg string, err error) {
	if raw == "" {
		return nil, "", nil
	}
	if pc.svc == nil {
		return nil, "本节点没有开启人物识别", nil
	}
	if !pc.read {
		return nil, "令牌缺少 people.read，请在桌面端重新复制 MCP 配置", nil
	}
	var keys []string
	for _, q := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '，' || r == '、' || r == ';' }) {
		if q = strings.TrimSpace(q); q != "" {
			keys = append(keys, q)
		}
	}
	if len(keys) == 0 {
		return nil, "", nil
	}
	for i, q := range keys {
		key, _, msg, err := resolvePerson(pc.svc, pc.owner, q)
		if err != nil || msg != "" {
			return nil, msg, err
		}
		keys[i] = key
	}
	only, err = pc.svc.PhotosWith(pc.owner, keys)
	if err != nil {
		msg, _, err = peopleResult(err)
		return nil, msg, err
	}
	if only == nil {
		only = map[string]bool{}
	}
	return only, "", nil
}

// callLibraryTool runs a photo library tool; loc is the home zone its dates
// and times are in, and pc filters by and names the people in the photos.
func callLibraryTool(lib *library.Service, pc peopleCtx, loc *time.Location, name string, args map[string]any) (string, bool, error) {
	switch name {
	case "search_photos":
		return toolSearchPhotos(lib, pc, loc, args)
	case "get_photo":
		return toolGetPhoto(lib, pc, loc, args)
	case "list_places":
		return toolListPlaces(lib, loc, args)
	default:
		return toolListAlbums(lib)
	}
}

// libraryLocation is a file's path, or why it cannot be opened now. Available
// is checked first: when the drive is unplugged, OriginalPath's glob and a
// constructed preview path both come up empty just like a genuinely missing
// file, but the two cases need different messages.
func libraryLocation(lib *library.Service, path string) string {
	if !lib.Available() {
		return "文件暂时不可用（移动硬盘未连接）"
	}
	if path == "" {
		return "找不到文件"
	}
	return path
}

// photoKindLabel names a library item's kind (media_tools.go's kindLabel
// names transcript kinds).
func photoKindLabel(kind string) string {
	if kind == "video" {
		return "视频"
	}
	return "照片"
}

func labelIDs(h library.Hit) string {
	ids := make([]string, 0, len(h.Labels))
	for _, l := range h.Labels {
		ids = append(ids, l.ID)
	}
	return strings.Join(ids, ", ")
}

func toolSearchPhotos(lib *library.Service, pc peopleCtx, loc *time.Location, args map[string]any) (string, bool, error) {
	from, to, msg := parseRange(argStr(args, "from"), argStr(args, "to"), loc)
	if msg != "" {
		return msg, true, nil
	}
	kind := argStr(args, "kind")
	if kind != "" && kind != "photo" && kind != "video" {
		return "kind 只能是 photo 或 video。", true, nil
	}
	only, msg, err := pc.only(argStr(args, "person"))
	if err != nil || msg != "" {
		return msg, msg != "", err
	}
	page, err := lib.Search(library.Query{From: from, To: to, Place: argStr(args, "place"), Text: argStr(args, "text"),
		Album: argStr(args, "album"), Device: argStr(args, "device"), Kind: kind,
		Limit: argInt(args, "limit", library.DefaultLimit), After: argStr(args, "after"), Only: only})
	if err != nil {
		return "", false, err
	}
	if len(page.Hits) == 0 {
		return homeZoneLine(loc) + "没有找到符合条件的照片或视频。", false, nil
	}
	ids := make([]string, 0, len(page.Hits))
	for _, h := range page.Hits {
		ids = append(ids, h.ID)
	}
	names, err := pc.names(ids)
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(loc))
	for _, h := range page.Hits {
		fmt.Fprintf(&b, "[%s] %s %s", h.At.In(loc).Format("2006-01-02 15:04"), photoKindLabel(h.Kind), h.ID)
		if h.Place != "" {
			fmt.Fprintf(&b, "  %s", h.Place)
		}
		if h.Device != "" {
			fmt.Fprintf(&b, "（%s）", h.Device)
		}
		b.WriteString("\n")
		fmt.Fprintf(&b, "    预览：%s\n", libraryLocation(lib, h.Preview))
		if who := names[h.ID]; len(who) > 0 {
			fmt.Fprintf(&b, "    人物：%s\n", strings.Join(who, "、"))
		}
		if h.Text != "" || len(h.Labels) > 0 {
			b.WriteString("    ")
			if h.Text != "" {
				fmt.Fprintf(&b, "图中文字：%s   ", preview(h.Text, 100))
			}
			if len(h.Labels) > 0 {
				fmt.Fprintf(&b, "标签：%s", labelIDs(h))
			}
			b.WriteString("\n")
		}
		if h.Heard != "" {
			fmt.Fprintf(&b, "    转写：%s\n", preview(h.Heard, 100))
		}
	}
	if page.Next != "" {
		fmt.Fprintf(&b, "（还有更多，继续请传 after=%s）\n", page.Next)
	}
	return b.String(), false, nil
}

func toolGetPhoto(lib *library.Service, pc peopleCtx, loc *time.Location, args map[string]any) (string, bool, error) {
	id := argStr(args, "id")
	if id == "" {
		return "id 必填。", true, nil
	}
	d, ok, err := lib.Photo(id)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return fmt.Sprintf("找不到照片 %q。", id), true, nil
	}
	names, err := pc.names([]string{d.ID})
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(loc))
	fmt.Fprintf(&b, "%s %s\n拍摄时间：%s\n", photoKindLabel(d.Kind), d.ID, d.At.In(loc).Format("2006-01-02 15:04:05"))
	if d.Device != "" {
		fmt.Fprintf(&b, "设备：%s\n", d.Device)
	}
	switch {
	case d.Place != "" && d.Coordinates != "":
		fmt.Fprintf(&b, "地点：%s（坐标 %s）\n", d.Place, d.Coordinates)
	case d.Place != "":
		fmt.Fprintf(&b, "地点：%s\n", d.Place)
	case d.Coordinates != "":
		fmt.Fprintf(&b, "地点：坐标 %s（地名还在查询中）\n", d.Coordinates)
	}
	if len(d.Albums) > 0 {
		fmt.Fprintf(&b, "相册：%s\n", strings.Join(d.Albums, "、"))
	}
	if who := names[d.ID]; len(who) > 0 {
		fmt.Fprintf(&b, "人物：%s\n", strings.Join(who, "、"))
	}
	if d.Width > 0 {
		fmt.Fprintf(&b, "分辨率：%d×%d，大小 %.1f MB\n", d.Width, d.Height, float64(d.Size)/1e6)
	}
	fmt.Fprintf(&b, "预览：%s\n原图：%s\n", libraryLocation(lib, d.Preview), libraryLocation(lib, d.Original))
	if d.Text != "" {
		fmt.Fprintf(&b, "图中文字：\n%s\n", d.Text)
	}
	if len(d.Labels) > 0 {
		parts := make([]string, 0, len(d.Labels))
		for _, l := range d.Labels {
			parts = append(parts, fmt.Sprintf("%s（%.2f）", l.ID, l.Confidence))
		}
		fmt.Fprintf(&b, "场景标签：%s\n", strings.Join(parts, "、"))
	}
	if t := d.Transcript; t != nil {
		fmt.Fprintf(&b, "时长：%d 秒\n", t.DurationMs/1000)
		if t.Text != "" {
			fmt.Fprintf(&b, "转写：\n%s\n", t.Text)
		} else {
			fmt.Fprintf(&b, "转写：（%s）\n", statusLabel(t.Status))
		}
	} else if d.Kind == "video" {
		b.WriteString("转写：还没有（可用 request_transcript 提前排队）\n")
	}
	return b.String(), false, nil
}

func toolListPlaces(lib *library.Service, loc *time.Location, args map[string]any) (string, bool, error) {
	from, to, msg := parseRange(argStr(args, "from"), argStr(args, "to"), loc)
	if msg != "" {
		return msg, true, nil
	}
	level := argStr(args, "level")
	if level == "" {
		level = "city"
	}
	if level != "city" && level != "spot" {
		return "level 只能是 city 或 spot。", true, nil
	}
	places, err := lib.Places(level, from, to, argInt(args, "limit", library.DefaultLimit))
	if err != nil {
		return "", false, err
	}
	if len(places) == 0 {
		return homeZoneLine(loc) + "这段时间里没有带地名的照片（地名可能还在查询中）。", false, nil
	}
	var b strings.Builder
	b.WriteString(homeZoneLine(loc))
	for _, p := range places {
		first := p.First.In(loc).Format("2006-01-02")
		fmt.Fprintf(&b, "%s：%d 张，%s", p.Label, p.Count, first)
		if last := p.Last.In(loc).Format("2006-01-02"); last != first {
			fmt.Fprintf(&b, " 至 %s", last)
		}
		b.WriteString("\n")
	}
	return b.String(), false, nil
}

func toolListAlbums(lib *library.Service) (string, bool, error) {
	albums, err := lib.Albums()
	if err != nil {
		return "", false, err
	}
	if len(albums) == 0 {
		return "还没有相册。", false, nil
	}
	sort.SliceStable(albums, func(i, j int) bool { return albums[i].Phone && !albums[j].Phone })
	var b strings.Builder
	for _, a := range albums {
		kind := "任我存相册"
		switch {
		case a.Phone:
			kind = "手机相册"
		case a.ByAI:
			kind = "AI 建的相册"
		}
		fmt.Fprintf(&b, "%s（%s，%d 张，id %s）\n", a.Name, kind, a.Count, a.ID)
	}
	return b.String(), false, nil
}
