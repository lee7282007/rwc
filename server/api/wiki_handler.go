//go:build !lite

package api

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/wikis"
)

// WikiHandler serves the wiki (the Wiki plugin's) to the desktop app and the
// phone. AI tools write it through the MCP wiki tools; the owner reads it
// here and may edit it too, under the same rev check. A slug can hold any
// character but [[ ]] | and line breaks, so it travels as a query parameter.
//
//	GET    /api/wiki?kind=&q=&limit=      → {pages} (body cut to a preview)
//	GET    /api/wiki/page?slug=&rev=      → {page, links, missing, backlinks, sources}
//	GET    /api/wiki/history?slug=        → {revisions}
//	PUT    /api/wiki/page                 {slug, title?, kind, body, sources?, base_rev} → page; 409 {error, page} on a stale rev
//	DELETE /api/wiki/page?slug=&base_rev= → 204; 409 on a stale rev
type WikiHandler struct {
	db  *database.DB
	cfg *config.Config
}

// WikiRoutes puts the wiki's routes on api, the /api group. The Wiki plugin
// mounts them, so they answer only while it is on.
func WikiRoutes(api *gin.RouterGroup, db *database.DB, cfg *config.Config) {
	h := &WikiHandler{db: db, cfg: cfg}
	api.GET("/wiki", h.List)
	api.GET("/wiki/page", h.Get)
	api.GET("/wiki/history", h.History)
	api.PUT("/wiki/page", h.Put)
	api.DELETE("/wiki/page", h.Delete)
}

func (h *WikiHandler) scope(c *gin.Context) string {
	owner := ""
	if h.cfg != nil {
		owner = h.cfg.UserID
	}
	return ownScope(c, owner)
}

const wikiPreviewRunes = 160

var wikiKinds = []string{model.WikiPerson, model.WikiTrip, model.WikiPlace, model.WikiProject, model.WikiTopic}

func (h *WikiHandler) List(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "200"))
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	var pages []*model.WikiPage
	var err error
	if q := strings.TrimSpace(c.Query("q")); q != "" {
		pages, err = h.db.SearchWikiPages(h.scope(c), q, limit)
	} else {
		pages, err = h.db.ListWikiPages(database.WikiFilter{Owner: h.scope(c), Kind: c.Query("kind"), Limit: limit})
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	for _, p := range pages {
		p.Body = preview(p.Body)
	}
	c.JSON(http.StatusOK, gin.H{"pages": pages})
}

func preview(body string) string {
	s := strings.Join(strings.Fields(body), " ")
	if utf8.RuneCountInString(s) <= wikiPreviewRunes {
		return s
	}
	return string([]rune(s)[:wikiPreviewRunes]) + "…"
}

var wikiLinkPattern = regexp.MustCompile(`\[\[([^\[\]|\n]+)(?:\|[^\[\]\n]*)?\]\]`)

func (h *WikiHandler) Get(c *gin.Context) {
	owner, slug := h.scope(c), strings.Join(strings.Fields(c.Query("slug")), " ")
	if rev, _ := strconv.Atoi(c.Query("rev")); rev > 0 {
		revs, err := h.db.WikiRevisions(owner, slug)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		for _, r := range revs {
			if r.Rev == rev {
				c.JSON(http.StatusOK, gin.H{"revision": r, "sources": h.sources(owner, r.Sources)})
				return
			}
		}
		c.JSON(http.StatusNotFound, gin.H{"error": "没有这一版"})
		return
	}
	p, err := h.db.GetWikiPage(owner, slug)
	if errors.Is(err, database.ErrWikiNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "没有这一页"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var links, missing []string
	for _, m := range wikiLinkPattern.FindAllStringSubmatch(p.Body, -1) {
		l := strings.Join(strings.Fields(m[1]), " ")
		if l == "" || slices.Contains(links, l) {
			continue
		}
		links = append(links, l)
		if _, err := h.db.GetWikiPage(owner, l); errors.Is(err, database.ErrWikiNotFound) {
			missing = append(missing, l)
		}
	}
	back, err := h.db.WikiBacklinks(owner, p.Slug)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	backSlugs := make([]string, 0, len(back))
	for _, b := range back {
		backSlugs = append(backSlugs, b.Slug)
	}
	c.JSON(http.StatusOK, gin.H{"page": p, "links": nonNil(links), "missing": nonNil(missing),
		"backlinks": backSlugs, "sources": h.sources(owner, p.Sources)})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// sources turns a page's sources into what the apps show: the text, and
// for one citing a 文档区 document its id and current name (gone: missing).
func (h *WikiHandler) sources(owner string, sources []string) []gin.H {
	out := make([]gin.H, 0, len(sources))
	for _, s := range sources {
		item := gin.H{"text": s}
		if id := database.WikiSourceDocID(s); id > 0 {
			item["document_id"] = id
			if d, err := h.db.GetDocument(owner, id); err == nil && d.DeletedAt == nil {
				item["document_name"] = d.Name
			} else {
				item["missing"] = true
			}
		}
		out = append(out, item)
	}
	return out
}

func (h *WikiHandler) History(c *gin.Context) {
	revs, err := h.db.WikiRevisions(h.scope(c), strings.Join(strings.Fields(c.Query("slug")), " "))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"revisions": revs})
}

