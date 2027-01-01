package runner

import (
	"context"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	adkrunner "google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
	"github.com/apex-nerd-labs/issue-factory/internal/workspace"
)

// fakeLLM implements ADK's model.LLM for deterministic unit testing.
type fakeLLM struct {
	name    string
	mu      sync.Mutex
	calls   int
	reqs    []*model.LLMRequest
	handler func(ctx context.Context, call int, req *model.LLMRequest) (*model.LLMResponse, error)
}

func (f *fakeLLM) Name() string { return f.name }

func (f *fakeLLM) Capabilities() model.Capabilities { return model.Capabilities{} }

func (f *fakeLLM) GenerateContent(ctx context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		f.mu.Lock()
		f.calls++
		call := f.calls
		f.reqs = append(f.reqs, req)
		h := f.handler
		f.mu.Unlock()

		resp, err := h(ctx, call, req)
		yield(resp, err)
	}
}

func (f *fakeLLM) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// memWorkspace is an in-memory workspace.Workspace for fast ADK loop tests.
type memWorkspace struct {
	mu      sync.Mutex
	files   map[string]string
	runCmd  func(ctx context.Context, argv []string, files map[string]string) (workspace.CommandResult, error)
	diffVal string
}

func newMemWorkspace(runCmd func(ctx context.Context, argv []string, files map[string]string) (workspace.CommandResult, error)) *memWorkspace {
	return &memWorkspace{
		files:  map[string]string{"main.go": "package main\n"},
		runCmd: runCmd,
	}
}

func (w *memWorkspace) Dir() string { return "/mem" }
func (w *memWorkspace) ReadFile(relPath string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	v, ok := w.files[relPath]
	if !ok {
		return "", errors.New("not found")
	}
	return v, nil
}
func (w *memWorkspace) WriteFile(relPath, content string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.files[relPath] = content
	w.diffVal = "diff --git a/" + relPath + " b/" + relPath + "\n+" + content
	return nil
}
func (w *memWorkspace) ListFiles(_ string) ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, 0, len(w.files))
	for k := range w.files {
		out = append(out, k)
	}
	return out, nil
}
func (w *memWorkspace) SearchFiles(pattern string) ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for k, v := range w.files {
		if strings.Contains(v, pattern) {
			out = append(out, k)
		}
	}
	return out, nil
}
func (w *memWorkspace) RunCommand(ctx context.Context, argv []string) (workspace.CommandResult, error) {
	w.mu.Lock()
	cp := make(map[string]string, len(w.files))
	for k, v := range w.files {
		cp[k] = v
	}
	fn := w.runCmd
	w.mu.Unlock()
	if fn == nil {
		return workspace.CommandResult{Argv: argv, ExitCode: 0, Output: "PASS"}, nil
	}
	return fn(ctx, argv, cp)
}
func (w *memWorkspace) GitDiff(_ context.Context) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.diffVal, nil
}
func (w *memWorkspace) HasChanges(_ context.Context) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.diffVal != "", nil
}
func (w *memWorkspace) CommitAndPush(_ context.Context, _, _, _ string) (string, error) {
	return "deadbeef", nil
}
func (w *memWorkspace) Cleanup() error { return nil }

func textResp(text string, promptTok, compTok int32) *model.LLMResponse {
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

func toolCallResp(id, name string, args map[string]any, promptTok, compTok int32) *model.LLMResponse {
	return &model.LLMResponse{
		Content: &genai.Content{
			Role: genai.RoleModel,
			Parts: []*genai.Part{
				genai.NewPartFromFunctionCall(name, args),
			},
		},
		TurnComplete: true,
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount:     promptTok,
			CandidatesTokenCount: compTok,
			TotalTokenCount:      promptTok + compTok,
		},
	}
}

func sysInstruction(req *model.LLMRequest) string {
	if req == nil || req.Config == nil || req.Config.SystemInstruction == nil {
		return ""
	}
	return extractText(req.Config.SystemInstruction)
}

func defaultTestPricing() map[string]config.ModelPrice {
	return map[string]config.ModelPrice{
		"qwen/qwen3-coder":    {PromptPer1M: 0.30, CompletionPer1M: 1.00},
		"openai/gpt-4.1-mini": {PromptPer1M: 0.40, CompletionPer1M: 1.60},
	}
}

