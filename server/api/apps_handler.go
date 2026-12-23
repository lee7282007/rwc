//go:build !lite

package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/apps"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/memos"
	"github.com/lee7282007/rwc/server/model"
)

// AppsHandler serves 应用 to the phone: the tab layout, each app's files to
// run, the owner's agreement to what an app may do, and the calls a running
// app makes through the phone's bridge. AI tools write apps over MCP.
//
//	GET    /api/apps                          → {apps, tabs, api}
//	GET    /api/apps/:id                      → {app, versions, errors}
//	GET    /api/apps/:id/versions/:rev        → version with its files
//	GET    /api/apps/:id/versions/:rev/raw/*p → one file
//	PUT    /api/apps/:id/grants   {granted, rev?} → app
//	POST   /api/apps/:id/rollback             → app
//	PUT    /api/apps/:id/enabled  {enabled}   → app
//	DELETE /api/apps/:id
//	POST   /api/apps/:id/call     {method, args} → {result} or {error: {code, message}}
//	GET    /api/tabs                          → {tabs}
//	PUT    /api/tabs              {tabs}      → {tabs}
//
// The phone, not the page, names the app a call is for: an app never sees
// the device credential, and the node checks each call against what that
// app asked for and the owner agreed to.
type AppsHandler struct {
	db  *database.DB
	cfg *config.Config
}

// registerAppRoutes puts the app routes on the /api group.
func registerAppRoutes(api *gin.RouterGroup, h *AppsHandler) {
	api.GET("/apps", h.List)
	api.GET("/apps/:id", h.Get)
	api.GET("/apps/:id/versions/:rev", h.Version)
	api.GET("/apps/:id/versions/:rev/raw/*path", h.Raw)
	api.PUT("/apps/:id/grants", h.Grants)
	api.POST("/apps/:id/rollback", h.Rollback)
	api.PUT("/apps/:id/enabled", h.Enabled)
	api.DELETE("/apps/:id", h.Delete)
	api.POST("/apps/:id/call", h.Call)
	api.GET("/tabs", h.Tabs)
	api.PUT("/tabs", h.SetTabs)
}

// owner is the account whose apps this request sees.
func (h *AppsHandler) owner(c *gin.Context) string {
	if uid := authUserID(c); uid != "" {
		return uid
	}
	if h.cfg == nil {
		return ""
	}
	return h.cfg.UserID
}

func (h *AppsHandler) fail(c *gin.Context, err error) {
	var problem *database.AppProblem
	switch {
	case errors.Is(err, database.ErrAppNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "app not found"})
	case errors.As(err, &problem):
		c.JSON(http.StatusBadRequest, gin.H{"error": problem.Msg})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}

func (h *AppsHandler) List(c *gin.Context) {
	owner := h.owner(c)
	list, err := h.db.ListApps(owner)
	if err != nil {
		h.fail(c, err)
		return
	}
	tabs, err := h.db.TabLayout(owner)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"apps": list, "tabs": tabs, "api": apps.API})
}

func (h *AppsHandler) Get(c *gin.Context) {
	owner, id := h.owner(c), c.Param("id")
	a, err := h.db.GetApp(owner, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	versions, err := h.db.ListAppVersions(owner, id, 20)
	if err != nil {
		h.fail(c, err)
		return
	}
	errs, err := h.db.RecentAppErrors(owner, id, 20)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"app": a, "versions": versions, "errors": errs})
}

func appRev(c *gin.Context) (int, bool) {
	rev, err := strconv.Atoi(c.Param("rev"))
	if err != nil || rev <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid rev"})
		return 0, false
	}
	return rev, true
}

func (h *AppsHandler) Version(c *gin.Context) {
	rev, ok := appRev(c)
	if !ok {
		return
	}
	v, err := h.db.GetAppVersion(h.owner(c), c.Param("id"), rev)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

// Raw serves one file of a version. A version never changes, so the phone
// may keep it for good.
func (h *AppsHandler) Raw(c *gin.Context) {
	rev, ok := appRev(c)
	if !ok {
		return
	}
	p := strings.TrimPrefix(c.Param("path"), "/")
	data, f, err := h.db.AppFileData(h.owner(c), c.Param("id"), rev, p)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.Header("ETag", `"`+f.SHA256+`"`)
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, apps.ContentType(p), data)
}

