package wechat

import (
	"reflect"
	"testing"
	"time"
)

// selfStore opens a store in dir (a fresh temp dir when dir is "").
func selfStore(t *testing.T, dir string) *Store {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// selfMessage stores one text message from sender in chat wxid_test_mom.
func selfMessage(t *testing.T, s *Store, localID int64, sender string) {
	t.Helper()
	if _, err := s.InsertMessages([]Message{{ChatID: "wxid_test_mom", LocalID: localID, Sender: sender, Kind: "text",
		Text: "测试", SentAt: time.Unix(1700000000+localID, 0)}}); err != nil {
		t.Fatal(err)
	}
}

// setSelfAndCheck runs SetSelf(account) and checks what Self returns after it.
func setSelfAndCheck(t *testing.T, s *Store, account, wantAccount, wantWxid string) {
	t.Helper()
	if err := s.SetSelf(account); err != nil {
		t.Fatalf("SetSelf(%q): %v", account, err)
	}
	gotAccount, gotWxid, err := s.Self()
	if err != nil || gotAccount != wantAccount || gotWxid != wantWxid {
		t.Fatalf("after SetSelf(%q): Self = %q, %q, %v; want %q, %q", account, gotAccount, gotWxid, err, wantAccount, wantWxid)
	}
}

// selfStamp reads self_updated_at; setSelfStamp overwrites it, so a test
// can tell a write from none within one second.
func selfStamp(t *testing.T, s *Store) string {
	t.Helper()
	var v string
	if err := s.db.QueryRow(`SELECT value FROM account_meta WHERE key = 'self_updated_at'`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func setSelfStamp(t *testing.T, s *Store, v string) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE account_meta SET value = ? WHERE key = 'self_updated_at'`, v); err != nil {
		t.Fatal(err)
	}
}

func TestSelfCandidates(t *testing.T) {
	for _, tc := range []struct {
		account string
		want    []string
	}{
		{"wxid_abc_1f2e", []string{"wxid_abc_1f2e", "wxid_abc", "wxid"}},
		{"testuser_abc", []string{"testuser_abc", "testuser"}},
		{"testuser", []string{"testuser"}},
		{"_abc", []string{"_abc"}},
		{"", nil},
	} {
		if got := selfCandidates(tc.account); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("selfCandidates(%q) = %q, want %q", tc.account, got, tc.want)
		}
	}
}

// The folder name carries a suffix the messages' sender id does not.
func TestSetSelfFindsTheSenderBehindTheFolderName(t *testing.T) {
	s := selfStore(t, "")
	selfMessage(t, s, 1, "wxid_test_mom")
	selfMessage(t, s, 2, "wxid_abc")
	setSelfAndCheck(t, s, "wxid_abc_1f2e", "wxid_abc_1f2e", "wxid_abc")
}

// When the folder name itself is the sender id, it wins over its prefixes.
func TestSetSelfTakesTheWholeFolderNameWhenThatIsTheSender(t *testing.T) {
	s := selfStore(t, "")
	selfMessage(t, s, 1, "wxid_test_mom")
	selfMessage(t, s, 2, "wxid_abc_1f2e")
	setSelfAndCheck(t, s, "wxid_abc_1f2e", "wxid_abc_1f2e", "wxid_abc_1f2e")
}

// Before any message of its own the sender id stays "", and a later call
// finds it; what was found survives reopening the store.
func TestSetSelfBeforeAnyMessageFindsItLater(t *testing.T) {
	dir := t.TempDir()
	s := selfStore(t, dir)
	setSelfAndCheck(t, s, "wxid_abc_1f2e", "wxid_abc_1f2e", "")
	selfMessage(t, s, 1, "wxid_test_mom")
	setSelfAndCheck(t, s, "wxid_abc_1f2e", "wxid_abc_1f2e", "")
	selfMessage(t, s, 2, "wxid_abc")
	setSelfAndCheck(t, s, "wxid_abc_1f2e", "wxid_abc_1f2e", "wxid_abc")
	s.Close()

	again := selfStore(t, dir)
	if account, wxid, err := again.Self(); err != nil || account != "wxid_abc_1f2e" || wxid != "wxid_abc" {
		t.Fatalf("after reopening: Self = %q, %q, %v", account, wxid, err)
	}
}

// Once the sender id is known, SetSelf with the same account writes
// nothing; so does a call that still finds no sender id.
func TestSetSelfWritesNothingWhenNothingChanged(t *testing.T) {
	s := selfStore(t, "")
	setSelfAndCheck(t, s, "wxid_abc_1f2e", "wxid_abc_1f2e", "")
	setSelfStamp(t, s, "1")
	setSelfAndCheck(t, s, "wxid_abc_1f2e", "wxid_abc_1f2e", "")
	if got := selfStamp(t, s); got != "1" {
		t.Fatalf("self_updated_at = %q after a call that found nothing new, want it left at 1", got)
	}
	selfMessage(t, s, 1, "wxid_abc")
	setSelfAndCheck(t, s, "wxid_abc_1f2e", "wxid_abc_1f2e", "wxid_abc")
	if got := selfStamp(t, s); got == "1" {
		t.Fatal("self_updated_at not written when the sender id was found")
	}
	setSelfStamp(t, s, "2")
	setSelfAndCheck(t, s, "wxid_abc_1f2e", "wxid_abc_1f2e", "wxid_abc")
	if got := selfStamp(t, s); got != "2" {
		t.Fatalf("self_updated_at = %q after the cheap path, want it left at 2", got)
	}
}

// Another account (WeChat signed in as someone else) clears the old sender
// id and looks again.
func TestSetSelfStartsOverForAnotherAccount(t *testing.T) {
	s := selfStore(t, "")
	selfMessage(t, s, 1, "wxid_abc")
	setSelfAndCheck(t, s, "wxid_abc_1f2e", "wxid_abc_1f2e", "wxid_abc")
	setSelfStamp(t, s, "1")
	setSelfAndCheck(t, s, "wxid_other_9a8b", "wxid_other_9a8b", "")
	if got := selfStamp(t, s); got == "1" {
		t.Fatal("self_updated_at not written for another account")
	}
	selfMessage(t, s, 2, "wxid_other")
	setSelfAndCheck(t, s, "wxid_other_9a8b", "wxid_other_9a8b", "wxid_other")
}

func TestSetSelfWithoutAnAccountDoesNothing(t *testing.T) {
	s := selfStore(t, "")
	selfMessage(t, s, 1, "wxid_abc")
	setSelfAndCheck(t, s, "", "", "")
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM account_meta`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("account_meta rows = %d, %v; want 0", n, err)
	}
}
