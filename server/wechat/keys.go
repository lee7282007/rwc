package wechat

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ErrNoKey means no key is stored for a database (never captured, or removed).
var ErrNoKey = errors.New("wechat: no key for database")

// errNoKeyRaw is the sentinel a keyLoader returns when the item is absent; it
// is wrapped into ErrNoKey by LoadKey.
var errNoKeyRaw = errors.New("not found")

// keychainService is the macOS keychain service name under which the one-time
// keygrab tool stores each database's key.
const keychainService = "rwc.wechat"

// keyLoader reads a secret from the keychain given a service and account. It is
// a variable so tests can inject keys without touching the real keychain.
var keyLoader = securityFindPassword

// LoadKey returns the hex key for the database at relPath under the given
// account, reading it from the keychain. It returns ErrNoKey when absent.
func LoadKey(wxid, relPath string) (string, error) {
	key, err := loadChatlogKeeperKey(wxid)
	if err == nil {
		return key, nil
	}
	if !errors.Is(err, errNoKeyRaw) {
		return "", err
	}

	account := wxid + "/" + relPath
	key, err = keyLoader(keychainService, account)
	if err != nil {
		if errors.Is(err, errNoKeyRaw) {
			return "", fmt.Errorf("%w: %s", ErrNoKey, relPath)
		}
		return "", err
	}
	return strings.TrimSpace(key), nil
}

// loadChatlogKeeperKey reads the account-scoped master-key cache maintained by
// chatlog-keeper. The cache filename is SHA-256(wxid), which lets us find the
// matching local key without exposing the account id in a path. New WeChat 4.1
// clients use this one master key to derive a page key for each database.
func loadChatlogKeeperKey(wxid string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("wechat: resolve home for chatlog-keeper key: %w", err)
	}
	digest := sha256.Sum256([]byte(wxid))
	path := filepath.Join(
		home,
		"Library",
		"Application Support",
		"chatlog-keeper",
		"secrets",
		"wechat_accounts",
		hex.EncodeToString(digest[:])+".key",
	)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", errNoKeyRaw
		}
		return "", fmt.Errorf("wechat: read chatlog-keeper key: %w", err)
	}
	key := strings.TrimSpace(string(raw))
	decoded, err := hex.DecodeString(key)
	if err != nil || len(decoded) != 32 {
		return "", fmt.Errorf("wechat: invalid chatlog-keeper key cache")
	}
	return key, nil
}

// securityFindPassword shells out to /usr/bin/security to read a generic
// password. A missing item (exit status 44) maps to errNoKeyRaw.
func securityFindPassword(service, account string) (string, error) {
	cmd := exec.Command("/usr/bin/security", "find-generic-password", "-s", service, "-a", account, "-w")
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 44 {
			return "", errNoKeyRaw
		}
		return "", fmt.Errorf("wechat: read keychain: %w", err)
	}
	return string(out), nil
}
