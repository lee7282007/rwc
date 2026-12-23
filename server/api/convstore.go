package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/model"
)

// Every conversation is kept on the 主节点 too (the owner, 2026-12-01: a
// conversation must not vanish from the lists because its host is away, and
// can go on on another host). Each host pushes its conversations there —
// the thread, its entries, and Claude Code's session file — into
//
//	<data_dir>/conversations/<host>/<thread>/{meta.json,events.jsonl,session.jsonl}
//
// The lists show a host's conversations from this copy while the host is
// offline; one of them can be moved on to an online host from it.

var (
	storeHostRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,127}$`)
	storeIDRe   = regexp.MustCompile(`^t_[A-Za-z0-9]{6,64}$`)
)

// storedMeta is a conversation's meta.json on the 主节点.
type storedMeta struct {
	Host    string            `json:"host"`
	Project string            `json:"project,omitempty"`
	Thread  model.AgentThread `json:"thread"`
	// Seq is the newest entry stored.
	Seq int64 `json:"seq"`
	// SessionMtime is the change time (Unix ms) of the session file stored.
	SessionMtime int64 `json:"session_mtime,omitempty"`
	// MovedTo is where it went on from this copy ("host/thread"); the host
	// it came from files its own away when it is back.
	MovedTo  string    `json:"moved_to,omitempty"`
	PushedAt time.Time `json:"pushed_at"`
}

type convStore struct {
	mu  sync.Mutex
	dir string
}

var (
	convStoresMu sync.Mutex
	convStores   = map[string]*convStore{}
)

// conversationStore is this node's store, under its data folder.
func (h *AgentsHandler) conversationStore() *convStore {
	base := ""
	if h.cfg != nil {
		base = h.cfg.DataDir
	}
	if base == "" {
		base = stateDirForStore()
	}
	dir := filepath.Join(base, "conversations")
	convStoresMu.Lock()
	defer convStoresMu.Unlock()
	if s, ok := convStores[dir]; ok {
		return s
	}
	s := &convStore{dir: dir}
	convStores[dir] = s
	return s
}

// stateDirForStore is where a node without a data folder keeps it.
var stateDirForStore = func() string {
	if d := os.Getenv("RWC_STATE_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".rwc")
}

func (s *convStore) path(host, id string) (string, error) {
	if !storeHostRe.MatchString(host) || !storeIDRe.MatchString(id) {
		return "", errors.New("主机或对话编号不对")
	}
	return filepath.Join(s.dir, host, id), nil
}

func (s *convStore) readMeta(dir string) (*storedMeta, error) {
	b, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return nil, err
	}
	var m storedMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// storePush is one push of a conversation from its host.
type storePush struct {
	Host    string             `json:"host"`
	Project string             `json:"project"`
	Thread  model.AgentThread  `json:"thread"`
	Events  []model.AgentEvent `json:"events"`
	// Session, when set, is the whole session file as of SessionMtime.
	Session      *string `json:"session,omitempty"`
	SessionMtime int64   `json:"session_mtime,omitempty"`
}

// storeAck is what the 主节点 holds of a conversation.
type storeAck struct {
	Seq          int64  `json:"seq"`
	SessionMtime int64  `json:"session_mtime"`
	MovedTo      string `json:"moved_to,omitempty"`
}

// put stores a push: the thread as it is now, the entries after those
// already stored (a push again is harmless), and the session when sent.
func (s *convStore) put(p storePush) (storeAck, error) {
	dir, err := s.path(p.Host, p.Thread.ID)
	if err != nil {
		return storeAck{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return storeAck{}, err
	}
	meta, err := s.readMeta(dir)
	if err != nil {
		meta = &storedMeta{Host: p.Host}
	}
	sort.Slice(p.Events, func(i, j int) bool { return p.Events[i].Seq < p.Events[j].Seq })
	var buf bytes.Buffer
	for _, e := range p.Events {
		if e.Seq <= meta.Seq {
			continue
		}
		line, err := json.Marshal(e)
		if err != nil {
			return storeAck{}, err
		}
		buf.Write(line)
		buf.WriteByte('\n')
		meta.Seq = e.Seq
	}
	if buf.Len() > 0 {
		f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return storeAck{}, err
		}
		_, werr := f.Write(buf.Bytes())
		cerr := f.Close()
		if werr != nil || cerr != nil {
			return storeAck{}, errors.Join(werr, cerr)
		}
	}
	if p.Session != nil {
		if err := writeFileAtomic(filepath.Join(dir, "session.jsonl"), []byte(*p.Session)); err != nil {
			return storeAck{}, err
		}
		meta.SessionMtime = p.SessionMtime
	}
	if p.Project != "" {
		meta.Project = p.Project
	}
	meta.Thread = p.Thread
	meta.Thread.Live = false
	meta.PushedAt = time.Now().UTC()
	b, _ := json.Marshal(meta)
	if err := writeFileAtomic(filepath.Join(dir, "meta.json"), b); err != nil {
		return storeAck{}, err
	}
	return storeAck{Seq: meta.Seq, SessionMtime: meta.SessionMtime, MovedTo: meta.MovedTo}, nil
}

// acks is what the 主节点 holds of host's conversations.
func (s *convStore) acks(host string) (map[string]storeAck, error) {
	if !storeHostRe.MatchString(host) {
		return nil, errors.New("主机名不对")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]storeAck{}
	entries, err := os.ReadDir(filepath.Join(s.dir, host))
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	for _, e := range entries {
		if m, err := s.readMeta(filepath.Join(s.dir, host, e.Name())); err == nil {
			out[m.Thread.ID] = storeAck{Seq: m.Seq, SessionMtime: m.SessionMtime, MovedTo: m.MovedTo}
		}
	}
	return out, nil
}

// list is every stored conversation of every host, newest first.
func (s *convStore) list() ([]storedMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []storedMeta
	hosts, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	for _, h := range hosts {
		if !h.IsDir() {
			continue
		}
		threads, err := os.ReadDir(filepath.Join(s.dir, h.Name()))
		if err != nil {
			continue
		}
		for _, t := range threads {
			if m, err := s.readMeta(filepath.Join(s.dir, h.Name(), t.Name())); err == nil {
				out = append(out, *m)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Thread.UpdatedAt.After(out[j].Thread.UpdatedAt) })
	return out, nil
}

// view is a stored conversation as the conversation page reads one.
func (s *convStore) view(host, id string, after int64) (*agents.View, *storedMeta, error) {
	dir, err := s.path(host, id)
	if err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, err := s.readMeta(dir)
	if err != nil {
		return nil, nil, agents.ErrNotFound
	}
	evs := []model.AgentEvent{}
	if f, err := os.Open(filepath.Join(dir, "events.jsonl")); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			var e model.AgentEvent
			if json.Unmarshal(sc.Bytes(), &e) == nil && e.Seq > after {
				evs = append(evs, e)
			}
		}
		f.Close()
	}
	// Gone on from this copy: a last notice says where, as a move by its
	// own host does, so the page follows it there.
	if to := strings.SplitN(meta.MovedTo, "/", 2); len(to) == 2 && meta.Seq+1 > after {
		d, _ := json.Marshal(map[string]any{
			"text":     "已转到 " + to[0] + " 接着做，在那里继续这个对话",
			"moved_to": map[string]string{"host": to[0], "thread": to[1]},
		})
		evs = append(evs, model.AgentEvent{Seq: meta.Seq + 1, Kind: model.AgentEvNotice, Data: d, At: meta.PushedAt})
	}
	t := meta.Thread
	return &agents.View{Thread: &t, Events: evs}, meta, nil
}

func (s *convStore) session(host, id string) ([]byte, error) {
	dir, err := s.path(host, id)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, "session.jsonl"))
}

func (s *convStore) markMoved(host, id, to string) error {
	dir, err := s.path(host, id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, err := s.readMeta(dir)
	if err != nil {
		return err
	}
	meta.MovedTo = to
	meta.Thread.Archived = true
	b, _ := json.Marshal(meta)
	return writeFileAtomic(filepath.Join(dir, "meta.json"), b)
}

// ── Routes, on the 主节点 ───────────────────────────────────────────────

// StorePush: POST /agents/store/push storePush → storeAck.
func (h *AgentsHandler) StorePush(c *gin.Context) {
	var p storePush
	if err := c.ShouldBindJSON(&p); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	ack, err := h.conversationStore().put(p)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "bad_request"})
		return
	}
	c.JSON(http.StatusOK, ack)
}

// StoreAcks: GET /agents/store/acks?host= → {threads: {id: storeAck}}.
func (h *AgentsHandler) StoreAcks(c *gin.Context) {
	acks, err := h.conversationStore().acks(c.Query("host"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "bad_request"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"threads": acks})
}

// StoreList: GET /agents/store → {threads: [{host, project, thread}]}.
func (h *AgentsHandler) StoreList(c *gin.Context) {
	all, err := h.conversationStore().list()
	if err != nil {
		h.fail(c, err)
		return
	}
	out := make([]gin.H, 0, len(all))
	for _, m := range all {
		out = append(out, gin.H{"host": m.Host, "project": m.Project, "thread": m.Thread, "moved_to": m.MovedTo})
	}
	c.JSON(http.StatusOK, gin.H{"threads": out})
}

// StoreView: GET /agents/store/:host/:id?after= → the conversation as kept.
func (h *AgentsHandler) StoreView(c *gin.Context) {
	v, _, err := h.conversationStore().view(c.Param("host"), c.Param("id"), int64Param(c, "after", 0))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

// StoreMove: POST /agents/store/:host/:id/move {host} → 202; the kept
// conversation goes on on host, from its stored session, without its own
// host. Its copy here says where it went.
func (h *AgentsHandler) StoreMove(c *gin.Context) {
	var body struct {
		Host string `json:"host"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.Host) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "要说清楚转到哪台电脑", "code": "bad_request"})
		return
	}
	from, id := c.Param("host"), c.Param("id")
	st := h.conversationStore()
	_, meta, err := st.view(from, id, 1<<62)
	if err != nil {
		h.fail(c, err)
		return
	}
	if meta.MovedTo != "" {
		c.JSON(http.StatusConflict, gin.H{"error": "这个对话已经转到 " + meta.MovedTo, "code": "moved"})
		return
	}
	if meta.Project == "" || meta.Thread.ProviderSession == "" {
		c.JSON(http.StatusConflict, gin.H{"error": "这个对话没有可以接着做的记录（不在项目里，或还没真正开始）", "code": "no_session"})
		return
	}
	session, err := st.session(from, id)
	if err != nil || len(session) == 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "主节点上还没有这个对话的完整记录", "code": "no_session"})
		return
	}
	mv := &hostMover{h: h, client: meshClient(h.cfg), token: func() string { return h.cfg.AccessToken }}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Minute)
	defer cancel()
	host, thread, err := mv.moveStored(ctx, meta, session, body.Host)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "没能转过去：" + err.Error(), "code": "move_failed"})
		return
	}
	_ = st.markMoved(from, id, host+"/"+thread)
	c.JSON(http.StatusOK, gin.H{"host": host, "thread": thread})
}