func (h *AppsHandler) Grants(c *gin.Context) {
	var req struct {
		Granted []string `json:"granted"`
		Rev     int      `json:"rev"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	a, err := h.db.SetAppGrants(h.owner(c), c.Param("id"), req.Granted, req.Rev)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, a)
}

func (h *AppsHandler) Rollback(c *gin.Context) {
	a, err := h.db.RollbackApp(h.owner(c), c.Param("id"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, a)
}

func (h *AppsHandler) Enabled(c *gin.Context) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Enabled == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled is required"})
		return
	}
	a, err := h.db.SetAppEnabled(h.owner(c), c.Param("id"), *req.Enabled)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, a)
}

func (h *AppsHandler) Delete(c *gin.Context) {
	if err := h.db.DeleteApp(h.owner(c), c.Param("id")); err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *AppsHandler) Tabs(c *gin.Context) {
	tabs, err := h.db.TabLayout(h.owner(c))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"tabs": tabs})
}

func (h *AppsHandler) SetTabs(c *gin.Context) {
	var req struct {
		Tabs []string `json:"tabs"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	owner := h.owner(c)
	tabs, msg := apps.CheckTabs(req.Tabs, func(id string) bool { return appRunnable(h.db, owner, id) })
	if msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}
	if err := h.db.SetTabLayout(owner, tabs); err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"tabs": tabs})
}

// appRunnable reports whether an app may take a tab: installed and on. A
// version waiting on the owner's agreement still counts; its tab asks.
func appRunnable(db *database.DB, owner, id string) bool {
	a, err := db.GetApp(owner, id)
	return err == nil && a.Enabled
}

// --- calls from a running app ---

// appCallError is what a failed call tells the page; Code is one of
// bad_request, permission_denied, not_found, too_large, data_full,
// unknown_method, disabled, internal.
type appCallError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func callErr(code, format string, a ...any) *appCallError {
	msg := format
	if len(a) > 0 {
		msg = fmt.Sprintf(format, a...)
	}
	return &appCallError{Code: code, Message: msg}
}

