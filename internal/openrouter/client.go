package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
)

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type ToolDef struct {
	Type     string          `json:"type"`
	Function ToolFunctionDef `json:"function"`
}

type ToolFunctionDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type ChatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Tools       []ToolDef `json:"tools,omitempty"`
	Temperature float64   `json:"temperature,omitempty"`
}

type Usage struct {
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	Cost             float64 `json:"cost,omitempty"`
}

type ChatResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Index        int     `json:"index"`
		Message      Message `json:"message"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Usage Usage `json:"usage"`
}

// Client calls OpenRouter's OpenAI-compatible Chat Completions API.
type Client struct {
	apiKey     string
	baseURL    string
	pricing    map[string]config.ModelPrice
	httpClient *http.Client
}

func NewClient(apiKey, baseURL string, pricing map[string]config.ModelPrice, hc *http.Client) *Client {
	if baseURL == "" {
		baseURL = "https://openrouter.ai/api/v1"
	}
	if hc == nil {
		hc = &http.Client{Timeout: 120 * time.Second}
	}
	return &Client{
		apiKey:     apiKey,
		baseURL:    strings.TrimRight(baseURL, "/"),
		pricing:    pricing,
		httpClient: hc,
	}
}

// Chat sends a chat completion request with basic retry on 429/5xx.
func (c *Client) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, float64, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, 0, err
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, 0, ctx.Err()
			case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
			}
		}
		hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(payload))
		if err != nil {
			return nil, 0, err
		}
		hreq.Header.Set("Authorization", "Bearer "+c.apiKey)
		hreq.Header.Set("Content-Type", "application/json")
		hreq.Header.Set("X-Title", "issue-factory")

		resp, err := c.httpClient.Do(hreq)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("openrouter status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, 0, fmt.Errorf("openrouter status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var out ChatResponse
		if err := json.Unmarshal(body, &out); err != nil {
			return nil, 0, fmt.Errorf("decode openrouter response: %w", err)
		}
		cost := c.EstimateCost(req.Model, out.Usage)
		return &out, cost, nil
	}
	return nil, 0, lastErr
}

// EstimateCost uses OpenRouter's reported cost if > 0, otherwise computes from configured per-1M pricing.
func (c *Client) EstimateCost(model string, u Usage) float64 {
	if u.Cost > 0 {
		return u.Cost
	}
	p, ok := c.pricing[model]
	if !ok {
		return 0
	}
	return (float64(u.PromptTokens)/1_000_000.0)*p.PromptPer1M +
		(float64(u.CompletionTokens)/1_000_000.0)*p.CompletionPer1M
}
