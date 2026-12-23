package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLoggingInFromATerminalOnTheServer(t *testing.T) {
	var finished map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Local-Token") != "tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/agents/claude-login/start":
			json.NewEncoder(w).Encode(map[string]string{"id": "t_1", "url": "https://claude.com/cai/oauth/authorize?code=true"})
		case "/api/agents/claude-login/finish":
			json.NewDecoder(r.Body).Decode(&finished)
			exp := time.Date(2027, 11, 16, 12, 0, 0, 0, time.Local)
			json.NewEncoder(w).Encode(map[string]any{"has_token": true, "label": finished["label"], "expires_at": exp})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := &agentsClient{base: srv.URL + "/api/agents", token: "tok", http: srv.Client()}

	var opened string
	var out bytes.Buffer
	code := claudeLogin(c, strings.NewReader("  abc#def \n家里的号\n"), &out, func(u string) { opened = u })
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if opened != "https://claude.com/cai/oauth/authorize?code=true" || !strings.Contains(out.String(), opened) {
		t.Fatalf("link not shown or opened: %q", out.String())
	}
	if finished["id"] != "t_1" || finished["code"] != "abc#def" || finished["label"] != "家里的号" {
		t.Fatalf("finish got %v", finished)
	}
	if !strings.Contains(out.String(), "家里的号，2027年11月16日到期") {
		t.Fatalf("result: %s", out.String())
	}
}

func TestAServerLeavesItsTerminalTheWayIn(t *testing.T) {
	home := t.TempDir()
	if err := writeLocalAccess(home, nil, localAccess{Port: 18081, Token: "secret"}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(localAccessPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v: others could read the token", st.Mode().Perm())
	}
	t.Setenv("HOME", home)
	c, err := newLocalAgentsClient()
	if err != nil {
		t.Fatal(err)
	}
	if c.base != "http://127.0.0.1:18081/api/agents" || c.token != "secret" {
		t.Fatalf("client %+v", c)
	}
}
