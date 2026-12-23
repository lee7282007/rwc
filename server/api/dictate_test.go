package api

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func dictateReq(t *testing.T, r *gin.Engine, as who, audio []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if audio != nil {
		fw, err := mw.CreateFormFile("audio", "voice.m4a")
		if err != nil {
			t.Fatal(err)
		}
		fw.Write(audio)
	}
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/agents/dictate", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	switch as {
	case bearer:
		req.Header.Set("Authorization", "Bearer account-token")
	case localApp:
		req.Header.Set("X-Local-Token", agentsLocalToken)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestDictateTurnsTheClipIntoText(t *testing.T) {
	r, _ := newProjectsNode(t, "primary")
	old := DictateNow
	t.Cleanup(func() { DictateNow = old })

	DictateNow = nil
	if w := dictateReq(t, r, bearer, []byte("aac")); w.Code != http.StatusServiceUnavailable || codeOf(t, w) != "no_asr" {
		t.Fatalf("without whisper: %d %s", w.Code, w.Body)
	}

	var got []byte
	DictateNow = func(ctx context.Context, path string) (string, error) {
		if !strings.HasSuffix(path, ".m4a") {
			t.Errorf("saved as %s", path)
		}
		got, _ = os.ReadFile(path)
		return "帮我看看行情", nil
	}
	if w := dictateReq(t, r, nobody, []byte("aac")); w.Code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d %s", w.Code, w.Body)
	}
	if w := dictateReq(t, r, bearer, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("no clip: %d %s", w.Code, w.Body)
	}
	w := dictateReq(t, r, bearer, []byte("aac"))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "帮我看看行情") || string(got) != "aac" {
		t.Fatalf("dictate: %d %s, clip %q", w.Code, w.Body, got)
	}
}
