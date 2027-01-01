package orchestrator_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"iter"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
	"github.com/apex-nerd-labs/issue-factory/internal/github"
	"github.com/apex-nerd-labs/issue-factory/internal/metrics"
	"github.com/apex-nerd-labs/issue-factory/internal/orchestrator"
	"github.com/apex-nerd-labs/issue-factory/internal/runner"
	"github.com/apex-nerd-labs/issue-factory/internal/store"
	"github.com/apex-nerd-labs/issue-factory/internal/webhook"
)

type e2eFakeLLM struct {
	name    string
	mu      sync.Mutex
	calls   int
	handler func(ctx context.Context, call int, req *model.LLMRequest) (*model.LLMResponse, error)
}

func (f *e2eFakeLLM) Name() string                     { return f.name }
func (f *e2eFakeLLM) Capabilities() model.Capabilities { return model.Capabilities{} }
func (f *e2eFakeLLM) GenerateContent(ctx context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		f.mu.Lock()
		f.calls++
		c := f.calls
		h := f.handler
		f.mu.Unlock()
		resp, err := h(ctx, c, req)
		yield(resp, err)
	}
}

func e2eTextResp(text string, promptTok, compTok int32) *model.LLMResponse {
	return &model.LLMResponse{
		Content:      genai.NewContentFromText(text, genai.RoleModel),
		TurnComplete: true,
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount:     promptTok,
			CandidatesTokenCount: compTok,
			TotalTokenCount:      promptTok + compTok,
		},
	}
}

func e2eToolResp(name string, args map[string]any, promptTok, compTok int32) *model.LLMResponse {
	return &model.LLMResponse{
		Content: &genai.Content{
			Role:  genai.RoleModel,
			Parts: []*genai.Part{genai.NewPartFromFunctionCall(name, args)},
		},
		TurnComplete: true,
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount:     promptTok,
			CandidatesTokenCount: compTok,
			TotalTokenCount:      promptTok + compTok,
		},
	}
}

