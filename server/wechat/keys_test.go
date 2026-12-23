package wechat

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadKeyInjected(t *testing.T) {
	orig := keyLoader
	t.Cleanup(func() { keyLoader = orig })

	keyLoader = func(service, account string) (string, error) {
		if account == "lixu_abc/message/message_0.db" {
			return "deadbeef", nil
		}
		return "", errNoKeyRaw
	}

	got, err := LoadKey("lixu_abc", "message/message_0.db")
	if err != nil {
		t.Fatalf("LoadKey: %v", err)
	}
	if got != "deadbeef" {
		t.Fatalf("LoadKey = %q", got)
	}

	if _, err := LoadKey("lixu_abc", "message/message_9.db"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("missing key = %v, want ErrNoKey", err)
	}
}

func TestLoadKeyUsesChatlogKeeperAccountCache(t *testing.T) {
	orig := keyLoader
	t.Cleanup(func() { keyLoader = orig })
	keyLoader = func(_, _ string) (string, error) { return "", errNoKeyRaw }

	home := t.TempDir()
	t.Setenv("HOME", home)
	wxid := "lixu_abc"
	digest := sha256.Sum256([]byte(wxid))
	keyPath := filepath.Join(
		home,
		"Library",
		"Application Support",
		"chatlog-keeper",
		"secrets",
		"wechat_accounts",
		fmt.Sprintf("%x.key", digest),
	)
	if err := os.MkdirAll(filepath.Dir(keyPath), 0700); err != nil {
		t.Fatalf("create chatlog-keeper cache dir: %v", err)
	}
	const cachedKey = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	if err := os.WriteFile(keyPath, []byte(cachedKey+"\n"), 0600); err != nil {
		t.Fatalf("write chatlog-keeper cache: %v", err)
	}

	got, err := LoadKey(wxid, "message/message_0.db")
	if err != nil {
		t.Fatalf("LoadKey(chatlog-keeper cache): %v", err)
	}
	if got != cachedKey {
		t.Fatalf("LoadKey = %q, want chatlog-keeper cached key", got)
	}
}
