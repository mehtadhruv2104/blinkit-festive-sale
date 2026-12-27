package checkout

import (
	"testing"
	"time"
)

func TestSignature(t *testing.T) {
	now, body := time.Now(), []byte(`{"order_id":"x"}`)
	h := Sign("s", body, now)
	if !Verify("s", h, body, now) {
		t.Fatal("valid signature rejected")
	}
	if Verify("other", h, body, now) || Verify("s", h, []byte(`{}`), now) || Verify("s", h, body, now.Add(time.Hour)) || Verify("s", "", body, now) {
		t.Fatal("invalid signature accepted")
	}
}