func setupADKEnv(t *testing.T, allowedCmds [][]string) (*config.Config, *store.Store, *mockGitHubServer, *rsa.PrivateKey, string) {
	t.Helper()
	mockGH := newMockGitHub(t)
	bare := makeBareRepo(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Database.Path = filepath.Join(t.TempDir(), "test.db")
	cfg.Workspace.BaseDir = t.TempDir()
	cfg.GitHub.AppID = 101
	cfg.GitHub.WebhookSecret = "test-secret"
	cfg.GitHub.APIBaseURL = mockGH.srv.URL
	cfg.Limits.MaxRetries = 1
	cfg.Repos = []config.RepoConfig{{
		Name:            "apex/demo",
		Enabled:         true,
		DefaultBranch:   "main",
		AllowedCommands: allowedCmds,
	}}
	st, err := store.Open(cfg.Database.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return cfg, st, mockGH, key, bare
}

func TestEndToEndADKLoopResolvedOpensPR(t *testing.T) {
	cfg, st, mockGH, privKey, bareRepo := setupADKEnv(t, [][]string{{"test", "-f", "solution.txt"}})

	coderLLM := &e2eFakeLLM{
		name: "qwen/qwen3-coder",
		handler: func(_ context.Context, call int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			switch call {
			case 1:
				// Iteration 1: don't create solution.txt yet -> verifier fails.
				return e2eTextResp("exploring repo", 300, 50), nil
			case 2:
				// Iteration 2: create solution.txt -> verifier passes.
				return e2eToolResp("write_file", map[string]any{"path": "solution.txt", "content": "resolved\n"}, 400, 80), nil
			default:
				return e2eTextResp("wrote solution.txt", 200, 40), nil
			}
		},
	}
	reviewLLM := &e2eFakeLLM{
		name: "openai/gpt-4.1-mini",
		handler: func(_ context.Context, _ int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			return e2eToolResp("exit_loop", map[string]any{"decision": "APPROVE", "summary": "Verified and clean."}, 300, 60), nil
		},
	}

	adkRunner := runner.NewADKRunner(runner.ADKConfig{
		Pricing: cfg.OpenRouter.ModelPricing,
		ModelFactory: func(_ context.Context, modelName string) (model.LLM, error) {
			if modelName == cfg.OpenRouter.ReviewModel {
				return reviewLLM, nil
			}
			return coderLLM, nil
		},
	})

	reg := metrics.New()
	ghClient := github.NewClient(cfg.GitHub.AppID, privKey, mockGH.srv.URL, mockGH.srv.Client())
	orch := orchestrator.New(cfg, st, ghClient, adkRunner, reg, slog.Default())
	orch.GitCloneURLOverride = bareRepo

	h := webhook.NewHandler(cfg, st, reg, slog.Default())
	rec := sendSignedWebhook(t, h, cfg.GitHub.WebhookSecret, "issues", "adk-e2e-resolved", map[string]any{
		"action":       "opened",
		"installation": map[string]any{"id": 99},
		"repository": map[string]any{
			"full_name":      "apex/demo",
			"default_branch": "main",
			"owner":          map[string]any{"login": "apex"},
			"name":           "demo",
		},
		"sender": map[string]any{"login": "cjbrown822"},
		"issue": map[string]any{
			"number":             201,
			"title":              "Add solution file",
			"body":               "Create solution.txt",
			"author_association": "OWNER",
			"labels":             []map[string]any{{"name": "enhancement"}},
		},
	})
	if rec.Code != 202 {
		t.Fatalf("webhook status=%d body=%s", rec.Code, rec.Body.String())
	}

	drain(t, orch)

	mockGH.mu.Lock()
	prCount := len(mockGH.prs)
	appliedLabels := append([]string(nil), mockGH.issueLabelsApplied...)
	mockGH.mu.Unlock()

	if prCount != 1 {
		t.Fatalf("expected 1 PR opened after resolved ADK loop, got %d", prCount)
	}
	if len(appliedLabels) != 0 {
		t.Fatalf("expected no needs-human label on resolved run, got %v", appliedLabels)
	}

	rendered := reg.Render()
	for _, metric := range []string{
		`issue_factory_loop_exits_total{reason="resolved"} 1`,
		`issue_factory_loop_iterations_total{exit_reason="resolved"} 2`,
		`issue_factory_loop_cost_usd_total{exit_reason="resolved"}`,
	} {
		if !strings.Contains(rendered, metric) {
			t.Errorf("metrics missing %q:\n%s", metric, rendered)
		}
	}
}

func TestEndToEndADKLoopCostCapNeedsHumanNoPR(t *testing.T) {
	cfg, st, mockGH, privKey, bareRepo := setupADKEnv(t, [][]string{{"test", "-f", "never-created.txt"}})
	cfg.Limits.MaxCostUSD = 1.00
	cfg.Limits.MaxTokens = 10_000_000
	cfg.Limits.MaxIterations = 5

	coderLLM := &e2eFakeLLM{
		name: "qwen/qwen3-coder",
		handler: func(_ context.Context, _ int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			// 2M completion tokens at $1.00/1M = $2.00 > $1.00 cap.
			return e2eTextResp("spent budget", 500_000, 2_000_000), nil
		},
	}

	adkRunner := runner.NewADKRunner(runner.ADKConfig{
		Pricing: cfg.OpenRouter.ModelPricing,
		ModelFactory: func(_ context.Context, _ string) (model.LLM, error) {
			return coderLLM, nil
		},
	})

	reg := metrics.New()
	ghClient := github.NewClient(cfg.GitHub.AppID, privKey, mockGH.srv.URL, mockGH.srv.Client())
	orch := orchestrator.New(cfg, st, ghClient, adkRunner, reg, slog.Default())
	orch.GitCloneURLOverride = bareRepo

	h := webhook.NewHandler(cfg, st, reg, slog.Default())
	rec := sendSignedWebhook(t, h, cfg.GitHub.WebhookSecret, "issues", "adk-e2e-costcap", map[string]any{
		"action":       "opened",
		"installation": map[string]any{"id": 99},
		"repository": map[string]any{
			"full_name":      "apex/demo",
			"default_branch": "main",
			"owner":          map[string]any{"login": "apex"},
			"name":           "demo",
		},
		"sender": map[string]any{"login": "cjbrown822"},
		"issue": map[string]any{
			"number":             202,
			"title":              "Expensive issue",
			"body":               "Will exceed cost cap",
			"author_association": "OWNER",
			"labels":             []map[string]any{{"name": "bug"}},
		},
	})
	if rec.Code != 202 {
		t.Fatalf("webhook status=%d body=%s", rec.Code, rec.Body.String())
	}

	drain(t, orch)

	mockGH.mu.Lock()
	prCount := len(mockGH.prs)
	appliedLabels := append([]string(nil), mockGH.issueLabelsApplied...)
	_, repoHasLabel := mockGH.labels["factory:needs-human"]
	lastComment := ""
	if len(mockGH.comments) > 0 {
		lastComment = mockGH.comments[len(mockGH.comments)-1]
	}
	mockGH.mu.Unlock()

	if prCount != 0 {
		t.Fatalf("expected 0 PRs when cost cap hit, got %d", prCount)
	}
	if !repoHasLabel {
		t.Fatal("expected factory:needs-human repo label to be auto-created")
	}
	if len(appliedLabels) != 1 || appliedLabels[0] != "factory:needs-human" {
		t.Fatalf("expected factory:needs-human applied to issue, got %v", appliedLabels)
	}
	for _, want := range []string{"cost_cap", "Iterations used", "Estimated cost", "Last verifier output"} {
		if !strings.Contains(lastComment, want) {
			t.Errorf("needs-human comment missing %q:\n%s", want, lastComment)
		}
	}
	if !strings.Contains(reg.Render(), `issue_factory_loop_exits_total{reason="cost_cap"} 1`) {
		t.Fatalf("expected cost_cap exit metric, got:\n%s", reg.Render())
	}
}
