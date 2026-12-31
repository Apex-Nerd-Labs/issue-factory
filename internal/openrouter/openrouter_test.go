package openrouter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
)

func TestChatAndCostCalculation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "gen-1",
			"model": "qwen/qwen3-coder",
			"choices": []map[string]any{{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": "done",
				},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":     100000,
				"completion_tokens": 50000,
				"total_tokens":      150000,
			},
		})
	}))
	defer srv.Close()

	c := NewClient("test-key", srv.URL, map[string]config.ModelPrice{
		"qwen/qwen3-coder": {PromptPer1M: 0.30, CompletionPer1M: 1.00},
	}, srv.Client())

	resp, cost, err := c.Chat(context.Background(), ChatRequest{
		Model:    "qwen/qwen3-coder",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "done" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	// 0.1M * $0.30 + 0.05M * $1.00 = $0.03 + $0.05 = $0.08
	if cost < 0.0799 || cost > 0.0801 {
		t.Fatalf("expected cost ~0.08, got %f", cost)
	}
}
