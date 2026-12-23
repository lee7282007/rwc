package mcp

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

// The 素材区 for AI tools: what videos and pages are made from, found by name
// and folder. Read only: AI never moves or deletes a material.
const materialsPermission = "materials.read"

// materialsRule points AI tools at the 素材区.
const materialsRule = "做视频、配图要用的素材（实拍、录屏、参考视频、图片、音频）在素材区，不在照片里：用 search_materials 找，结果给出主节点上的文件路径，在那台电脑上可以直接读取；不要改动或删除原件，要加工先复制到项目里。"

func materialToolDefs() []toolDef {
	return []toolDef{
		{
			Name: "search_materials",
			Description: "在素材区找图片、视频、音频：query 里的每个词（空格分开）都要出现在文件名或文件夹名里，不写就全列出来。可选 folder（文件夹，含子文件夹）、kind（image、video、audio）、limit（默认 50，最多 200）、offset（从第几条开始）。" +
				"每条给出 #编号、文件夹、文件名、大小、尺寸、时长和主节点上的文件路径。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"folder":{"type":"string"},"kind":{"type":"string","enum":["image","video","audio"]},"limit":{"type":"integer"},"offset":{"type":"integer"}}}`),
		},
		{
			Name:        "list_material_folders",
			Description: "列出素材区的文件夹和每个文件夹里的素材数量（不含子文件夹里的）。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		},
	}
}

func isMaterialTool(name string) bool {
	return name == "search_materials" || name == "list_material_folders"
}

var materialKindNames = map[string]string{model.MaterialImage: "图片", model.MaterialVideo: "视频", model.MaterialAudio: "音频"}

// callMaterialTool runs a 素材区 tool on owner's materials ("" for all).
func callMaterialTool(m Media, owner, name string, args map[string]any) (string, bool, error) {
	var b strings.Builder
	if name == "list_material_folders" {
		fs, err := m.Materials.Folders(owner)
		if err != nil {
			return "", false, err
		}
		if len(fs) == 0 {
			return "素材区里还没有东西。", false, nil
		}
		for _, f := range fs {
			fmt.Fprintf(&b, "%s（%d）\n", materialPlace(f.Folder), f.Count)
		}
		return strings.TrimSpace(b.String()), false, nil
	}

	limit := argInt(args, "limit", 50)
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	offset := max(argInt(args, "offset", 0), 0)
	kind := argStr(args, "kind")
	if kind != "" && materialKindNames[kind] == "" {
		return "kind 只能是 image、video 或 audio", true, nil
	}
	ms, err := m.DB.ListMaterials(database.MaterialFilter{Owner: owner, Folder: strings.Trim(argStr(args, "folder"), "/"),
		Recursive: true, Kind: kind, Query: argStr(args, "query"), Limit: limit + 1, Offset: offset})
	if err != nil {
		return "", false, err
	}
	if len(ms) == 0 {
		return "没有找到。用 list_material_folders 看有哪些文件夹。", false, nil
	}
	more := len(ms) > limit
	for _, mt := range ms[:min(len(ms), limit)] {
		fmt.Fprintf(&b, "#%d %s · %s · %s · %s", mt.ID, mt.Name, materialPlace(mt.Folder), materialKindNames[mt.Kind], sizeLabel(mt.Size))
		if mt.Width > 0 {
			fmt.Fprintf(&b, " · %d×%d", mt.Width, mt.Height)
		}
		if mt.DurationMS > 0 {
			b.WriteString(" · " + clipLength(mt.DurationMS))
		}
		if abs, err := m.Materials.Abs(mt.RelPath); err == nil {
			b.WriteString("\n    " + abs)
		}
		b.WriteByte('\n')
	}
	if more {
		fmt.Fprintf(&b, "\n（还有更多，用 offset=%d 接着看，或把条件写细一点。）", offset+limit)
	}
	return strings.TrimSpace(b.String()), false, nil
}

func materialPlace(folder string) string {
	if folder == "" {
		return "素材区根目录"
	}
	return folder
}

// clipLength is 75300 ms as 1:15.
func clipLength(ms int64) string {
	s := (ms + 500) / 1000
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}
