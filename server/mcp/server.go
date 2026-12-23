// Package mcp answers questions about the node's data over the Model Context
// Protocol (JSON-RPC 2.0 over HTTP): WeChat chat history when WeChat sync runs,
// and transcripts of backed-up videos and recordings. It is meant to run on a
// loopback-only listener and additionally requires a signed plugin token, so
// none of it is reachable from the LAN or through the relay tunnel.
package mcp

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/materials"
	"github.com/lee7282007/rwc/server/memos"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/plugin"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/transcribe"
	"github.com/lee7282007/rwc/server/wechat"
	"github.com/lee7282007/rwc/server/wikis"
)

const (
	protocolVersion = "2024-11-05"
	// pluginID stays "wechat.mcp": tokens already pasted into AI tools carry it.
	pluginID           = "wechat.mcp"
	permission         = "wechat.read"
	mediaPermission    = "media.read"
	organizePermission = "media.organize"
	calendarPermission = "calendar.read"
	contactsPermission = "contacts.read"
	// people.read covers list_people, get_person, the person filter of
	// search_photos and the 人物 lines; people.write covers rename_person,
	// set_person_aliases and link_person.
	peopleReadPermission  = "people.read"
	peopleWritePermission = "people.write"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Deps is what the server can answer about. Wechat is nil when WeChat sync is
// off; Media.DB is nil when the library is not wired (WeChat-only tests).
type Deps struct {
	Wechat *wechat.Store
	// WechatMediaRoot is <data_dir>/wechat-media, where copies of WeChat media
	// live; "" when media import is off.
	WechatMediaRoot string
	// WechatSelf is the WeChat account's folder name, to tell own messages.
	WechatSelf string
	// WechatNow, when set, supplies the WeChat state at request time instead
	// of the fields above: WeChat starts after this server, and may take a
	// while.
	WechatNow func() WechatState
	Media     Media
	Secret    string
	// Home is the owner's home zone (config.Config.HomeLocation), asked on
	// each call so a change in the desktop settings applies at once. The
	// photo, transcript and WeChat tools show times in it, and a date in
	// from/to means that day there. nil means config.DefaultHomeLocation.
	Home func() *time.Location
	// Forward, when set, hands listing and calling tools to the 主节点
	// (forward.go): on any other host its data is not here.
	Forward Forwarder
}

// WechatState is what the WeChat tools read: the store (nil when WeChat is
// off or not started yet), where its media copies live, and the account.
type WechatState struct {
	Store     *wechat.Store
	MediaRoot string
	Self      string
	Starting  bool // WeChat is on but has not finished starting
}

// home is the zone the photo, transcript and WeChat tools count days and
// show times in: the owner's home zone, never the Mac's own.
func (s *server) home() *time.Location {
	if s.deps.Home != nil {
		if loc := s.deps.Home(); loc != nil {
			return loc
		}
	}
	return config.DefaultHomeLocation()
}

func (s *server) wechatState() WechatState {
	if s.deps.WechatNow != nil {
		return s.deps.WechatNow()
	}
	return WechatState{Store: s.deps.Wechat, MediaRoot: s.deps.WechatMediaRoot, Self: s.deps.WechatSelf}
}

// Media is the node's own library, for the transcript tools.
type Media struct {
	DB          *database.DB
	Store       *storage.Storage
	Transcriber *transcribe.Worker // nil when speech-to-text is unavailable
	Missing     []string           // what is absent when Transcriber is nil
	// Materials is the 素材区; nil leaves its tools out.
	Materials *materials.Store
	// Library answers photo searches; nil when the AI index is not running.
	Library *library.Service
	// Personal answers the calendar and contacts tools (phone data in the
	// main database); nil leaves them out.
	Personal *personal.Store
	// People answers the people tools and the person filter; nil leaves them out.
	People People
	// Timeline answers the 时间线 tools and its status; nil leaves them out.
	Timeline Timeline
	// PeopleNow and TimelineNow, when set, answer for People and Timeline
	// at each request: 人物识别 and 时间线 are plugins, switched while
	// this server runs.
	PeopleNow   func() People
	TimelineNow func() Timeline
}

// people is the people service now, nil while there is none.
func (s *server) people() People {
	if f := s.deps.Media.PeopleNow; f != nil {
		return f()
	}
	return s.deps.Media.People
}

// timeline is the timeline now, nil while there is none.
func (s *server) timeline() Timeline {
	if f := s.deps.Media.TimelineNow; f != nil {
		return f()
	}
	return s.deps.Media.Timeline
}

// Handler serves WeChat queries only. secret is the plugin-token signing
// secret (cfg.PairingSecret + ":plugin").
func Handler(store *wechat.Store, secret string) http.Handler {
	return NewHandler(Deps{Wechat: store, Secret: secret})
}

func NewHandler(d Deps) http.Handler { return &server{deps: d} }

type server struct {
	deps Deps
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !isLoopback(r.RemoteAddr) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	perms, userID, ok := s.authorize(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}})
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}})
		return
	}

	if s.forward(w, r, body, req, perms) {
		return
	}

	// Notifications (no id) get no response body.
	resp, notify := s.dispatch(req, perms, userID)
	if notify {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeRPC(w, resp)
}