func (h *AppsHandler) Call(c *gin.Context) {
	owner, id := h.owner(c), c.Param("id")
	var req struct {
		Method string          `json:"method"`
		Args   json.RawMessage `json:"args"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	a, err := h.db.GetApp(owner, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	var result any
	var cerr *appCallError
	if !a.Enabled || a.Manifest == nil {
		cerr = callErr("disabled", "这个应用已停用，或者还没同意它的权限")
	} else {
		result, cerr = appCall(h.db, owner, a, req.Method, req.Args)
	}
	if cerr != nil {
		if cerr.Code != "not_found" {
			_ = h.db.LogAppError(owner, id, req.Method, cerr.Code, cerr.Message)
		}
		c.JSON(http.StatusOK, gin.H{"error": cerr})
		return
	}
	c.JSON(http.StatusOK, gin.H{"result": result})
}

type callArgs struct {
	Key    string          `json:"key"`
	Value  json.RawMessage `json:"value"`
	Prefix string          `json:"prefix"`
	Status string          `json:"status"`
	Text   string          `json:"text"`
	Limit  int             `json:"limit"`
}

func checkKey(key string) *appCallError {
	if key == "" || utf8.RuneCountInString(key) > apps.MaxKeyLen {
		return callErr("bad_request", "key 必填，最多 %d 字", apps.MaxKeyLen)
	}
	return nil
}

// appCall runs one bridge method for app a. The bridge's JavaScript side
// (window.rwc) is the phone's; this is its node half.
func appCall(db *database.DB, owner string, a *model.App, method string, raw json.RawMessage) (any, *appCallError) {
	var args callArgs
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, callErr("bad_request", "args 不是对象")
		}
	}
	need := func(perm string) *appCallError {
		if !apps.Allowed(*a.Manifest, a.Granted, perm) {
			return callErr("permission_denied", "需要权限 %s：写进 manifest 的 permissions，并在手机上同意", perm)
		}
		return nil
	}
	switch method {
	case "storage.get":
		if e := checkKey(args.Key); e != nil {
			return nil, e
		}
		v, ok, err := db.AppKVGet(owner, a.ID, args.Key)
		if err != nil {
			return nil, callErr("internal", "读取失败")
		}
		if !ok {
			return nil, nil
		}
		return v, nil

	case "storage.set":
		if e := checkKey(args.Key); e != nil {
			return nil, e
		}
		if len(args.Value) == 0 || !json.Valid(args.Value) {
			return nil, callErr("bad_request", "value 必须是 JSON 值")
		}
		if len(args.Value) > apps.MaxValueSize {
			return nil, callErr("too_large", "value 太大（最多 %d KB）", apps.MaxValueSize>>10)
		}
		if err := db.AppKVSet(owner, a.ID, args.Key, args.Value); errors.Is(err, database.ErrAppDataFull) {
			return nil, callErr("data_full", "这个应用的数据已满（最多 %d MB）", apps.MaxDataSize>>20)
		} else if err != nil {
			return nil, callErr("internal", "保存失败")
		}
		return true, nil

	case "storage.remove":
		if e := checkKey(args.Key); e != nil {
			return nil, e
		}
		if err := db.AppKVRemove(owner, a.ID, args.Key); err != nil {
			return nil, callErr("internal", "删除失败")
		}
		return true, nil

	case "storage.list":
		items, err := db.AppKVList(owner, a.ID, args.Prefix, args.Limit, false)
		if err != nil {
			return nil, callErr("internal", "读取失败")
		}
		out := make([]gin.H, 0, len(items))
		for _, kv := range items {
			out = append(out, gin.H{"key": kv.Key, "updatedAt": kv.UpdatedAt})
		}
		return out, nil

	case "memo.list":
		if !memos.Enabled() {
			return nil, callErr("plugin_off", "%s", memos.OffMessage)
		}
		if e := need("memo.read"); e != nil {
			return nil, e
		}
		f := database.MemoFilter{Owner: owner, Limit: args.Limit}
		switch args.Status {
		case "", "open":
			f.Statuses = []string{model.MemoWaiting, model.MemoDoing, model.MemoTodo}
		case "done":
			f.Statuses = []string{model.MemoDone}
		case "all":
		default:
			return nil, callErr("bad_request", "status 只能是 open、done 或 all")
		}
		if f.Limit <= 0 || f.Limit > 200 {
			f.Limit = 50
		}
		memos, err := db.ListMemos(f)
		if err != nil {
			return nil, callErr("internal", "读取失败")
		}
		out := make([]gin.H, 0, len(memos))
		for _, m := range memos {
			out = append(out, appMemo(m))
		}
		return out, nil

	case "memo.add":
		if !memos.Enabled() {
			return nil, callErr("plugin_off", "%s", memos.OffMessage)
		}
		if e := need("memo.write"); e != nil {
			return nil, e
		}
		text, msg := memoText(args.Text)
		if msg != "" {
			return nil, callErr("bad_request", "%s", msg)
		}
		m := &model.Memo{Text: text, OwnerUserID: owner, CreatedBy: "应用 · " + a.Manifest.Name}
		if err := db.CreateMemo(m); err != nil {
			return nil, callErr("internal", "保存失败")
		}
		return appMemo(m), nil
	}
	return nil, callErr("unknown_method", "没有 %s 这个方法（api %d）", method, apps.API)
}

func appMemo(m *model.Memo) gin.H {
	return gin.H{"id": m.ID, "text": m.Text, "status": m.Status, "assignee": m.Assignee,
		"claimedBy": m.ClaimedBy, "updatedAt": m.UpdatedAt}
}
