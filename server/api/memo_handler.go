//go:build !lite

package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

// MemoHandler serves the 备忘录 to the phone and the desktop app. AI tools on
// the owner's computers reach the same items through the MCP tools.
//
//	GET    /api/memos?status=open|done&worker=&logs=1 → {memos}
//	POST   /api/memos            {text, assignee?}  → 201 memo
//	GET    /api/memos/:id                  → memo with its logs
//	PATCH  /api/memos/:id        {text?, status?, assignee?} → memo
//	DELETE /api/memos/:id
//	POST   /api/memos/:id/logs   {text}    → 201 log; answers an item waiting on the owner
//	POST   /api/memos/:id/accept           → memo; a done item, looked over
//	POST   /api/memos/:id/reopen {text}    → memo; a done item, sent back with why
//	GET    /api/memo-workers               → {workers}: the AI tools seen, newest first
//
// worker= lists what one AI tool took or was given (its latest 30), and
// logs=1 puts every note in each item. status "waiting" (等你决定) is set
// only by an AI tool's ask_owner.
type MemoHandler struct {
	db  *database.DB
	cfg *config.Config
}

// MemoRoutes puts the 备忘录's routes on api, the /api group. The 备忘录
// plugin mounts them, so they answer only while it is on.
func MemoRoutes(api *gin.RouterGroup, db *database.DB, cfg *config.Config) {
	mh := &MemoHandler{db: db, cfg: cfg}
	api.GET("/memos", mh.List)
	api.POST("/memos", mh.Create)
	api.GET("/memos/:id", mh.Get)
	api.PATCH("/memos/:id", mh.Update)
	api.DELETE("/memos/:id", mh.Delete)
	api.POST("/memos/:id/logs", mh.AddLog)
	api.POST("/memos/:id/accept", mh.Accept)
	api.POST("/memos/:id/reopen", mh.Reopen)
	api.GET("/memo-workers", mh.Workers)
}

// maxMemoText caps an item or a note; a pasted wall of text belongs in a file.
const maxMemoText = 4000

func (h *MemoHandler) nodeUserID() string {
	if h.cfg == nil {
		return ""
	}
	return h.cfg.UserID
}

// scope is the account whose items this request sees: its own, the node's
// owner included (ownScope). "" only on a node bound to no account.
func (h *MemoHandler) scope(c *gin.Context) string { return ownScope(c, h.nodeUserID()) }

// owner is the account a new item belongs to.
func (h *MemoHandler) owner(c *gin.Context) string {
	if uid := authUserID(c); uid != "" {
		return uid
	}
	return h.nodeUserID()
}

func memoID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid memo id"})
		return 0, false
	}
	return id, true
}

// memoText trims t and says what is wrong with it, "" when nothing is.
func memoText(t string) (string, string) {
	t = strings.TrimSpace(t)
	switch {
	case t == "":
		return "", "text is required"
	case utf8.RuneCountInString(t) > maxMemoText:
		return "", "text is too long"
	}
	return t, ""
}

func validMemoStatus(s string) bool {
	return s == model.MemoTodo || s == model.MemoDoing || s == model.MemoDone
}

func (h *MemoHandler) answer(c *gin.Context, m *model.Memo, err error, ok int) {
	switch {
	case errors.Is(err, database.ErrMemoNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "memo not found"})
	case errors.Is(err, database.ErrMemoNotDone):
		c.JSON(http.StatusConflict, gin.H{"error": "memo is not done"})
	case err != nil:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "memo store failed"})
	default:
		c.JSON(ok, m)
	}
}

func (h *MemoHandler) List(c *gin.Context) {
	f := database.MemoFilter{Owner: h.scope(c), Limit: 500,
		Worker: strings.TrimSpace(c.Query("worker"))}
	if f.Worker != "" {
		f.Limit = 30
	}
	switch c.Query("status") {
	case "open":
		f.Statuses = []string{model.MemoTodo, model.MemoDoing, model.MemoWaiting}
	case "done":
		f.Statuses = []string{model.MemoDone}
	}
	memos, err := h.db.ListMemos(f)
	if err == nil && c.Query("logs") == "1" {
		err = h.db.FillMemoLogs(memos)
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"memos": memos})
}

// Workers lists the AI tools on the owner's computers that used the memo.
func (h *MemoHandler) Workers(c *gin.Context) {
	ws, err := h.db.ListMemoWorkers(h.scope(c))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"workers": ws})
}

// Accept puts a done item away once the owner has looked it over.
func (h *MemoHandler) Accept(c *gin.Context) {
	id, ok := memoID(c)
	if !ok {
		return
	}
	m, err := h.db.AcceptMemo(id, h.scope(c))
	h.answer(c, m, err, http.StatusOK)
}

// Reopen sends a done item back, saying what is still wrong.
func (h *MemoHandler) Reopen(c *gin.Context) {
	id, ok := memoID(c)
	if !ok {
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	text, msg := memoText(req.Text)
	if msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}
	m, err := h.db.ReopenMemo(id, h.scope(c), text)
	h.answer(c, m, err, http.StatusOK)
}

func (h *MemoHandler) Create(c *gin.Context) {
	var req struct {
		Text     string `json:"text"`
		Assignee string `json:"assignee"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	text, msg := memoText(req.Text)
	if msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}
	m := &model.Memo{Text: text, Assignee: strings.TrimSpace(req.Assignee),
		CreatedBy: model.MemoOwnerAuthor, OwnerUserID: h.owner(c)}
	if err := h.db.CreateMemo(m); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "create failed"})
		return
	}
	c.JSON(http.StatusCreated, m)
}

func (h *MemoHandler) Get(c *gin.Context) {
	id, ok := memoID(c)
	if !ok {
		return
	}
	m, err := h.db.GetMemo(id, h.scope(c))
	h.answer(c, m, err, http.StatusOK)
}

func (h *MemoHandler) Update(c *gin.Context) {
	id, ok := memoID(c)
	if !ok {
		return
	}
	var req struct {
		Text     *string `json:"text"`
		Status   *string `json:"status"`
		Assignee *string `json:"assignee"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	var change database.MemoChange
	if req.Text != nil {
		text, msg := memoText(*req.Text)
		if msg != "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": msg})
			return
		}
		change.Text = &text
	}
	if req.Status != nil {
		if !validMemoStatus(*req.Status) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "status must be todo, doing or done"})
			return
		}
		change.Status = req.Status
	}
	if req.Assignee != nil {
		a := strings.TrimSpace(*req.Assignee)
		change.Assignee = &a
	}
	m, err := h.db.UpdateMemo(id, h.scope(c), change)
	h.answer(c, m, err, http.StatusOK)
}

func (h *MemoHandler) Delete(c *gin.Context) {
	id, ok := memoID(c)
	if !ok {
		return
	}
	err := h.db.DeleteMemo(id, h.scope(c))
	switch {
	case errors.Is(err, database.ErrMemoNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "memo not found"})
	case err != nil:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "delete failed"})
	default:
		c.Status(http.StatusNoContent)
	}
}

func (h *MemoHandler) AddLog(c *gin.Context) {
	id, ok := memoID(c)
	if !ok {
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	text, msg := memoText(req.Text)
	if msg != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}
	l, err := h.db.AddMemoLog(id, h.scope(c), model.MemoOwnerAuthor, text)
	switch {
	case errors.Is(err, database.ErrMemoNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "memo not found"})
	case err != nil:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "log failed"})
	default:
		c.JSON(http.StatusCreated, l)
	}
}
