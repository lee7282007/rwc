package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/registry/database"
)

// recordingSender keeps the codes that would have gone out by SMS.
type recordingSender struct{ codes []string }

func (s *recordingSender) Send(phone, code string) error {
	s.codes = append(s.codes, code)
	return nil
}

// loginRoutes are the two ways in: the apps and the web console. Both share
// one set of codes, so both must obey the same limits.
var loginRoutes = map[string]struct{ send, login string }{
	"app":     {"/api/auth/send-code", "/api/auth/login"},
	"console": {"/console/api/send-code", "/console/api/login"},
}

func newLoginRouter(t *testing.T) (*gin.Engine, *recordingSender) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.CreateUser(&database.User{ID: "u1", Phone: "13800000001", NetworkUser: "pb_u1"}); err != nil {
		t.Fatalf("create user: %v", err)
	}
	sender := &recordingSender{}
	auth := NewAuthHandler(db, sender, "secret")
	web := NewWebHandler(db, sender, "secret", nil)
	r := gin.New()
	r.POST("/api/auth/send-code", auth.SendCode)
	r.POST("/api/auth/login", auth.Login)
	r.POST("/console/api/send-code", web.SendCode)
	r.POST("/console/api/login", web.Login)
	return r, sender
}

func postJSON(r *gin.Engine, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func wrongCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func TestSendCodeRefusesASecondCodeRightAway(t *testing.T) {
	for name, route := range loginRoutes {
		t.Run(name, func(t *testing.T) {
			r, sender := newLoginRouter(t)
			if w := postJSON(r, route.send, `{"phone":"13800000001"}`); w.Code != http.StatusOK {
				t.Fatalf("first send: %d %s", w.Code, w.Body)
			}
			w := postJSON(r, route.send, `{"phone":"13800000001"}`)
			if w.Code != http.StatusTooManyRequests {
				t.Errorf("second send: got %d, want 429", w.Code)
			}
			if w.Header().Get("Retry-After") == "" {
				t.Errorf("second send: no Retry-After")
			}
			if len(sender.codes) != 1 {
				t.Errorf("sent %d messages, want 1", len(sender.codes))
			}
		})
	}
}

func TestSendCodeRefusesAnythingButAPlainPhoneNumber(t *testing.T) {
	// Each spelling of one number would otherwise get its own allowance.
	for name, route := range loginRoutes {
		for _, phone := range []string{"+8613800000001", "8613800000001", " 13800000001", "138-0000-0001", "1380000000", "abc"} {
			t.Run(name+"/"+phone, func(t *testing.T) {
				r, sender := newLoginRouter(t)
				if w := postJSON(r, route.send, `{"phone":"`+phone+`"}`); w.Code != http.StatusBadRequest {
					t.Errorf("got %d, want 400", w.Code)
				}
				if len(sender.codes) != 0 {
					t.Errorf("a message was sent")
				}
			})
		}
	}
}

func TestLoginStopsAcceptingACodeAfterFiveWrongGuesses(t *testing.T) {
	for name, route := range loginRoutes {
		t.Run(name, func(t *testing.T) {
			r, sender := newLoginRouter(t)
			postJSON(r, route.send, `{"phone":"13800000001"}`)
			code := sender.codes[0]
			for i := 0; i < 5; i++ {
				postJSON(r, route.login, `{"phone":"13800000001","code":"`+wrongCode(code)+`"}`)
			}
			if w := postJSON(r, route.login, `{"phone":"13800000001","code":"`+code+`"}`); w.Code != http.StatusUnauthorized {
				t.Errorf("right code after five wrong ones: got %d, want 401", w.Code)
			}
		})
	}
}

func TestLoginStillWorksAfterFourWrongGuesses(t *testing.T) {
	for name, route := range loginRoutes {
		t.Run(name, func(t *testing.T) {
			r, sender := newLoginRouter(t)
			postJSON(r, route.send, `{"phone":"13800000001"}`)
			code := sender.codes[0]
			for i := 0; i < 4; i++ {
				postJSON(r, route.login, `{"phone":"13800000001","code":"`+wrongCode(code)+`"}`)
			}
			if w := postJSON(r, route.login, `{"phone":"13800000001","code":"`+code+`"}`); w.Code != http.StatusOK {
				t.Errorf("got %d %s, want 200", w.Code, w.Body)
			}
			if w := postJSON(r, route.login, `{"phone":"13800000001","code":"`+code+`"}`); w.Code != http.StatusUnauthorized {
				t.Errorf("the same code twice: got %d, want 401", w.Code)
			}
		})
	}
}

func TestLimitAddress(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.9":          "203.0.113.9",
		"::ffff:203.0.113.9":   "203.0.113.9",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"172.18.0.1":           "",
		"127.0.0.1":            "",
		"":                     "",
	} {
		if got := limitAddress(in); got != want {
			t.Errorf("limitAddress(%q) = %q, want %q", in, got, want)
		}
	}
}
