package projsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Base is where the 主节点 serves projects to the other hosts.
const Base = "/api/agents/project-sync/"

// HTTPRemote is the 主节点's rwc API.
type HTTPRemote struct {
	URL    string // http://name:port
	Client *http.Client
	Token  string
}

func (h *HTTPRemote) url(project, what string) string {
	return h.URL + Base + url.PathEscape(project) + "/" + what
}

func (h *HTTPRemote) do(ctx context.Context, method, u, ctype string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if h.Token != "" {
		req.Header.Set("Authorization", "Bearer "+h.Token)
	}
	resp, err := h.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 == 2 {
		return resp, nil
	}
	defer resp.Body.Close()
	var e struct {
		Error  string `json:"error"`
		Holder string `json:"holder"`
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = json.Unmarshal(data, &e)
	switch {
	case resp.StatusCode == http.StatusConflict && e.Holder != "":
		return nil, &HeldError{Holder: e.Holder}
	case resp.StatusCode == http.StatusNotFound && e.Error == ErrNoProject.Error():
		return nil, ErrNoProject
	case e.Error != "":
		return nil, errors.New(e.Error)
	}
	return nil, fmt.Errorf("主节点回答 HTTP %d", resp.StatusCode)
}

// callTimeout bounds the small calls, so a stalled 主机互联 cannot hold up
// a turn; file streams run on the caller's deadline.
const callTimeout = 2 * time.Minute

func (h *HTTPRemote) json(ctx context.Context, method, u string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var body io.Reader
	ctype := ""
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, ctype = bytes.NewReader(b), "application/json"
	}
	resp, err := h.do(ctx, method, u, ctype, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (h *HTTPRemote) Manifest(ctx context.Context, project string) ([]Entry, error) {
	var out struct {
		Entries []Entry `json:"entries"`
	}
	err := h.json(ctx, http.MethodGet, h.url(project, "manifest"), nil, &out)
	return out.Entries, err
}

func (h *HTTPRemote) Fetch(ctx context.Context, project string, paths []string) (io.ReadCloser, error) {
	b, _ := json.Marshal(map[string]any{"paths": paths})
	resp, err := h.do(ctx, http.MethodPost, h.url(project, "fetch"), "application/json", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (h *HTTPRemote) Push(ctx context.Context, project, holder string, body io.Reader) (PushResult, error) {
	var out PushResult
	resp, err := h.do(ctx, http.MethodPost, h.url(project, "push")+"?holder="+url.QueryEscape(holder), "application/x-tar", body)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

func (h *HTTPRemote) Lease(ctx context.Context, project, holder string, ttl time.Duration) error {
	return h.json(ctx, http.MethodPost, h.url(project, "lease"), map[string]any{"holder": holder, "ttl_s": int(ttl.Seconds())}, nil)
}

func (h *HTTPRemote) Release(ctx context.Context, project, holder string) error {
	return h.json(ctx, http.MethodPost, h.url(project, "release"), map[string]any{"holder": holder}, nil)
}

func (h *HTTPRemote) Memory(ctx context.Context, project string) (map[string]string, error) {
	var out struct {
		Files map[string]string `json:"files"`
	}
	err := h.json(ctx, http.MethodGet, h.url(project, "memory"), nil, &out)
	return out.Files, err
}

func (h *HTTPRemote) PutMemory(ctx context.Context, project, file string, content []byte) error {
	u := h.URL + "/api/agents/project-registry/" + url.PathEscape(project) + "/memory/" + url.PathEscape(file)
	return h.json(ctx, http.MethodPut, u, map[string]string{"content": string(content)}, nil)
}
