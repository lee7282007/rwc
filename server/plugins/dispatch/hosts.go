package dispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/model"
)

// The assistant reaches each host's 电脑上的 AI (/api/agents) over 主机互联,
// with the account's own login, exactly as the phone would.

// Host and Hosts are the core's (package meshhosts), named here as the
// assistant has always called them.
type (
	Host  = meshhosts.Host
	Hosts = meshhosts.Hosts
)

// Agents is a host's 电脑上的 AI.
type Agents interface {
	Info(ctx context.Context, h Host) (*agents.HostInfo, error)
	Projects(ctx context.Context, h Host) ([]agents.Project, error)
	Create(ctx context.Context, h Host, req agents.CreateRequest) (*model.AgentThread, error)
	Send(ctx context.Context, h Host, thread, commandID, text string) (*model.AgentThread, error)
	View(ctx context.Context, h Host, thread string, after, pv int64, wait time.Duration) (*agents.View, error)
	Respond(ctx context.Context, h Host, thread, requestID string, d agents.Decision) (*model.AgentThread, error)
	Interrupt(ctx context.Context, h Host, thread string) (*model.AgentThread, error)
	// Threads are the host's rwc conversations; Sessions the Claude
	// Code conversations found on its disk (desktop app, terminal), which
	// Continue carries on as a rwc conversation.
	Threads(ctx context.Context, h Host) ([]model.AgentThread, error)
	Sessions(ctx context.Context, h Host) ([]agents.DiskSession, error)
	Continue(ctx context.Context, h Host, session string, force bool) (*model.AgentThread, error)
}

// HostError is a host's own refusal, with its code (operate_disabled, …).
type HostError struct {
	Code string
	Msg  string
}

func (e *HostError) Error() string { return e.Msg }

// HTTPAgents calls /api/agents on a host through a dialer (主机互联 in the
// node, a test listener in tests) with the account login.
type HTTPAgents struct {
	Dial  func(ctx context.Context, host string, port int) (net.Conn, error)
	Token func() string
	http  *http.Client
}

func NewHTTPAgents(dial func(ctx context.Context, host string, port int) (net.Conn, error), token func() string) *HTTPAgents {
	a := &HTTPAgents{Dial: dial, Token: token}
	a.http = &http.Client{Transport: a.Transport(), Timeout: 60 * time.Second}
	return a
}

// Transport dials "host:port" URLs through a.Dial.
func (a *HTTPAgents) Transport() http.RoundTripper { return meshhosts.Transport(a.Dial) }

func (a *HTTPAgents) do(ctx context.Context, h Host, method, path string, body, out any) error {
	if h.Port == 0 {
		return &HostError{Code: "no_service", Msg: h.Name + " 上没有运行 rwc 桌面端，还不能在上面派任务"}
	}
	var rd io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, meshhosts.BaseURL(h)+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if t := a.Token(); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := a.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &HostError{Code: "offline", Msg: "连不上 " + h.Name + "：" + err.Error()}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Error == "" {
			e.Error = fmt.Sprintf("%s 返回 %d", h.Name, resp.StatusCode)
		}
		if resp.StatusCode == http.StatusNotFound && e.Code == "" {
			e.Code, e.Error = "unsupported", h.Name+" 上的 rwc 太旧，还没有 AI 对话"
		}
		return &HostError{Code: e.Code, Msg: e.Error}
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func seg(s string) string { return url.PathEscape(s) }

func (a *HTTPAgents) Info(ctx context.Context, h Host) (*agents.HostInfo, error) {
	var out struct {
		Host agents.HostInfo `json:"host"`
	}
	if err := a.do(ctx, h, http.MethodGet, "/api/agents", nil, &out); err != nil {
		return nil, err
	}
	return &out.Host, nil
}

func (a *HTTPAgents) Projects(ctx context.Context, h Host) ([]agents.Project, error) {
	var out struct {
		Projects []agents.Project `json:"projects"`
	}
	err := a.do(ctx, h, http.MethodGet, "/api/agents/projects", nil, &out)
	return out.Projects, err
}

func (a *HTTPAgents) Create(ctx context.Context, h Host, req agents.CreateRequest) (*model.AgentThread, error) {
	var t model.AgentThread
	if err := a.do(ctx, h, http.MethodPost, "/api/agents/threads", req, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func (a *HTTPAgents) Send(ctx context.Context, h Host, thread, commandID, text string) (*model.AgentThread, error) {
	var t model.AgentThread
	err := a.do(ctx, h, http.MethodPost, "/api/agents/threads/"+seg(thread)+"/messages",
		map[string]string{"command_id": commandID, "text": text}, &t)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (a *HTTPAgents) View(ctx context.Context, h Host, thread string, after, pv int64, wait time.Duration) (*agents.View, error) {
	q := url.Values{"after": {strconv.FormatInt(after, 10)}, "pv": {strconv.FormatInt(pv, 10)}}
	if s := int(wait / time.Second); s > 0 {
		q.Set("wait", strconv.Itoa(s))
	}
	var v agents.View
	if err := a.do(ctx, h, http.MethodGet, "/api/agents/threads/"+seg(thread)+"?"+q.Encode(), nil, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func (a *HTTPAgents) Respond(ctx context.Context, h Host, thread, requestID string, d agents.Decision) (*model.AgentThread, error) {
	var t model.AgentThread
	if err := a.do(ctx, h, http.MethodPost, "/api/agents/threads/"+seg(thread)+"/requests/"+seg(requestID), d, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func (a *HTTPAgents) Interrupt(ctx context.Context, h Host, thread string) (*model.AgentThread, error) {
	var t model.AgentThread
	if err := a.do(ctx, h, http.MethodPost, "/api/agents/threads/"+seg(thread)+"/interrupt", nil, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func (a *HTTPAgents) Threads(ctx context.Context, h Host) ([]model.AgentThread, error) {
	var out struct {
		Threads []model.AgentThread `json:"threads"`
	}
	err := a.do(ctx, h, http.MethodGet, "/api/agents", nil, &out)
	return out.Threads, err
}

func (a *HTTPAgents) Sessions(ctx context.Context, h Host) ([]agents.DiskSession, error) {
	var out struct {
		Sessions []agents.DiskSession `json:"sessions"`
	}
	err := a.do(ctx, h, http.MethodGet, "/api/agents/sessions", nil, &out)
	return out.Sessions, err
}

func (a *HTTPAgents) Continue(ctx context.Context, h Host, session string, force bool) (*model.AgentThread, error) {
	var t model.AgentThread
	err := a.do(ctx, h, http.MethodPost, "/api/agents/sessions/"+seg(session)+"/continue", map[string]bool{"force": force}, &t)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// Proxy passes the phone's /api/agents requests for host h through this
// node, which the phone is paired with, so a dispatched conversation on
// any host opens in the phone's usual conversation screen. path is the
// part from /api/agents on. The phone's own credentials stay here; the
// host sees the account login, and its own phone-control switch applies.
func (a *HTTPAgents) Proxy(h Host, path string) http.Handler {
	return meshhosts.Proxy(h, path, a.Transport(), a.Token)
}
