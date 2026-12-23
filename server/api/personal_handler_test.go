package api

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/storage"
)

// syncDevice is the phone's id as the app sends it: the iPhone's
// identifierForVendor.
const syncDevice = "6F1C2A4B-8D3E-4F5A-9B7C-1D2E3F4A5B6C"

func personalJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func personalGzip(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// wantSyncError checks a refusal's status and its exact JSON body.
func wantSyncError(t *testing.T, w *httptest.ResponseRecorder, status int, msg string) {
	t.Helper()
	want := `{"error":"` + msg + `"}`
	if got := w.Body.String(); w.Code != status || got != want {
		if len(got) > 200 {
			got = got[:200] + "..."
		}
		t.Fatalf("got %d %s, want %d %s", w.Code, got, status, want)
	}
}

// syncBodyRouter answers /echo with the device_id of a body read through
// decodeSyncBody with the given caps.
func syncBodyRouter(maxWire, maxPlain int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/echo", decodeSyncBody(maxWire, maxPlain), func(c *gin.Context) {
		var req struct {
			DeviceID string `json:"device_id"`
		}
		if !bindSyncJSON(c, &req) {
			return
		}
		c.JSON(http.StatusOK, gin.H{"device_id": req.DeviceID})
	})
	return r
}

func postSyncBody(t *testing.T, r *gin.Engine, encoding string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/echo", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if encoding != "" {
		req.Header.Set("Content-Encoding", encoding)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestSyncBodyAcceptsPlainAndGzippedJSON(t *testing.T) {
	r := syncBodyRouter(1<<10, 4<<10)
	body := personalJSON(t, map[string]any{"device_id": syncDevice, "items": []any{}})
	for _, tc := range []struct {
		encoding string
		body     []byte
	}{
		{"", body},
		{"identity", body},
		{"gzip", personalGzip(t, body)},
		{"GZIP", personalGzip(t, body)},
	} {
		w := postSyncBody(t, r, tc.encoding, tc.body)
		if w.Code != http.StatusOK || w.Body.String() != `{"device_id":"`+syncDevice+`"}` {
			t.Fatalf("Content-Encoding %q: %d %s", tc.encoding, w.Code, w.Body)
		}
	}
}

func TestSyncBodyRefusesUnreadableGzip(t *testing.T) {
	w := postSyncBody(t, syncBodyRouter(1<<10, 4<<10), "gzip", []byte(`{"device_id":"`+syncDevice+`"}`))
	wantSyncError(t, w, http.StatusBadRequest, "invalid gzip body")
}

func TestSyncBodyRefusesOtherEncodings(t *testing.T) {
	body := personalJSON(t, map[string]any{"device_id": syncDevice})
	w := postSyncBody(t, syncBodyRouter(1<<10, 4<<10), "br", body)
	wantSyncError(t, w, http.StatusUnsupportedMediaType, "unsupported content encoding")
}

func TestSyncBodyRefusesMalformedJSON(t *testing.T) {
	w := postSyncBody(t, syncBodyRouter(1<<10, 4<<10), "", []byte(`{"device_id":`))
	wantSyncError(t, w, http.StatusBadRequest, "invalid request")
}

func TestSyncBodyCapsTheCompressedSize(t *testing.T) {
	// Base64 of random bytes barely compresses: about 3 KiB of JSON, still
	// over 2 KiB once gzipped.
	noise := make([]byte, 2304)
	rand.Read(noise)
	plain := personalJSON(t, map[string]any{"device_id": base64.StdEncoding.EncodeToString(noise)})
	wire := personalGzip(t, plain)
	if len(plain) >= 4<<10 || len(wire) <= 1<<10 {
		t.Fatalf("test body: %d bytes plain, %d gzipped; want < 4 KiB and > 1 KiB", len(plain), len(wire))
	}
	wantSyncError(t, postSyncBody(t, syncBodyRouter(1<<10, 4<<10), "gzip", wire),
		http.StatusRequestEntityTooLarge, "body too large")
	// The same body passes a larger wire cap, so the wire cap refused it.
	if w := postSyncBody(t, syncBodyRouter(64<<10, 4<<10), "gzip", wire); w.Code != http.StatusOK {
		t.Fatalf("under a 64 KiB wire cap: %d %s", w.Code, w.Body)
	}
	// Sent uncompressed, only the plain cap applies.
	if w := postSyncBody(t, syncBodyRouter(1<<10, 4<<10), "", plain); w.Code != http.StatusOK {
		t.Fatalf("plain body under the plain cap: %d %s", w.Code, w.Body)
	}
}

func TestSyncBodyCapsTheDecompressedSize(t *testing.T) {
	// A gzip bomb: well under 1 KiB on the wire, 64 KiB once unpacked.
	bomb := personalGzip(t, personalJSON(t, map[string]any{"device_id": strings.Repeat("a", 64<<10)}))
	if len(bomb) >= 1<<10 {
		t.Fatalf("bomb is %d bytes gzipped; want under 1 KiB", len(bomb))
	}
	wantSyncError(t, postSyncBody(t, syncBodyRouter(1<<10, 4<<10), "gzip", bomb),
		http.StatusRequestEntityTooLarge, "body too large")
	// Plain JSON over the plain cap is refused the same way.
	big := personalJSON(t, map[string]any{"device_id": strings.Repeat("a", 8<<10)})
	wantSyncError(t, postSyncBody(t, syncBodyRouter(64<<10, 4<<10), "", big),
		http.StatusRequestEntityTooLarge, "body too large")
}

type personalNode struct {
	r      *gin.Engine
	people *personal.Store
	db     *database.DB
}

// personalCfg is a node bound to owner-1. MobileBackupEnabled has no default,
// so a test that expects sync to go through must pass true.
func personalCfg(mobileBackup bool) *config.Config {
	return &config.Config{UserID: "owner-1", MobileBackupEnabled: mobileBackup}
}

// syncTestNow is the handler's clock in these tests: noon in Beijing on
// 2026-09-30.
func syncTestNow() time.Time { return time.Date(2026, 9, 30, 4, 0, 0, 0, time.UTC) }

// newPersonalNode serves the four sync routes exactly as SetupRouter does,
// with the body middleware, behind the phone's auth chain. Any Bearer token
// verifies through lookup.
func newPersonalNode(t *testing.T, lookup stubLookup, cfg *config.Config) *personalNode {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	people, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	h := &PersonalHandler{people: people, cfg: cfg, now: syncTestNow}
	r := gin.New()
	r.Use(DeviceIdentity())
	r.Use(ShadowAuth(auth.New(lookup, time.Minute, time.Hour), NewAuthStats(), db))
	syncBody := decodeSyncBody(syncMaxWireBytes, syncMaxPlainBytes)
	r.POST("/api/calendar/manifest", syncBody, h.CalendarManifest)
	r.POST("/api/calendar/items", syncBody, h.CalendarItems)
	r.POST("/api/contacts/manifest", syncBody, h.ContactsManifest)
	r.POST("/api/contacts/items", syncBody, h.ContactsItems)
	return &personalNode{r: r, people: people, db: db}
}

// post sends body as the phone does: JSON, "Bearer tok", X-Device-ID when
// device is set, gzipped when gz. Header pairs come last; an empty value
// removes that header.
func (n *personalNode) post(t *testing.T, path, device string, body []byte, gz bool, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	if gz {
		body = personalGzip(t, body)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	if device != "" {
		req.Header.Set("X-Device-ID", device)
	}
	if gz {
		req.Header.Set("Content-Encoding", "gzip")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		if headers[i+1] == "" {
			req.Header.Del(headers[i])
		} else {
			req.Header.Set(headers[i], headers[i+1])
		}
	}
	w := httptest.NewRecorder()
	n.r.ServeHTTP(w, req)
	return w
}

// count runs a COUNT(*) query against the node's database.
func (n *personalNode) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var got int
	if err := n.db.SQL().QueryRow(query, args...).Scan(&got); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return got
}

// Keys as the phone builds them: calendar id | event id | this occurrence's
// start (UTC for timed events, the date for all-day ones); a contact's key is
// its iOS identifier.
const (
	meetingKey = "CAL-1|EV-9|2026-09-30T01:20:00Z"
	holidayKey = "CAL-2|EV-7|2026-10-01"
	heWeiKey   = "410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson"
)

// jfifThumb is the start of a JPEG thumbnail, as flutter_contacts returns it.
var jfifThumb = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}

