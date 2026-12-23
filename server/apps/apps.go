// Package apps holds the rules for 应用: small web pages that can take a tab
// in the phone app. An app is a manifest plus static files; the node stores
// them and answers their calls, the phone runs them in a sandboxed WebView,
// and AI tools write them over MCP. Nothing here runs app code.
//
// See docs/superpowers/specs/2026-11-07-app-platform-design.md.
package apps

import (
	"fmt"
	"mime"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/lee7282007/rwc/server/model"
)

const (
	// API is the bridge version this node serves (window.rwc).
	API     = 1
	KindWeb = "web"

	MaxFiles      = 200
	MaxFileSize   = 5 << 20
	MaxBundleSize = 10 << 20

	MaxKeyLen    = 200
	MaxValueSize = 256 << 10
	MaxDataSize  = 50 << 20

	// MaxTabs is how many tabs a layout may hold besides 我的, which is
	// always there and always last.
	MaxTabs = 4

	// LocalPrefix marks the owner's own apps, the only ones AI tools write.
	LocalPrefix = "local."

	// NetPrefix marks a granted outside origin in an app's grants.
	NetPrefix = "net:"
)

// Permissions are what an app may ask for, with what the owner is told.
// An app's own data needs none.
var Permissions = map[string]string{
	"memo.read":  "读你的备忘录",
	"memo.write": "往你的备忘录里加待办",
}

// BuiltinTabs are the phone's own tabs, as they appear in a layout.
var BuiltinTabs = []string{"builtin:work", "builtin:photos", "builtin:audio", "builtin:docs"}

// DefaultTabs is the layout of a node that never set one.
var DefaultTabs = []string{"builtin:work", "builtin:photos", "builtin:audio", "builtin:docs"}

var (
	idRe  = regexp.MustCompile(`^[a-z][a-z0-9]*(\.[a-z0-9][a-z0-9-]*)+$`)
	segRe = regexp.MustCompile(`^[A-Za-z0-9_\-][A-Za-z0-9_.\-]*$`)
)

// ValidID reports whether id can name an app: dotted lower-case words, like
// "local.vocab" or "com.zhangsan.vocab".
func ValidID(id string) bool { return len(id) <= 100 && idRe.MatchString(id) }

// ValidPath reports whether p can name a file in an app: relative, with
// "/" between parts, no part hidden or "..".
func ValidPath(p string) bool {
	if p == "" || len(p) > 200 {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if !segRe.MatchString(seg) {
			return false
		}
	}
	return true
}

func permissionNames() string {
	names := make([]string, 0, len(Permissions))
	for p := range Permissions {
		names = append(names, p)
	}
	sort.Strings(names)
	return strings.Join(names, "、")
}

// CheckManifest fills m's defaults and says what is wrong with it, "" when
// nothing is. The files are checked by CheckFiles.
func CheckManifest(m *model.AppManifest) string {
	m.ID = strings.TrimSpace(m.ID)
	m.Name = strings.TrimSpace(m.Name)
	m.Version = strings.TrimSpace(m.Version)
	if m.Kind == "" {
		m.Kind = KindWeb
	}
	if m.Entry == "" {
		m.Entry = "index.html"
	}
	switch {
	case !ValidID(m.ID):
		return "id 只能用小写字母、数字、点和连字符，至少两段，例如 local.vocab"
	case m.Name == "" || utf8.RuneCountInString(m.Name) > 20:
		return "name 必填，最多 20 字"
	case m.Version == "" || len(m.Version) > 32:
		return "version 必填，例如 1.0.0"
	case m.API != API:
		return fmt.Sprintf("api 必须是 %d", API)
	case m.Kind != KindWeb:
		return "kind 只能是 web"
	case !ValidPath(m.Entry) || path.Ext(m.Entry) != ".html":
		return "entry 必须是包里的一个 .html 文件"
	case m.Icon != "" && !ValidPath(m.Icon):
		return "icon 必须是包里的一个文件"
	case utf8.RuneCountInString(m.Description) > 200:
		return "description 最多 200 字"
	case utf8.RuneCountInString(m.Author) > 40:
		return "author 最多 40 字"
	}
	perms := []string{}
	seen := map[string]bool{}
	for _, p := range m.Permissions {
		p = strings.TrimSpace(p)
		if seen[p] {
			continue
		}
		if _, ok := Permissions[p]; !ok {
			return fmt.Sprintf("不认识的权限 %q（可用：%s；应用自己的数据不需要权限）", p, permissionNames())
		}
		seen[p] = true
		perms = append(perms, p)
	}
	sort.Strings(perms)
	m.Permissions = perms

	if len(m.Network) > 10 {
		return "network 最多 10 个网址"
	}
	origins := []string{}
	seen = map[string]bool{}
	for _, raw := range m.Network {
		o, ok := Origin(raw)
		if !ok {
			return fmt.Sprintf("network 里的 %q 不是 https 网址（只写到域名，例如 https://api.example.com）", raw)
		}
		if !seen[o] {
			seen[o] = true
			origins = append(origins, o)
		}
	}
	sort.Strings(origins)
	m.Network = origins
	return ""
}

