package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/apex-nerd-labs/issue-factory/internal/classify"
	"github.com/apex-nerd-labs/issue-factory/internal/config"
	"github.com/apex-nerd-labs/issue-factory/internal/github"
	"github.com/apex-nerd-labs/issue-factory/internal/metrics"
	"github.com/apex-nerd-labs/issue-factory/internal/reviewgate"
	"github.com/apex-nerd-labs/issue-factory/internal/runner"
	"github.com/apex-nerd-labs/issue-factory/internal/store"
	"github.com/apex-nerd-labs/issue-factory/internal/webhook"
	"github.com/apex-nerd-labs/issue-factory/internal/workspace"
)

// GitHubAPI is the subset of github.Client used by Orchestrator.
type GitHubAPI interface {
	InstallationToken(ctx context.Context, installationID int64) (string, error)
	CreateIssueComment(ctx context.Context, instID int64, owner, repo string, issueNum int, body string) (*github.Comment, error)
	UpdateIssueComment(ctx context.Context, instID int64, owner, repo string, commentID int64, body string) (*github.Comment, error)
	AddIssueLabel(ctx context.Context, instID int64, owner, repo string, issueNum int, label string) error
	RemoveIssueLabel(ctx context.Context, instID int64, owner, repo string, issueNum int, label string) error
	EnsureRepoLabel(ctx context.Context, instID int64, owner, repo, name, color, description string) (bool, error)
	BranchExists(ctx context.Context, instID int64, owner, repo, branch string) (bool, error)
	CreatePullRequest(ctx context.Context, instID int64, owner, repo string, req github.CreatePRRequest) (*github.PullRequest, error)
	GetPullRequest(ctx context.Context, instID int64, owner, repo string, number int) (*github.PullRequest, error)
	ListOpenPullRequests(ctx context.Context, instID int64, owner, repo string) ([]github.PullRequest, error)
	GetPullRequestDiff(ctx context.Context, instID int64, owner, repo string, number int) (string, error)
	CreatePullRequestReview(ctx context.Context, instID int64, owner, repo string, prNum int, req github.CreateReviewRequest) (*github.PRReview, error)
	ListPullRequestReviews(ctx context.Context, instID int64, owner, repo string, prNum int) ([]github.PRReview, error)
	DismissPullRequestReview(ctx context.Context, instID int64, owner, repo string, prNum int, reviewID int64, message string) error
	RequestReviewers(ctx context.Context, instID int64, owner, repo string, prNum int, reviewers []string) error
	CreateCheckRun(ctx context.Context, instID int64, owner, repo string, req github.CheckRunRequest) (*github.CheckRun, error)
	UpdateCheckRun(ctx context.Context, instID int64, owner, repo string, checkRunID int64, req github.CheckRunRequest) (*github.CheckRun, error)
	ListCheckRuns(ctx context.Context, instID int64, owner, repo, ref string) ([]github.CheckRun, error)
}

// WorkspaceFactory creates a Workspace for a job (overridable in tests).
type WorkspaceFactory func(ctx context.Context, opts workspace.Options) (workspace.Workspace, error)

// Orchestrator drains durable jobs from SQLite and executes them with concurrency limits.
type Orchestrator struct {
	cfg                 *config.Config
	store               *store.Store
	gh                  GitHubAPI
	runner              runner.Runner
	metrics             *metrics.Registry
	logger              *slog.Logger
	wsFactory           WorkspaceFactory
	GitCloneURLOverride string
}

func New(cfg *config.Config, st *store.Store, gh GitHubAPI, r runner.Runner, m *metrics.Registry, logger *slog.Logger) *Orchestrator {
	if logger == nil {
		logger = slog.Default()
	}
	return &Orchestrator{
		cfg:       cfg,
		store:     st,
		gh:        gh,
		runner:    r,
		metrics:   m,
		logger:    logger,
		wsFactory: workspace.New,
	}
}

