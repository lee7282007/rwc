package watch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/registry/database"
)

type recorder struct {
	alerts []Alert
	fail   int // fail this many deliveries before succeeding
}

func (r *recorder) Notify(_ context.Context, a Alert) error {
	if r.fail > 0 {
		r.fail--
		return errors.New("delivery failed")
	}
	r.alerts = append(r.alerts, a)
	return nil
}

type fixture struct {
	t    *testing.T
	db   *database.DB
	now  time.Time
	rec  *recorder
	w    *Watcher
	node string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })

	f := &fixture{t: t, db: db, rec: &recorder{}, node: "node-1",
		now: time.Date(2026, 9, 15, 5, 0, 0, 0, time.UTC)}
	if err := db.UpsertNode(&database.Node{
		NodeID: f.node, InstanceID: "i1", NodeType: "server", NodeName: "家里的 Mac mini",
		Platform: "darwin", ServicePort: 18081, UserID: "owner-1",
	}); err != nil {
		t.Fatalf("UpsertNode() error = %v", err)
	}
	f.w = &Watcher{DB: db, OfflineAfter: 10 * time.Minute, Notifier: f.rec,
		Now: func() time.Time { return f.now }}
	return f
}

func (f *fixture) heartbeat(at time.Time) {
	f.t.Helper()
	if err := f.db.SetLastSeenForTest(f.node, at); err != nil {
		f.t.Fatalf("SetLastSeenForTest() error = %v", err)
	}
}

func (f *fixture) check(at time.Time) {
	f.t.Helper()
	f.now = at
	if err := f.w.Check(context.Background()); err != nil {
		f.t.Fatalf("Check() error = %v", err)
	}
}

// 56 nodes already sit in the registry, most long gone. Deploying the watcher
// must not page anyone about nodes that were dead before it existed.
func TestNodesAlreadyOfflineWhenWatchingStartsStayQuiet(t *testing.T) {
	f := newFixture(t)
	f.heartbeat(f.now.Add(-5 * 24 * time.Hour))

	for i := 0; i < 5; i++ {
		f.check(f.now.Add(time.Duration(i) * time.Minute))
	}
	if len(f.rec.alerts) != 0 {
		t.Fatalf("got %d alerts for a node that was offline before watching began", len(f.rec.alerts))
	}
}

func TestGoingOfflineSendsOneAlert(t *testing.T) {
	f := newFixture(t)
	last := f.now
	f.heartbeat(last)
	f.check(last) // baseline: online

	f.check(last.Add(9 * time.Minute))
	if len(f.rec.alerts) != 0 {
		t.Fatal("alerted before the offline threshold")
	}

	for m := 11; m < 60; m++ {
		f.check(last.Add(time.Duration(m) * time.Minute))
	}
	if len(f.rec.alerts) != 1 {
		t.Fatalf("got %d alerts over an hour offline, want exactly 1", len(f.rec.alerts))
	}
	a := f.rec.alerts[0]
	if a.Kind != KindOffline || a.NodeName != "家里的 Mac mini" || !a.Since.Equal(last) {
		t.Errorf("alert = %+v, want offline for the Mac mini since its last heartbeat", a)
	}
}

func TestComingBackAnnouncesTheRecovery(t *testing.T) {
	f := newFixture(t)
	last := f.now
	f.heartbeat(last)
	f.check(last)
	f.check(last.Add(15 * time.Minute)) // offline alert

	back := last.Add(2 * time.Hour)
	f.heartbeat(back)
	f.check(back)
	f.check(back.Add(time.Minute))

	if len(f.rec.alerts) != 2 {
		t.Fatalf("got %d alerts, want offline then recovered", len(f.rec.alerts))
	}
	r := f.rec.alerts[1]
	if r.Kind != KindRecovered || r.Downtime != 2*time.Hour {
		t.Errorf("recovery = %+v, want recovered after 2h", r)
	}
}

// A heartbeat that is merely late — a restart, a brief network drop — is not
// an outage anyone needs to hear about.
func TestABriefGapIsNotAnOutage(t *testing.T) {
	f := newFixture(t)
	f.heartbeat(f.now)
	f.check(f.now)

	f.heartbeat(f.now.Add(8 * time.Minute))
	f.check(f.now.Add(8 * time.Minute))

	if len(f.rec.alerts) != 0 {
		t.Fatalf("got %d alerts for an 8-minute gap", len(f.rec.alerts))
	}
}

func TestAFailedDeliveryIsRetriedNotDropped(t *testing.T) {
	f := newFixture(t)
	f.rec.fail = 2
	last := f.now
	f.heartbeat(last)
	f.check(last)

	for m := 11; m < 20; m++ {
		f.check(last.Add(time.Duration(m) * time.Minute))
	}
	if len(f.rec.alerts) != 1 {
		t.Fatalf("got %d delivered alerts, want 1 after two failed attempts", len(f.rec.alerts))
	}
}

