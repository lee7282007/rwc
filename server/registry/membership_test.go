package registry

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUserNodeIDsListsEveryNodeTheTokenReaches(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/servers" {
			t.Errorf("path = %q, want /api/servers", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		w.Write([]byte(`{"servers":[{"node_id":"node-a"},{"node_id":"node-b"}]}`))
	}))
	defer srv.Close()

	ids, err := NewClient(srv.URL).UserNodeIDs("tok-1")
	if err != nil {
		t.Fatalf("UserNodeIDs() error = %v", err)
	}
	if len(ids) != 2 || !ids["node-a"] || !ids["node-b"] {
		t.Errorf("ids = %v, want node-a and node-b", ids)
	}
	if gotAuth != "Bearer tok-1" {
		t.Errorf("Authorization = %q, want the caller's token", gotAuth)
	}
}

// A rejected token is a definite "no". It must be distinguishable from the
// registry being down, so a caller never grants access on a failed lookup.
func TestUserNodeIDsReportsRejectionDistinctly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	_, err := NewClient(srv.URL).UserNodeIDs("bad")
	if !errors.Is(err, ErrUnauthorized) {
		t.Errorf("error = %v, want ErrUnauthorized", err)
	}
}

func TestUserNodeIDsErrorsWhenRegistryIsUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close() // nothing listening

	_, err := NewClient(srv.URL).UserNodeIDs("tok")
	if err == nil {
		t.Fatal("want an error when the registry cannot be reached")
	}
	if errors.Is(err, ErrUnauthorized) {
		t.Error("an unreachable registry must not look like a rejection")
	}
}

func TestUserNodeIDsHandlesAnEmptyList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"servers":[]}`))
	}))
	defer srv.Close()

	ids, err := NewClient(srv.URL).UserNodeIDs("tok")
	if err != nil {
		t.Fatalf("UserNodeIDs() error = %v", err)
	}
	if len(ids) != 0 {
		t.Errorf("ids = %v, want empty", ids)
	}
}
