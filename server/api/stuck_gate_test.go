package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/storagehealth"
)

// TestAStuckDriveAnswersAtOnce: with the drive hung in the kernel (11-18),
// the routes that read it answer 503 stuck at once instead of waiting with
// it, the recordings list still lists, and the orphan cleanup refuses to
// run: with the drive gone every original looks missing.
func TestAStuckDriveAnswersAtOnce(t *testing.T) {
	n := newGateNode(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	c := n.drive.c
	c.StuckAfter = 20 * time.Millisecond
	c.Statfs = func(string) (storagehealth.Volume, error) {
		<-release
		return storagehealth.Volume{Free: 1 << 40, Total: 1 << 41}, nil
	}
	if st := c.Check(true); st.State != storagehealth.StateStuck {
		t.Fatalf("drive state %s, want stuck", st.State)
	}

	mustCreatePhoto(t, n.db, "a.jpg", "device-1", time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC))
	ph := &PhotoHandler{db: n.db, store: n.store}
	rh := &RecordingHandler{db: n.db, store: n.store}
	sh := &SystemHandler{db: n.db, store: n.store}
	r := n.r
	r.GET("/api/photos/:id/original", ph.Original)
	r.GET("/api/photos/:id/thumb/:size", ph.Thumb)
	r.GET("/api/photos/:id/play", ph.Play)
	r.GET("/api/recordings", rh.List)
	r.POST("/api/system/cleanup", sh.CleanupOrphans)

	for _, url := range []string{
		"/api/photos/a.jpg-id/original",
		"/api/photos/a.jpg-id/thumb/thumb",
		"/api/photos/a.jpg-id/play",
	} {
		begin := time.Now()
		wantRefusal(t, n.do(http.MethodGet, url, nil, ""), storagehealth.StateStuck)
		if d := time.Since(begin); d > time.Second {
			t.Errorf("%s took %v", url, d)
		}
	}
	if w := n.do(http.MethodGet, "/api/recordings", nil, ""); w.Code != http.StatusOK {
		t.Errorf("recordings: %d %s", w.Code, w.Body.String())
	}
	wantRefusal(t, n.do(http.MethodPost, "/api/system/cleanup", nil, ""), storagehealth.StateStuck)
	if count, _ := n.db.PhotoCount(); count != 1 {
		t.Fatalf("the cleanup ran: %d photos left", count)
	}
}