// Limits on a page written here, the same as the MCP tool's.
const (
	maxWikiSlugRunes   = 80
	maxWikiTitleRunes  = 100
	maxWikiBodyRunes   = 20000
	maxWikiSources     = 50
	maxWikiSourceRunes = 300
)

func (h *WikiHandler) Put(c *gin.Context) {
	var req struct {
		Slug    string   `json:"slug"`
		Title   string   `json:"title"`
		Kind    string   `json:"kind"`
		Body    string   `json:"body"`
		Sources []string `json:"sources"`
		BaseRev *int     `json:"base_rev"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	slug := strings.Join(strings.Fields(req.Slug), " ")
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = slug
	}
	var sources []string
	for _, s := range req.Sources {
		if s = strings.TrimSpace(s); s != "" {
			sources = append(sources, s)
		}
	}
	switch {
	case slug == "" || utf8.RuneCountInString(slug) > maxWikiSlugRunes ||
		strings.Contains(slug, "[[") || strings.Contains(slug, "]]") || strings.Contains(slug, "|"):
		c.JSON(http.StatusBadRequest, gin.H{"error": "页名不能为空、不能超过 80 字，不能含 [[ ]] |"})
		return
	case !slices.Contains(wikiKinds, req.Kind):
		c.JSON(http.StatusBadRequest, gin.H{"error": "kind 只能是 person、trip、place、project、topic"})
		return
	case strings.TrimSpace(req.Body) == "" || utf8.RuneCountInString(req.Body) > maxWikiBodyRunes:
		c.JSON(http.StatusBadRequest, gin.H{"error": "正文不能为空，最多 20000 字"})
		return
	case utf8.RuneCountInString(title) > maxWikiTitleRunes || len(sources) > maxWikiSources:
		c.JSON(http.StatusBadRequest, gin.H{"error": "标题最多 100 字，出处最多 50 条"})
		return
	case req.BaseRev == nil:
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少 base_rev（新建写 0）"})
		return
	}
	for _, s := range sources {
		if utf8.RuneCountInString(s) > maxWikiSourceRunes {
			c.JSON(http.StatusBadRequest, gin.H{"error": "每条出处最多 300 字"})
			return
		}
	}
	p, err := h.db.WriteWikiPage(&model.WikiPage{Slug: slug, Title: title, Kind: req.Kind, Body: req.Body, Sources: sources},
		h.scope(c), "用户", *req.BaseRev)
	if errors.Is(err, database.ErrWikiConflict) {
		c.JSON(http.StatusConflict, gin.H{"error": "这一页刚被改过，先看看新内容再改", "page": p})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, p)
}

func (h *WikiHandler) Delete(c *gin.Context) {
	baseRev, err := strconv.Atoi(c.Query("base_rev"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少 base_rev"})
		return
	}
	p, err := h.db.DeleteWikiPage(h.scope(c), strings.Join(strings.Fields(c.Query("slug")), " "), "用户", baseRev)
	switch {
	case errors.Is(err, database.ErrWikiNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "没有这一页"})
	case errors.Is(err, database.ErrWikiConflict):
		c.JSON(http.StatusConflict, gin.H{"error": "这一页刚被改过，先看看新内容再删", "page": p})
	case err != nil:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
	default:
		c.Status(http.StatusNoContent)
	}
}

// documentWikiRefs lists the wiki pages citing a document, for the 文档区's
// detail; none while the wiki is off.
func documentWikiRefs(db *database.DB, owner string, id int64) []gin.H {
	if !wikis.Enabled() {
		return []gin.H{}
	}
	pages, err := db.WikiPagesCitingDocument(owner, id)
	if err != nil {
		return []gin.H{}
	}
	out := make([]gin.H, 0, len(pages))
	for _, p := range pages {
		out = append(out, gin.H{"slug": p.Slug, "title": p.Title, "kind": p.Kind})
	}
	return out
}