// replyDraftRule makes a drafted WeChat reply copyable in one click: the
// person pastes it into WeChat and presses send themselves. Claude and
// ChatGPT both put a copy button on code blocks.
const replyDraftRule = "替用户起草微信回复时，把要发出的回复原文单独放进一个代码块（不加语言标记），" +
	"代码块里只放回复本身，不放称呼说明、备注或多个备选；有多个备选就各用一个代码块，前面一句话说明区别。" +
	"这样用户点代码块的复制按钮就能直接粘贴到微信发送。"

// serverInstructions is sent at initialize; clients that read it apply it to
// the whole conversation.
const serverInstructions = "这是用户本人的数据：照片、视频、录音、日程、通讯录、微信聊天记录和文档。" + replyDraftRule + memoRule + appRule +
	documentsRule + materialsRule + wikiRule

// appRule points AI tools at the SDK before they write a phone app.
const appRule = "用户让你做或改手机上的小应用（任我存的 tab 页，例如背单词、记账）时，先调用 app_sdk 看格式和限制，再用 write_app 写、set_tabs 放进 tab 栏。"

// memoRule asks AI tools on the owner's computers to keep the 备忘录 current:
// it is how the owner, on the phone, sees what got done where.
const memoRule = "备忘录（list_memos 等工具）是用户的待办清单，手机上能看到。" +
	"你在用户的电脑上开始做备忘录里的事时先 claim_memo；做完用 complete_memo 写明做了什么、结果在哪里。" +
	"完成了用户交代的、值得记下的工作，即使备忘录里没有，也先 add_memo 再 complete_memo。agent 参数写成「主机 · 工具」。"

// dispatch answers one JSON-RPC request. userID is the token's account; the
// calendar, contacts and people tools read only its rows.
func (s *server) dispatch(req rpcRequest, perms map[string]bool, userID string) (rpcResponse, bool) {
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		resp.Result = map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "rwc", "version": "1"},
			"instructions":    serverInstructions,
		}
		return resp, false

	case "notifications/initialized", "notifications/cancelled":
		return resp, true

	case "tools/list":
		var tools []toolDef
		if s.wechatState().Store != nil {
			tools = append(tools, toolDefs()...)
		}
		if s.deps.Media.DB != nil {
			tools = append(tools, mediaToolDefs()...)
			if perms[memoReadPermission] && memos.Enabled() {
				tools = append(tools, memoReadToolDefs()...)
			}
			// 主机互联 goes with memo.read: handing work to a host needs both.
			if perms[memoReadPermission] {
				tools = append(tools, meshToolDefs()...)
			}
			if perms[memoWritePermission] && memos.Enabled() {
				tools = append(tools, memoWriteToolDefs()...)
			}
			if perms[appsReadPermission] {
				tools = append(tools, appReadToolDefs()...)
			}
			if perms[appsWritePermission] {
				tools = append(tools, appWriteToolDefs()...)
			}
			if perms[documentsPermission] {
				tools = append(tools, documentToolDefs()...)
			}
			if perms[materialsPermission] && s.deps.Media.Materials != nil {
				tools = append(tools, materialToolDefs()...)
			}
			if perms[wikiReadPermission] && wikis.Enabled() {
				tools = append(tools, wikiReadToolDefs()...)
			}
			if perms[wikiWritePermission] && wikis.Enabled() {
				tools = append(tools, wikiWriteToolDefs()...)
			}
		}
		if s.deps.Media.Library != nil {
			tools = append(tools, libraryToolDefs()...)
			if perms[organizePermission] {
				tools = append(tools, libraryOrganizeToolDefs()...)
			}
		}
		if s.deps.Media.Personal != nil {
			if perms[calendarPermission] {
				tools = append(tools, calendarToolDefs()...)
			}
			if perms[contactsPermission] {
				tools = append(tools, contactsToolDefs()...)
			}
		}
		if s.people() != nil {
			if perms[peopleReadPermission] {
				tools = append(tools, peopleReadToolDefs()...)
			}
			if perms[peopleWritePermission] {
				tools = append(tools, peopleWriteToolDefs()...)
			}
		}
		if s.timeline() != nil {
			tools = append(tools, timelineToolDefs(perms)...)
		}
		resp.Result = map[string]any{"tools": tools}
		return resp, false

	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			resp.Error = &rpcError{Code: -32602, Message: "invalid params"}
			return resp, false
		}
		text, isErr, err := s.call(p.Name, p.Arguments, perms, userID)
		if err != nil {
			resp.Error = &rpcError{Code: -32603, Message: err.Error()}
			return resp, false
		}
		resp.Result = map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
			"isError": isErr,
		}
		return resp, false

	default:
		resp.Error = &rpcError{Code: -32601, Message: "method not found"}
		return resp, false
	}
}

