package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
	"github.com/apex-nerd-labs/issue-factory/internal/runner"
)

type llmTestOptions struct {
	Agent   string
	Tools   bool
	Timeout time.Duration
}

type llmTestResult struct {
	Agent            string
	Provider         string
	BaseURL          string
	Model            string
	APIMode          string
	TTFT             time.Duration
	TotalLatency     time.Duration
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	CostUSD          float64
	ResponsePreview  string
	ToolCalls        []string
}

func newLLMCmd() *cobra.Command {
	llmCmd := &cobra.Command{
		Use:   "llm",
		Short: "Inspect and test configured LLM providers",
	}

	var agentName string
	var withTools bool
	var timeout time.Duration

	testCmd := &cobra.Command{
		Use:   "test",
		Short: "Send a short smoke-test prompt through the configured coder or reviewer provider",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _, err := config.Load(cfgFile, cmd.Flags())
			if err != nil {
				return err
			}
			res, err := runLLMTest(cmd.Context(), cfg, llmTestOptions{
				Agent:   agentName,
				Tools:   withTools,
				Timeout: timeout,
			}, nil)
			if err != nil {
				return err
			}
			printLLMTestResult(cmd.OutOrStdout(), res)
			return nil
		},
	}
	testCmd.Flags().StringVar(&agentName, "agent", "coder", "which agent config to test: coder or reviewer")
	testCmd.Flags().BoolVar(&withTools, "tools", false, "include a test function tool declaration in the request")
	testCmd.Flags().DurationVar(&timeout, "timeout", 45*time.Second, "request timeout")

	llmCmd.AddCommand(testCmd)
	return llmCmd
}

