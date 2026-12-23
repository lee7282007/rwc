package main

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// The login-code limits count by address, so a caller must not be able to
// pick its own by sending X-Forwarded-For.
func TestClientAddressCannotBeForged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for name, tc := range map[string]struct{ remote, forwarded, want string }{
		"direct":        {"203.0.113.9:5000", "", "203.0.113.9"},
		"direct, lying": {"203.0.113.9:5000", "198.51.100.1", "203.0.113.9"},
		"behind nginx":  {"127.0.0.1:5000", "203.0.113.9", "203.0.113.9"},
		"docker nginx":  {"172.18.0.1:5000", "203.0.113.9", "203.0.113.9"},
		"nginx, lying":  {"172.18.0.1:5000", "198.51.100.1, 203.0.113.9", "203.0.113.9"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newEngine()
			var got string
			r.GET("/ip", func(c *gin.Context) { got = c.ClientIP() })
			req := httptest.NewRequest("GET", "/ip", nil)
			req.RemoteAddr = tc.remote
			if tc.forwarded != "" {
				req.Header.Set("X-Forwarded-For", tc.forwarded)
			}
			r.ServeHTTP(httptest.NewRecorder(), req)
			if got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}
