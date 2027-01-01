package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
	"github.com/apex-nerd-labs/issue-factory/internal/workspace"
)

func TestBuildADKModel_OpenAIChatCompletions(t *testing.T) {
	var callCount atomic.Int32
	var seenReferer, seenAuth string
	var seenToolNames []string
	var sawToolResult bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
			return
		}
		seenAuth = r.Header.Get("Authorization")
		seenReferer = r.Header.Get("HTTP-Referer")

		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if tools, ok := req["tools"].([]any); ok {
			for _, raw := range tools {
				tm, _ := raw.(map[string]any)
				fn, _ := tm["function"].(map[string]any)
				if name, _ := fn["name"].(string); name != "" {
					seenToolNames = append(seenToolNames, name)
				}
			}
		}
		if msgs, ok := req["messages"].([]any); ok {
			for _, raw := range msgs {
				mm, _ := raw.(map[string]any)
				if mm["role"] == "tool" {
					sawToolResult = true
				}
			}
		}

		n := callCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":      "chatcmpl-1",
				"object":  "chat.completion",
				"created": 1700000000,
				"model":   "qwen/qwen3-coder",
				"choices": []any{
					map[string]any{
						"index": 0,
						"message": map[string]any{
							"role":    "assistant",
							"content": "",
							"tool_calls": []any{
								map[string]any{
									"id":   "call_1",
									"type": "function",
									"function": map[string]any{
										"name":      "echo",
										"arguments": "{\"msg\":\"hi\"}",
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
				"usage": map[string]any{
					"prompt_tokens":     120,
					"completion_tokens": 30,
					"total_tokens":      150,
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl-2",
			"object":  "chat.completion",
			"created": 1700000001,
			"model":   "qwen/qwen3-coder",
			"choices": []any{
				map[string]any{
					"index": 0,
					"message": map[string]any{
						"role":    "assistant",
						"content": "Done echoing.",
					},
					"finish_reason": "stop",
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     200,
				"completion_tokens": 20,
				"total_tokens":      220,
			},
		})
	}))
	defer srv.Close()

	llm, err := BuildADKModel(context.Background(), config.AgentLLMConfig{
		Provider: config.ProviderOpenRouter,
		BaseURL:  srv.URL,
		APIKey:   "or-test-key",
		Model:    "qwen/qwen3-coder",
		APIMode:  config.APIModeChatCompletions,
		Headers:  map[string]string{"HTTP-Referer": "https://apexnerdlabs.com"},
	}, srv.Client())
	if err != nil {
		t.Fatalf("BuildADKModel: %v", err)
	}

	req1 := &model.LLMRequest{
		Model: "qwen/qwen3-coder",
		Contents: []*genai.Content{
			genai.NewContentFromText("Call echo", genai.RoleUser),
		},
		Config: &genai.GenerateContentConfig{
			SystemInstruction: genai.NewContentFromText("Be helpful.", genai.RoleUser),
			Tools: []*genai.Tool{{
				FunctionDeclarations: []*genai.FunctionDeclaration{{
					Name:        "echo",
					Description: "Echoes a message",
					ParametersJsonSchema: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"msg": map[string]any{"type": "string"},
						},
					},
				}},
			}},
		},
	}

	var firstResp *model.LLMResponse
	for resp, err := range llm.GenerateContent(context.Background(), req1, false) {
		if err != nil {
			t.Fatalf("turn 1 error: %v", err)
		}
		firstResp = resp
	}
	if firstResp == nil || firstResp.UsageMetadata == nil || firstResp.UsageMetadata.PromptTokenCount != 120 {
		t.Fatalf("unexpected turn 1 response: %+v", firstResp)
	}
	if seenAuth != "Bearer or-test-key" || seenReferer != "https://apexnerdlabs.com" {
		t.Fatalf("headers not forwarded: auth=%q referer=%q", seenAuth, seenReferer)
	}
	if len(seenToolNames) == 0 || seenToolNames[0] != "echo" {
		t.Fatalf("expected tool declaration echo, got %v", seenToolNames)
	}

	// Turn 2: send tool result back.
	req2 := &model.LLMRequest{
		Model: "qwen/qwen3-coder",
		Contents: []*genai.Content{
			genai.NewContentFromText("Call echo", genai.RoleUser),
			firstResp.Content,
			{
				Role: genai.RoleUser,
				Parts: []*genai.Part{
					genai.NewPartFromFunctionResponse("echo", map[string]any{"result": "hi"}),
				},
			},
		},
	}
	req2.Contents[2].Parts[0].FunctionResponse.ID = "call_1"

	var secondResp *model.LLMResponse
	for resp, err := range llm.GenerateContent(context.Background(), req2, false) {
		if err != nil {
			t.Fatalf("turn 2 error: %v", err)
		}
		secondResp = resp
	}
	if !sawToolResult {
		t.Fatal("expected OpenAI wire request to carry tool result message")
	}
	if secondResp == nil || extractText(secondResp.Content) != "Done echoing." {
		t.Fatalf("unexpected turn 2 text: %+v", secondResp)
	}
}

