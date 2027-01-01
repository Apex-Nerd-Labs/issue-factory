package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
)

func TestLLMTestCommand_OpenAIAndTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		hasTools := req["tools"] != nil

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		if hasTools {
			chunks := []string{
				`data: {"id":"c1","object":"chat.completion.chunk","created":1700000000,"model":"local-coder","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ping","arguments":"{\"message\":\"hello\"}"}}]},"finish_reason":null}]}` + "\n\n",
				`data: {"id":"c1","object":"chat.completion.chunk","created":1700000000,"model":"local-coder","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":40,"completion_tokens":15,"total_tokens":55}}` + "\n\n",
				"data: [DONE]\n\n",
			}
			for _, c := range chunks {
				_, _ = io.WriteString(w, c)
				if flusher != nil {
					flusher.Flush()
				}
			}
			return
		}
		chunks := []string{
			`data: {"id":"c2","object":"chat.completion.chunk","created":1700000000,"model":"local-coder","choices":[{"index":0,"delta":{"role":"assistant","content":"OK"},"finish_reason":null}]}` + "\n\n",
			`data: {"id":"c2","object":"chat.completion.chunk","created":1700000000,"model":"local-coder","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":5,"total_tokens":25}}` + "\n\n",
			"data: [DONE]\n\n",
		}
		for _, c := range chunks {
			_, _ = io.WriteString(w, c)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	zero := 0.0
	cfg := config.DefaultConfig()
	cfg.LLM.Coder = config.AgentLLMConfig{
		Provider: config.ProviderOpenAI,
		BaseURL:  srv.URL,
		Model:    "local-coder",
		APIMode:  config.APIModeChatCompletions,
	}
	cfg.LLM.Pricing = map[string]config.ModelPrice{
		"openai/local-coder": {Price: &zero},
	}

	res, err := runLLMTest(context.Background(), cfg, llmTestOptions{
		Agent:   "coder",
		Tools:   true,
		Timeout: 10 * time.Second,
	}, srv.Client())
	if err != nil {
		t.Fatalf("runLLMTest openai --tools: %v", err)
	}
	if len(res.ToolCalls) != 1 || !strings.Contains(res.ToolCalls[0], "ping") {
		t.Fatalf("expected ping tool call, got %v", res.ToolCalls)
	}
	if res.PromptTokens != 40 || res.CompletionTokens != 15 || res.CostUSD != 0 {
		t.Fatalf("unexpected usage/cost: %+v", res)
	}
	var buf bytes.Buffer
	printLLMTestResult(&buf, res)
	out := buf.String()
	for _, want := range []string{"TTFT:", "Total Latency:", "Usage:", "Computed Cost:", "Tool Calls:"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestLLMTestCommand_AnthropicAndFailClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		events := []string{
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-haiku-4-5\",\"content\":[],\"usage\":{\"input_tokens\":100,\"output_tokens\":1}}}\n\n",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":10}}\n\n",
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

	cfg := config.DefaultConfig()
	cfg.LLM.Reviewer = config.AgentLLMConfig{
		Provider:  config.ProviderAnthropic,
		BaseURL:   srv.URL,
		APIKey:    "sk-ant-test",
		Model:     "claude-haiku-4-5",
		MaxTokens: 256,
	}
	// Missing pricing should fail closed.
	if _, err := runLLMTest(context.Background(), cfg, llmTestOptions{Agent: "reviewer"}, srv.Client()); err == nil {
		t.Fatal("expected fail-closed error when pricing is missing")
	}

	cfg.LLM.Pricing = map[string]config.ModelPrice{
		"anthropic/claude-haiku-4-5": {PromptPer1M: 0.80, CompletionPer1M: 4.00},
	}
	res, err := runLLMTest(context.Background(), cfg, llmTestOptions{Agent: "reviewer", Timeout: 10 * time.Second}, srv.Client())
	if err != nil {
		t.Fatalf("runLLMTest anthropic: %v", err)
	}
	if res.ResponsePreview != "OK" {
		t.Fatalf("expected OK preview, got %q", res.ResponsePreview)
	}
	if res.PromptTokens != 100 || res.CompletionTokens != 10 {
		t.Fatalf("unexpected usage: %+v", res)
	}
	// 100/1e6 * 0.80 + 10/1e6 * 4.00 = 0.00012
	if res.CostUSD < 0.00011 || res.CostUSD > 0.00013 {
		t.Fatalf("unexpected cost: %.6f", res.CostUSD)
	}
}