// meetingItem is a 09:20–10:00 Beijing-time meeting read by
// device_calendar_plus on an iPhone, in the wire shape of POST
// /api/calendar/items.
func meetingItem(fp string) map[string]any {
	return map[string]any{
		"key": meetingKey, "fp": fp, "calendar_id": "CAL-1", "calendar_name": "工作", "account_name": "iCloud",
		"title": "项目评审", "all_day": false, "start": "2026-09-30T01:20:00Z", "end": "2026-09-30T02:00:00Z",
		"time_zone": "Asia/Shanghai", "start_date": "", "end_date": "", "location": "会议室 3", "notes": "带上周报",
		"attendees": []map[string]any{
			{"name": "何伟", "email": "hewei@example.com", "status": "accepted", "role": "required"},
		},
		"recurring": false, "recurrence_rule": "", "url": "",
	}
}

// holidayItem is a week-long all-day event from a subscribed holiday
// calendar: dates only, end_date is the last day.
func holidayItem(fp string) map[string]any {
	return map[string]any{
		"key": holidayKey, "fp": fp, "calendar_id": "CAL-2", "calendar_name": "中国节假日", "account_name": "订阅日历",
		"title": "国庆节", "all_day": true, "start": "", "end": "", "time_zone": "",
		"start_date": "2026-10-01", "end_date": "2026-10-07", "location": "", "notes": "",
		"attendees": []map[string]any{}, "recurring": false, "recurrence_rule": "", "url": "",
	}
}