func TestADKLoopExitsWhenGreenAndApproved(t *testing.T) {
	ws := newMemWorkspace(func(_ context.Context, argv []string, files map[string]string) (workspace.CommandResult, error) {
		if strings.Contains(files["fix.go"], "ok") {
			return workspace.CommandResult{Argv: argv, ExitCode: 0, Output: "ok ./..."}, nil
		}
		return workspace.CommandResult{Argv: argv, ExitCode: 1, Output: "missing fix"}, nil
	})

	coderLLM := &fakeLLM{
		name: "qwen/qwen3-coder",
		handler: func(_ context.Context, call int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			if call == 1 {
				return toolCallResp("c1", "write_file", map[string]any{"path": "fix.go", "content": "package main // ok\n"}, 1000, 200), nil
			}
			return textResp("Wrote fix.go", 500, 100), nil
		},
	}
	reviewLLM := &fakeLLM{
		name: "openai/gpt-4.1-mini",
		handler: func(_ context.Context, _ int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			return toolCallResp("r1", "exit_loop", map[string]any{
				"decision": "APPROVE",
				"summary":  "Looks clean and verified.",
			}, 800, 150), nil
		},
	}

	r := NewADKRunner(ADKConfig{
		Pricing: defaultTestPricing(),
		ModelFactory: func(_ context.Context, modelName string) (model.LLM, error) {
			if modelName == "openai/gpt-4.1-mini" {
				return reviewLLM, nil
			}
			return coderLLM, nil
		},
	})

	res, err := r.RunIssue(context.Background(), IssueRequest{
		RepoFullName:    "Apex-Nerd-Labs/issue-factory",
		IssueNumber:     42,
		Title:           "Add fix",
		Body:            "Please add fix.go",
		Branch:          "feat/42-add-fix",
		Model:           "qwen/qwen3-coder",
		ReviewModel:     "openai/gpt-4.1-mini",
		AllowedCommands: [][]string{{"go", "test", "./..."}},
		Limits:          config.LimitsConfig{MaxIterations: 5, MaxSteps: 25, MaxTokens: 150000, MaxCostUSD: 2.00, WallTimeout: time.Minute},
		Workspace:       ws,
	})
	if err != nil {
		t.Fatalf("RunIssue: %v", err)
	}
	if res.Unresolved || res.ExitReason != ExitReasonResolved {
		t.Fatalf("expected resolved, got %+v", res)
	}
	if res.Iterations != 1 {
		t.Fatalf("expected 1 iteration, got %d", res.Iterations)
	}
	if res.Tokens != 2750 || res.CostUSD <= 0 {
		t.Fatalf("expected tokens=2750 and cost>0, got tokens=%d cost=%.6f", res.Tokens, res.CostUSD)
	}
}

func TestADKLoopReviewRequestChangesFeedsBackToCoder(t *testing.T) {
	ws := newMemWorkspace(nil) // always green
	var secondIterInstruction string

	coderLLM := &fakeLLM{
		name: "qwen/qwen3-coder",
		handler: func(_ context.Context, call int, req *model.LLMRequest) (*model.LLMResponse, error) {
			switch call {
			case 1:
				return toolCallResp("c1", "write_file", map[string]any{"path": "a.go", "content": "v1"}, 500, 100), nil
			case 2:
				return textResp("wrote v1", 300, 50), nil
			case 3:
				secondIterInstruction = sysInstruction(req)
				return toolCallResp("c2", "write_file", map[string]any{"path": "a.go", "content": "v2 with nil check"}, 500, 100), nil
			default:
				return textResp("added nil check", 300, 50), nil
			}
		},
	}
	reviewLLM := &fakeLLM{
		name: "openai/gpt-4.1-mini",
		handler: func(_ context.Context, call int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			if call == 1 {
				return textResp(`{"decision":"REQUEST_CHANGES","summary":"Missing nil guard","comments":[{"path":"a.go","line":1,"body":"Add nil check"}]}`, 400, 80), nil
			}
			return toolCallResp("r2", "exit_loop", map[string]any{"decision": "APPROVE", "summary": "Nil check added."}, 400, 80), nil
		},
	}

	r := NewADKRunner(ADKConfig{
		Pricing: defaultTestPricing(),
		ModelFactory: func(_ context.Context, modelName string) (model.LLM, error) {
			if modelName == "openai/gpt-4.1-mini" {
				return reviewLLM, nil
			}
			return coderLLM, nil
		},
	})

	res, err := r.RunIssue(context.Background(), IssueRequest{
		RepoFullName:    "Apex-Nerd-Labs/issue-factory",
		IssueNumber:     43,
		Title:           "Nil safety",
		Branch:          "fix/43-nil-safety",
		Model:           "qwen/qwen3-coder",
		ReviewModel:     "openai/gpt-4.1-mini",
		AllowedCommands: [][]string{{"go", "test", "./..."}},
		Limits:          config.LimitsConfig{MaxIterations: 5, MaxSteps: 25, MaxTokens: 150000, MaxCostUSD: 2.00, WallTimeout: time.Minute},
		Workspace:       ws,
	})
	if err != nil {
		t.Fatalf("RunIssue: %v", err)
	}
	if res.Unresolved || res.ExitReason != ExitReasonResolved || res.Iterations != 2 {
		t.Fatalf("expected resolved in 2 iterations, got %+v", res)
	}
	if !strings.Contains(secondIterInstruction, "Missing nil guard") || !strings.Contains(secondIterInstruction, "Add nil check") {
		t.Fatalf("expected review feedback in coder's 2nd iteration instruction, got:\n%s", secondIterInstruction)
	}
}

