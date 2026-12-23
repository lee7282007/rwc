package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/claudearchive"
)

// Every host's Claude Code records (~/.claude/projects: transcripts and
// memory, from rwc or not) are kept on the 主节点's data drive too
// (package claudearchive):
//
//	<data_dir>/claude-records/<host>/projects/...

var (
	claudeStoresMu sync.Mutex
	claudeStores   = map[string]*claudearchive.Store{}
)

// claudeRecords is this node's copy, under its data folder only: without
// one there is nowhere to keep it (never the system disk).
func (h *AgentsHandler) claudeRecords() *claudearchive.Store {
	base := ""
	if h.cfg != nil {
		base = h.cfg.DataDir
	}
	claudeStoresMu.Lock()
	defer claudeStoresMu.Unlock()
	if s, ok := claudeStores[base]; ok {
		return s
	}
	s := claudearchive.OpenStore(base)
	claudeStores[base] = s
	return s
}

// ClaudeRecordsManifest: GET /agents/claude-records/manifest?host= →
// {files: {path: File}}.
func (h *AgentsHandler) ClaudeRecordsManifest(c *gin.Context) {
	m, err := h.claudeRecords().Manifest(c.Query("host"))
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error(), "code": "unavailable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"files": m})
}

// ClaudeRecordsPut: POST /agents/claude-records/put?host=&path=&offset=
// &check=&mtime=&final=1 with the piece as the body → {size}.
func (h *AgentsHandler) ClaudeRecordsPut(c *gin.Context) {
	offset, err1 := strconv.ParseInt(c.DefaultQuery("offset", "0"), 10, 64)
	mtime, err2 := strconv.ParseInt(c.DefaultQuery("mtime", "0"), 10, 64)
	if err1 != nil || err2 != nil || offset < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	body := http.MaxBytesReader(c.Writer, c.Request.Body, claudearchive.Piece+1<<20)
	size, err := h.claudeRecords().Write(claudearchive.Put{
		Host: c.Query("host"), Path: c.Query("path"), Offset: offset, Check: c.Query("check"),
		Mtime: mtime, Final: c.Query("final") == "1", Data: body,
	})
	switch {
	case errors.Is(err, claudearchive.ErrMismatch):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "mismatch"})
	case err != nil:
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "bad_request"})
	default:
		c.JSON(http.StatusOK, gin.H{"size": size})
	}
}

// claudeRemote is the 主节点's copy reached over 主机互联.
type claudeRemote struct {
	url    string
	client *http.Client
	token  func() string
}

func (r claudeRemote) do(ctx context.Context, method, u string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	if tok := r.token(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode == http.StatusConflict {
		return claudearchive.ErrMismatch
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(data, out)
}

func (r claudeRemote) Manifest(ctx context.Context, host string) (map[string]claudearchive.File, error) {
	var out struct {
		Files map[string]claudearchive.File `json:"files"`
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := r.do(cctx, http.MethodGet, r.url+"/api/agents/claude-records/manifest?host="+url.QueryEscape(host), nil, &out); err != nil {
		return nil, err
	}
	if out.Files == nil {
		out.Files = map[string]claudearchive.File{}
	}
	return out.Files, nil
}

func (r claudeRemote) Write(ctx context.Context, p claudearchive.Put) (int64, error) {
	q := url.Values{}
	q.Set("host", p.Host)
	q.Set("path", p.Path)
	q.Set("offset", strconv.FormatInt(p.Offset, 10))
	q.Set("mtime", strconv.FormatInt(p.Mtime, 10))
	if p.Check != "" {
		q.Set("check", p.Check)
	}
	if p.Final {
		q.Set("final", "1")
	}
	var out struct {
		Size int64 `json:"size"`
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	err := r.do(cctx, http.MethodPost, r.url+"/api/agents/claude-records/put?"+q.Encode(), p.Data, &out)
	return out.Size, err
}

// startClaudeRecords keeps the 主节点's copy of this host's Claude Code
// records current, every 10 minutes, until ctx ends.
func (h *AgentsHandler) startClaudeRecords(ctx context.Context, m *agents.Manager) {
	p := &claudearchive.Pusher{
		Root: m.ClaudeProjects,
		Target: func() (string, claudearchive.Remote, bool) {
			u, self, name, ok := storeTarget(h)
			if !ok {
				return "", nil, false
			}
			if self {
				return name, claudearchive.Local{S: h.claudeRecords()}, true
			}
			return name, claudeRemote{url: u, client: meshClient(h.cfg), token: func() string { return h.cfg.AccessToken }}, true
		},
		Logf: log.Printf,
	}
	go p.Run(ctx)
}