// moveStored starts a kept conversation on host target.
func (mv *hostMover) moveStored(ctx context.Context, meta *storedMeta, session []byte, target string) (string, string, error) {
	hosts := mv.hosts
	if hosts == nil {
		hosts = (meshhosts.Mesh{}).List
	}
	for _, host := range hosts() {
		if !sameHostName(host.Name, target) {
			continue
		}
		if host.Self {
			return mv.takeoverHere(meta, session, host.Name)
		}
		if !host.Online || host.Port == 0 {
			return "", "", fmt.Errorf("%s 不在线", host.Name)
		}
		c := moveCandidate{name: host.Name, url: "http://" + net.JoinHostPort(host.Name, strconv.Itoa(host.Port)), left: -1}
		if reason := mv.check(ctx, &c, meta.Project); reason != "" {
			return "", "", errors.New(host.Name + " " + reason)
		}
		var t struct {
			ID string `json:"id"`
		}
		err := mv.call(ctx, http.MethodPost, c.url+"/api/agents/takeover", mv.takeoverRequest(meta, session, c.folder), &t)
		if err != nil || t.ID == "" {
			return "", "", fmt.Errorf("%s 没接成：%v", host.Name, err)
		}
		return host.Name, t.ID, nil
	}
	return "", "", fmt.Errorf("主机互联里没有 %s", target)
}

