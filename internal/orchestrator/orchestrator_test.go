package orchestrator_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
	"github.com/apex-nerd-labs/issue-factory/internal/github"
	"github.com/apex-nerd-labs/issue-factory/internal/metrics"
	"github.com/apex-nerd-labs/issue-factory/internal/orchestrator"
	"github.com/apex-nerd-labs/issue-factory/internal/runner"
	"github.com/apex-nerd-labs/issue-factory/internal/store"
	"github.com/apex-nerd-labs/issue-factory/internal/webhook"
)

type fakeRunner struct {
	mu          sync.Mutex
	issueRuns   int
	reviewRuns  int
	failNextRun bool
	reviewDec   string
}

func (f *fakeRunner) RunIssue(ctx context.Context, req runner.IssueRequest) (*runner.IssueResult, error) {
	f.mu.Lock()
	f.issueRuns++
	fail := f.failNextRun
	f.failNextRun = false
	f.mu.Unlock()
	if fail {
		return &runner.IssueResult{Steps: 1}, fmt.Errorf("simulated agent failure")
	}
	if err := req.Workspace.WriteFile("solution.txt", fmt.Sprintf("fix for #%d\n", req.IssueNumber)); err != nil {
		return nil, err
	}
	return &runner.IssueResult{
		Summary:     fmt.Sprintf("Implemented fix for #%d", req.IssueNumber),
		TestResults: "go test ./... PASS",
		Steps:       2,
		Tokens:      400,
		CostUSD:     0.002,
	}, nil
}

func (f *fakeRunner) RunReview(ctx context.Context, req runner.ReviewRequest) (*runner.ReviewResult, error) {
	f.mu.Lock()
	f.reviewRuns++
	dec := f.reviewDec
	f.mu.Unlock()
	if dec == "" {
		dec = "APPROVE"
	}
	return &runner.ReviewResult{
		Decision: dec,
		Summary:  "Automated review verdict: " + dec,
		Tokens:   200,
		CostUSD:  0.001,
	}, nil
}

type mockGitHubServer struct {
	mu                 sync.Mutex
	srv                *httptest.Server
	labels             map[string]map[string]string
	labelCreates       int
	labelDeletes       []string
	issueLabelsApplied []string
	comments           []string
	prs                map[int]github.PullRequest
	nextPR             int
	checkRuns          []github.CheckRun
	nextCheckRunID     int64
	reviews            map[int][]github.PRReview
	dismissedReviews   []int64
	requestedReviewers []string
}

