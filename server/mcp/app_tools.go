package mcp

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lee7282007/rwc/server/apps"
	"github.com/lee7282007/rwc/server/database"
)

// 应用 for AI tools: Claude Code or Codex on the owner's computers write the
// small web apps that take tabs in the phone app, and put them in the tab
// bar. apps.read lists and reads apps (and the SDK), apps.write writes them
// and sets the tabs. AI tools write only the owner's own apps (local.*).
const (
	appsReadPermission  = "apps.read"
	appsWritePermission = "apps.write"
)

func appReadToolDefs() []toolDef {
	return []toolDef{
		{
			Name:        "app_sdk",
			Description: "写任我存手机应用（tab 页）前先调用：返回应用包格式、window.rwc 桥的全部方法、手机上的限制（不能联网、不能用 CDN）和一个最小示例。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		},
		{
			Name:        "list_apps",
			Description: "列出手机上装的应用（id、名字、正在用的版本、等用户同意的新版本、是否停用）和当前的 tab 布局。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		},
		{
			Name:        "get_app",
			Description: "看一个应用：id 必填。不带 path 时给出 manifest、文件列表、最近的版本和最近的调用错误（排错用）；带 path 时返回这个文件的内容。rev 可选，默认手机正在用的版本（还没有就用最新版）。",
			InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"},"rev":{"type":"integer"},"path":{"type":"string"}}}`),
		},
		{
			Name:        "get_app_data",
			Description: "看一个应用用 rwc.storage 存的数据（只读，排错用）：id 必填，prefix 可选，只看这个前缀的键。",
			InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"},"prefix":{"type":"string"}}}`),
		},
	}
}

func appWriteToolDefs() []toolDef {
	return []toolDef{
		{
			Name: "write_app",
			Description: "新建或修改一个手机应用，存成新的一版；手机下次打开这个 tab 就用新版。先调用 app_sdk 看格式。" +
				"id 必填，必须以 local. 开头（例如 local.vocab）。manifest：新建时必填，修改时可省略（沿用上一版），写了就整个替换。" +
				"files：新增或修改的文件，[{path, content}]，content 是文本；图片等二进制文件加 encoding:\"base64\"。没写到的文件沿用上一版。delete：要删掉的文件路径。" +
				"新版要了用户还没同意的权限时不会马上生效，要等用户在手机上点同意，在此之前手机继续用旧版。新应用写好后用 set_tabs 放进 tab 栏。" + agentArg,
			InputSchema: json.RawMessage(`{"type":"object","required":["id","agent"],"properties":{` +
				`"id":{"type":"string"},` +
				`"manifest":{"type":"object"},` +
				`"files":{"type":"array","items":{"type":"object","required":["path","content"],"properties":{"path":{"type":"string"},"content":{"type":"string"},"encoding":{"type":"string","enum":["text","base64"]}}}},` +
				`"delete":{"type":"array","items":{"type":"string"}},` +
				`"agent":{"type":"string"}}}`),
		},
		{
			Name: "set_tabs",
			Description: "设置手机底部的 tab 栏（不含固定在最后的「我的」）。tabs 必填，按顺序写，最多 4 个：内置的 builtin:work（工作）、builtin:photos（图片）、builtin:audio（音频）、builtin:docs（文档），应用写成 app:<id>。" +
				"换掉内置 tab 前先跟用户确认。" + agentArg,
			InputSchema: json.RawMessage(`{"type":"object","required":["tabs","agent"],"properties":{"tabs":{"type":"array","items":{"type":"string"}},"agent":{"type":"string"}}}`),
		},
	}
}

func isAppReadTool(name string) bool {
	switch name {
	case "app_sdk", "list_apps", "get_app", "get_app_data":
		return true
	}
	return false
}

func isAppWriteTool(name string) bool { return name == "write_app" || name == "set_tabs" }

// callAppTool runs an app tool on owner's apps.
func callAppTool(db *database.DB, owner string, loc *time.Location, name string, args map[string]any) (string, bool, error) {
	switch name {
	case "app_sdk":
		return appSDK, false, nil
	case "list_apps":
		return toolListApps(db, owner)
	case "get_app":
		return toolGetApp(db, owner, loc, args)
	case "get_app_data":
		return toolGetAppData(db, owner, args)
	}
	agent, msg := memoArgText(args, "agent")
	if msg != "" {
		return msg, true, nil
	}
	switch name {
	case "write_app":
		return toolWriteApp(db, owner, agent, args)
	case "set_tabs":
		return toolSetTabs(db, owner, args)
	}
	return "unknown tool: " + name, true, nil
}

func appProblemText(err error) (string, bool, error) {
	var p *database.AppProblem
	if errors.As(err, &p) {
		return p.Msg, true, nil
	}
	if errors.Is(err, database.ErrAppNotFound) {
		return "没有这个应用（用 list_apps 看装了哪些）", true, nil
	}
	return "", false, err
}

func tabsText(tabs []string) string {
	return strings.Join(append(append([]string{}, tabs...), "（我的）"), " | ")
}

func toolListApps(db *database.DB, owner string) (string, bool, error) {
	list, err := db.ListApps(owner)
	if err != nil {
		return "", false, err
	}
	tabs, err := db.TabLayout(owner)
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "tab 栏：%s\n", tabsText(tabs))
	if len(list) == 0 {
		b.WriteString("还没有装应用。用 app_sdk 看怎么写，write_app 写，set_tabs 放进 tab 栏。")
		return b.String(), false, nil
	}
	b.WriteString("应用：\n")
	for _, a := range list {
		name := "（还没有可用版本）"
		if a.Manifest != nil {
			name = fmt.Sprintf("%s %s，第 %d 版", a.Manifest.Name, a.Manifest.Version, a.Rev)
		}
		fmt.Fprintf(&b, "- %s：%s", a.ID, name)
		if !a.Enabled {
			b.WriteString("，已停用")
		}
		if a.Pending != nil {
			fmt.Fprintf(&b, "；第 %d 版等用户同意：%s", a.Pending.Rev, describeNeeds(a.Pending.Needs))
		} else if a.LatestRev > a.Rev {
			fmt.Fprintf(&b, "；用户回滚过，最新是第 %d 版", a.LatestRev)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n"), false, nil
}

func describeNeeds(needs []string) string {
	out := make([]string, 0, len(needs))
	for _, n := range needs {
		out = append(out, apps.Describe(n))
	}
	return strings.Join(out, "、")
}

func toolGetApp(db *database.DB, owner string, loc *time.Location, args map[string]any) (string, bool, error) {
	id := argStr(args, "id")
	a, err := db.GetApp(owner, id)
	if err != nil {
		return appProblemText(err)
	}
	rev := argInt(args, "rev", 0)
	if rev <= 0 {
		rev = a.Rev
		if rev == 0 {
			rev = a.LatestRev
		}
	}
	v, err := db.GetAppVersion(owner, id, rev)
	if err != nil {
		return appProblemText(err)
	}
	if p := argStr(args, "path"); p != "" {
		data, f, err := db.AppFileData(owner, id, rev, p)
		if err != nil {
			return fmt.Sprintf("第 %d 版里没有 %s", rev, p), true, nil
		}
		if !apps.IsText(p) || !utf8.Valid(data) {
			return fmt.Sprintf("%s 是二进制文件（%d 字节，sha256 %s）", p, f.Size, f.SHA256), false, nil
		}
		return string(data), false, nil
	}
	var b strings.Builder
	m, _ := json.MarshalIndent(v.Manifest, "", "  ")
	fmt.Fprintf(&b, "%s 第 %d 版（手机在用第 %d 版，最新第 %d 版）\nmanifest.json:\n%s\n文件：\n", id, rev, a.Rev, a.LatestRev, m)
	for _, f := range v.Files {
		fmt.Fprintf(&b, "- %s（%d 字节）\n", f.Path, f.Size)
	}
	if a.Pending != nil {
		fmt.Fprintf(&b, "第 %d 版等用户在手机上同意：%s\n", a.Pending.Rev, describeNeeds(a.Pending.Needs))
	}
	versions, err := db.ListAppVersions(owner, id, 10)
	if err != nil {
		return "", false, err
	}
	b.WriteString("最近的版本：\n")
	for _, ver := range versions {
		fmt.Fprintf(&b, "- 第 %d 版 %s，%s，%s\n", ver.Rev, ver.Manifest.Version, ver.CreatedBy, ver.CreatedAt.In(loc).Format("2006-01-02 15:04"))
	}
	errs, err := db.RecentAppErrors(owner, id, 20)
	if err != nil {
		return "", false, err
	}
	if len(errs) > 0 {
		b.WriteString("最近的调用错误（新的在前）：\n")
		for _, e := range errs {
			fmt.Fprintf(&b, "- %s %s %s：%s\n", e.At.In(loc).Format("01-02 15:04"), e.Method, e.Code, e.Message)
		}
	}
	return strings.TrimRight(b.String(), "\n"), false, nil
}

func toolGetAppData(db *database.DB, owner string, args map[string]any) (string, bool, error) {
	id := argStr(args, "id")
	if _, err := db.GetApp(owner, id); err != nil {
		return appProblemText(err)
	}
	items, err := db.AppKVList(owner, id, argStr(args, "prefix"), 200, true)
	if err != nil {
		return "", false, err
	}
	if len(items) == 0 {
		return "没有存数据", false, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d 个键：\n", len(items))
	for _, kv := range items {
		v := string(kv.Value)
		if r := []rune(v); len(r) > 500 {
			v = string(r[:500]) + fmt.Sprintf("…（共 %d 字节）", len(kv.Value))
		}
		fmt.Fprintf(&b, "- %s = %s\n", kv.Key, v)
	}
	return strings.TrimRight(b.String(), "\n"), false, nil
}

func toolWriteApp(db *database.DB, owner, agent string, args map[string]any) (string, bool, error) {
	id := argStr(args, "id")
	if !strings.HasPrefix(id, apps.LocalPrefix) || !apps.ValidID(id) {
		return "id 必须以 local. 开头，只用小写字母、数字、点和连字符，例如 local.vocab（别处装来的应用不能直接改，换个 local. 的 id 复制一份再改）", true, nil
	}
	w := database.AppWrite{CreatedBy: agent, Files: map[string][]byte{}, Source: "local"}
	if raw, ok := args["manifest"]; ok && raw != nil {
		b, _ := json.Marshal(raw)
		if err := json.Unmarshal(b, &w.Manifest); err != nil {
			return "manifest 格式不对：" + err.Error(), true, nil
		}
		if w.Manifest.ID == "" {
			w.Manifest.ID = id
		}
		if w.Manifest.ID != id {
			return fmt.Sprintf("manifest 里的 id（%s）和 id 参数（%s）不一致", w.Manifest.ID, id), true, nil
		}
	} else {
		a, err := db.GetApp(owner, id)
		if errors.Is(err, database.ErrAppNotFound) {
			return "新应用要写 manifest（格式见 app_sdk）", true, nil
		}
		if err != nil {
			return "", false, err
		}
		v, err := db.GetAppVersion(owner, id, a.LatestRev)
		if err != nil {
			return "", false, err
		}
		w.Manifest = v.Manifest
	}
	files, _ := args["files"].([]any)
	for i, f := range files {
		fm, _ := f.(map[string]any)
		p, _ := fm["path"].(string)
		content, ok := fm["content"].(string)
		if p == "" || !ok {
			return fmt.Sprintf("files 第 %d 项要有 path 和 content", i+1), true, nil
		}
		data := []byte(content)
		if enc, _ := fm["encoding"].(string); enc == "base64" {
			d, err := base64.StdEncoding.DecodeString(content)
			if err != nil {
				return fmt.Sprintf("%s 的 base64 内容不对", p), true, nil
			}
			data = d
		}
		w.Files[strings.TrimPrefix(p, "/")] = data
	}
	for _, d := range argStrings(args, "delete") {
		w.Delete = append(w.Delete, d)
	}
	a, v, err := db.WriteAppVersion(owner, w)
	if err != nil {
		return appProblemText(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "已存为 %s 第 %d 版（%s %s，%d 个文件）。", id, v.Rev, v.Manifest.Name, v.Manifest.Version, len(v.Files))
	if a.Rev == v.Rev {
		b.WriteString("手机下次打开这个 tab 就用新版。")
	} else if a.Pending != nil {
		fmt.Fprintf(&b, "这一版要用户在手机上同意：%s。同意之前手机继续用", describeNeeds(a.Pending.Needs))
		if a.Rev > 0 {
			fmt.Fprintf(&b, "第 %d 版。", a.Rev)
		} else {
			b.WriteString("不了这个应用。")
		}
	}
	tabs, err := db.TabLayout(owner)
	if err != nil {
		return "", false, err
	}
	inTabs := false
	for _, t := range tabs {
		inTabs = inTabs || t == "app:"+id
	}
	if !inTabs {
		fmt.Fprintf(&b, "\n它还不在 tab 栏里（现在是 %s），用 set_tabs 加进去。", tabsText(tabs))
	}
	return b.String(), false, nil
}

func toolSetTabs(db *database.DB, owner string, args map[string]any) (string, bool, error) {
	raw, _ := args["tabs"].([]any)
	tabs := make([]string, 0, len(raw))
	for _, t := range raw {
		s, _ := t.(string)
		tabs = append(tabs, s)
	}
	tabs, msg := apps.CheckTabs(tabs, func(id string) bool {
		a, err := db.GetApp(owner, id)
		return err == nil && a.Enabled
	})
	if msg != "" {
		return msg, true, nil
	}
	if err := db.SetTabLayout(owner, tabs); err != nil {
		return "", false, err
	}
	return "tab 栏已设为：" + tabsText(tabs) + "。手机回到前台时会换上。", false, nil
}

// appSDK is what an AI tool reads before writing an app. Keep it in step
// with the phone's bridge (app/lib/apps/app_bridge.dart).
var appSDK = `# 任我存手机应用（api ` + fmt.Sprint(apps.API) + `）

应用是一个占据手机底部某个 tab 的网页：manifest.json + 静态文件，存在用户自己的节点上，手机下载后在本机的 WebView 里运行。

## 包格式
manifest.json（write_app 的 manifest 参数，不用再作为文件写）：
{"id":"local.vocab","name":"背单词","version":"1.0.0","api":1,"kind":"web","entry":"index.html",
 "icon":"icon.svg","description":"一句话","author":"…","permissions":[],"network":[]}
- id 以 local. 开头；name 最多 20 字；icon 可选（包里的 svg/png）。
- permissions 可用：` + strings.Join(sortedPermissionList(), "、") + `。应用自己的数据（rwc.storage）不需要权限。
- network：要访问的外部网址，只写到域名（https://api.example.com）。默认空，也尽量保持空——每个网址都要用户单独同意。
- 文件最多 ` + fmt.Sprint(apps.MaxFiles) + ` 个，单个 ≤ ` + fmt.Sprint(apps.MaxFileSize>>20) + ` MB，总共 ≤ ` + fmt.Sprint(apps.MaxBundleSize>>20) + ` MB。

## 手机上的限制
- 页面有严格的 CSP：不能加载任何外部脚本、样式、字体、图片（不能用 CDN），所有代码和资源都放进包里；fetch 只能访问包内文件和 network 里的网址；不能用 iframe。
- 页面占满分给它的区域，不用处理刘海和底部 tab 栏。按手机竖屏设计，字号 ≥ 15px，按钮高 ≥ 44px。
- 数据存 rwc.storage（存在用户节点上，换手机还在）；不要用 localStorage 存重要数据（清缓存就没了）。
- 界面用中文。颜色跟随 rwc.theme，让应用看起来像任我存的一部分。

## window.rwc
所有方法返回 Promise；失败时 reject 一个 Error，带 code（bad_request、permission_denied、not_found、too_large、data_full、unknown_method、disabled、offline、internal）。
await rwc.ready                  // 桥就绪后再调用其他方法
rwc.app                          // {id, name, version, rev}
rwc.theme                        // {dark, colors:{bg, surface, text, textDim, accent, line}}，CSS 变量 --pb-bg 等也已设好
await rwc.storage.get(key)       // → 存过的 JSON 值，没有就是 null
await rwc.storage.set(key, value)// value 任意 JSON，≤ ` + fmt.Sprint(apps.MaxValueSize>>10) + ` KB；key ≤ ` + fmt.Sprint(apps.MaxKeyLen) + ` 字
await rwc.storage.remove(key)
await rwc.storage.list(prefix)   // → [{key, updatedAt}]，按 key 排序
await rwc.memo.list({status})    // 要 memo.read；status: open（默认）| done | all → [{id, text, status, assignee, claimedBy, updatedAt}]
await rwc.memo.add(text)         // 要 memo.write；→ 新建的那条
rwc.ui.toast(text)
rwc.ui.haptic('light' | 'success' | 'error')

## 建议
- 数据量大时按前缀分键（例如 progress/2026-11-09、words/apple），别把所有东西塞进一个键。
- 写完用 get_app 看「最近的调用错误」排错；用 get_app_data 看存了什么。
- 新应用写好后用 set_tabs 放进 tab 栏；换掉内置 tab 前先问用户。

## 最小示例（index.html）
<!doctype html><html lang="zh"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<style>body{margin:0;padding:20px;background:var(--pb-bg);color:var(--pb-text);font:16px -apple-system,sans-serif}
button{height:48px;padding:0 20px;border:0;border-radius:12px;background:var(--pb-accent);color:#fff;font-size:16px}</style>
</head><body><h1>计数器</h1><p id="n">…</p><button id="b">+1</button>
<script>
(async () => {
  await rwc.ready;
  let n = (await rwc.storage.get('count')) ?? 0;
  const show = () => document.getElementById('n').textContent = n;
  show();
  document.getElementById('b').onclick = async () => { n++; show(); await rwc.storage.set('count', n); };
})();
</script></body></html>
`

func sortedPermissionList() []string {
	out := make([]string, 0, len(apps.Permissions))
	for p, d := range apps.Permissions {
		out = append(out, p+"（"+d+"）")
	}
	sort.Strings(out)
	return out
}