func runLLMTest(ctx context.Context, cfg *config.Config, opts llmTestOptions, httpClient *http.Client) (*llmTestResult, error) {
	role := strings.ToLower(strings.TrimSpace(opts.Agent))
	if role == "" {
		role = "coder"
	}
	var agentCfg config.AgentLLMConfig
	switch role {
	case "coder":
		agentCfg = cfg.EffectiveCoderLLM(nil)
	case "reviewer":
		agentCfg = cfg.EffectiveReviewerLLM(nil)
	default:
		return nil, fmt.Errorf("invalid --agent %q (expected 'coder' or 'reviewer')", opts.Agent)
	}

	if err := cfg.ValidateAgentLLM(role, agentCfg); err != nil {
		return nil, err
	}
	price, ok := cfg.LookupModelPrice(agentCfg.Provider, agentCfg.Model)
	if !ok {
		return nil, fmt.Errorf("%w: %s", runner.ErrMissingModelPrice, config.PricingKey(agentCfg.Provider, agentCfg.Model))
	}

	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	llm, err := runner.BuildADKModel(ctx, agentCfg, httpClient)
	if err != nil {
		return nil, fmt.Errorf("init %s model: %w", role, err)
	}

	prompt := "Reply with the single word OK."
	req := &model.LLMRequest{
		Model: agentCfg.Model,
		Contents: []*genai.Content{
			genai.NewContentFromText(prompt, genai.RoleUser),
		},
		Config: &genai.GenerateContentConfig{
			SystemInstruction: genai.NewContentFromText("You are running a connectivity smoke test. Be concise.", genai.RoleUser),
			MaxOutputTokens:   128,
		},
	}

	if opts.Tools {
		req.Contents = []*genai.Content{
			genai.NewContentFromText("Call the ping tool with message \"hello\".", genai.RoleUser),
		}
		req.Config.Tools = []*genai.Tool{
			{
				FunctionDeclarations: []*genai.FunctionDeclaration{
					{
						Name:        "ping",
						Description: "Connectivity test tool that echoes a short message.",
						ParametersJsonSchema: map[string]any{
							"type": "object",
							"properties": map[string]any{
								"message": map[string]any{
									"type":        "string",
									"description": "Message to echo back.",
								},
							},
							"required": []string{"message"},
						},
					},
				},
			},
		}
	}

	start := time.Now()
	var ttft time.Duration
	var gotFirst bool
	var textBuf strings.Builder
	var toolCalls []string
	var promptTok, compTok, totalTok int

	for resp, err := range llm.GenerateContent(ctx, req, true) {
		if err != nil {
			return nil, fmt.Errorf("llm %s (%s/%s) request failed: %w", role, agentCfg.Provider, agentCfg.Model, err)
		}
		if resp == nil {
			continue
		}
		if !gotFirst && hasVisibleOutput(resp) {
			ttft = time.Since(start)
			gotFirst = true
		}
		if resp.Content != nil {
			for _, part := range resp.Content.Parts {
				if part == nil {
					continue
				}
				if part.Text != "" && !resp.Partial {
					textBuf.WriteString(part.Text)
				}
				if part.FunctionCall != nil && !resp.Partial {
					argsJSON, _ := json.Marshal(part.FunctionCall.Args)
					toolCalls = append(toolCalls, fmt.Sprintf("%s(%s)", part.FunctionCall.Name, string(argsJSON)))
				}
			}
		}
		if resp.UsageMetadata != nil && !resp.Partial {
			promptTok = int(resp.UsageMetadata.PromptTokenCount)
			compTok = int(resp.UsageMetadata.CandidatesTokenCount)
			totalTok = int(resp.UsageMetadata.TotalTokenCount)
		}
	}
	totalLatency := time.Since(start)
	if !gotFirst {
		ttft = totalLatency
	}
	if totalTok == 0 {
		totalTok = promptTok + compTok
	}

	preview := strings.TrimSpace(textBuf.String())
	if len(preview) > 120 {
		preview = preview[:120] + "..."
	}

	return &llmTestResult{
		Agent:            role,
		Provider:         agentCfg.Provider,
		BaseURL:          agentCfg.BaseURL,
		Model:            agentCfg.Model,
		APIMode:          agentCfg.APIMode,
		TTFT:             ttft,
		TotalLatency:     totalLatency,
		PromptTokens:     promptTok,
		CompletionTokens: compTok,
		TotalTokens:      totalTok,
		CostUSD:          runner.ComputeCostUSD(price, promptTok, compTok),
		ResponsePreview:  preview,
		ToolCalls:        toolCalls,
	}, nil
}

func hasVisibleOutput(resp *model.LLMResponse) bool {
	if resp == nil || resp.Content == nil {
		return false
	}
	for _, p := range resp.Content.Parts {
		if p == nil {
			continue
		}
		if p.Text != "" || p.FunctionCall != nil {
			return true
		}
	}
	return false
}

func printLLMTestResult(w io.Writer, res *llmTestResult) {
	fmt.Fprintf(w, "Agent:         %s\n", res.Agent)
	fmt.Fprintf(w, "Provider:      %s\n", res.Provider)
	fmt.Fprintf(w, "Base URL:      %s\n", res.BaseURL)
	fmt.Fprintf(w, "Model:         %s\n", res.Model)
	if res.APIMode != "" {
		fmt.Fprintf(w, "API Mode:      %s\n", res.APIMode)
	}
	fmt.Fprintf(w, "TTFT:          %s\n", res.TTFT.Round(time.Millisecond))
	fmt.Fprintf(w, "Total Latency: %s\n", res.TotalLatency.Round(time.Millisecond))
	fmt.Fprintf(w, "Usage:         prompt=%d completion=%d total=%d\n", res.PromptTokens, res.CompletionTokens, res.TotalTokens)
	fmt.Fprintf(w, "Computed Cost: $%.6f\n", res.CostUSD)
	if len(res.ToolCalls) > 0 {
		fmt.Fprintf(w, "Tool Calls:    %s\n", strings.Join(res.ToolCalls, ", "))
	}
	if res.ResponsePreview != "" {
		fmt.Fprintf(w, "Response:      %s\n", res.ResponsePreview)
	}
}