// heWeiContact is a contact read by flutter_contacts, in the wire shape of
// POST /api/contacts/items.
func heWeiContact(fp string) map[string]any {
	return map[string]any{
		"key": heWeiKey, "fp": fp, "display_name": "何伟",
		"name": map[string]any{
			"given": "伟", "middle": "", "family": "何", "prefix": "", "suffix": "", "nickname": "",
			"phonetic_given": "wei", "phonetic_middle": "", "phonetic_family": "he",
		},
		"phones": []map[string]any{
			{"value": "+86 138-0013-8000", "label": "mobile", "custom_label": ""},
			{"value": "010-12345678", "label": "custom", "custom_label": "工作2"},
		},
		"emails": []map[string]any{{"value": "hewei@example.com", "label": "work", "custom_label": ""}},
		"addresses": []map[string]any{{
			"formatted": "", "street": "中关村大街 1 号", "city": "北京", "state": "北京",
			"postal_code": "100080", "country": "中国", "label": "work", "custom_label": "",
		}},
		"organizations": []map[string]any{{"company": "某某科技", "department": "产品部", "job_title": "产品经理"}},
		"dates": []map[string]any{
			{"year": 1992, "month": 2, "day": 29, "label": "birthday", "custom_label": ""},
			{"year": 0, "month": 5, "day": 20, "label": "anniversary", "custom_label": ""},
		},
		"websites":  []map[string]any{},
		"social":    []map[string]any{{"value": "12345", "label": "qq", "custom_label": ""}},
		"relations": []map[string]any{},
		"groups":    []string{"同事"},
		"avatar":    base64.StdEncoding.EncodeToString(jfifThumb),
	}
}

// manifestBody is a manifest body; pairs are key, fp, key, fp, ...
func manifestBody(t *testing.T, device string, pairs ...string) []byte {
	t.Helper()
	items := []map[string]string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		items = append(items, map[string]string{"key": pairs[i], "fp": pairs[i+1]})
	}
	return personalJSON(t, map[string]any{"device_id": device, "items": items})
}

// itemsBody is an items body carrying items.
func itemsBody(t *testing.T, device string, items ...map[string]any) []byte {
	t.Helper()
	if items == nil {
		items = []map[string]any{}
	}
	return personalJSON(t, map[string]any{"device_id": device, "items": items})
}