func (mv *hostMover) takeoverRequest(meta *storedMeta, session []byte, folder string) agents.TakeoverRequest {
	t := meta.Thread
	return agents.TakeoverRequest{
		CommandID:  "store-move:" + meta.Host + ":" + t.ID + ":" + t.ProviderSession,
		Cwd:        folder,
		Session:    t.ProviderSession,
		Transcript: string(session),
		From:       meta.Host,
		FromCwd:    t.Cwd,
		Mode:       t.Mode,
		Model:      t.Model,
		Effort:     t.Effort,
		Title:      t.Title,
		Picked:     true,
	}
}

// takeoverHere starts the kept conversation on this host, the 主节点.
func (mv *hostMover) takeoverHere(meta *storedMeta, session []byte, self string) (string, string, error) {
	_, folders, err := mv.h.folders()
	if err != nil {
		return "", "", err
	}
	folder := folders[meta.Project]
	if folder == "" {
		return "", "", errors.New(self + " 还没有这个项目的文件夹")
	}
	t, err := mv.h.mgr().Takeover(mv.takeoverRequest(meta, session, folder))
	if err != nil {
		return "", "", err
	}
	return self, t.ID, nil
}

// ── Pushing, on every host ─────────────────────────────────────────────

// storePusher keeps the 主节点's copy of this host's conversations current.
type storePusher struct {
	h      *AgentsHandler
	m      *agents.Manager
	client *http.Client
	// acked is what the 主节点 holds, by thread; nil until read from it.
	acked map[string]storeAck
	// sent is each thread as last pushed: a rename or an archive changes
	// no entry, and still goes.
	sent map[string]string
}