// Run starts background worker goroutines until ctx is cancelled.
func (o *Orchestrator) Run(ctx context.Context) {
	workers := o.cfg.Limits.GlobalConcurrency
	if workers <= 0 {
		workers = 1
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ticker := time.NewTicker(250 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				processed, err := o.ProcessOne(ctx)
				if err != nil {
					o.logger.Error("worker error", "worker", id, "err", err)
				}
				if !processed {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
					}
				}
			}
		}(i)
	}
	wg.Wait()
}

// ProcessOne claims and executes a single due job. Returns false if no job is due.
func (o *Orchestrator) ProcessOne(ctx context.Context) (bool, error) {
	job, err := o.store.ClaimNext(ctx, o.cfg.Limits.GlobalConcurrency, o.cfg.Limits.PerRepoConcurrency)
	if err != nil {
		return false, err
	}
	if job == nil {
		return false, nil
	}

	start := time.Now()
	var payload webhook.JobPayload
	if err := json.Unmarshal([]byte(job.PayloadJSON), &payload); err != nil {
		_, _ = o.store.Fail(ctx, job.ID, "invalid payload: "+err.Error(), time.Second)
		return true, err
	}

	if o.cfg.Security.TriggerLabel != "" && payload.InstallationID > 0 {
		o.ensureTriggerLabel(ctx, payload.InstallationID, payload.Owner, payload.Repo, payload.RepoFullName)
	}

	var runErr error
	switch job.Kind {
	case store.KindIssueCode:
		runErr = o.handleIssueJob(ctx, job, payload)
	case store.KindRemoveUnauthorizedLabel:
		runErr = o.handleRejectLabelJob(ctx, payload)
	case store.KindPRReview:
		runErr = o.handlePRReviewJob(ctx, payload)
	case store.KindReviewOrderEval:
		runErr = o.handleReviewOrderJob(ctx, payload)
	case store.KindPRIterate:
		runErr = o.handlePRIterateJob(ctx, job, payload)
	default:
		runErr = fmt.Errorf("unknown job kind: %s", job.Kind)
	}

	dur := time.Since(start).Seconds()
	if o.metrics != nil {
		o.metrics.ObserveJobDuration(string(job.Kind), dur)
	}

	if runErr != nil {
		_, _ = o.store.Fail(ctx, job.ID, runErr.Error(), o.cfg.Limits.RetryBaseBackoff)
		if o.metrics != nil {
			o.metrics.IncJob(string(job.Kind), "failed")
		}
		o.logger.Error("job failed", "job_id", job.ID, "kind", job.Kind, "repo", job.Repo, "err", runErr)
		return true, runErr
	}

	_ = o.store.Complete(ctx, job.ID)
	if o.metrics != nil {
		o.metrics.IncJob(string(job.Kind), "succeeded")
	}
	return true, nil
}

func (o *Orchestrator) ensureTriggerLabel(ctx context.Context, instID int64, owner, repo, fullName string) {
	ensured, err := o.store.IsLabelEnsured(ctx, fullName)
	if err != nil || ensured {
		return
	}
	created, err := o.gh.EnsureRepoLabel(
		ctx, instID, owner, repo,
		o.cfg.Security.TriggerLabel,
		o.cfg.Security.TriggerLabelColor,
		o.cfg.Security.TriggerLabelDescription,
	)
	if err != nil {
		o.logger.Warn("failed to ensure trigger label", "repo", fullName, "label", o.cfg.Security.TriggerLabel, "err", err)
		return
	}
	_ = o.store.MarkLabelEnsured(ctx, fullName)
	if created {
		o.logger.Info("created trigger label on repo", "repo", fullName, "label", o.cfg.Security.TriggerLabel)
	}
}

func (o *Orchestrator) handleRejectLabelJob(ctx context.Context, p webhook.JobPayload) error {
	o.logger.Warn("removing unauthorized trigger label",
		"repo", p.RepoFullName, "issue", p.IssueNumber,
		"sender", p.SenderLogin, "label", p.LabelName)
	if err := o.gh.RemoveIssueLabel(ctx, p.InstallationID, p.Owner, p.Repo, p.IssueNumber, p.LabelName); err != nil {
		return fmt.Errorf("remove unauthorized label: %w", err)
	}
	if o.cfg.Security.TriggerLabelRejectComment {
		msg := fmt.Sprintf("Removed `%s`: only maintainers listed in `issue-factory` config can trigger automated runs.", p.LabelName)
		_, _ = o.gh.CreateIssueComment(ctx, p.InstallationID, p.Owner, p.Repo, p.IssueNumber, msg)
	}
	return nil
}

