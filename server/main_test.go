package main

import (
	"errors"
	"testing"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/registry"
)

type failingTokenRefresher struct{}

func (failingTokenRefresher) RefreshTokens(string) (*registry.AuthResponse, error) {
	return nil, errors.New("registry error 401: invalid refresh token")
}

func TestRefreshRegistryTokensKeepsExistingAccessTokenOnRefreshFailure(t *testing.T) {
	cfg := &config.Config{
		AccessToken:  "still-valid-access",
		RefreshToken: "stale-refresh",
		UserID:       "user-1",
	}

	refreshRegistryTokens(cfg, failingTokenRefresher{})

	if cfg.AccessToken != "still-valid-access" {
		t.Fatalf("AccessToken changed after refresh failure: got %q", cfg.AccessToken)
	}
	if cfg.RefreshToken != "stale-refresh" {
		t.Fatalf("RefreshToken changed after refresh failure: got %q", cfg.RefreshToken)
	}
}