func TestADKLoopVerifierFailureFeedsBackAndSkipsReviewer(t *testing.T) {
	ws := newMemWorkspace(func(_ context.Context, argv []string, files map[string]string) (workspace.CommandResult, error) {
		if strings.Contains(files["calc.go"], "return 4") {
			return workspace.CommandResult{Argv: argv, ExitCode: 0, Output: "PASS"}, nil
		}
		return workspace.CommandResult{Argv: argv, ExitCode: 1, Output: "FAIL: TestAdd expected 4 got 3"}, nil
	})

	var secondIterInstruction string
	coderLLM := &fakeLLM{
		name: "qwen/qwen3-coder",
		handler: func(_ context.Context, call int, req *model.LLMRequest) (*model.LLMResponse, error) {
			switch call {
			case 1:
				return toolCallResp("c1", "write_file", map[string]any{"path": "calc.go", "content": "return 3"}, 400, 80), nil
			case 2:
				return textResp("initial impl", 200, 40), nil
			case 3:
				secondIterInstruction = sysInstruction(req)
				return toolCallResp("c2", "write_file", map[string]any{"path": "calc.go", "content": "return 4"}, 400, 80), nil
			default:
				return textResp("fixed calc", 200, 40), nil
			}
		},
	}
	reviewLLM := &fakeLLM{
		name: "openai/gpt-4.1-mini",
		handler: func(_ context.Context, _ int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			return toolCallResp("r1", "exit_loop", map[string]any{"decision": "APPROVE", "summary": "Verified."}, 300, 60), nil
		},
	}

	r := NewADKRunner(ADKConfig{
		Pricing: defaultTestPricing(),
		ModelFactory: func(_ context.Context, modelName string) (model.LLM, error) {
			if modelName == "openai/gpt-4.1-mini" {
				return reviewLLM, nil
			}
			return coderLLM, nil
		},
	})

	res, err := r.RunIssue(context.Background(), IssueRequest{
		RepoFullName:    "Apex-Nerd-Labs/issue-factory",
		IssueNumber:     44,
		Title:           "Fix addition",
		Branch:          "fix/44-add",
		Model:           "qwen/qwen3-coder",
		ReviewModel:     "openai/gpt-4.1-mini",
		AllowedCommands: [][]string{{"go", "test", "./..."}},
		Limits:          config.LimitsConfig{MaxIterations: 5, MaxSteps: 25, MaxTokens: 150000, MaxCostUSD: 2.00, WallTimeout: time.Minute},
		Workspace:       ws,
	})
	if err != nil {
		t.Fatalf("RunIssue: %v", err)
	}
	if res.Iterations != 2 || res.ExitReason != ExitReasonResolved {
		t.Fatalf("expected resolved in 2 iterations, got %+v", res)
	}
	if reviewLLM.callCount() != 1 {
		t.Fatalf("expected reviewer to be skipped on red iteration (1 total call), got %d", reviewLLM.callCount())
	}
	if !strings.Contains(secondIterInstruction, "FAIL: TestAdd expected 4 got 3") {
		t.Fatalf("expected verifier failure in coder instruction, got:\n%s", secondIterInstruction)
	}
}

