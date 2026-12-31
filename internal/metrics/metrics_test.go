package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMetricsRender(t *testing.T) {
	reg := New()
	reg.IncJob("issue_code", "completed")
	reg.ObserveJobDuration("issue_code", 12.5)
	reg.AddTokens("coding", "qwen/qwen3-coder", 4200)
	reg.AddCostUSD("coding", "qwen/qwen3-coder", 0.0025)
	reg.IncReview("APPROVE")
	reg.IncWebhook("issues", "enqueued")

	rec := httptest.NewRecorder()
	reg.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != 200 {
		t.Fatalf("status=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"issue_factory_jobs_total{kind=\"issue_code\",status=\"completed\"} 1",
		"issue_factory_tokens_total{role=\"coding\",model=\"qwen/qwen3-coder\"} 4200",
		"issue_factory_reviews_total{outcome=\"APPROVE\"} 1",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
}