// State lives in the database: a registry restart must not re-send an alert.
func TestARegistryRestartDoesNotRepeatTheAlert(t *testing.T) {
	f := newFixture(t)
	last := f.now
	f.heartbeat(last)
	f.check(last)
	f.check(last.Add(15 * time.Minute))

	restarted := &Watcher{DB: f.db, OfflineAfter: 10 * time.Minute, Notifier: f.rec,
		Now: func() time.Time { return last.Add(30 * time.Minute) }}
	if err := restarted.Check(context.Background()); err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if len(f.rec.alerts) != 1 {
		t.Fatalf("got %d alerts after a restart, want still 1", len(f.rec.alerts))
	}
}

func TestAlertsCarryTheOwnersPhones(t *testing.T) {
	f := newFixture(t)
	if err := f.db.CreateUser(&database.User{ID: "owner-1", Phone: "13900000001", NetworkUser: "pb_o1"}); err != nil {
		t.Fatalf("CreateUser() error = %v", err)
	}
	if err := f.db.AddNodeMember(f.node, "owner-1", database.RoleOwner); err != nil {
		t.Fatalf("AddNodeMember() error = %v", err)
	}
	last := f.now
	f.heartbeat(last)
	f.check(last)
	f.check(last.Add(15 * time.Minute))

	if got := f.rec.alerts[0].OwnerPhones; len(got) != 1 || got[0] != "13900000001" {
		t.Errorf("owner phones = %v, want the owner's number", got)
	}
}

func TestAlertTextReadsInBeijingTime(t *testing.T) {
	a := Alert{Kind: KindOffline, NodeName: "家里的 Mac mini",
		Since: time.Date(2026, 9, 15, 5, 35, 0, 0, time.UTC), Downtime: 15 * time.Minute}
	text := a.Text()
	for _, want := range []string{"家里的 Mac mini", "离线", "09-15 13:35"} {
		if !strings.Contains(text, want) {
			t.Errorf("offline text %q missing %q", text, want)
		}
	}
	r := Alert{Kind: KindRecovered, NodeName: "家里的 Mac mini", Downtime: 2*time.Hour + 5*time.Minute}
	if text := r.Text(); !strings.Contains(text, "恢复") || !strings.Contains(text, "2小时5分钟") {
		t.Errorf("recovery text = %q", text)
	}
}

// 企业微信 and 钉钉 group robots both accept this shape.
func TestWebhookPostsARobotTextMessage(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		json.Unmarshal(raw, &body)
		w.Write([]byte(`{"errcode":0}`))
	}))
	defer srv.Close()

	n := &WebhookNotifier{URL: srv.URL}
	if err := n.Notify(context.Background(), Alert{Kind: KindOffline, NodeName: "Mac", Since: time.Now()}); err != nil {
		t.Fatalf("Notify() error = %v", err)
	}
	if body["msgtype"] != "text" {
		t.Fatalf("msgtype = %v, want text", body["msgtype"])
	}
	content, _ := body["text"].(map[string]any)["content"].(string)
	if !strings.Contains(content, "Mac") {
		t.Errorf("content = %q, want the node name", content)
	}
}

// A robot that answers 200 with an error code has not delivered anything.
func TestWebhookTreatsARobotErrorAsAFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"errcode":93000,"errmsg":"invalid webhook url"}`))
	}))
	defer srv.Close()

	err := (&WebhookNotifier{URL: srv.URL}).Notify(context.Background(), Alert{Kind: KindOffline, NodeName: "Mac"})
	if err == nil {
		t.Fatal("want an error when the robot rejects the message")
	}
}

type fakeSMS struct{ sent [][]string }

func (f *fakeSMS) SendTemplate(phone, templateID string, params []string) error {
	f.sent = append(f.sent, append([]string{phone, templateID}, params...))
	return nil
}

func TestSMSGoesToEachOwnerForOutagesOnly(t *testing.T) {
	sms := &fakeSMS{}
	n := &SMSNotifier{Sender: sms, TemplateID: "T1"}

	offline := Alert{Kind: KindOffline, NodeName: "Mac", Downtime: 12 * time.Minute, OwnerPhones: []string{"139", "138"}}
	if err := n.Notify(context.Background(), offline); err != nil {
		t.Fatalf("Notify() error = %v", err)
	}
	if len(sms.sent) != 2 || sms.sent[0][2] != "Mac" || sms.sent[0][3] != "12" {
		t.Errorf("sent = %v, want one SMS per owner with name and minutes", sms.sent)
	}

	// A text message for good news isn't worth what it costs.
	if err := n.Notify(context.Background(), Alert{Kind: KindRecovered, NodeName: "Mac", OwnerPhones: []string{"139"}}); err != nil {
		t.Fatalf("Notify(recovered) error = %v", err)
	}
	if len(sms.sent) != 2 {
		t.Errorf("recovery sent an SMS; want outages only")
	}
}