func TestADKLoopCostCapExceeded(t *testing.T) {
	ws := newMemWorkspace(nil)
	coderLLM := &fakeLLM{
		name: "qwen/qwen3-coder",
		handler: func(_ context.Context, _ int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			// At $0.30/1M prompt and $1.00/1M completion, 1M completion tokens = $1.00.
			return textResp("did some work", 1_000_000, 2_000_000), nil
		},
	}
	reviewLLM := &fakeLLM{
		name: "openai/gpt-4.1-mini",
		handler: func(_ context.Context, _ int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			t.Error("reviewer LLM should NOT be called once cost cap is exceeded")
			return textResp("should not run", 10, 10), nil
		},
	}

	r := NewADKRunner(ADKConfig{
		Pricing: defaultTestPricing(),
		ModelFactory: func(_ context.Context, modelName string) (model.LLM, error) {
			if modelName == "openai/gpt-4.1-mini" {
				return reviewLLM, nil
			}
			return coderLLM, nil
		},
	})

	res, err := r.RunIssue(context.Background(), IssueRequest{
		RepoFullName:    "Apex-Nerd-Labs/issue-factory",
		IssueNumber:     45,
		Title:           "Expensive task",
		Branch:          "chore/45-expensive",
		Model:           "qwen/qwen3-coder",
		ReviewModel:     "openai/gpt-4.1-mini",
		AllowedCommands: [][]string{{"go", "test", "./..."}},
		Limits:          config.LimitsConfig{MaxIterations: 5, MaxSteps: 25, MaxTokens: 10_000_000, MaxCostUSD: 2.00, WallTimeout: time.Minute},
		Workspace:       ws,
	})
	if !errors.Is(err, ErrCostCapExceeded) {
		t.Fatalf("expected ErrCostCapExceeded, got err=%v res=%+v", err, res)
	}
	if res == nil || !res.Unresolved || res.ExitReason != ExitReasonCostCap {
		t.Fatalf("expected unresolved cost_cap result, got %+v", res)
	}
	if reviewLLM.callCount() != 0 {
		t.Fatalf("expected 0 reviewer calls after cap hit, got %d", reviewLLM.callCount())
	}
}

func TestADKLoopMaxIterationsReached(t *testing.T) {
	ws := newMemWorkspace(nil)
	coderLLM := &fakeLLM{
		name: "qwen/qwen3-coder",
		handler: func(_ context.Context, _ int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			return textResp("tried again", 100, 50), nil
		},
	}
	reviewLLM := &fakeLLM{
		name: "openai/gpt-4.1-mini",
		handler: func(_ context.Context, _ int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			return textResp(`{"decision":"REQUEST_CHANGES","summary":"Still needs tests"}`, 100, 50), nil
		},
	}

	r := NewADKRunner(ADKConfig{
		Pricing: defaultTestPricing(),
		ModelFactory: func(_ context.Context, modelName string) (model.LLM, error) {
			if modelName == "openai/gpt-4.1-mini" {
				return reviewLLM, nil
			}
			return coderLLM, nil
		},
	})

	res, err := r.RunIssue(context.Background(), IssueRequest{
		RepoFullName:    "Apex-Nerd-Labs/issue-factory",
		IssueNumber:     46,
		Title:           "Stubborn issue",
		Branch:          "fix/46-stubborn",
		Model:           "qwen/qwen3-coder",
		ReviewModel:     "openai/gpt-4.1-mini",
		AllowedCommands: [][]string{{"go", "test", "./..."}},
		Limits:          config.LimitsConfig{MaxIterations: 2, MaxSteps: 25, MaxTokens: 150000, MaxCostUSD: 2.00, WallTimeout: time.Minute},
		Workspace:       ws,
	})
	if !errors.Is(err, ErrMaxIterations) {
		t.Fatalf("expected ErrMaxIterations, got err=%v", err)
	}
	if res == nil || !res.Unresolved || res.ExitReason != ExitReasonMaxIterations || res.Iterations != 2 {
		t.Fatalf("expected unresolved max_iterations with 2 iterations, got %+v", res)
	}
	if !strings.Contains(res.UnresolvedReview, "Still needs tests") {
		t.Fatalf("expected unresolved review summary, got %q", res.UnresolvedReview)
	}
}