// itemsReply decodes a 200 answer from an items endpoint.
func itemsReply(t *testing.T, w *httptest.ResponseRecorder) (saved int, rejected []string) {
	t.Helper()
	var got struct {
		Saved    int      `json:"saved"`
		Rejected []string `json:"rejected"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("items: %d %s", w.Code, w.Body)
	}
	return got.Saved, got.Rejected
}

func TestCalendarSyncUploadsOnlyWhatTheNodeLacks(t *testing.T) {
	n := newPersonalNode(t, stubLookup{userID: "u-1"}, personalCfg(true))
	fpMeeting, fpHoliday := sum([]byte("项目评审 v1")), sum([]byte("国庆节 v1"))
	manifest := func(pairs ...string) *httptest.ResponseRecorder {
		return n.post(t, "/api/calendar/manifest", syncDevice, manifestBody(t, syncDevice, pairs...), true)
	}

	// An empty manifest answers need as [] (never null) and marks nothing.
	if w := manifest(); w.Code != http.StatusOK || w.Body.String() != `{"need":[],"total":0,"deleted":0}` {
		t.Fatalf("empty manifest: %d %s", w.Code, w.Body)
	}
	w := manifest(meetingKey, fpMeeting, holidayKey, fpHoliday)
	if want := `{"need":["` + meetingKey + `","` + holidayKey + `"],"total":0,"deleted":0}`; w.Code != http.StatusOK || w.Body.String() != want {
		t.Fatalf("first manifest: %d %s, want %s", w.Code, w.Body, want)
	}
	w = n.post(t, "/api/calendar/items", syncDevice, itemsBody(t, syncDevice, meetingItem(fpMeeting), holidayItem(fpHoliday)), true)
	if w.Code != http.StatusOK || w.Body.String() != `{"rejected":[],"saved":2}` {
		t.Fatalf("items: %d %s", w.Code, w.Body)
	}
	// Nothing changed on the phone: nothing to upload.
	if w := manifest(meetingKey, fpMeeting, holidayKey, fpHoliday); w.Body.String() != `{"need":[],"total":2,"deleted":0}` {
		t.Fatalf("second manifest: %d %s", w.Code, w.Body)
	}
	// The meeting was deleted on the phone.
	if w := manifest(holidayKey, fpHoliday); w.Body.String() != `{"need":[],"total":1,"deleted":1}` {
		t.Fatalf("manifest without the meeting: %d %s", w.Code, w.Body)
	}
	if got := n.count(t, `SELECT COUNT(*) FROM phone_events WHERE owner_user_id = 'u-1' AND device_id = ? AND item_key = ? AND deleted_at = '2026-09-30T04:00:00Z'`,
		syncDevice, meetingKey); got != 1 {
		t.Fatalf("the meeting should be kept, marked deleted at the handler's clock; found %d", got)
	}
	states, err := n.people.SyncStates("u-1", personal.KindCalendar)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || states[0].DeviceID != syncDevice || states[0].Count != 1 || !states[0].LastManifestAt.Equal(syncTestNow()) {
		t.Fatalf("sync state = %+v", states)
	}
}

func TestContactsSyncTakesPlainJSONToo(t *testing.T) {
	n := newPersonalNode(t, stubLookup{userID: "u-1"}, personalCfg(true))
	fpHeWei := sum([]byte("何伟 v1"))
	w := n.post(t, "/api/contacts/manifest", syncDevice, manifestBody(t, syncDevice, heWeiKey, fpHeWei), false)
	if want := `{"need":["` + heWeiKey + `"],"total":0,"deleted":0}`; w.Code != http.StatusOK || w.Body.String() != want {
		t.Fatalf("manifest: %d %s, want %s", w.Code, w.Body, want)
	}
	if saved, rejected := itemsReply(t, n.post(t, "/api/contacts/items", syncDevice, itemsBody(t, syncDevice, heWeiContact(fpHeWei)), false)); saved != 1 || len(rejected) != 0 {
		t.Fatalf("saved %d, rejected %v", saved, rejected)
	}
	if got := n.count(t, `SELECT COUNT(*) FROM phone_contacts WHERE owner_user_id = 'u-1' AND device_id = ? AND item_key = ? AND length(avatar) = ?`,
		syncDevice, heWeiKey, len(jfifThumb)); got != 1 {
		t.Fatalf("contact with its thumbnail: found %d", got)
	}
	// Contacts and calendar are tracked apart.
	if got := n.count(t, `SELECT COUNT(*) FROM phone_sync_state WHERE kind = 'calendar'`); got != 0 {
		t.Fatalf("a contacts manifest recorded %d calendar syncs", got)
	}
}

func TestSyncWithoutACredentialWritesNothing(t *testing.T) {
	// The owner's phone has synced 何伟 with its token. A caller with no
	// credential, who only knows the phone's device id (GET /api/devices
	// hands it out), must not be able to mark the owner's rows deleted or
	// plant rows the AI reads as the owner's.
	n := newPersonalNode(t, stubLookup{userID: "owner-1"}, personalCfg(true))
	fpMeeting, fpHeWei := sum([]byte("项目评审 v1")), sum([]byte("何伟 v1"))
	if w := n.post(t, "/api/contacts/manifest", syncDevice, manifestBody(t, syncDevice, heWeiKey, fpHeWei), true); w.Code != http.StatusOK {
		t.Fatalf("owner's manifest: %d %s", w.Code, w.Body)
	}
	if saved, _ := itemsReply(t, n.post(t, "/api/contacts/items", syncDevice, itemsBody(t, syncDevice, heWeiContact(fpHeWei)), true)); saved != 1 {
		t.Fatalf("owner's items: saved %d", saved)
	}
	planted := heWeiContact(sum([]byte("何伟 planted")))
	planted["key"] = "planted-key"
	bogus := sum([]byte("bogus"))
	for _, tc := range []struct {
		path string
		body []byte
	}{
		{"/api/calendar/manifest", manifestBody(t, syncDevice, "bogus-key", bogus)},
		{"/api/calendar/items", itemsBody(t, syncDevice, meetingItem(fpMeeting))},
		{"/api/contacts/manifest", manifestBody(t, syncDevice, "bogus-key", bogus)},
		{"/api/contacts/items", itemsBody(t, syncDevice, planted)},
	} {
		wantSyncError(t, n.post(t, tc.path, syncDevice, tc.body, true, "Authorization", ""),
			http.StatusUnauthorized, "authentication required")
	}
	if got := n.count(t, `SELECT COUNT(*) FROM phone_contacts WHERE deleted_at IS NULL AND item_key = ?`, heWeiKey); got != 1 {
		t.Fatalf("live 何伟 rows = %d, want 1", got)
	}
	if got := n.count(t, `SELECT COUNT(*) FROM phone_contacts`); got != 1 {
		t.Fatalf("phone_contacts has %d rows, want only the owner's 何伟", got)
	}
	if got := n.count(t, `SELECT COUNT(*) FROM phone_events`); got != 0 {
		t.Fatalf("phone_events has %d rows, want 0", got)
	}
	if got := n.count(t, `SELECT COUNT(*) FROM phone_sync_state WHERE kind = 'calendar'`); got != 0 {
		t.Fatalf("an uncredentialed manifest recorded %d calendar syncs", got)
	}
}

func TestSyncFromTheDesktopAppBelongsToTheNodeOwner(t *testing.T) {
	// The bundled desktop app carries no account token, only the spawn-time
	// secret (AuthLocal); its rows go to the node's owner.
	t.Setenv("RWC_LOCAL_TOKEN", "spawn-secret")
	n := newPersonalNode(t, stubLookup{userID: "u-1"}, personalCfg(true))
	w := n.post(t, "/api/calendar/items", syncDevice, itemsBody(t, syncDevice, meetingItem(sum([]byte("项目评审 v1")))), true,
		"Authorization", "", "X-Local-Token", "spawn-secret")
	if w.Code != http.StatusOK {
		t.Fatalf("items from the desktop app: %d %s", w.Code, w.Body)
	}
	if got := n.count(t, `SELECT COUNT(*) FROM phone_events WHERE owner_user_id = 'owner-1'`); got != 1 {
		t.Fatalf("rows filed under the node owner = %d, want 1", got)
	}
}

func TestSyncWithARejectedCredentialWritesNothing(t *testing.T) {
	// The registry can't vouch for the token and nothing is cached, so the
	// auth status is AuthRejected. Photos would fall back to the node owner;
	// a family member's calendar must not.
	n := newPersonalNode(t, stubLookup{err: errors.New("registry down")}, personalCfg(true))
	fpMeeting, fpHeWei := sum([]byte("项目评审 v1")), sum([]byte("何伟 v1"))
	for _, tc := range []struct {
		path string
		body []byte
	}{
		{"/api/calendar/manifest", manifestBody(t, syncDevice, meetingKey, fpMeeting)},
		{"/api/calendar/items", itemsBody(t, syncDevice, meetingItem(fpMeeting))},
		{"/api/contacts/manifest", manifestBody(t, syncDevice, heWeiKey, fpHeWei)},
		{"/api/contacts/items", itemsBody(t, syncDevice, heWeiContact(fpHeWei))},
	} {
		wantSyncError(t, n.post(t, tc.path, syncDevice, tc.body, true), http.StatusUnauthorized, "authentication required")
	}
	// A device credential this node revoked, sent alone, is refused too.
	stale, err := n.db.IssueDeviceCredential(syncDevice, "u-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := n.db.RevokeDeviceCredentials(syncDevice); err != nil {
		t.Fatal(err)
	}
	wantSyncError(t, n.post(t, "/api/calendar/manifest", syncDevice, manifestBody(t, syncDevice, meetingKey, fpMeeting), true,
		"Authorization", "", "X-Device-Token", stale), http.StatusUnauthorized, "authentication required")
	for _, table := range []string{"phone_events", "phone_contacts", "phone_sync_state"} {
		if got := n.count(t, "SELECT COUNT(*) FROM "+table); got != 0 {
			t.Fatalf("%s has %d rows after refused calls", table, got)
		}
	}
}

func TestSyncWithADeviceCredentialOutlivesAnExpiredToken(t *testing.T) {
	// The account token no longer verifies, but the phone also carries the
	// credential this node issued it for u-2, which is checked first.
	n := newPersonalNode(t, stubLookup{err: errors.New("registry down")}, personalCfg(true))
	tok, err := n.db.IssueDeviceCredential(syncDevice, "u-2")
	if err != nil {
		t.Fatal(err)
	}
	w := n.post(t, "/api/calendar/items", syncDevice, itemsBody(t, syncDevice, meetingItem(sum([]byte("项目评审 v1")))), true,
		"X-Device-Token", tok)
	if w.Code != http.StatusOK {
		t.Fatalf("items with a device credential: %d %s", w.Code, w.Body)
	}
	if got := n.count(t, `SELECT COUNT(*) FROM phone_events WHERE owner_user_id = 'u-2'`); got != 1 {
		t.Fatalf("rows filed under u-2 = %d, want 1", got)
	}
}

func TestSyncIsRefusedWhenMobileBackupIsOff(t *testing.T) {
	n := newPersonalNode(t, stubLookup{userID: "u-1"}, personalCfg(false))
	fpMeeting, fpHeWei := sum([]byte("项目评审 v1")), sum([]byte("何伟 v1"))
	for _, tc := range []struct {
		path string
		body []byte
	}{
		{"/api/calendar/manifest", manifestBody(t, syncDevice, meetingKey, fpMeeting)},
		{"/api/calendar/items", itemsBody(t, syncDevice, meetingItem(fpMeeting))},
		{"/api/contacts/manifest", manifestBody(t, syncDevice, heWeiKey, fpHeWei)},
		{"/api/contacts/items", itemsBody(t, syncDevice, heWeiContact(fpHeWei))},
	} {
		wantSyncError(t, n.post(t, tc.path, syncDevice, tc.body, true), http.StatusForbidden, "mobile backup is disabled")
	}
	for _, table := range []string{"phone_events", "phone_contacts", "phone_sync_state"} {
		if got := n.count(t, "SELECT COUNT(*) FROM "+table); got != 0 {
			t.Fatalf("%s has %d rows with mobile backup off", table, got)
		}
	}
}

func TestSyncChecksTheSwitchAndTheCredentialBeforeTheBody(t *testing.T) {
	// Gzipped JSON cut off mid-item: a handler that binds it answers 400
	// "invalid request", as the first loop shows.
	garbled := []byte(`{"device_id":"` + syncDevice + `","items":[{"key":"` + meetingKey + `","fp":`)
	paths := []string{"/api/calendar/manifest", "/api/calendar/items", "/api/contacts/manifest", "/api/contacts/items"}
	n := newPersonalNode(t, stubLookup{userID: "u-1"}, personalCfg(true))
	for _, path := range paths {
		wantSyncError(t, n.post(t, path, syncDevice, garbled, true), http.StatusBadRequest, "invalid request")
	}
	// A refused credential is answered before the JSON is read: 401, not 400.
	refused := newPersonalNode(t, stubLookup{err: errors.New("registry down")}, personalCfg(true))
	for _, path := range paths {
		wantSyncError(t, refused.post(t, path, syncDevice, garbled, true), http.StatusUnauthorized, "authentication required")
	}
	// With 允许手机备份 off, the switch answers before the credential is
	// looked at: 403, not 401.
	off := newPersonalNode(t, stubLookup{err: errors.New("registry down")}, personalCfg(false))
	for _, path := range paths {
		wantSyncError(t, off.post(t, path, syncDevice, garbled, true), http.StatusForbidden, "mobile backup is disabled")
	}
}

func TestSyncDeviceIDComesFromTheHeaderOrTheBody(t *testing.T) {
	n := newPersonalNode(t, stubLookup{userID: "u-1"}, personalCfg(true))
	const ipad = "0B7E61D4-3C2A-4E8F-A1B9-5D6C7E8F9A0B"
	fpMeeting := sum([]byte("项目评审 v1"))
	manifest := func(header, body string) *httptest.ResponseRecorder {
		return n.post(t, "/api/calendar/manifest", header, manifestBody(t, body, meetingKey, fpMeeting), true)
	}
	if w := manifest(syncDevice, ""); w.Code != http.StatusOK {
		t.Fatalf("header only: %d %s", w.Code, w.Body)
	}
	if w := manifest("", ipad); w.Code != http.StatusOK {
		t.Fatalf("body only: %d %s", w.Code, w.Body)
	}
	if w := manifest(syncDevice, syncDevice); w.Code != http.StatusOK {
		t.Fatalf("header and body agreeing: %d %s", w.Code, w.Body)
	}
	wantSyncError(t, manifest("", ""), http.StatusBadRequest, "device_id is required")
	wantSyncError(t, manifest(syncDevice, ipad), http.StatusBadRequest, "device_id mismatch")
	wantSyncError(t, n.post(t, "/api/contacts/items", "", itemsBody(t, "", heWeiContact(sum([]byte("何伟 v1")))), true),
		http.StatusBadRequest, "device_id is required")
	for _, device := range []string{syncDevice, ipad} {
		if got := n.count(t, `SELECT COUNT(*) FROM phone_sync_state WHERE owner_user_id = 'u-1' AND device_id = ?`, device); got != 1 {
			t.Fatalf("sync state rows for %s = %d, want 1", device, got)
		}
	}
}

func TestManifestRefusesItemsWithoutKeyOrFingerprint(t *testing.T) {
	n := newPersonalNode(t, stubLookup{userID: "u-1"}, personalCfg(true))
	fpMeeting := sum([]byte("项目评审 v1"))
	wantSyncError(t, n.post(t, "/api/calendar/manifest", syncDevice, manifestBody(t, syncDevice, meetingKey, fpMeeting, holidayKey, ""), true),
		http.StatusBadRequest, "invalid manifest")
	wantSyncError(t, n.post(t, "/api/contacts/manifest", syncDevice, manifestBody(t, syncDevice, "", fpMeeting), true),
		http.StatusBadRequest, "invalid manifest")
	if got := n.count(t, `SELECT COUNT(*) FROM phone_sync_state`); got != 0 {
		t.Fatalf("a refused manifest was recorded (%d rows)", got)
	}
}

func TestItemsBatchHoldsOneToFiveHundred(t *testing.T) {
	n := newPersonalNode(t, stubLookup{userID: "u-1"}, personalCfg(true))
	wantSyncError(t, n.post(t, "/api/calendar/items", syncDevice, itemsBody(t, syncDevice), true), http.StatusBadRequest, "no items")
	wantSyncError(t, n.post(t, "/api/contacts/items", syncDevice, itemsBody(t, syncDevice), true), http.StatusBadRequest, "no items")

	// A daily 09:30 stand-up, expanded occurrence by occurrence as the
	// plugin returns it: 501 is one more than a batch may hold.
	first := time.Date(2025, 5, 18, 1, 30, 0, 0, time.UTC)
	standUps := make([]map[string]any, 0, 501)
	for i := 0; i < 501; i++ {
		start := first.AddDate(0, 0, i)
		it := meetingItem(sum([]byte(start.Format(time.RFC3339))))
		it["key"] = "CAL-1|EV-42|" + start.Format(time.RFC3339)
		it["title"] = "站会"
		it["start"] = start.Format(time.RFC3339)
		it["end"] = start.Add(15 * time.Minute).Format(time.RFC3339)
		it["recurring"] = true
		it["recurrence_rule"] = "FREQ=DAILY"
		standUps = append(standUps, it)
	}
	wantSyncError(t, n.post(t, "/api/calendar/items", syncDevice, itemsBody(t, syncDevice, standUps...), true),
		http.StatusBadRequest, "too many items")
	if got := n.count(t, `SELECT COUNT(*) FROM phone_events`); got != 0 {
		t.Fatalf("an oversized batch stored %d rows", got)
	}
	if saved, _ := itemsReply(t, n.post(t, "/api/calendar/items", syncDevice, itemsBody(t, syncDevice, standUps[:500]...), true)); saved != 500 {
		t.Fatalf("a full batch saved %d, want 500", saved)
	}
}

func TestItemsReportTheKeysTheyRefuse(t *testing.T) {
	n := newPersonalNode(t, stubLookup{userID: "u-1"}, personalCfg(true))
	broken := meetingItem(sum([]byte("broken")))
	broken["key"] = "CAL-1|EV-10|2026-10-02T06:00:00Z"
	broken["start"] = "2026-10-02T06:00:00Z"
	broken["end"] = "2026-10-02T05:00:00Z" // ends before it starts
	saved, rejected := itemsReply(t, n.post(t, "/api/calendar/items", syncDevice,
		itemsBody(t, syncDevice, meetingItem(sum([]byte("项目评审 v1"))), broken), true))
	if saved != 1 || !slices.Equal(rejected, []string{"CAL-1|EV-10|2026-10-02T06:00:00Z"}) {
		t.Fatalf("saved %d, rejected %v", saved, rejected)
	}
}

func TestSyncStoreFailureIsReported(t *testing.T) {
	n := newPersonalNode(t, stubLookup{userID: "u-1"}, personalCfg(true))
	for _, table := range []string{"phone_sync_state", "phone_contacts"} {
		if _, err := n.db.SQL().Exec("DROP TABLE " + table); err != nil {
			t.Fatal(err)
		}
	}
	fpHeWei := sum([]byte("何伟 v1"))
	wantSyncError(t, n.post(t, "/api/calendar/manifest", syncDevice, manifestBody(t, syncDevice, meetingKey, sum([]byte("项目评审 v1"))), true),
		http.StatusInternalServerError, "sync failed")
	wantSyncError(t, n.post(t, "/api/contacts/items", syncDevice, itemsBody(t, syncDevice, heWeiContact(fpHeWei)), true),
		http.StatusInternalServerError, "sync failed")
}

func TestSetupRouterSyncsWithTheDataDriveUnplugged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("RWC_ENFORCE_AUTH", "")
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	people, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	// A data dir under a plain file can't be created: the drive is not
	// there, and photo uploads would get 503.
	blocker := filepath.Join(t.TempDir(), "Volumes-RWC")
	if err := os.WriteFile(blocker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := storage.New(filepath.Join(blocker, "RWC"))
	if err != nil {
		t.Fatal(err)
	}
	if store.Available() {
		t.Fatal("storage should be unavailable")
	}
	v := auth.New(stubLookup{userID: "u-1"}, time.Minute, time.Hour)
	body := manifestBody(t, syncDevice, meetingKey, sum([]byte("项目评审 v1")))
	if err := db.AddNodeUser("u-1"); err != nil {
		t.Fatal(err)
	}

	n := &personalNode{r: SetupRouter(db, store, nil, nil, nil, personalCfg(true), v, people), people: people, db: db}
	w := n.post(t, "/api/calendar/manifest", syncDevice, body, true)
	if want := `{"need":["` + meetingKey + `"],"total":0,"deleted":0}`; w.Code != http.StatusOK || w.Body.String() != want {
		t.Fatalf("manifest with the drive unplugged: %d %s, want %s", w.Code, w.Body, want)
	}
	// The routes sit in the /api group, behind ShadowAuth: the sync is filed
	// under the account the token verified as. Outside it, the auth status
	// would be unset and the rows would fall to the node owner, owner-1.
	if got := n.count(t, `SELECT COUNT(*) FROM phone_sync_state WHERE owner_user_id = 'u-1' AND device_id = ?`, syncDevice); got != 1 {
		t.Fatalf("sync state rows for u-1 = %d, want 1", got)
	}

	// Without a store the routes are left out, like on an old node.
	old := &personalNode{r: SetupRouter(db, store, nil, nil, nil, personalCfg(true), v, nil), db: db}
	if w := old.post(t, "/api/calendar/manifest", syncDevice, body, true); w.Code != http.StatusNotFound {
		t.Fatalf("no store: %d %s, want 404", w.Code, w.Body)
	}
}
