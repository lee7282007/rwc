package plugin_test

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/plugin"
)

const testSecret = "test-secret-value"

func TestSignAndVerify(t *testing.T) {
	claims := plugin.TokenClaims{
		UserID:      "user-123",
		PluginID:    "com.example.test",
		Permissions: []string{"photos.read", "credits.spend"},
		ExpiresAt:   time.Now().Add(time.Hour).Unix(),
	}
	tok, err := plugin.Sign(claims, testSecret)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	got, err := plugin.Verify(tok, testSecret)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got.UserID != claims.UserID {
		t.Errorf("UserID: got %q want %q", got.UserID, claims.UserID)
	}
	if got.PluginID != claims.PluginID {
		t.Errorf("PluginID: got %q want %q", got.PluginID, claims.PluginID)
	}
	if len(got.Permissions) != len(claims.Permissions) {
		t.Errorf("Permissions len: got %d want %d", len(got.Permissions), len(claims.Permissions))
	}
}

func TestVerifyWrongSecret(t *testing.T) {
	claims := plugin.TokenClaims{
		UserID:    "user-123",
		PluginID:  "com.example.test",
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}
	tok, _ := plugin.Sign(claims, testSecret)
	_, err := plugin.Verify(tok, "wrong-secret")
	if err == nil {
		t.Fatal("expected error for wrong secret, got nil")
	}
}

func TestVerifyExpired(t *testing.T) {
	claims := plugin.TokenClaims{
		UserID:    "user-123",
		PluginID:  "com.example.test",
		ExpiresAt: time.Now().Add(-time.Minute).Unix(),
	}
	tok, _ := plugin.Sign(claims, testSecret)
	_, err := plugin.Verify(tok, testSecret)
	if err == nil {
		t.Fatal("expected error for expired token, got nil")
	}
}

func TestVerifyMalformed(t *testing.T) {
	_, err := plugin.Verify("not.a.valid.token.here", testSecret)
	if err == nil {
		t.Fatal("expected error for malformed token")
	}
	_, err = plugin.Verify("onlytwoparts.split", testSecret)
	if err == nil {
		t.Fatal("expected error for two-part token")
	}
}

func TestHasPermission(t *testing.T) {
	claims := &plugin.TokenClaims{Permissions: []string{"photos.read", "credits.spend"}}
	if !plugin.HasPermission(claims, "photos.read") {
		t.Error("should have photos.read")
	}
	if !plugin.HasPermission(claims, "credits.spend") {
		t.Error("should have credits.spend")
	}
	if plugin.HasPermission(claims, "photos.write") {
		t.Error("should not have photos.write")
	}
	if plugin.HasPermission(claims, "") {
		t.Error("should not have empty permission")
	}
}
