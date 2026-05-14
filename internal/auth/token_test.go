package auth

import (
	"testing"
	"time"
)

func TestSignAndParse(t *testing.T) {
	token, err := Sign(TokenClaims{
		ServiceID:      "db",
		Subject:        "tester",
		ExpireAt:       time.Now().Add(time.Minute).Unix(),
		MaxConnections: 2,
	}, "secret")
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	claims, err := Parse(token, "secret")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if claims.ServiceID != "db" || claims.Subject != "tester" || claims.MaxConnections != 2 {
		t.Fatalf("unexpected claims: %#v", claims)
	}
}
