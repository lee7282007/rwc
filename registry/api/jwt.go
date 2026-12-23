package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// JWTClaims holds the payload of an access token.
type JWTClaims struct {
	UserID      string `json:"sub"`
	NetworkUser string `json:"network_user"`
	Exp         int64  `json:"exp"`
	Iat         int64  `json:"iat"`
}

// GenerateAccessToken creates a non-expiring HMAC-SHA256 signed JWT.
// Login remains valid until the refresh token is revoked.
func GenerateAccessToken(secret, userID, networkUser string) (string, error) {
	header := base64url(mustJSON(map[string]string{"alg": "HS256", "typ": "JWT"}))

	claims := JWTClaims{
		UserID:      userID,
		NetworkUser: networkUser,
		Exp:         0, // no expiry
		Iat:         0,
	}
	payload := base64url(mustJSON(claims))

	sig := sign(secret, header+"."+payload)
	return header + "." + payload + "." + sig, nil
}

// ValidateAccessToken verifies the JWT signature. Tokens do not expire.
func ValidateAccessToken(secret, tokenStr string) (*JWTClaims, error) {
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid token format")
	}

	expected := sign(secret, parts[0]+"."+parts[1])
	if !hmac.Equal([]byte(expected), []byte(parts[2])) {
		return nil, fmt.Errorf("invalid signature")
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}

	var claims JWTClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, fmt.Errorf("parse claims: %w", err)
	}

	return &claims, nil
}

// GenerateRefreshToken returns a random 32-byte hex string.
func GenerateRefreshToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func sign(secret, data string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(data))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func base64url(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}

func mustJSON(v interface{}) []byte {
	b, _ := json.Marshal(v)
	return b
}
