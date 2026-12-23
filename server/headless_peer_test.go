package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lee7282007/rwc/server/config"
)

// With the AI off, a server still answers what another host needs to see
// its screen, and nothing else: no terminal, no AI, no setup.
func TestHeadlessPeerRouterOffersOnlyRemoteDesktop(t *testing.T) {
	r := headlessPeerRouter(&config.Config{UserID: "owner"}, nil)
	for path, want := range map[string]int{
		"/api/system/status":          http.StatusOK,
		"/api/mesh/rustdesk/password": http.StatusUnauthorized,
		"/api/terminal/ws":            http.StatusNotFound,
		"/api/agents":                 http.StatusNotFound,
		"/api/mesh/rustdesk":          http.StatusNotFound,
		"/api/mesh/desktop":           http.StatusNotFound,
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != want {
			t.Errorf("GET %s = %d, want %d", path, w.Code, want)
		}
	}
}
