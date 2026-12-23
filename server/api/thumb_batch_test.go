package api

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/thumbnail"
)

// decodeBatch mirrors what the Flutter client does, so the wire format is
// asserted from the reader's side rather than the writer's.
func decodeBatch(t *testing.T, body []byte) map[string][]byte {
	t.Helper()
	if len(body) < 5 {
		t.Fatalf("body too short: %d bytes", len(body))
	}
	if got := string(body[:4]); got != thumbBatchMagic {
		t.Fatalf("magic = %q, want %q", got, thumbBatchMagic)
	}
	if body[4] != thumbBatchVersion {
		t.Fatalf("version = %d, want %d", body[4], thumbBatchVersion)
	}
	out := map[string][]byte{}
	r := bytes.NewReader(body[5:])
	for r.Len() > 0 {
		var idLen uint16
		if err := binary.Read(r, binary.BigEndian, &idLen); err != nil {
			t.Fatalf("read id length: %v", err)
		}
		id := make([]byte, idLen)
		if _, err := r.Read(id); err != nil {
			t.Fatalf("read id: %v", err)
		}
		var dataLen uint32
		if err := binary.Read(r, binary.BigEndian, &dataLen); err != nil {
			t.Fatalf("read data length: %v", err)
		}
		data := make([]byte, dataLen)
		if dataLen > 0 {
			if _, err := r.Read(data); err != nil {
				t.Fatalf("read data: %v", err)
			}
		}
		out[string(id)] = data
	}
	return out
}

func newThumbBatchRouter(t *testing.T) (*gin.Engine, *storage.Storage) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	handler := &PhotoHandler{store: store}
	router := gin.New()
	router.POST("/api/photos/thumbs", handler.ThumbBatch)
	return router, store
}

func postBatch(t *testing.T, router *gin.Engine, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/photos/thumbs", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestThumbBatchReturnsEveryRequestedThumbnail(t *testing.T) {
	router, store := newThumbBatchRouter(t)

	want := map[string][]byte{
		"11111111-1111-1111-1111-111111111111": []byte("first-jpeg-bytes"),
		"22222222-2222-2222-2222-222222222222": []byte("second"),
		// Live Photo ids carry a suffix, so the format must not assume a UUID.
		"33333333-3333-3333-3333-333333333333#live": []byte("third-one"),
	}
	for id, data := range want {
		if _, err := store.SaveThumbnail(id, "thumb", data); err != nil {
			t.Fatalf("SaveThumbnail(%s) error = %v", id, err)
		}
	}

	w := postBatch(t, router, `{"ids":["11111111-1111-1111-1111-111111111111","22222222-2222-2222-2222-222222222222","33333333-3333-3333-3333-333333333333#live"],"size":"small"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	got := decodeBatch(t, w.Body.Bytes())
	if len(got) != len(want) {
		t.Fatalf("got %d entries, want %d", len(got), len(want))
	}
	for id, data := range want {
		if !bytes.Equal(got[id], data) {
			t.Errorf("thumb %s = %q, want %q", id, got[id], data)
		}
	}
}

// A missing thumbnail must still appear in the response. If it were simply
// omitted the client could not tell "not ready" from "lost in transit", and
// would keep asking for it on every scroll.
func TestThumbBatchReportsMissingThumbnailAsEmpty(t *testing.T) {
	router, store := newThumbBatchRouter(t)
	if _, err := store.SaveThumbnail("have-it", "thumb", []byte("data")); err != nil {
		t.Fatalf("SaveThumbnail() error = %v", err)
	}

	w := postBatch(t, router, `{"ids":["have-it","missing"],"size":"small"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	got := decodeBatch(t, w.Body.Bytes())
	if _, ok := got["missing"]; !ok {
		t.Fatal("missing id absent from response; client cannot distinguish it from a dropped entry")
	}
	if len(got["missing"]) != 0 {
		t.Errorf("missing thumb = %q, want empty", got["missing"])
	}
	if string(got["have-it"]) != "data" {
		t.Errorf("have-it = %q, want %q", got["have-it"], "data")
	}
}

func TestThumbBatchDefaultsToTheGridTier(t *testing.T) {
	router, store := newThumbBatchRouter(t)
	if _, err := store.SaveThumbnail("x", "thumb", []byte("grid")); err != nil {
		t.Fatalf("SaveThumbnail() error = %v", err)
	}
	if _, err := store.SaveThumbnail("x", "tiny", []byte("tiny")); err != nil {
		t.Fatalf("SaveThumbnail() error = %v", err)
	}

	w := postBatch(t, router, `{"ids":["x"]}`)
	if got := string(decodeBatch(t, w.Body.Bytes())["x"]); got != "grid" {
		t.Errorf("default tier served %q, want the 256px grid tier", got)
	}

	w = postBatch(t, router, `{"ids":["x"],"size":"tiny"}`)
	if got := string(decodeBatch(t, w.Body.Bytes())["x"]); got != "tiny" {
		t.Errorf("tiny tier served %q, want %q", got, "tiny")
	}
}

// The whole point of the endpoint is spending one relay round-trip instead of
// one per tile, so the cap has to be high enough to cover a screen of grid.
func TestThumbBatchAcceptsAFullScreenOfTiles(t *testing.T) {
	if thumbBatchMaxIDs < 100 {
		t.Fatalf("thumbBatchMaxIDs = %d, too small to cover a scrolled screen", thumbBatchMaxIDs)
	}

	router, _ := newThumbBatchRouter(t)
	ids := make([]string, thumbBatchMaxIDs+1)
	for i := range ids {
		ids[i] = `"id"`
	}
	w := postBatch(t, router, `{"ids":[`+strings.Join(ids, ",")+`]}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status for oversized batch = %d, want 400", w.Code)
	}
}

// Ids arrive from the client, and the store builds a filesystem path out of
// them. A traversal attempt must not reach outside the thumbnail directory.
func TestThumbBatchRejectsPathTraversalIDs(t *testing.T) {
	router, _ := newThumbBatchRouter(t)

	w := postBatch(t, router, `{"ids":["../../../../etc/passwd","ok/../../secret"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	for id, data := range decodeBatch(t, w.Body.Bytes()) {
		if len(data) != 0 {
			t.Errorf("id %q returned %d bytes; traversal must yield nothing", id, len(data))
		}
	}
}

// A photo the database says has thumbnails, whose files are gone, comes back
// empty and is queued to be made again, once however often it is asked for.
func TestThumbBatchRemakesMissingThumbnail(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	const id = "22222222-2222-2222-2222-222222222222"
	if err := db.CreatePhoto(&model.Photo{ID: id, Filename: "photo.jpg", MimeType: "image/jpeg", HasThumb: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveOriginal(id, ".jpg", nil, strings.NewReader("jpeg")); err != nil {
		t.Fatal(err)
	}
	worker := thumbnail.NewWorker(store, db, 10) // not started
	router := gin.New()
	router.POST("/api/photos/thumbs", (&PhotoHandler{db: db, store: store, thumbWorker: worker}).ThumbBatch)

	for i := 0; i < 3; i++ {
		w := postBatch(t, router, `{"ids":["`+id+`","no-such-photo"]}`)
		if got := decodeBatch(t, w.Body.Bytes()); len(got[id]) != 0 {
			t.Fatalf("got %d bytes for a missing thumbnail", len(got[id]))
		}
	}
	if got := worker.QueueLen(); got != 1 {
		t.Fatalf("QueueLen() = %d, want 1", got)
	}
}