// startStorePusher pushes this host's conversations to the 主节点 as they
// change, all of them first (the old ones too), until ctx ends.
func (h *AgentsHandler) startStorePusher(ctx context.Context, m *agents.Manager) {
	p := &storePusher{h: h, m: m, client: meshClient(h.cfg), sent: map[string]string{}}
	go p.run(ctx)
}

// storeTarget is where this host's pushes go: the 主节点 (self when this is
// it), and this host's name.
var storeTarget = func(h *AgentsHandler) (url string, self bool, name string, ok bool) {
	for _, host := range (meshhosts.Mesh{}).List() {
		if host.Self {
			name = host.Name
		}
	}
	for _, host := range (meshhosts.Mesh{}).List() {
		if host.Role != "primary" {
			continue
		}
		if host.Self {
			return "", true, name, name != ""
		}
		if !host.Online || host.Port == 0 {
			return "", false, name, false
		}
		return "http://" + net.JoinHostPort(host.Name, strconv.Itoa(host.Port)), false, name, name != ""
	}
	return "", false, name, false
}

func (p *storePusher) run(ctx context.Context) {
	var version int64 = -1
	for ctx.Err() == nil {
		if err := p.pushAll(ctx); err != nil {
			log.Printf("agents: keeping conversations on the 主节点: %v", err)
			p.acked = nil // read again: the 主节点 may have restarted or changed
			p.sent = map[string]string{}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
			continue
		}
		_, v, err := p.m.WaitList(ctx, version, 2*time.Minute)
		if err == nil {
			version = v
		}
		// A burst of changes goes in one push.
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (p *storePusher) pushAll(ctx context.Context) error {
	url, self, name, ok := storeTarget(p.h)
	if !ok {
		return nil // no 主节点 reachable now: the next change tries again
	}
	if p.acked == nil {
		acks, err := p.readAcks(ctx, url, self, name)
		if err != nil {
			return err
		}
		p.acked = acks
	}
	threads, _, err := p.m.List()
	if err != nil {
		return err
	}
	_, folders, _ := p.h.folders()
	for _, t := range threads {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ack := p.acked[t.ID]
		if ack.MovedTo != "" {
			// Gone on elsewhere while this host was away: file this copy away.
			if !t.Archived {
				_, _ = p.m.Archive(t.ID, true)
			}
			continue
		}
		size, mtime, hasSession := p.m.SessionStat(t.ID)
		newSession := hasSession && mtime > ack.SessionMtime && t.Status != agents.StatusRunning
		t.Live = false
		tj, _ := json.Marshal(t)
		_, known := p.acked[t.ID]
		if known && t.LastSeq <= ack.Seq && !newSession && p.sent[t.ID] == string(tj) {
			continue
		}
		push := storePush{Host: name, Thread: t, Project: projectOf(folders, t.Cwd)}
		for after := ack.Seq; ; {
			evs, err := p.m.EventsAfter(t.ID, after, 500)
			if err != nil {
				return err
			}
			push.Events = append(push.Events, evs...)
			if len(evs) < 500 {
				break
			}
			after = evs[len(evs)-1].Seq
		}
		if newSession && size < 64<<20 {
			if data, err := p.m.SessionData(t.ID); err == nil {
				s := string(data)
				push.Session, push.SessionMtime = &s, mtime
			}
		}
		got, err := p.send(ctx, url, self, push)
		if err != nil {
			return fmt.Errorf("%s: %w", t.ID, err)
		}
		p.acked[t.ID] = got
		p.sent[t.ID] = string(tj)
	}
	return nil
}

// projectOf is the project whose folder on this host is cwd, "" for none.
func projectOf(folders map[string]string, cwd string) string {
	for name, dir := range folders {
		if samePath(dir, cwd) {
			return name
		}
	}
	return ""
}

func (p *storePusher) readAcks(ctx context.Context, url string, self bool, name string) (map[string]storeAck, error) {
	if self {
		return p.h.conversationStore().acks(name)
	}
	var out struct {
		Threads map[string]storeAck `json:"threads"`
	}
	mv := &hostMover{h: p.h, client: p.client, token: func() string { return p.h.cfg.AccessToken }}
	if err := mv.call(ctx, http.MethodGet, url+"/api/agents/store/acks?host="+name, nil, &out); err != nil {
		return nil, err
	}
	if out.Threads == nil {
		out.Threads = map[string]storeAck{}
	}
	return out.Threads, nil
}

func (p *storePusher) send(ctx context.Context, url string, self bool, push storePush) (storeAck, error) {
	if self {
		return p.h.conversationStore().put(push)
	}
	var ack storeAck
	mv := &hostMover{h: p.h, client: p.client, token: func() string { return p.h.cfg.AccessToken }}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	err := mv.call(cctx, http.MethodPost, url+"/api/agents/store/push", push, &ack)
	return ack, err
}