func newMockGitHub(t *testing.T) *mockGitHubServer {
	t.Helper()
	m := &mockGitHubServer{
		labels:         map[string]map[string]string{},
		prs:            map[int]github.PullRequest{},
		nextPR:         100,
		nextCheckRunID: 1,
		reviews:        map[int][]github.PRReview{},
	}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		p := r.URL.Path

		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/access_tokens"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":      "ghs_mock",
				"expires_at": time.Now().UTC().Add(time.Hour),
			})

		case r.Method == http.MethodGet && strings.Contains(p, "/labels/"):
			name := p[strings.LastIndex(p, "/labels/")+len("/labels/"):]
			if _, ok := m.labels[name]; !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(m.labels[name])

		case r.Method == http.MethodPost && strings.Contains(p, "/issues/") && strings.HasSuffix(p, "/labels"):
			var body struct {
				Labels []string `json:"labels"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.issueLabelsApplied = append(m.issueLabelsApplied, body.Labels...)
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(body.Labels)

		case r.Method == http.MethodPost && strings.HasSuffix(p, "/labels"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.labels[body["name"]] = body
			m.labelCreates++
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(body)

		case r.Method == http.MethodDelete && strings.Contains(p, "/issues/") && strings.Contains(p, "/labels/"):
			m.labelDeletes = append(m.labelDeletes, p)
			w.WriteHeader(http.StatusOK)

		case r.Method == http.MethodGet && strings.Contains(p, "/git/ref/heads/"):
			w.WriteHeader(http.StatusNotFound)

		case r.Method == http.MethodPost && strings.Contains(p, "/issues/") && strings.HasSuffix(p, "/comments"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.comments = append(m.comments, body["body"])
			_ = json.NewEncoder(w).Encode(github.Comment{ID: int64(len(m.comments)), Body: body["body"]})

		case r.Method == http.MethodPatch && strings.Contains(p, "/issues/comments/"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.comments = append(m.comments, body["body"])
			_ = json.NewEncoder(w).Encode(github.Comment{ID: 1, Body: body["body"]})

		case r.Method == http.MethodGet && strings.HasSuffix(p, "/pulls"):
			var list []github.PullRequest
			for _, pr := range m.prs {
				list = append(list, pr)
			}
			_ = json.NewEncoder(w).Encode(list)

		case r.Method == http.MethodPost && strings.HasSuffix(p, "/pulls"):
			var req github.CreatePRRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			num := m.nextPR
			m.nextPR++
			pr := github.PullRequest{
				Number:  num,
				Title:   req.Title,
				Body:    req.Body,
				State:   "open",
				HTMLURL: fmt.Sprintf("https://github.com/apex/demo/pull/%d", num),
			}
			pr.Head.Ref = req.Head
			pr.Head.SHA = "sha-initial-1"
			pr.Base.Ref = req.Base
			m.prs[num] = pr
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(pr)

		case r.Method == http.MethodGet && strings.Contains(p, "/pulls/") && !strings.Contains(p, "/reviews"):
			var num int
			_, _ = fmt.Sscanf(p[strings.LastIndex(p, "/")+1:], "%d", &num)
			if r.Header.Get("Accept") == "application/vnd.github.v3.diff" {
				_, _ = w.Write([]byte("diff --git a/solution.txt b/solution.txt\n+fix\n"))
				return
			}
			_ = json.NewEncoder(w).Encode(m.prs[num])

		case r.Method == http.MethodPost && strings.HasSuffix(p, "/check-runs"):
			var req github.CheckRunRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			id := m.nextCheckRunID
			m.nextCheckRunID++
			var comp *time.Time
			if req.CompletedAt != "" {
				tParsed, _ := time.Parse(time.RFC3339, req.CompletedAt)
				comp = &tParsed
			}
			cr := github.CheckRun{
				ID:          id,
				Name:        req.Name,
				HeadSHA:     req.HeadSHA,
				Status:      req.Status,
				Conclusion:  req.Conclusion,
				CompletedAt: comp,
			}
			m.checkRuns = append(m.checkRuns, cr)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(cr)

		case r.Method == http.MethodPatch && strings.Contains(p, "/check-runs/"):
			var id int64
			_, _ = fmt.Sscanf(p[strings.LastIndex(p, "/")+1:], "%d", &id)
			var req github.CheckRunRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			var comp *time.Time
			if req.CompletedAt != "" {
				tParsed, _ := time.Parse(time.RFC3339, req.CompletedAt)
				comp = &tParsed
			}
			for i := range m.checkRuns {
				if m.checkRuns[i].ID == id {
					m.checkRuns[i].Status = req.Status
					m.checkRuns[i].Conclusion = req.Conclusion
					m.checkRuns[i].CompletedAt = comp
					_ = json.NewEncoder(w).Encode(m.checkRuns[i])
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)

		case r.Method == http.MethodGet && strings.HasSuffix(p, "/check-runs"):
			_ = json.NewEncoder(w).Encode(map[string]any{"check_runs": m.checkRuns})

		case r.Method == http.MethodPost && strings.HasSuffix(p, "/reviews"):
			var req github.CreateReviewRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			var prNum int
			parts := strings.Split(p, "/")
			for i, s := range parts {
				if s == "pulls" && i+1 < len(parts) {
					_, _ = fmt.Sscanf(parts[i+1], "%d", &prNum)
				}
			}
			rv := github.PRReview{
				ID:          int64(len(m.reviews[prNum]) + 1),
				State:       "APPROVED",
				CommitID:    req.CommitID,
				SubmittedAt: time.Now().UTC(),
			}
			if req.Event == "REQUEST_CHANGES" {
				rv.State = "CHANGES_REQUESTED"
			}
			rv.User.Login = "issue-factory[bot]"
			rv.User.Type = "Bot"
			m.reviews[prNum] = append(m.reviews[prNum], rv)
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(rv)

		case r.Method == http.MethodGet && strings.HasSuffix(p, "/reviews"):
			var prNum int
			parts := strings.Split(p, "/")
			for i, s := range parts {
				if s == "pulls" && i+1 < len(parts) {
					_, _ = fmt.Sscanf(parts[i+1], "%d", &prNum)
				}
			}
			_ = json.NewEncoder(w).Encode(m.reviews[prNum])

		case r.Method == http.MethodPut && strings.HasSuffix(p, "/dismissals"):
			var revID int64
			parts := strings.Split(p, "/")
			for i, s := range parts {
				if s == "reviews" && i+1 < len(parts) {
					_, _ = fmt.Sscanf(parts[i+1], "%d", &revID)
				}
			}
			m.dismissedReviews = append(m.dismissedReviews, revID)
			w.WriteHeader(http.StatusOK)

		case r.Method == http.MethodPost && strings.HasSuffix(p, "/requested_reviewers"):
			var body struct {
				Reviewers []string `json:"reviewers"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.requestedReviewers = append(m.requestedReviewers, body.Reviewers...)
			w.WriteHeader(http.StatusCreated)

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func makeBareRepo(t *testing.T) string {
	t.Helper()
	bare := filepath.Join(t.TempDir(), "demo.git")
	seed := filepath.Join(t.TempDir(), "seed")
	_ = os.MkdirAll(bare, 0o755)
	_ = os.MkdirAll(seed, 0o755)
	run := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = gitEnv()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, string(out), err)
		}
	}
	run(bare, "init", "--bare", "-b", "main")
	run(seed, "init", "-b", "main")
	run(seed, "config", "user.name", "tester")
	run(seed, "config", "user.email", "tester@example.com")
	_ = os.WriteFile(filepath.Join(seed, "README.md"), []byte("# demo\n"), 0o644)
	run(seed, "add", ".")
	run(seed, "commit", "-m", "init")
	run(seed, "remote", "add", "origin", bare)
	run(seed, "push", "-u", "origin", "main")
	return bare
}

