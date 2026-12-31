package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
	"github.com/apex-nerd-labs/issue-factory/internal/openrouter"
	"github.com/apex-nerd-labs/issue-factory/internal/workspace"
)

func TestOpenRouterRunnerIssueAndLimits(t *testing.T) {
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := step.Add(1)
		switch n {
		case 1:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id":   "call_1",
							"type": "function",
							"function": map[string]string{
								"name":      "write_file",
								"arguments": `{"path":"hello.txt","content":"fixed"}`,
							},
						}},
					},
				}},
				"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 50, "total_tokens": 150, "cost": 0.01},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id":   "call_2",
							"type": "function",
							"function": map[string]string{
								"name":      "finish",
								"arguments": `{"summary":"Fixed hello.txt","test_results":"all green"}`,
							},
						}},
					},
				}},
				"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 50, "total_tokens": 150, "cost": 0.01},
			})
		}
	}))
	defer srv.Close()

	ws := workspace.NewFromExistingDir(t.TempDir(), [][]string{{"echo", "ok"}}, true)
	r := NewOpenRouterRunner(openrouter.NewClient("key", srv.URL, nil, srv.Client()))

	res, err := r.RunIssue(context.Background(), IssueRequest{
		RepoFullName: "apex/demo",
		IssueNumber:  1,
		Title:        "Fix hello",
		Body:         "Write hello.txt",
		Branch:       "fix/1-fix-hello",
		Model:        "qwen/qwen3-coder",
		Limits: config.LimitsConfig{
			MaxSteps:    5,
			MaxTokens:   10000,
			MaxCostUSD:  1.0,
			WallTimeout: 10 * time.Second,
		},
		Workspace: ws,
	})
	if err != nil {
		t.Fatalf("RunIssue: %v", err)
	}
	if res.Summary != "Fixed hello.txt" || res.Steps != 2 || res.Tokens != 300 {
		t.Fatalf("unexpected result: %+v", res)
	}
	content, err := ws.ReadFile("hello.txt")
	if err != nil || content != "fixed" {
		t.Fatalf("expected hello.txt='fixed', got %q err=%v", content, err)
	}

	step.Store(0)
	_, err = r.RunIssue(context.Background(), IssueRequest{
		RepoFullName: "apex/demo",
		IssueNumber:  2,
		Title:        "Too costly",
		Model:        "qwen/qwen3-coder",
		Limits: config.LimitsConfig{
			MaxSteps:   5,
			MaxTokens:  10000,
			MaxCostUSD: 0.005,
		},
		Workspace: ws,
	})
	if err == nil || !strings.Contains(err.Error(), "cost limit exceeded") {
		t.Fatalf("expected cost limit error, got %v", err)
	}
}

func TestOpenRouterRunnerReview(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{
					"role":    "assistant",
					"content": `{"decision":"APPROVE","summary":"Looks clean","comments":[]}`,
				},
			}},
			"usage": map[string]any{"prompt_tokens": 500, "completion_tokens": 100, "total_tokens": 600, "cost": 0.002},
		})
	}))
	defer srv.Close()

	r := NewOpenRouterRunner(openrouter.NewClient("key", srv.URL, nil, srv.Client()))
	rev, err := r.RunReview(context.Background(), ReviewRequest{
		RepoFullName: "apex/demo",
		PRNumber:     10,
		Title:        "fix: demo",
		Diff:         "+hello",
		Model:        "openai/gpt-4.1-mini",
	})
	if err != nil {
		t.Fatalf("RunReview: %v", err)
	}
	if rev.Decision != "APPROVE" || rev.Summary != "Looks clean" {
		t.Fatalf("unexpected review: %+v", rev)
	}
}
