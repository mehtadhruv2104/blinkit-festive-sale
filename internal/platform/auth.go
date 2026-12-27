package platform

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
)

// Tokens are "<userID>.<hmac>", so any service can verify one without a lookup.
func secret() []byte { return []byte(Env("AUTH_SECRET", "dev-only-secret")) }

func Token(userID string) string {
	m := hmac.New(sha256.New, secret())
	m.Write([]byte(userID))
	return userID + "." + hex.EncodeToString(m.Sum(nil))
}

// User returns the authenticated user ID from the Authorization header.
func User(r *http.Request) (string, bool) {
	t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return "", false
	}
	id, _, ok := strings.Cut(t, ".")
	if !ok || !hmac.Equal([]byte(t), []byte(Token(id))) {
		return "", false
	}
	return id, true
}

func InternalToken() string { return Env("INTERNAL_TOKEN", "dev-internal") }