func sendSignedWebhook(t *testing.T, h http.Handler, secret, event, delivery string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(b)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(b))
	req.Header.Set("X-GitHub-Event", event)
	req.Header.Set("X-GitHub-Delivery", delivery)
	req.Header.Set("X-Hub-Signature-256", sig)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func drain(t *testing.T, orch *orchestrator.Orchestrator) {
	t.Helper()
	for i := 0; i < 20; i++ {
		ok, _ := orch.ProcessOne(context.Background())
		if !ok {
			return
		}
	}
}

func setupEnv(t *testing.T) (*config.Config, *store.Store, *mockGitHubServer, *fakeRunner, *webhook.Handler, *orchestrator.Orchestrator) {
	t.Helper()
	mockGH := newMockGitHub(t)
	bare := makeBareRepo(t)
	key, _ := rsa.GenerateKey(rand.Reader, 2048)

	cfg := config.DefaultConfig()
	cfg.Database.Path = filepath.Join(t.TempDir(), "test.db")
	cfg.Workspace.BaseDir = t.TempDir()
	cfg.GitHub.AppID = 101
	cfg.GitHub.WebhookSecret = "test-secret"
	cfg.GitHub.APIBaseURL = mockGH.srv.URL
	cfg.Limits.MaxRetries = 1
	cfg.Repos = []config.RepoConfig{{
		Name:          "apex/demo",
		Enabled:       true,
		DefaultBranch: "main",
	}}

	st, err := store.Open(cfg.Database.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ghClient := github.NewClient(cfg.GitHub.AppID, key, mockGH.srv.URL, mockGH.srv.Client())
	fr := &fakeRunner{reviewDec: "APPROVE"}
	reg := metrics.New()
	wh := webhook.NewHandler(cfg, st, reg, nil)
	orch := orchestrator.New(cfg, st, ghClient, fr, reg, nil)
	orch.GitCloneURLOverride = bare
	return cfg, st, mockGH, fr, wh, orch
}

func TestTriggerLabelPrivateWorkflow(t *testing.T) {
	_, st, mockGH, fr, wh, orch := setupEnv(t)

	// 1. Stranger opens issue -> ignored by author_association allowlist.
	rr := sendSignedWebhook(t, wh, "test-secret", "issues", "del-1", map[string]any{
		"action":       "opened",
		"installation": map[string]any{"id": 7},
		"repository":   map[string]any{"full_name": "apex/demo", "name": "demo", "default_branch": "main", "owner": map[string]any{"login": "apex"}},
		"sender":       map[string]any{"login": "stranger99"},
		"issue":        map[string]any{"number": 12, "title": "[Bug] Crash on boot", "body": "steps", "author_association": "NONE"},
	})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", rr.Code)
	}
	drain(t, orch)
	if fr.issueRuns != 0 {
		t.Fatalf("expected 0 runs for stranger issue, got %d", fr.issueRuns)
	}

	// 2. Unauthorized user applies factory:run -> ignored, label REMOVED via DELETE, no comment by default.
	rr = sendSignedWebhook(t, wh, "test-secret", "issues", "del-2", map[string]any{
		"action":       "labeled",
		"installation": map[string]any{"id": 7},
		"repository":   map[string]any{"full_name": "apex/demo", "name": "demo", "default_branch": "main", "owner": map[string]any{"login": "apex"}},
		"sender":       map[string]any{"login": "random-triage"},
		"label":        map[string]any{"name": "factory:run"},
		"issue":        map[string]any{"number": 12, "title": "[Bug] Crash on boot", "body": "steps", "author_association": "NONE"},
	})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", rr.Code)
	}
	drain(t, orch)
	if fr.issueRuns != 0 {
		t.Fatalf("expected 0 runs for unauthorized labeler, got %d", fr.issueRuns)
	}
	if len(mockGH.labelDeletes) != 1 || !strings.HasSuffix(mockGH.labelDeletes[0], "/issues/12/labels/factory:run") {
		t.Fatalf("expected DELETE call for factory:run label, got %v", mockGH.labelDeletes)
	}
	if len(mockGH.comments) != 0 {
		t.Fatalf("expected 0 comments when trigger_label_reject_comment=false, got %v", mockGH.comments)
	}
	// Label auto-creation happened once on first event for repo!
	if mockGH.labelCreates != 1 {
		t.Fatalf("expected 1 auto-created trigger label, got %d", mockGH.labelCreates)
	}
	if lbl := mockGH.labels["factory:run"]; lbl["description"] != "Only maintainers listed in issue-factory config can trigger" {
		t.Fatalf("unexpected label metadata: %+v", lbl)
	}

	// 3. Allowed maintainer (cjbrown822) applies factory:run on the SAME stranger issue -> bypasses author allowlist & runs!
	rr = sendSignedWebhook(t, wh, "test-secret", "issues", "del-3", map[string]any{
		"action":       "labeled",
		"installation": map[string]any{"id": 7},
		"repository":   map[string]any{"full_name": "apex/demo", "name": "demo", "default_branch": "main", "owner": map[string]any{"login": "apex"}},
		"sender":       map[string]any{"login": "cjbrown822"},
		"label":        map[string]any{"name": "factory:run"},
		"issue":        map[string]any{"number": 12, "title": "[Bug] Crash on boot", "body": "steps", "author_association": "NONE"},
	})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", rr.Code)
	}

	// 4. Duplicate label event while job is still queued -> ignored (no duplicate job).
	_ = sendSignedWebhook(t, wh, "test-secret", "issues", "del-4", map[string]any{
		"action":       "labeled",
		"installation": map[string]any{"id": 7},
		"repository":   map[string]any{"full_name": "apex/demo", "name": "demo", "default_branch": "main", "owner": map[string]any{"login": "apex"}},
		"sender":       map[string]any{"login": "cjbrown822"},
		"label":        map[string]any{"name": "factory:run"},
		"issue":        map[string]any{"number": 12, "title": "[Bug] Crash on boot", "body": "steps", "author_association": "NONE"},
	})
	drain(t, orch)
	if fr.issueRuns != 1 {
		t.Fatalf("expected exactly 1 issue run, got %d", fr.issueRuns)
	}
	if len(mockGH.prs) != 1 {
		t.Fatalf("expected 1 PR opened, got %d", len(mockGH.prs))
	}
	// Label auto-creation remained idempotent (still 1).
	if mockGH.labelCreates != 1 {
		t.Fatalf("expected label auto-creation to remain idempotent (1), got %d", mockGH.labelCreates)
	}

	// 5. Re-applying label when an open factory PR already exists -> skipped (no duplicate PR).
	_ = sendSignedWebhook(t, wh, "test-secret", "issues", "del-5", map[string]any{
		"action":       "labeled",
		"installation": map[string]any{"id": 7},
		"repository":   map[string]any{"full_name": "apex/demo", "name": "demo", "default_branch": "main", "owner": map[string]any{"login": "apex"}},
		"sender":       map[string]any{"login": "cjbrown822"},
		"label":        map[string]any{"name": "factory:run"},
		"issue":        map[string]any{"number": 12, "title": "[Bug] Crash on boot", "body": "steps", "author_association": "NONE"},
	})
	drain(t, orch)
	if fr.issueRuns != 1 {
		t.Fatalf("expected no re-run when open factory PR exists, got %d runs", fr.issueRuns)
	}

	// 6. On a different issue (#15), simulate failure, then re-adding label re-runs it cleanly!
	fr.failNextRun = true
	_ = sendSignedWebhook(t, wh, "test-secret", "issues", "del-6", map[string]any{
		"action":       "labeled",
		"installation": map[string]any{"id": 7},
		"repository":   map[string]any{"full_name": "apex/demo", "name": "demo", "default_branch": "main", "owner": map[string]any{"login": "apex"}},
		"sender":       map[string]any{"login": "cjbrown822"},
		"label":        map[string]any{"name": "factory:run"},
		"issue":        map[string]any{"number": 15, "title": "Docs update", "body": "update", "author_association": "NONE"},
	})
	drain(t, orch)
	if fr.issueRuns != 2 {
		t.Fatalf("expected failed attempt on #15, runs=%d", fr.issueRuns)
	}
	// Verify #15 job is dead-lettered (no longer active).
	active, _ := st.HasActiveIssueJob(context.Background(), "apex/demo", 15)
	if active {
		t.Fatal("expected failed/dead-lettered job not to be active")
	}
	// Re-add label -> runs again and succeeds!
	_ = sendSignedWebhook(t, wh, "test-secret", "issues", "del-7", map[string]any{
		"action":       "labeled",
		"installation": map[string]any{"id": 7},
		"repository":   map[string]any{"full_name": "apex/demo", "name": "demo", "default_branch": "main", "owner": map[string]any{"login": "apex"}},
		"sender":       map[string]any{"login": "cjbrown822"},
		"label":        map[string]any{"name": "factory:run"},
		"issue":        map[string]any{"number": 15, "title": "Docs update", "body": "update", "author_association": "NONE"},
	})
	drain(t, orch)
	if fr.issueRuns != 3 || len(mockGH.prs) != 2 {
		t.Fatalf("expected re-run on #15 to succeed and open PR #2, runs=%d prs=%d", fr.issueRuns, len(mockGH.prs))
	}
}

