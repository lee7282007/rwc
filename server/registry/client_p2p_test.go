package registry

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPollP2POfferAndAnswer(t *testing.T) {
	var gotAnswer map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/p2p/node/poll":
			if r.URL.Query().Get("node_id") != "node-1" {
				t.Errorf("node_id = %q", r.URL.Query().Get("node_id"))
			}
			if r.Header.Get("X-App-Key") == "" {
				t.Errorf("missing X-App-Key")
			}
			json.NewEncoder(w).Encode(map[string]string{
				"session_id": "s1", "payload": "OFFER",
			})
		case "/api/p2p/node/answer":
			json.NewDecoder(r.Body).Decode(&gotAnswer)
			w.WriteHeader(http.StatusAccepted)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	sess, payload, ok, err := c.PollP2POffer("node-1")
	if err != nil || !ok || sess != "s1" || payload != "OFFER" {
		t.Fatalf("PollP2POffer = (%q,%q,%v,%v)", sess, payload, ok, err)
	}
	if err := c.SendP2PAnswer("s1", "ANSWER"); err != nil {
		t.Fatalf("SendP2PAnswer: %v", err)
	}
	if gotAnswer["session_id"] != "s1" || gotAnswer["payload"] != "ANSWER" {
		t.Fatalf("answer body = %v", gotAnswer)
	}
}

func TestPollP2POfferEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	_, _, ok, err := NewClient(srv.URL).PollP2POffer("node-1")
	if err != nil || ok {
		t.Fatalf("empty poll = (ok=%v, err=%v), want (false, nil)", ok, err)
	}
}
