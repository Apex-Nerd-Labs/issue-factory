package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	anthropicopt "github.com/anthropics/anthropic-sdk-go/option"
	openaiopt "github.com/openai/openai-go/v3/option"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/model/anthropicmodel"
	"google.golang.org/adk/v2/model/openaimodel"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
)

// ErrMissingModelPrice is returned when a configured provider+model has no entry in pricing.
var ErrMissingModelPrice = errors.New("missing model pricing")

// ResolveModelPrice looks up the price for provider+model, preferring "<provider>/<model>"
// before falling back to bare "<model>".
func ResolveModelPrice(pricing map[string]config.ModelPrice, provider, modelName string) (config.ModelPrice, bool) {
	if len(pricing) == 0 {
		return config.ModelPrice{}, false
	}
	if p, ok := pricing[config.PricingKey(provider, modelName)]; ok {
		return p, true
	}
	if p, ok := pricing[modelName]; ok {
		return p, true
	}
	return config.ModelPrice{}, false
}

// ComputeCostUSD calculates USD cost from prompt and completion token counts.
func ComputeCostUSD(price config.ModelPrice, promptTokens, completionTokens int) float64 {
	promptPer1M, completionPer1M := price.Effective()
	return (float64(promptTokens)/1_000_000.0)*promptPer1M + (float64(completionTokens)/1_000_000.0)*completionPer1M
}

// BuildADKModel constructs an ADK model.LLM for the given per-agent provider configuration.
// Supported providers:
//   - "openrouter": OpenAI-compatible preset defaulting to https://openrouter.ai/api/v1
//   - "openai": OpenAI-compatible endpoint (chat_completions or responses API mode)
//   - "anthropic": Anthropic Messages API via google.golang.org/adk/v2/model/anthropicmodel
func BuildADKModel(ctx context.Context, agentCfg config.AgentLLMConfig, httpClient *http.Client) (model.LLM, error) {
	provider := strings.ToLower(strings.TrimSpace(agentCfg.Provider))
	if provider == "" {
		provider = config.ProviderOpenRouter
	}
	modelName := strings.TrimSpace(agentCfg.Model)
	if modelName == "" {
		return nil, fmt.Errorf("llm model name is required for provider %q", provider)
	}

	switch provider {
	case config.ProviderOpenRouter, config.ProviderOpenAI:
		baseURL := strings.TrimSpace(agentCfg.BaseURL)
		if baseURL == "" {
			if provider == config.ProviderOpenRouter {
				baseURL = config.DefaultOpenRouterBaseURL
			} else {
				baseURL = config.DefaultOpenAIBaseURL
			}
		}

		apiMode := openaimodel.APIChatCompletions
		switch strings.ToLower(strings.TrimSpace(agentCfg.APIMode)) {
		case "", config.APIModeChatCompletions:
			apiMode = openaimodel.APIChatCompletions
		case config.APIModeResponses:
			apiMode = openaimodel.APIResponses
		default:
			return nil, fmt.Errorf("unsupported api_mode %q for provider %q (expected %q or %q)",
				agentCfg.APIMode, provider, config.APIModeChatCompletions, config.APIModeResponses)
		}

		apiKey := strings.TrimSpace(agentCfg.APIKey)
		if apiKey == "" {
			// Local OpenAI-compatible servers (e.g. Ollama) accept requests without a key,
			// but openai-go looks for OPENAI_API_KEY unless a non-empty key is supplied.
			apiKey = "local"
		}

		var opts []openaiopt.RequestOption
		for _, k := range sortedHeaderKeys(agentCfg.Headers) {
			opts = append(opts, openaiopt.WithHeader(k, agentCfg.Headers[k]))
		}

		return openaimodel.NewModel(ctx, modelName, &openaimodel.ClientConfig{
			APIKey:     apiKey,
			BaseURL:    baseURL,
			HTTPClient: httpClient,
			Options:    opts,
			API:        apiMode,
		})

	case config.ProviderAnthropic:
		baseURL := strings.TrimSpace(agentCfg.BaseURL)
		if baseURL == "" {
			baseURL = config.DefaultAnthropicBaseURL
		}

		apiKey := strings.TrimSpace(agentCfg.APIKey)
		if apiKey == "" {
			// anthropicmodel refuses ambient env vars when BaseURL is set and requires
			// an explicit credential; use a placeholder for keyless local endpoints.
			apiKey = "local"
		}

		var reqOpts []anthropicopt.RequestOption
		for _, k := range sortedHeaderKeys(agentCfg.Headers) {
			reqOpts = append(reqOpts, anthropicopt.WithHeader(k, agentCfg.Headers[k]))
		}

		cfg := anthropicmodel.ClientConfig{
			Backend:        anthropicmodel.BackendAnthropic,
			APIKey:         apiKey,
			BaseURL:        baseURL,
			HTTPClient:     httpClient,
			MaxTokens:      agentCfg.MaxTokens,
			RequestOptions: reqOpts,
		}
		return anthropicmodel.NewModel(ctx, modelName, cfg)

	default:
		return nil, fmt.Errorf("unsupported llm provider %q (expected %q, %q, or %q)",
			provider, config.ProviderOpenRouter, config.ProviderOpenAI, config.ProviderAnthropic)
	}
}

func sortedHeaderKeys(h map[string]string) []string {
	if len(h) == 0 {
		return nil
	}
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