func TestEndToEndReviewOrderEnforcement(t *testing.T) {
	_, _, mockGH, _, wh, orch := setupEnv(t)

	// Owner opens issue -> coding agent opens PR #100.
	_ = sendSignedWebhook(t, wh, "test-secret", "issues", "e2e-1", map[string]any{
		"action":       "opened",
		"installation": map[string]any{"id": 7},
		"repository":   map[string]any{"full_name": "apex/demo", "name": "demo", "default_branch": "main", "owner": map[string]any{"login": "apex"}},
		"sender":       map[string]any{"login": "cjbrown822"},
		"issue":        map[string]any{"number": 5, "title": "[Feature] Add ping", "body": "add ping", "author_association": "OWNER"},
	})
	drain(t, orch)
	if len(mockGH.prs) != 1 {
		t.Fatalf("expected PR #100, got %d PRs", len(mockGH.prs))
	}

	// Simulate premature human approval BEFORE ai-review runs.
	mockGH.mu.Lock()
	earlyRev := github.PRReview{
		ID:          50,
		State:       "APPROVED",
		CommitID:    "sha-initial-1",
		SubmittedAt: time.Now().UTC().Add(-10 * time.Minute),
	}
	earlyRev.User.Login = "cjbrown822"
	earlyRev.User.Type = "User"
	mockGH.reviews[100] = append(mockGH.reviews[100], earlyRev)
	mockGH.mu.Unlock()

	// Trigger pull_request.opened -> ai-review runs & succeeds, requests human reviewer, evaluates review-order (must FAIL because human approved before ai-review).
	_ = sendSignedWebhook(t, wh, "test-secret", "pull_request", "e2e-2", map[string]any{
		"action":       "opened",
		"installation": map[string]any{"id": 7},
		"repository":   map[string]any{"full_name": "apex/demo", "name": "demo", "default_branch": "main", "owner": map[string]any{"login": "apex"}},
		"sender":       map[string]any{"login": "cjbrown822"},
		"pull_request": map[string]any{"number": 100, "head": map[string]any{"ref": "feat/5-add-ping", "sha": "sha-initial-1"}, "base": map[string]any{"ref": "main"}},
	})
	drain(t, orch)

	if len(mockGH.requestedReviewers) != 1 || mockGH.requestedReviewers[0] != "cjbrown822" {
		t.Fatalf("expected cjbrown822 requested after ai-review, got %v", mockGH.requestedReviewers)
	}
	lastOrder := latestCheck(mockGH.checkRuns, "review-order")
	if lastOrder == nil || lastOrder.Conclusion != "failure" {
		t.Fatalf("expected premature human approval to FAIL review-order, got %+v", lastOrder)
	}

	// Now human submits a fresh APPROVED review AFTER ai-review completed.
	mockGH.mu.Lock()
	lateRev := github.PRReview{
		ID:          51,
		State:       "APPROVED",
		CommitID:    "sha-initial-1",
		SubmittedAt: time.Now().UTC().Add(5 * time.Second),
	}
	lateRev.User.Login = "cjbrown822"
	lateRev.User.Type = "User"
	mockGH.reviews[100] = append(mockGH.reviews[100], lateRev)
	mockGH.mu.Unlock()

	_ = sendSignedWebhook(t, wh, "test-secret", "pull_request_review", "e2e-3", map[string]any{
		"action":       "submitted",
		"installation": map[string]any{"id": 7},
		"repository":   map[string]any{"full_name": "apex/demo", "name": "demo", "default_branch": "main", "owner": map[string]any{"login": "apex"}},
		"sender":       map[string]any{"login": "cjbrown822"},
		"pull_request": map[string]any{"number": 100, "head": map[string]any{"ref": "feat/5-add-ping", "sha": "sha-initial-1"}, "base": map[string]any{"ref": "main"}},
		"review":       map[string]any{"id": 51, "state": "approved", "body": "LGTM"},
	})
	drain(t, orch)

	lastOrder = latestCheck(mockGH.checkRuns, "review-order")
	if lastOrder == nil || lastOrder.Conclusion != "success" {
		t.Fatalf("expected post-AI human approval to PASS review-order, got %+v", lastOrder)
	}

	// Now push a new commit (synchronize) -> stale approvals on older SHA are dismissed!
	mockGH.mu.Lock()
	pr := mockGH.prs[100]
	pr.Head.SHA = "sha-second-2"
	mockGH.prs[100] = pr
	mockGH.mu.Unlock()

	_ = sendSignedWebhook(t, wh, "test-secret", "pull_request", "e2e-4", map[string]any{
		"action":       "synchronize",
		"installation": map[string]any{"id": 7},
		"repository":   map[string]any{"full_name": "apex/demo", "name": "demo", "default_branch": "main", "owner": map[string]any{"login": "apex"}},
		"sender":       map[string]any{"login": "cjbrown822"},
		"pull_request": map[string]any{"number": 100, "head": map[string]any{"ref": "feat/5-add-ping", "sha": "sha-second-2"}, "base": map[string]any{"ref": "main"}},
	})
	drain(t, orch)

	if len(mockGH.dismissedReviews) == 0 {
		t.Fatal("expected stale approvals to be dismissed on synchronize")
	}
	lastOrder = latestCheck(mockGH.checkRuns, "review-order")
	if lastOrder == nil || lastOrder.Conclusion != "failure" {
		t.Fatalf("expected review-order to FAIL again on new head SHA until human re-approves, got %+v", lastOrder)
	}
}

func latestCheck(runs []github.CheckRun, name string) *github.CheckRun {
	for i := len(runs) - 1; i >= 0; i-- {
		if runs[i].Name == name {
			return &runs[i]
		}
	}
	return nil
}

// gitEnv returns the process environment without the repository variables Git
// sets while a hook runs (GIT_DIR, GIT_WORK_TREE, GIT_INDEX_FILE, and similar).
// Without this, git commands in these tests operate on the repository being
// committed instead of the temporary repositories created by the test.
func gitEnv() []string {
	var env []string
	for _, e := range os.Environ() {
		key, _, _ := strings.Cut(e, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_PREFIX", "GIT_CONFIG", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS":
			continue
		}
		if strings.HasPrefix(key, "GIT_CONFIG_KEY_") || strings.HasPrefix(key, "GIT_CONFIG_VALUE_") {
			continue
		}
		env = append(env, e)
	}
	return env
}