func (o *Orchestrator) handleIssueJob(ctx context.Context, job *store.Job, p webhook.JobPayload) error {
	repoCfg, _ := o.cfg.Repo(p.RepoFullName)

	openPRs, err := o.gh.ListOpenPullRequests(ctx, p.InstallationID, p.Owner, p.Repo)
	if err == nil && hasOpenFactoryPR(openPRs, p.IssueNumber) {
		o.logger.Info("open factory PR already exists for issue; skipping duplicate",
			"repo", p.RepoFullName, "issue", p.IssueNumber)
		return nil
	}

	issueType, _ := classify.Classify(ctx, p.IssueTitle, p.IssueBody, p.IssueLabels, nil)
	baseBranchName := classify.BranchName(issueType, p.IssueNumber, p.IssueTitle)
	branch, err := classify.ResolveBranchName(baseBranchName, func(candidate string) (bool, error) {
		return o.gh.BranchExists(ctx, p.InstallationID, p.Owner, p.Repo, candidate)
	})
	if err != nil {
		return fmt.Errorf("resolve unique branch: %w", err)
	}

	statusBody := fmt.Sprintf("`issue-factory` picked up this issue (trigger: `%s`).\n- **Branch:** `%s`\n- **Status:** Working on implementation...", p.Trigger, branch)
	comment, err := o.gh.CreateIssueComment(ctx, p.InstallationID, p.Owner, p.Repo, p.IssueNumber, statusBody)
	if err != nil {
		return fmt.Errorf("post initial status comment: %w", err)
	}
	_ = o.store.UpdateProgress(ctx, job.ID, branch, comment.ID)
	updateStatus := func(msg string) {
		_, _ = o.gh.UpdateIssueComment(ctx, p.InstallationID, p.Owner, p.Repo, comment.ID, msg)
	}

	cloneURL, pushURL, err := o.gitURLs(ctx, p.InstallationID, p.RepoFullName)
	if err != nil {
		updateStatus(fmt.Sprintf("`issue-factory` failed on branch `%s`: %v", branch, err))
		return err
	}

	var allowedCmds [][]string
	if repoCfg != nil {
		allowedCmds = repoCfg.AllowedCommands
	}
	ws, err := o.wsFactory(ctx, workspace.Options{
		BaseDir:         o.cfg.Workspace.BaseDir,
		JobID:           job.ID,
		CloneURL:        cloneURL,
		BaseBranch:      p.DefaultBranch,
		Branch:          branch,
		AllowedCommands: allowedCmds,
		OfflineGoFlags:  o.cfg.Workspace.OfflineGoFlags,
		GoModCache:      o.cfg.Workspace.GoModCache,
		ContainerMode:   o.cfg.Workspace.Mode == "container",
		ContainerImage:  o.cfg.Workspace.ContainerImage,
	})
	if err != nil {
		updateStatus(fmt.Sprintf("`issue-factory` failed to prepare workspace on `%s`: %v", branch, err))
		return err
	}
	defer ws.Cleanup()

	model := o.cfg.EffectiveCodingModel(repoCfg)
	reviewModel := o.cfg.EffectiveReviewModel(repoCfg)
	res, err := o.runner.RunIssue(ctx, runner.IssueRequest{
		RepoFullName:    p.RepoFullName,
		IssueNumber:     p.IssueNumber,
		Title:           p.IssueTitle,
		Body:            p.IssueBody,
		Labels:          p.IssueLabels,
		Branch:          branch,
		Model:           model,
		ReviewModel:     reviewModel,
		SkipDocsRule:    !o.cfg.Review.FlagMissingDocsEnabled(),
		AllowedCommands: allowedCmds,
		Limits:          o.cfg.Limits,
		Workspace:       ws,
	})
	if res != nil && o.metrics != nil {
		o.metrics.AddTokens("coding", model, res.Tokens)
		o.metrics.AddCostUSD("coding", model, res.CostUSD)
		if res.ExitReason != "" {
			o.metrics.RecordLoop(res.ExitReason, res.Iterations, res.CostUSD)
		}
	}
	if res != nil && res.Unresolved {
		o.handleUnresolvedIssue(ctx, p, branch, res, err, updateStatus)
		return nil
	}
	if err != nil {
		updateStatus(fmt.Sprintf("`issue-factory` failed on branch `%s`:\n> %v", branch, err))
		return err
	}

	changed, err := ws.HasChanges(ctx)
	if err != nil {
		updateStatus(fmt.Sprintf("`issue-factory` failed checking git status on `%s`: %v", branch, err))
		return err
	}
	if !changed {
		updateStatus(fmt.Sprintf("`issue-factory` completed on `%s` without making any file changes.\n\nSummary: %s", branch, res.Summary))
		return nil
	}

	commitMsg := fmt.Sprintf("%s: %s (#%d)", issueType, strings.TrimSpace(p.IssueTitle), p.IssueNumber)
	if _, err := ws.CommitAndPush(ctx, branch, commitMsg, pushURL); err != nil {
		updateStatus(fmt.Sprintf("`issue-factory` failed pushing branch `%s`: %v", branch, err))
		return err
	}

	prBody := fmt.Sprintf("Closes #%d\n\n### Summary\n%s\n\n### Verification\n%s\n\n---\n*Opened by `issue-factory` (model: `%s`, steps: %d, tokens: %d, est. cost: $%.4f)*",
		p.IssueNumber, res.Summary, emptyFallback(res.TestResults, "No test output reported."), model, res.Steps, res.Tokens, res.CostUSD)
	pr, err := o.gh.CreatePullRequest(ctx, p.InstallationID, p.Owner, p.Repo, github.CreatePRRequest{
		Title: fmt.Sprintf("%s: %s", issueType, strings.TrimSpace(p.IssueTitle)),
		Head:  branch,
		Base:  p.DefaultBranch,
		Body:  prBody,
	})
	if err != nil {
		updateStatus(fmt.Sprintf("`issue-factory` pushed `%s` but failed opening PR: %v", branch, err))
		return err
	}

	updateStatus(fmt.Sprintf("`issue-factory` opened PR #%d (%s)\n- **Branch:** `%s`\n- **Status:** Waiting for `ai-review` before requesting human review.", pr.Number, pr.HTMLURL, branch))
	return nil
}