// call routes a tool to its set (WeChat, media, library, calendar, contacts,
// people) and checks its permission. The calendar, contacts and people tools
// read only userID's rows.
func (s *server) call(name string, args map[string]any, perms map[string]bool, userID string) (string, bool, error) {
	if isAppReadTool(name) || isAppWriteTool(name) {
		if s.deps.Media.DB == nil {
			return "本节点未接入应用", true, nil
		}
		need := appsReadPermission
		if isAppWriteTool(name) {
			need = appsWritePermission
		}
		if !perms[need] {
			return "令牌缺少 " + need + "，请在桌面端重新复制 MCP 配置", true, nil
		}
		return callAppTool(s.deps.Media.DB, userID, s.home(), name, args)
	}
	if isDocumentTool(name) {
		if s.deps.Media.DB == nil {
			return "本节点未接入文档区", true, nil
		}
		if !perms[documentsPermission] {
			return "令牌缺少 " + documentsPermission + "，请在桌面端重新复制 MCP 配置", true, nil
		}
		return callDocumentTool(s.deps.Media, userID, s.home(), name, args)
	}
	if isMaterialTool(name) {
		if s.deps.Media.DB == nil || s.deps.Media.Materials == nil {
			return "本节点未接入素材区", true, nil
		}
		if !perms[materialsPermission] {
			return "令牌缺少 " + materialsPermission + "，请在桌面端重新复制 MCP 配置", true, nil
		}
		return callMaterialTool(s.deps.Media, userID, name, args)
	}
	if isWikiReadTool(name) || isWikiWriteTool(name) {
		if !wikis.Enabled() {
			return wikis.OffMessage, true, nil
		}
		if s.deps.Media.DB == nil {
			return "本节点未接入 wiki", true, nil
		}
		need := wikiReadPermission
		if isWikiWriteTool(name) {
			need = wikiWritePermission
		}
		if !perms[need] {
			return "令牌缺少 " + need + "，请在桌面端重新复制 MCP 配置", true, nil
		}
		return callWikiTool(s.deps.Media.DB, userID, s.home(), name, args)
	}
	if isMeshTool(name) {
		if !perms[memoReadPermission] {
			return "令牌缺少 " + memoReadPermission + "，请在桌面端重新复制 MCP 配置", true, nil
		}
		return callMeshTool()
	}
	if isMemoReadTool(name) || isMemoWriteTool(name) {
		if !memos.Enabled() {
			return memos.OffMessage, true, nil
		}
		if s.deps.Media.DB == nil {
			return "本节点未接入备忘录", true, nil
		}
		need := memoReadPermission
		if isMemoWriteTool(name) {
			need = memoWritePermission
		}
		if !perms[need] {
			return "令牌缺少 " + need + "，请在桌面端重新复制 MCP 配置", true, nil
		}
		return callMemoTool(s.deps.Media.DB, userID, s.home(), name, args)
	}
	if isOrganizeTool(name) {
		if s.deps.Media.Library == nil {
			return "照片库索引未启动", true, nil
		}
		if !perms[organizePermission] {
			return "令牌缺少 media.organize，请在桌面端重新复制 MCP 配置", true, nil
		}
		return callOrganizeTool(s.deps.Media.Library, name, args)
	}
	if isLibraryTool(name) {
		if s.deps.Media.Library == nil {
			return "照片库索引未启动", true, nil
		}
		if !perms[mediaPermission] {
			return "令牌缺少 media.read，请在桌面端重新复制 MCP 配置", true, nil
		}
		pc := peopleCtx{svc: s.people(), owner: userID, read: perms[peopleReadPermission]}
		return callLibraryTool(s.deps.Media.Library, pc, s.home(), name, args)
	}
	if isMediaTool(name) {
		if s.deps.Media.DB == nil {
			return "本节点未接入媒体库", true, nil
		}
		if !perms[mediaPermission] {
			return "令牌缺少 media.read，请在桌面端重新复制 MCP 配置", true, nil
		}
		return callMediaTool(s.deps.Media, s.home(), name, args)
	}
	if isCalendarTool(name) {
		if s.deps.Media.Personal == nil {
			return "本节点未接入日历和通讯录", true, nil
		}
		if !perms[calendarPermission] {
			return "令牌缺少 calendar.read，请在桌面端重新复制 MCP 配置", true, nil
		}
		return callCalendarTool(s.deps.Media, userID, name, args)
	}
	if isContactsTool(name) {
		if s.deps.Media.Personal == nil {
			return "本节点未接入日历和通讯录", true, nil
		}
		if !perms[contactsPermission] {
			return "令牌缺少 contacts.read，请在桌面端重新复制 MCP 配置", true, nil
		}
		return callContactsTool(s.deps.Media, userID, name, args)
	}
	if isPeopleReadTool(name) {
		if s.people() == nil {
			return "本节点没有开启人物识别", true, nil
		}
		if !perms[peopleReadPermission] {
			return "令牌缺少 people.read，请在桌面端重新复制 MCP 配置", true, nil
		}
		return callPeopleTool(s.people(), s.wechatState().Store, userID, s.home(), perms, name, args)
	}
	if isPeopleWriteTool(name) {
		if s.people() == nil {
			return "本节点没有开启人物识别", true, nil
		}
		if !perms[peopleWritePermission] {
			return "令牌缺少 people.write，请在桌面端重新复制 MCP 配置", true, nil
		}
		return callPeopleTool(s.people(), s.wechatState().Store, userID, s.home(), perms, name, args)
	}
	if isTimelineTool(name) {
		return s.callTimelineTool(name, args, perms, userID)
	}
	st := s.wechatState()
	if st.Store == nil {
		if st.Starting {
			return "微信同步正在启动（如果电脑上有系统弹窗，请点\"允许\"），请稍后再试", true, nil
		}
		return "微信同步未开启", true, nil
	}
	if !perms[permission] {
		return "令牌缺少 wechat.read 权限", true, nil
	}
	pc := peopleCtx{svc: s.people(), owner: userID, read: perms[peopleReadPermission]}
	return callTool(wechatView{store: st.Store, mediaRoot: st.MediaRoot, self: st.Self, loc: s.home()}, pc, name, args)
}

// authorize checks the Bearer plugin token: a valid signature, the wechat.mcp
// plugin id, and at least one of the read permissions or people.write. Each
// tool then checks the permission it needs. userID is the account the token
// was issued for.
func (s *server) authorize(r *http.Request) (perms map[string]bool, userID string, ok bool) {
	tok, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found {
		return nil, "", false
	}
	claims, err := plugin.Verify(strings.TrimSpace(tok), s.deps.Secret)
	if err != nil || claims.PluginID != pluginID {
		return nil, "", false
	}
	perms = map[string]bool{}
	for _, p := range claims.Permissions {
		perms[p] = true
	}
	return perms, claims.UserID, perms[permission] || perms[mediaPermission] || perms[calendarPermission] || perms[contactsPermission] ||
		perms[peopleReadPermission] || perms[peopleWritePermission] || perms[memoReadPermission] || perms[memoWritePermission] ||
		perms[appsReadPermission] || perms[appsWritePermission] || perms[documentsPermission] || perms[materialsPermission] ||
		perms[wikiReadPermission] || perms[wikiWritePermission]
}

func isLoopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeRPC(w http.ResponseWriter, resp rpcResponse) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
