package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/registry"
)

// fakeRegistry stands in for the real one: it answers "who is this token" and
// "which nodes may that account use".
func fakeRegistry(t *testing.T, userByToken map[string]string, nodesByUser map[string][]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		user, known := userByToken[token]
		if !known {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/auth/me":
			w.Write([]byte(`{"id":"` + user + `"}`))
		case "/api/servers":
			out := `{"servers":[`
			for i, n := range nodesByUser[user] {
				if i > 0 {
					out += ","
				}
				out += `{"node_id":"` + n + `"}`
			}
			w.Write([]byte(out + `]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func registerDevice(t *testing.T, h *DeviceHandler, token string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/devices/register", h.Register)

	req := httptest.NewRequest(http.MethodPost, "/api/devices/register",
		strings.NewReader(`{"name":"Phone","platform":"ios","device_id":"dev-1"}`))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func memberTestHandler(t *testing.T, srvURL string) *DeviceHandler {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })
	h := NewDeviceHandler(db, srvURL, "owner-1", "node-1")
	h.registryRC = registry.NewClient(srvURL)
	return h
}

func TestRegisterAdmitsTheNodeOwner(t *testing.T) {
	srv := fakeRegistry(t,
		map[string]string{"owner-tok": "owner-1"},
		map[string][]string{"owner-1": {"node-1"}})

	if got := registerDevice(t, memberTestHandler(t, srv.URL), "owner-tok").Code; got != http.StatusCreated {
		t.Errorf("owner registration = %d, want 201", got)
	}
}

// The point of the change: a family member the owner shared this node with can
// register their phone, and so can back up to it.
func TestRegisterAdmitsAnAccountSharedIntoTheNode(t *testing.T) {
	srv := fakeRegistry(t,
		map[string]string{"member-tok": "member-2"},
		map[string][]string{"member-2": {"node-1"}})

	w := registerDevice(t, memberTestHandler(t, srv.URL), "member-tok")
	if w.Code != http.StatusCreated {
		t.Errorf("member registration = %d, want 201: %s", w.Code, w.Body.String())
	}
}

// Having an account is not the same as having been given this node.
func TestRegisterRefusesAnAccountWithNoAccessToThisNode(t *testing.T) {
	srv := fakeRegistry(t,
		map[string]string{"stranger-tok": "stranger-3"},
		map[string][]string{"stranger-3": {"someone-elses-node"}})

	if got := registerDevice(t, memberTestHandler(t, srv.URL), "stranger-tok").Code; got != http.StatusUnauthorized {
		t.Errorf("stranger registration = %d, want 401", got)
	}
}

// Registration mints a long-lived device credential. A member must get one too,
// or their background uploads would have nothing durable to authenticate with.
func TestRegisterIssuesADeviceCredentialToAMember(t *testing.T) {
	srv := fakeRegistry(t,
		map[string]string{"member-tok": "member-2"},
		map[string][]string{"member-2": {"node-1"}})

	body := registerDevice(t, memberTestHandler(t, srv.URL), "member-tok").Body.String()
	if !strings.Contains(body, "device_token") {
		t.Errorf("response carried no device credential: %s", body)
	}
}