// Origin normalizes an https origin ("https://Api.Example.com/" →
// "https://api.example.com"); ok is false for anything else.
func Origin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	return "https://" + strings.ToLower(u.Host), true
}

// Required is what the owner must agree to before a version runs: its
// permissions, and "net:<origin>" for each outside site it reaches.
func Required(m model.AppManifest) []string {
	need := append([]string{}, m.Permissions...)
	for _, o := range m.Network {
		need = append(need, NetPrefix+o)
	}
	return need
}

// Missing lists what of need is not in granted.
func Missing(need, granted []string) []string {
	have := map[string]bool{}
	for _, g := range granted {
		have[g] = true
	}
	var out []string
	for _, n := range need {
		if !have[n] {
			out = append(out, n)
		}
	}
	return out
}

// Allowed reports whether a version may use perm: it asked for it, and the
// owner agreed.
func Allowed(m model.AppManifest, granted []string, perm string) bool {
	asked := false
	for _, p := range m.Permissions {
		asked = asked || p == perm
	}
	return asked && len(Missing([]string{perm}, granted)) == 0
}

// Describe says a grant the way the owner is asked for it.
func Describe(grant string) string {
	if o, ok := strings.CutPrefix(grant, NetPrefix); ok {
		return "访问 " + o
	}
	if d, ok := Permissions[grant]; ok {
		return d
	}
	return grant
}

// CleanGrants keeps the grants that mean something, once each, sorted.
func CleanGrants(granted []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, g := range granted {
		g = strings.TrimSpace(g)
		ok := false
		if o, isNet := strings.CutPrefix(g, NetPrefix); isNet {
			norm, valid := Origin(o)
			g, ok = NetPrefix+norm, valid
		} else {
			_, ok = Permissions[g]
		}
		if ok && !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	sort.Strings(out)
	return out
}

// CheckFiles says what is wrong with a version's whole file set, "" when
// nothing is.
func CheckFiles(m model.AppManifest, files []model.AppFile) string {
	if len(files) > MaxFiles {
		return fmt.Sprintf("文件太多（最多 %d 个）", MaxFiles)
	}
	var total int64
	has := map[string]bool{}
	for _, f := range files {
		total += f.Size
		has[f.Path] = true
	}
	switch {
	case total > MaxBundleSize:
		return fmt.Sprintf("整个应用太大（最多 %d MB）", MaxBundleSize>>20)
	case !has[m.Entry]:
		return fmt.Sprintf("入口文件 %s 不在包里", m.Entry)
	case m.Icon != "" && !has[m.Icon]:
		return fmt.Sprintf("图标文件 %s 不在包里", m.Icon)
	}
	return ""
}

var contentTypes = map[string]string{
	".html":  "text/html; charset=utf-8",
	".htm":   "text/html; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".json":  "application/json",
	".txt":   "text/plain; charset=utf-8",
	".md":    "text/plain; charset=utf-8",
	".csv":   "text/csv; charset=utf-8",
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".gif":   "image/gif",
	".webp":  "image/webp",
	".ico":   "image/x-icon",
	".woff":  "font/woff",
	".woff2": "font/woff2",
	".ttf":   "font/ttf",
	".mp3":   "audio/mpeg",
	".m4a":   "audio/mp4",
	".wav":   "audio/wav",
	".mp4":   "video/mp4",
	".wasm":  "application/wasm",
}

// ContentType is what an app file is served as.
func ContentType(p string) string {
	ext := strings.ToLower(path.Ext(p))
	if t, ok := contentTypes[ext]; ok {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

// IsText reports whether an app file is text an AI tool can read and write
// as a string.
func IsText(p string) bool {
	t := ContentType(p)
	return strings.HasPrefix(t, "text/") || t == "application/json" || t == "image/svg+xml"
}

// CheckTabs cleans a tab layout and says what is wrong with it, "" when
// nothing is. hasApp reports whether an app id is installed and enabled.
func CheckTabs(tabs []string, hasApp func(id string) bool) ([]string, string) {
	builtin := map[string]bool{}
	for _, b := range BuiltinTabs {
		builtin[b] = true
	}
	out := []string{}
	seen := map[string]bool{}
	for _, t := range tabs {
		t = strings.TrimSpace(t)
		if seen[t] {
			return nil, fmt.Sprintf("%s 重复了", t)
		}
		seen[t] = true
		switch {
		case builtin[t]:
		case strings.HasPrefix(t, "app:"):
			id := strings.TrimPrefix(t, "app:")
			if !hasApp(id) {
				return nil, fmt.Sprintf("没有装 %s 这个应用，或者它已停用", id)
			}
		case t == "builtin:me":
			return nil, "「我的」固定在最后，不用写"
		default:
			return nil, fmt.Sprintf("不认识的 tab %q（内置的有 %s，应用写成 app:<id>）", t, strings.Join(BuiltinTabs, "、"))
		}
		out = append(out, t)
	}
	switch {
	case len(out) == 0:
		return nil, "至少要有一个 tab"
	case len(out) > MaxTabs:
		return nil, fmt.Sprintf("最多 %d 个 tab（另加固定的「我的」）", MaxTabs)
	}
	return out, ""
}