func (o *Orchestrator) handlePRReviewJob(ctx context.Context, p webhook.JobPayload) error {
	repoCfg, _ := o.cfg.Repo(p.RepoFullName)
	pr, err := o.gh.GetPullRequest(ctx, p.InstallationID, p.Owner, p.Repo, p.PRNumber)
	if err != nil {
		return err
	}
	headSHA := pr.Head.SHA
	if headSHA == "" {
		headSHA = p.PRHeadSHA
	}

	if p.Action == "synchronize" {
		reviews, err := o.gh.ListPullRequestReviews(ctx, p.InstallationID, p.Owner, p.Repo, p.PRNumber)
		if err == nil {
			for _, rev := range reviews {
				if strings.EqualFold(rev.State, "APPROVED") && rev.CommitID != headSHA {
					_ = o.gh.DismissPullRequestReview(ctx, p.InstallationID, p.Owner, p.Repo, p.PRNumber, rev.ID, "New commits pushed; re-running ai-review.")
				}
			}
		}
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	checkRun, err := o.gh.CreateCheckRun(ctx, p.InstallationID, p.Owner, p.Repo, github.CheckRunRequest{
		Name:      o.cfg.Review.CheckRunName,
		HeadSHA:   headSHA,
		Status:    "in_progress",
		StartedAt: nowStr,
		Output: &github.CheckRunOutput{
			Title:   "AI review in progress",
			Summary: "Automated review is analyzing the pull request diff.",
		},
	})
	if err != nil {
		return fmt.Errorf("create ai-review check run: %w", err)
	}

	diff, err := o.gh.GetPullRequestDiff(ctx, p.InstallationID, p.Owner, p.Repo, p.PRNumber)
	if err != nil {
		return err
	}

	model := o.cfg.EffectiveReviewModel(repoCfg)
	revRes, err := o.runner.RunReview(ctx, runner.ReviewRequest{
		RepoFullName: p.RepoFullName,
		PRNumber:     p.PRNumber,
		Title:        pr.Title,
		Body:         pr.Body,
		Diff:         diff,
		Model:        model,
		Limits:       o.cfg.Limits,
		SkipDocsRule: !o.cfg.Review.FlagMissingDocsEnabled(),
	})
	if revRes != nil && o.metrics != nil {
		o.metrics.AddTokens("review", model, revRes.Tokens)
		o.metrics.AddCostUSD("review", model, revRes.CostUSD)
	}
	if err != nil {
		_, _ = o.gh.UpdateCheckRun(ctx, p.InstallationID, p.Owner, p.Repo, checkRun.ID, github.CheckRunRequest{
			Name:        o.cfg.Review.CheckRunName,
			HeadSHA:     headSHA,
			Status:      "completed",
			Conclusion:  "failure",
			CompletedAt: time.Now().UTC().Format(time.RFC3339),
			Output: &github.CheckRunOutput{
				Title:   "AI review errored",
				Summary: err.Error(),
			},
		})
		return err
	}

	var inline []github.ReviewCommentInput
	for _, c := range revRes.Comments {
		if c.Path != "" && c.Line > 0 && c.Body != "" {
			inline = append(inline, github.ReviewCommentInput{
				Path: c.Path,
				Line: c.Line,
				Side: "RIGHT",
				Body: c.Body,
			})
		}
	}
	if _, err := o.gh.CreatePullRequestReview(ctx, p.InstallationID, p.Owner, p.Repo, p.PRNumber, github.CreateReviewRequest{
		CommitID: headSHA,
		Body:     revRes.Summary,
		Event:    revRes.Decision,
		Comments: inline,
	}); err != nil {
		return fmt.Errorf("post PR review: %w", err)
	}

	conclusion := "failure"
	title := "AI review requested changes"
	if revRes.Decision == "APPROVE" {
		conclusion = "success"
		title = "AI review passed"
	}
	if o.metrics != nil {
		o.metrics.IncReview(conclusion)
	}
	_, err = o.gh.UpdateCheckRun(ctx, p.InstallationID, p.Owner, p.Repo, checkRun.ID, github.CheckRunRequest{
		Name:        o.cfg.Review.CheckRunName,
		HeadSHA:     headSHA,
		Status:      "completed",
		Conclusion:  conclusion,
		CompletedAt: time.Now().UTC().Format(time.RFC3339),
		Output: &github.CheckRunOutput{
			Title:   title,
			Summary: revRes.Summary,
		},
	})
	if err != nil {
		return fmt.Errorf("update ai-review check run: %w", err)
	}

	if conclusion == "success" {
		reviewers := o.cfg.EffectiveHumanReviewers(repoCfg)
		if err := o.gh.RequestReviewers(ctx, p.InstallationID, p.Owner, p.Repo, p.PRNumber, reviewers); err != nil {
			o.logger.Warn("request reviewers failed", "pr", p.PRNumber, "err", err)
		}
	}

	p.PRHeadSHA = headSHA
	return o.handleReviewOrderJob(ctx, p)
}

func (o *Orchestrator) handleReviewOrderJob(ctx context.Context, p webhook.JobPayload) error {
	headSHA := p.PRHeadSHA
	if headSHA == "" {
		pr, err := o.gh.GetPullRequest(ctx, p.InstallationID, p.Owner, p.Repo, p.PRNumber)
		if err != nil {
			return err
		}
		headSHA = pr.Head.SHA
	}
	checkRuns, err := o.gh.ListCheckRuns(ctx, p.InstallationID, p.Owner, p.Repo, headSHA)
	if err != nil {
		return err
	}
	reviews, err := o.gh.ListPullRequestReviews(ctx, p.InstallationID, p.Owner, p.Repo, p.PRNumber)
	if err != nil {
		return err
	}

	repoCfg, _ := o.cfg.Repo(p.RepoFullName)
	var gateChecks []reviewgate.CheckRun
	for _, cr := range checkRuns {
		if cr.HeadSHA != "" && cr.HeadSHA != headSHA {
			continue
		}
		var comp time.Time
		if cr.CompletedAt != nil {
			comp = *cr.CompletedAt
		}
		gateChecks = append(gateChecks, reviewgate.CheckRun{
			Name:        cr.Name,
			Status:      cr.Status,
			Conclusion:  cr.Conclusion,
			CompletedAt: comp,
		})
	}
	var gateReviews []reviewgate.Review
	for _, rv := range reviews {
		gateReviews = append(gateReviews, reviewgate.Review{
			ID:          rv.ID,
			Author:      rv.User.Login,
			State:       rv.State,
			CommitID:    rv.CommitID,
			SubmittedAt: rv.SubmittedAt,
		})
	}

	res := reviewgate.Evaluate(headSHA, o.cfg.Review.CheckRunName, o.cfg.GitHub.BotLogin, o.cfg.EffectiveHumanReviewers(repoCfg), gateChecks, gateReviews)
	conclusion := "failure"
	title := "Waiting for post-AI human approval"
	if res.Pass {
		conclusion = "success"
		title = "Review order verified (AI then human)"
	}

	_, err = o.gh.CreateCheckRun(ctx, p.InstallationID, p.Owner, p.Repo, github.CheckRunRequest{
		Name:        o.cfg.Review.OrderCheckName,
		HeadSHA:     headSHA,
		Status:      "completed",
		Conclusion:  conclusion,
		CompletedAt: time.Now().UTC().Format(time.RFC3339),
		Output: &github.CheckRunOutput{
			Title:   title,
			Summary: res.Summary,
		},
	})
	return err
}

func (o *Orchestrator) handlePRIterateJob(ctx context.Context, job *store.Job, p webhook.JobPayload) error {
	count, err := o.store.CountPRIterations(ctx, p.RepoFullName, p.PRNumber)
	if err != nil {
		return err
	}
	if count >= o.cfg.Limits.MaxReviewIterations {
		o.logger.Info("max review iterations reached; skipping", "repo", p.RepoFullName, "pr", p.PRNumber, "count", count)
		return nil
	}
	repoCfg, _ := o.cfg.Repo(p.RepoFullName)
	pr, err := o.gh.GetPullRequest(ctx, p.InstallationID, p.Owner, p.Repo, p.PRNumber)
	if err != nil {
		return err
	}
	cloneURL, pushURL, err := o.gitURLs(ctx, p.InstallationID, p.RepoFullName)
	if err != nil {
		return err
	}
	var allowedCmds [][]string
	if repoCfg != nil {
		allowedCmds = repoCfg.AllowedCommands
	}
	ws, err := o.wsFactory(ctx, workspace.Options{
		BaseDir:          o.cfg.Workspace.BaseDir,
		JobID:            job.ID,
		CloneURL:         cloneURL,
		BaseBranch:       pr.Base.Ref,
		Branch:           pr.Head.Ref,
		CheckoutExisting: true,
		AllowedCommands:  allowedCmds,
		OfflineGoFlags:   o.cfg.Workspace.OfflineGoFlags,
		GoModCache:       o.cfg.Workspace.GoModCache,
		ContainerMode:    o.cfg.Workspace.Mode == "container",
		ContainerImage:   o.cfg.Workspace.ContainerImage,
	})
	if err != nil {
		return err
	}
	defer ws.Cleanup()

	model := o.cfg.EffectiveCodingModel(repoCfg)
	res, err := o.runner.RunIssue(ctx, runner.IssueRequest{
		RepoFullName:    p.RepoFullName,
		IssueNumber:     p.IssueNumber,
		Title:           pr.Title,
		Body:            pr.Body,
		Branch:          pr.Head.Ref,
		Model:           model,
		Feedback:        p.ReviewBody,
		AllowedCommands: allowedCmds,
		Limits:          o.cfg.Limits,
		Workspace:       ws,
	})
	if res != nil && o.metrics != nil {
		o.metrics.AddTokens("coding", model, res.Tokens)
		o.metrics.AddCostUSD("coding", model, res.CostUSD)
	}
	if err != nil {
		return err
	}
	changed, err := ws.HasChanges(ctx)
	if err != nil || !changed {
		return err
	}
	_, err = ws.CommitAndPush(ctx, pr.Head.Ref, fmt.Sprintf("fix: address review feedback on PR #%d", p.PRNumber), pushURL)
	return err
}

func (o *Orchestrator) gitURLs(ctx context.Context, instID int64, repoFullName string) (string, string, error) {
	if o.GitCloneURLOverride != "" {
		return o.GitCloneURLOverride, o.GitCloneURLOverride, nil
	}
	tok, err := o.gh.InstallationToken(ctx, instID)
	if err != nil {
		return "", "", err
	}
	base := strings.TrimPrefix(strings.TrimRight(o.cfg.GitHub.GitBaseURL, "/"), "https://")
	u := fmt.Sprintf("https://x-access-token:%s@%s/%s.git", tok, base, repoFullName)
	return u, u, nil
}

func hasOpenFactoryPR(prs []github.PullRequest, issueNum int) bool {
	closesRe := regexp.MustCompile(fmt.Sprintf(`(?i)\b(closes|fixes|resolves)\s+#%d\b`, issueNum))
	branchRe := regexp.MustCompile(fmt.Sprintf(`^(fix|feat|docs|chore)/%d-`, issueNum))
	for _, pr := range prs {
		if strings.EqualFold(pr.State, "open") {
			if closesRe.MatchString(pr.Body) || branchRe.MatchString(pr.Head.Ref) {
				return true
			}
		}
	}
	return false
}

func emptyFallback(s, fb string) string {
	if strings.TrimSpace(s) == "" {
		return fb
	}
	return s
}

func (o *Orchestrator) handleUnresolvedIssue(ctx context.Context, p webhook.JobPayload, branch string, res *runner.IssueResult, runErr error, updateStatus func(string)) {
	label := o.cfg.Security.NeedsHumanLabel
	if label == "" {
		label = "factory:needs-human"
	}
	color := o.cfg.Security.NeedsHumanLabelColor
	if color == "" {
		color = "d93f0b"
	}
	desc := o.cfg.Security.NeedsHumanLabelDescription
	if desc == "" {
		desc = "Automated factory loop stopped before resolving; human attention needed"
	}
	if _, err := o.gh.EnsureRepoLabel(ctx, p.InstallationID, p.Owner, p.Repo, label, color, desc); err != nil {
		o.logger.Warn("failed to ensure needs-human label", "repo", p.RepoFullName, "label", label, "err", err)
	}
	if err := o.gh.AddIssueLabel(ctx, p.InstallationID, p.Owner, p.Repo, p.IssueNumber, label); err != nil {
		o.logger.Warn("failed to apply needs-human label", "repo", p.RepoFullName, "issue", p.IssueNumber, "label", label, "err", err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "`issue-factory` stopped on branch `%s` without opening a pull request and added `%s`.\n", branch, label)
	fmt.Fprintf(&b, "- **Exit reason:** `%s`\n", emptyFallback(res.ExitReason, "unresolved"))
	fmt.Fprintf(&b, "- **Iterations used:** %d\n", res.Iterations)
	fmt.Fprintf(&b, "- **Estimated cost:** $%.4f (%d tokens)\n", res.CostUSD, res.Tokens)
	if runErr != nil {
		fmt.Fprintf(&b, "- **Detail:** %v\n", runErr)
	}
	if strings.TrimSpace(res.LastVerifierOutput) != "" {
		fmt.Fprintf(&b, "\n### Last verifier output\n```\n%s\n```\n", strings.TrimSpace(res.LastVerifierOutput))
	}
	if strings.TrimSpace(res.UnresolvedReview) != "" {
		fmt.Fprintf(&b, "\n### Unresolved AI review feedback\n%s\n", strings.TrimSpace(res.UnresolvedReview))
	}
	updateStatus(b.String())
}
