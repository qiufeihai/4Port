package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type TokenClaims struct {
	ServiceID      string `json:"service_id"`
	Subject        string `json:"sub,omitempty"`
	ExpireAt       int64  `json:"exp"`
	MaxConnections int    `json:"max_connections,omitempty"`
	Note           string `json:"note,omitempty"`
}

func Sign(claims TokenClaims, secret string) (string, error) {
	if claims.ServiceID == "" {
		return "", errors.New("service_id is required")
	}
	if claims.ExpireAt <= 0 {
		return "", errors.New("exp must be set")
	}

	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}

	body := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return body + "." + sig, nil
}

func Parse(token, secret string) (TokenClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return TokenClaims{}, errors.New("invalid token format")
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(parts[0]))
	expected := mac.Sum(nil)

	got, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return TokenClaims{}, fmt.Errorf("decode token signature: %w", err)
	}
	if !hmac.Equal(expected, got) {
		return TokenClaims{}, errors.New("invalid token signature")
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return TokenClaims{}, fmt.Errorf("decode token payload: %w", err)
	}

	var claims TokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return TokenClaims{}, fmt.Errorf("decode token claims: %w", err)
	}
	if claims.ServiceID == "" {
		return TokenClaims{}, errors.New("token missing service_id")
	}
	if claims.MaxConnections <= 0 {
		claims.MaxConnections = 1
	}
	if time.Now().Unix() >= claims.ExpireAt {
		return TokenClaims{}, errors.New("token expired")
	}
	return claims, nil
}