func TestBuildADKModel_OpenAIResponses(t *testing.T) {
	var seenPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "resp_123",
			"object": "response",
			"status": "completed",
			"model":  "gpt-4.1-mini",
			"output": []any{
				map[string]any{
					"id":     "msg_1",
					"type":   "message",
					"status": "completed",
					"role":   "assistant",
					"content": []any{
						map[string]any{
							"type":        "output_text",
							"text":        "Responses API OK",
							"annotations": []any{},
						},
					},
				},
			},
			"usage": map[string]any{
				"input_tokens":  50,
				"output_tokens": 12,
				"total_tokens":  62,
			},
		})
	}))
	defer srv.Close()

	llm, err := BuildADKModel(context.Background(), config.AgentLLMConfig{
		Provider: config.ProviderOpenAI,
		BaseURL:  srv.URL,
		APIKey:   "sk-test",
		Model:    "gpt-4.1-mini",
		APIMode:  config.APIModeResponses,
	}, srv.Client())
	if err != nil {
		t.Fatalf("BuildADKModel responses: %v", err)
	}

	req := &model.LLMRequest{
		Model:    "gpt-4.1-mini",
		Contents: []*genai.Content{genai.NewContentFromText("Ping", genai.RoleUser)},
	}
	var got *model.LLMResponse
	for resp, err := range llm.GenerateContent(context.Background(), req, false) {
		if err != nil {
			t.Fatalf("responses turn error: %v", err)
		}
		got = resp
	}
	if seenPath != "/responses" {
		t.Fatalf("expected /responses path, got %q", seenPath)
	}
	if got == nil || extractText(got.Content) != "Responses API OK" {
		t.Fatalf("unexpected responses output: %+v", got)
	}
	if got.UsageMetadata == nil || got.UsageMetadata.PromptTokenCount != 50 || got.UsageMetadata.CandidatesTokenCount != 12 {
		t.Fatalf("unexpected responses usage: %+v", got.UsageMetadata)
	}
}