func TestADKLoopTimeout(t *testing.T) {
	ws := newMemWorkspace(nil)
	coderLLM := &fakeLLM{
		name: "qwen/qwen3-coder",
		handler: func(ctx context.Context, _ int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	r := NewADKRunner(ADKConfig{
		Pricing: defaultTestPricing(),
		ModelFactory: func(_ context.Context, _ string) (model.LLM, error) {
			return coderLLM, nil
		},
	})

	res, err := r.RunIssue(context.Background(), IssueRequest{
		RepoFullName:    "Apex-Nerd-Labs/issue-factory",
		IssueNumber:     47,
		Title:           "Slow task",
		Branch:          "chore/47-slow",
		Model:           "qwen/qwen3-coder",
		ReviewModel:     "openai/gpt-4.1-mini",
		AllowedCommands: [][]string{{"go", "test", "./..."}},
		Limits:          config.LimitsConfig{MaxIterations: 5, MaxSteps: 25, MaxTokens: 150000, MaxCostUSD: 2.00, WallTimeout: 40 * time.Millisecond},
		Workspace:       ws,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if res == nil || !res.Unresolved || res.ExitReason != ExitReasonTimeout {
		t.Fatalf("expected unresolved timeout, got %+v", res)
	}
}

func TestADKGuardedExitToolRefusesWhenNotGreenOrNotApproved(t *testing.T) {
	// 1. Direct refusal when verifier is NOT green (even if model passes APPROVE).
	state := &loopState{verifierGreen: false}
	exitTool, err := newGuardedExitTool(state)
	if err != nil {
		t.Fatalf("newGuardedExitTool: %v", err)
	}
	// Run a minimal llmagent with exit_loop when verifierGreen is false.
	attemptLLM := &fakeLLM{
		name: "fake-reviewer",
		handler: func(_ context.Context, call int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			if call == 1 {
				return toolCallResp("e1", "exit_loop", map[string]any{"decision": "APPROVE", "summary": "premature"}, 10, 10), nil
			}
			return textResp("refused as expected", 10, 10), nil
		},
	}
	_ = exitTool
	// Verify via a 1-iteration loop where a sub-agent tries exit_loop with verifierGreen=false:
	ws := newMemWorkspace(nil)
	reviewerCalls := 0
	reviewLLM := &fakeLLM{
		name: "openai/gpt-4.1-mini",
		handler: func(_ context.Context, call int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			reviewerCalls++
			if call == 1 {
				// Try calling exit_loop with REQUEST_CHANGES -> must be refused and NOT exit!
				return toolCallResp("r1", "exit_loop", map[string]any{
					"decision": "REQUEST_CHANGES",
					"summary":  "Need error check",
				}, 100, 30), nil
			}
			if call == 2 {
				return textResp("Waiting for coder to fix.", 50, 20), nil
			}
			return toolCallResp("r2", "exit_loop", map[string]any{
				"decision": "APPROVE",
				"summary":  "Fixed.",
			}, 100, 30), nil
		},
	}
	coderLLM := &fakeLLM{
		name: "qwen/qwen3-coder",
		handler: func(_ context.Context, _ int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			return textResp("updated", 50, 20), nil
		},
	}
	r := NewADKRunner(ADKConfig{
		Pricing: defaultTestPricing(),
		ModelFactory: func(_ context.Context, modelName string) (model.LLM, error) {
			if modelName == "openai/gpt-4.1-mini" {
				return reviewLLM, nil
			}
			return coderLLM, nil
		},
	})
	res, err := r.RunIssue(context.Background(), IssueRequest{
		RepoFullName:    "Apex-Nerd-Labs/issue-factory",
		IssueNumber:     48,
		Title:           "Guard test",
		Branch:          "fix/48-guard",
		Model:           "qwen/qwen3-coder",
		ReviewModel:     "openai/gpt-4.1-mini",
		AllowedCommands: [][]string{{"go", "test", "./..."}},
		Limits:          config.LimitsConfig{MaxIterations: 3, MaxSteps: 25, MaxTokens: 150000, MaxCostUSD: 2.00, WallTimeout: time.Minute},
		Workspace:       ws,
	})
	if err != nil {
		t.Fatalf("RunIssue: %v", err)
	}
	if res.Iterations != 2 || res.ExitReason != ExitReasonResolved {
		t.Fatalf("expected refusal on iter 1 and approval on iter 2, got %+v", res)
	}

	// 2. Also exercise exit_loop directly while verifierGreen == false inside an ADK session.
	_ = attemptLLM
	_ = tool.Tool(exitTool)
	_ = agent.RunConfig{}
	if err := testExitToolRefusalWhenRed(t); err != nil {
		t.Fatal(err)
	}
}

func testExitToolRefusalWhenRed(t *testing.T) error {
	t.Helper()
	state := &loopState{verifierGreen: false}
	exitTool, err := newGuardedExitTool(state)
	if err != nil {
		return err
	}
	redLLM := &fakeLLM{
		name: "red-test",
		handler: func(_ context.Context, call int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			if call == 1 {
				return toolCallResp("x1", "exit_loop", map[string]any{"decision": "APPROVE", "summary": "trying early exit"}, 10, 10), nil
			}
			return textResp("exit was refused", 10, 10), nil
		},
	}
	r := NewADKRunner(ADKConfig{
		Pricing: defaultTestPricing(),
		ModelFactory: func(_ context.Context, _ string) (model.LLM, error) {
			return redLLM, nil
		},
	})
	// Build a single-agent run using the guarded tool directly with verifierGreen=false.
	ag, err := newExitProbeAgent(redLLM, exitTool)
	if err != nil {
		return err
	}
	escalated, err := runProbeAgent(context.Background(), ag)
	if err != nil {
		return err
	}
	if escalated {
		return errors.New("exit_loop escalated while verifierGreen was false")
	}
	if state.isResolved() {
		return errors.New("state became resolved while verifierGreen was false")
	}
	_ = r
	return nil
}

func TestNewFromConfigSelectsRunner(t *testing.T) {
	cfg := &config.Config{}
	cfg.OpenRouter.APIKey = "test-key"

	r, err := NewFromConfig(cfg, nil)
	if err != nil {
		t.Fatalf("default runner: %v", err)
	}
	if _, ok := r.(*ADKRunner); !ok {
		t.Fatalf("expected default runner to be *ADKRunner, got %T", r)
	}

	cfg.Runner.Kind = "openrouter"
	r, err = NewFromConfig(cfg, nil)
	if err != nil {
		t.Fatalf("openrouter runner: %v", err)
	}
	if _, ok := r.(*OpenRouterRunner); !ok {
		t.Fatalf("expected *OpenRouterRunner, got %T", r)
	}

	cfg.Runner.Kind = "unknown"
	if _, err := NewFromConfig(cfg, nil); err == nil {
		t.Fatal("expected error for unknown runner kind")
	}
}

func TestADKRunReview(t *testing.T) {
	revLLM := &fakeLLM{
		name: "openai/gpt-4.1-mini",
		handler: func(_ context.Context, _ int, _ *model.LLMRequest) (*model.LLMResponse, error) {
			return textResp(`{"decision":"APPROVE","summary":"All good","comments":[]}`, 500, 100), nil
		},
	}
	r := NewADKRunner(ADKConfig{
		Pricing: defaultTestPricing(),
		ModelFactory: func(_ context.Context, _ string) (model.LLM, error) {
			return revLLM, nil
		},
	})
	res, err := r.RunReview(context.Background(), ReviewRequest{
		RepoFullName: "Apex-Nerd-Labs/issue-factory",
		PRNumber:     7,
		Title:        "Test PR",
		Diff:         "+fmt.Println(1)",
		Model:        "openai/gpt-4.1-mini",
		Limits:       config.LimitsConfig{MaxSteps: 5, MaxTokens: 10000, MaxCostUSD: 1.0, WallTimeout: time.Minute},
	})
	if err != nil {
		t.Fatalf("RunReview: %v", err)
	}
	if res.Decision != "APPROVE" || res.Tokens != 600 || res.CostUSD <= 0 {
		t.Fatalf("unexpected review result: %+v", res)
	}
}

func newExitProbeAgent(llm model.LLM, exitTool tool.Tool) (agent.Agent, error) {
	return llmagent.New(llmagent.Config{
		Name:        "exit_probe",
		Description: "Tests exit_loop refusal when verifier is red.",
		Model:       llm,
		Mode:        llmagent.ModeChat,
		Tools:       []tool.Tool{exitTool},
		Instruction: "Try calling exit_loop.",
	})
}

func runProbeAgent(ctx context.Context, ag agent.Agent) (bool, error) {
	sessSvc := session.InMemoryService()
	if _, err := sessSvc.Create(ctx, &session.CreateRequest{AppName: adkAppName, UserID: adkUserID, SessionID: "probe"}); err != nil {
		return false, err
	}
	r, err := adkrunner.New(adkrunner.Config{AppName: adkAppName, Agent: ag, SessionService: sessSvc})
	if err != nil {
		return false, err
	}
	escalated := false
	for ev, err := range r.Run(ctx, adkUserID, "probe", genai.NewContentFromText("go", genai.RoleUser), agent.RunConfig{}) {
		if err != nil {
			return false, err
		}
		if ev != nil && ev.Actions.Escalate {
			escalated = true
		}
	}
	return escalated, nil
}
