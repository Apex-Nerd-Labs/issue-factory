package webhook

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
	"github.com/apex-nerd-labs/issue-factory/internal/metrics"
	"github.com/apex-nerd-labs/issue-factory/internal/store"
)

func sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func TestWebhookSignatureDedupAndSelfIgnore(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.GitHub.WebhookSecret = "whsec"
	cfg.Repos = []config.RepoConfig{{Name: "apex/demo", Enabled: true}}
	st, err := store.Open(filepath.Join(t.TempDir(), "wh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	h := NewHandler(cfg, st, metrics.New(), nil)

	// Invalid signature -> 401.
	req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewBufferString("{}"))
	req.Header.Set("X-GitHub-Event", "ping")
	req.Header.Set("X-GitHub-Delivery", "d1")
	req.Header.Set("X-Hub-Signature-256", "sha256=bad")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rr.Code)
	}

	// Valid ping -> 200; duplicate delivery -> 200 ignored.
	body := []byte(`{"zen":"keep it simple"}`)
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(body))
		req.Header.Set("X-GitHub-Event", "ping")
		req.Header.Set("X-GitHub-Delivery", "d-ping-1")
		req.Header.Set("X-Hub-Signature-256", sign("whsec", body))
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("ping attempt %d: expected 200, got %d", i, rr.Code)
		}
	}

	// Self event from bot -> 202 and no job enqueued.
	selfPayload := []byte(`{"action":"opened","repository":{"full_name":"apex/demo","name":"demo","owner":{"login":"apex"}},"sender":{"login":"issue-factory[bot]"},"issue":{"number":1,"title":"hi","author_association":"OWNER"}}`)
	req = httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(selfPayload))
	req.Header.Set("X-GitHub-Event", "issues")
	req.Header.Set("X-GitHub-Delivery", "d-self-1")
	req.Header.Set("X-Hub-Signature-256", sign("whsec", selfPayload))
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", rr.Code)
	}
	jobs, _ := st.ListJobs(t.Context(), "", 10)
	if len(jobs) != 0 {
		t.Fatalf("expected 0 jobs for self event, got %d", len(jobs))
	}

	// HealthHandler -> 200.
	rr = httptest.NewRecorder()
	HealthHandler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", rr.Code)
	}
}