func TestBuildADKModel_AnthropicMessages_ToolsStreamingAndRetry(t *testing.T) {
	var attempts atomic.Int32
	var seenAPIKey string
	var seenMaxTokens float64
	var sawSystem, sawToolDecl, sawToolResult bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
			return
		}
		seenAPIKey = r.Header.Get("x-api-key")

		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		if mt, ok := req["max_tokens"].(float64); ok {
			seenMaxTokens = mt
		}
		if req["system"] != nil {
			sawSystem = true
		}
		if tools, ok := req["tools"].([]any); ok && len(tools) > 0 {
			sawToolDecl = true
		}
		if msgs, ok := req["messages"].([]any); ok {
			for _, raw := range msgs {
				mm, _ := raw.(map[string]any)
				if blocks, ok := mm["content"].([]any); ok {
					for _, b := range blocks {
						bm, _ := b.(map[string]any)
						if bm["type"] == "tool_result" {
							sawToolResult = true
						}
					}
				}
			}
		}

		n := attempts.Add(1)
		// First attempt returns 500 to verify SDK retry handling.
		if n == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"api_error","message":"transient"}}`))
			return
		}

		isStream, _ := req["stream"].(bool)
		if !isStream && n == 2 {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":          "msg_1",
				"type":        "message",
				"role":        "assistant",
				"model":       "claude-sonnet-4-6",
				"stop_reason": "tool_use",
				"content": []any{
					map[string]any{
						"type":  "tool_use",
						"id":    "toolu_01",
						"name":  "ping",
						"input": map[string]any{"message": "hello"},
					},
				},
				"usage": map[string]any{
					"input_tokens":  140,
					"output_tokens": 35,
				},
			})
			return
		}

		// Streaming SSE response for turn 2 (after tool_result).
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		events := []string{
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_2\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-4-6\",\"content\":[],\"usage\":{\"input_tokens\":210,\"output_tokens\":1}}}\n\n",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Anthropic \"}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":18}}\n\n",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		}
		for _, ev := range events {
			_, _ = io.WriteString(w, ev)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	llm, err := BuildADKModel(context.Background(), config.AgentLLMConfig{
		Provider:  config.ProviderAnthropic,
		BaseURL:   srv.URL,
		APIKey:    "sk-ant-test",
		Model:     "claude-sonnet-4-6",
		MaxTokens: 2048,
	}, srv.Client())
	if err != nil {
		t.Fatalf("BuildADKModel anthropic: %v", err)
	}

	// Turn 1: non-streaming with system prompt + tool declaration (hits 500 once then succeeds).
	req1 := &model.LLMRequest{
		Model:    "claude-sonnet-4-6",
		Contents: []*genai.Content{genai.NewContentFromText("Call ping", genai.RoleUser)},
		Config: &genai.GenerateContentConfig{
			SystemInstruction: genai.NewContentFromText("You are a concise tester.", genai.RoleUser),
			Tools: []*genai.Tool{{
				FunctionDeclarations: []*genai.FunctionDeclaration{{
					Name:        "ping",
					Description: "Echoes a message",
					ParametersJsonSchema: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"message": map[string]any{"type": "string"},
						},
						"required": []string{"message"},
					},
				}},
			}},
		},
	}

	var turn1 *model.LLMResponse
	for resp, err := range llm.GenerateContent(context.Background(), req1, false) {
		if err != nil {
			t.Fatalf("anthropic turn 1 failed: %v", err)
		}
		turn1 = resp
	}
	if seenAPIKey != "sk-ant-test" {
		t.Fatalf("expected x-api-key header, got %q", seenAPIKey)
	}
	if !sawSystem || !sawToolDecl || seenMaxTokens != 2048 {
		t.Fatalf("missing anthropic fields: system=%v tools=%v max_tokens=%v", sawSystem, sawToolDecl, seenMaxTokens)
	}
	if turn1 == nil || turn1.UsageMetadata == nil || turn1.UsageMetadata.PromptTokenCount != 140 || turn1.UsageMetadata.CandidatesTokenCount != 35 {
		t.Fatalf("unexpected anthropic turn 1 usage: %+v", turn1)
	}
	if len(turn1.Content.Parts) == 0 || turn1.Content.Parts[0].FunctionCall == nil || turn1.Content.Parts[0].FunctionCall.Name != "ping" {
		t.Fatalf("expected tool_use -> FunctionCall ping, got %+v", turn1.Content)
	}

	// Turn 2: streaming SSE with tool_result round-trip.
	toolRespPart := genai.NewPartFromFunctionResponse("ping", map[string]any{"ok": true})
	toolRespPart.FunctionResponse.ID = turn1.Content.Parts[0].FunctionCall.ID
	req2 := &model.LLMRequest{
		Model: "claude-sonnet-4-6",
		Contents: []*genai.Content{
			genai.NewContentFromText("Call ping", genai.RoleUser),
			turn1.Content,
			{Role: genai.RoleUser, Parts: []*genai.Part{toolRespPart}},
		},
		Config: req1.Config,
	}

	var partials int
	var finalResp *model.LLMResponse
	for resp, err := range llm.GenerateContent(context.Background(), req2, true) {
		if err != nil {
			t.Fatalf("anthropic streaming turn 2 failed: %v", err)
		}
		if resp.Partial {
			partials++
		} else {
			finalResp = resp
		}
	}
	if !sawToolResult {
		t.Fatal("expected anthropic wire request to carry tool_result block")
	}
	if partials == 0 {
		t.Fatal("expected streaming partial chunks from anthropic SSE")
	}
	if finalResp == nil || extractText(finalResp.Content) != "Anthropic OK" {
		t.Fatalf("unexpected final streamed text: %+v", finalResp)
	}
	if finalResp.UsageMetadata == nil || finalResp.UsageMetadata.PromptTokenCount != 210 || finalResp.UsageMetadata.CandidatesTokenCount != 18 {
		t.Fatalf("unexpected streamed usage: %+v", finalResp.UsageMetadata)
	}
}

func TestADKRunner_MixedProvidersAndFailClosedPricing(t *testing.T) {
	// Strip git hook env vars before initializing temp git repo.
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"} {
		t.Setenv(k, "")
	}

	// Fake OpenAI Chat Completions server for coder: writes hello.txt on turn 1, finishes on turn 2.
	var coderCalls atomic.Int32
	openaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := coderCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "c1", "object": "chat.completion", "created": 1700000000, "model": "qwen/qwen3-coder",
				"choices": []any{map[string]any{
					"index": 0,
					"message": map[string]any{
						"role": "assistant", "content": "",
						"tool_calls": []any{map[string]any{
							"id": "call_w1", "type": "function",
							"function": map[string]any{
								"name":      "write_file",
								"arguments": "{\"path\":\"hello.txt\",\"content\":\"hello mixed\\n\"}",
							},
						}},
					},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 1000, "completion_tokens": 200, "total_tokens": 1200},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "c2", "object": "chat.completion", "created": 1700000001, "model": "qwen/qwen3-coder",
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": "Wrote hello.txt."},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 500, "completion_tokens": 100, "total_tokens": 600},
		})
	}))
	defer openaiSrv.Close()

	// Fake Anthropic Messages server for reviewer: calls exit_loop with APPROVE.
	var reviewerCalls atomic.Int32
	anthropicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reviewerCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "m1", "type": "message", "role": "assistant", "model": "claude-haiku-4-5",
			"stop_reason": "tool_use",
			"content": []any{map[string]any{
				"type": "tool_use",
				"id":   "toolu_exit",
				"name": "exit_loop",
				"input": map[string]any{
					"decision": "APPROVE",
					"summary":  "Mixed-provider diff looks good.",
				},
			}},
			"usage": map[string]any{"input_tokens": 800, "output_tokens": 100},
		})
	}))
	defer anthropicSrv.Close()

	ws := newMemWorkspace(func(_ context.Context, _ []string, _ map[string]string) (workspace.CommandResult, error) {
		return workspace.CommandResult{ExitCode: 0, Output: "ok"}, nil
	})

	// Verify fail-closed when pricing is missing.
	unpriced := NewADKRunner(ADKConfig{
		Coder: config.AgentLLMConfig{
			Provider: config.ProviderOpenAI,
			BaseURL:  openaiSrv.URL,
			APIKey:   "local",
			Model:    "unpriced-coder",
		},
		Reviewer: config.AgentLLMConfig{
			Provider: config.ProviderAnthropic,
			BaseURL:  anthropicSrv.URL,
			APIKey:   "sk-ant-test",
			Model:    "claude-haiku-4-5",
		},
		Pricing: map[string]config.ModelPrice{},
	})
	_, err := unpriced.RunIssue(context.Background(), IssueRequest{
		IssueNumber: 99,
		Title:       "Should fail closed",
		Workspace:   ws,
		Limits:      config.LimitsConfig{MaxIterations: 2, MaxCostUSD: 1.0, WallTimeout: 10 * time.Second},
	})
	if !errors.Is(err, ErrMissingModelPrice) {
		t.Fatalf("expected ErrMissingModelPrice, got: %v", err)
	}

	// Now run mixed providers with explicit pricing.
	wsReal := ws
	mixed := NewADKRunner(ADKConfig{
		Coder: config.AgentLLMConfig{
			Provider: config.ProviderOpenAI,
			BaseURL:  openaiSrv.URL,
			APIKey:   "local",
			Model:    "qwen/qwen3-coder",
			APIMode:  config.APIModeChatCompletions,
		},
		Reviewer: config.AgentLLMConfig{
			Provider:  config.ProviderAnthropic,
			BaseURL:   anthropicSrv.URL,
			APIKey:    "sk-ant-test",
			Model:     "claude-haiku-4-5",
			MaxTokens: 1024,
		},
		Pricing: map[string]config.ModelPrice{
			"openai/qwen/qwen3-coder":    {PromptPer1M: 1.0, CompletionPer1M: 2.0},
			"anthropic/claude-haiku-4-5": {PromptPer1M: 0.8, CompletionPer1M: 4.0},
		},
	})

	res, err := mixed.RunIssue(context.Background(), IssueRequest{
		IssueNumber:     42,
		Title:           "Create hello.txt",
		Body:            "Write hello.txt",
		AllowedCommands: [][]string{{"go", "test", "./..."}},
		Workspace:       wsReal,
		Limits: config.LimitsConfig{
			MaxIterations: 2,
			MaxSteps:      10,
			MaxCostUSD:    5.0,
			WallTimeout:   15 * time.Second,
		},
	})
	if err != nil {
		t.Fatalf("mixed RunIssue failed: %v", err)
	}
	if res.ExitReason != ExitReasonResolved {
		t.Fatalf("expected resolved, got %s", res.ExitReason)
	}
	if coderCalls.Load() < 2 || reviewerCalls.Load() < 1 {
		t.Fatalf("expected both servers called: coder=%d reviewer=%d", coderCalls.Load(), reviewerCalls.Load())
	}
	// Tokens: coder (1000+200 + 500+100 = 1800) + reviewer (800+100 = 900) = 2700.
	if res.Tokens != 2700 {
		t.Fatalf("expected 2700 total tokens, got %d", res.Tokens)
	}
	// Cost: coder (1500/1e6*1.0 + 300/1e6*2.0 = 0.0021) + reviewer (800/1e6*0.8 + 100/1e6*4.0 = 0.00104) = 0.00314.
	if fmt.Sprintf("%.5f", res.CostUSD) != "0.00314" {
		t.Fatalf("expected cost $0.00314, got $%.5f", res.CostUSD)
	}
}
