package github

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVerifyWebhookSignature(t *testing.T) {
	secret := "top-secret-webhook"
	payload := []byte(`{"action":"opened"}`)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	if !VerifyWebhookSignature(secret, payload, sig) {
		t.Fatal("expected valid signature")
	}
	if VerifyWebhookSignature(secret, payload, "sha256=deadbeef") {
		t.Fatal("expected invalid signature to fail")
	}
	if VerifyWebhookSignature(secret, payload, "") {
		t.Fatal("expected empty signature to fail")
	}
}

func TestClientJWTAndTokenCachingAndLabels(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var tokenCalls atomic.Int32
	var labelCreated atomic.Bool
	var labelDeleted atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/app/installations/99/access_tokens":
			tokenCalls.Add(1)
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":      "ghs_mock_token",
				"expires_at": time.Now().UTC().Add(time.Hour),
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/apex/demo/labels/factory:run":
			if !labelCreated.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"name": "factory:run"})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/apex/demo/labels":
			labelCreated.Store(true)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"name": "factory:run"})
		case r.Method == http.MethodDelete && r.URL.Path == "/repos/apex/demo/issues/7/labels/factory:run":
			labelDeleted.Store(true)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(12345, key, srv.URL, srv.Client())
	ctx := context.Background()

	created, err := c.EnsureRepoLabel(ctx, 99, "apex", "demo", "factory:run", "6f42c1", "Only maintainers")
	if err != nil || !created {
		t.Fatalf("expected label created, got created=%v err=%v", created, err)
	}
	// Second call is idempotent (no-op).
	created2, err := c.EnsureRepoLabel(ctx, 99, "apex", "demo", "factory:run", "6f42c1", "Only maintainers")
	if err != nil || created2 {
		t.Fatalf("expected idempotent no-op, got created=%v err=%v", created2, err)
	}
	if err := c.RemoveIssueLabel(ctx, 99, "apex", "demo", 7, "factory:run"); err != nil {
		t.Fatalf("RemoveIssueLabel: %v", err)
	}
	if !labelDeleted.Load() {
		t.Fatal("expected DELETE call for label removal")
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("expected 1 installation token request (cached), got %d", tokenCalls.Load())
	}
}
