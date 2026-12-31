package webhook

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
	"github.com/apex-nerd-labs/issue-factory/internal/github"
	"github.com/apex-nerd-labs/issue-factory/internal/metrics"
	"github.com/apex-nerd-labs/issue-factory/internal/store"
)

// Handler receives and validates GitHub App webhooks and enqueues durable jobs.
type Handler struct {
	cfg     *config.Config
	store   *store.Store
	metrics *metrics.Registry
	logger  *slog.Logger
}

func NewHandler(cfg *config.Config, st *store.Store, m *metrics.Registry, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{cfg: cfg, store: st, metrics: m, logger: logger}
}

type JobPayload struct {
	RepoFullName      string   `json:"repo_full_name"`
	Owner             string   `json:"owner"`
	Repo              string   `json:"repo"`
	DefaultBranch     string   `json:"default_branch"`
	InstallationID    int64    `json:"installation_id"`
	Action            string   `json:"action"`
	Trigger           string   `json:"trigger,omitempty"`
	SenderLogin       string   `json:"sender_login"`
	IssueNumber       int      `json:"issue_number,omitempty"`
	IssueTitle        string   `json:"issue_title,omitempty"`
	IssueBody         string   `json:"issue_body,omitempty"`
	IssueLabels       []string `json:"issue_labels,omitempty"`
	AuthorAssociation string   `json:"author_association,omitempty"`
	LabelName         string   `json:"label_name,omitempty"`
	PRNumber          int      `json:"pr_number,omitempty"`
	PRHeadSHA         string   `json:"pr_head_sha,omitempty"`
	PRHeadRef         string   `json:"pr_head_ref,omitempty"`
	PRBaseRef         string   `json:"pr_base_ref,omitempty"`
	ReviewBody        string   `json:"review_body,omitempty"`
	ReviewState       string   `json:"review_state,omitempty"`
}

type rawEnvelope struct {
	Action       string `json:"action"`
	Installation struct {
		ID int64 `json:"id"`
	} `json:"installation"`
	Repository struct {
		FullName      string `json:"full_name"`
		Name          string `json:"name"`
		DefaultBranch string `json:"default_branch"`
		Owner         struct {
			Login string `json:"login"`
		} `json:"owner"`
	} `json:"repository"`
	Sender struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"sender"`
	Label *struct {
		Name string `json:"name"`
	} `json:"label"`
	Issue *struct {
		Number            int       `json:"number"`
		Title             string    `json:"title"`
		Body              string    `json:"body"`
		AuthorAssociation string    `json:"author_association"`
		PullRequest       *struct{} `json:"pull_request,omitempty"`
		Labels            []struct {
			Name string `json:"name"`
		} `json:"labels"`
	} `json:"issue"`
	PullRequest *struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Body   string `json:"body"`
		Head   struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	} `json:"pull_request"`
	Review *struct {
		ID    int64  `json:"id"`
		State string `json:"state"`
		Body  string `json:"body"`
	} `json:"review"`
	CheckRun *struct {
		Name         string `json:"name"`
		HeadSHA      string `json:"head_sha"`
		Conclusion   string `json:"conclusion"`
		PullRequests []struct {
			Number int `json:"number"`
		} `json:"pull_requests"`
	} `json:"check_run"`
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 5<<20))
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	event := r.Header.Get("X-GitHub-Event")
	deliveryID := r.Header.Get("X-GitHub-Delivery")
	sig := r.Header.Get("X-Hub-Signature-256")

	if !github.VerifyWebhookSignature(h.cfg.GitHub.WebhookSecret, body, sig) {
		h.incMetric(event, "invalid_signature")
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}
	if deliveryID == "" {
		http.Error(w, "missing delivery id", http.StatusBadRequest)
		return
	}
	duplicate, err := h.store.RecordDelivery(r.Context(), deliveryID, event)
	if err != nil {
		h.logger.Error("record delivery failed", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if duplicate {
		h.incMetric(event, "duplicate")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("duplicate delivery ignored"))
		return
	}

	if event == "ping" {
		h.incMetric(event, "ok")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("pong"))
		return
	}

	var env rawEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		h.incMetric(event, "bad_json")
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	isBotSelf := strings.EqualFold(env.Sender.Login, h.cfg.GitHub.BotLogin)
	if isBotSelf && !(event == "check_run" && env.Action == "completed" && env.CheckRun != nil && env.CheckRun.Name == h.cfg.Review.CheckRunName) {
		h.incMetric(event, "self_ignored")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("self event ignored"))
		return
	}

	repoFull := env.Repository.FullName
	repoCfg, enabled := h.cfg.Repo(repoFull)
	if !enabled {
		h.incMetric(event, "repo_not_enabled")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("repo not enabled"))
		return
	}

	base := JobPayload{
		RepoFullName:   repoFull,
		Owner:          env.Repository.Owner.Login,
		Repo:           env.Repository.Name,
		DefaultBranch:  env.Repository.DefaultBranch,
		InstallationID: env.Installation.ID,
		Action:         env.Action,
		SenderLogin:    env.Sender.Login,
	}
	if repoCfg.DefaultBranch != "" {
		base.DefaultBranch = repoCfg.DefaultBranch
	}
	if base.DefaultBranch == "" {
		base.DefaultBranch = "main"
	}

	switch event {
	case "issues":
		h.handleIssues(r, w, env, repoCfg, base)
	case "pull_request":
		h.handlePullRequest(r, w, env, base)
	case "pull_request_review":
		h.handlePullRequestReview(r, w, env, base)
	case "check_run":
		h.handleCheckRun(r, w, env, base)
	default:
		h.incMetric(event, "ignored")
		w.WriteHeader(http.StatusAccepted)
	}
}

func (h *Handler) handleIssues(r *http.Request, w http.ResponseWriter, env rawEnvelope, repoCfg *config.RepoConfig, base JobPayload) {
	if env.Issue == nil || env.Issue.PullRequest != nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var labels []string
	for _, l := range env.Issue.Labels {
		labels = append(labels, l.Name)
	}
	base.IssueNumber = env.Issue.Number
	base.IssueTitle = env.Issue.Title
	base.IssueBody = env.Issue.Body
	base.IssueLabels = labels
	base.AuthorAssociation = env.Issue.AuthorAssociation

	switch env.Action {
	case "opened":
		allowed := h.cfg.EffectiveAuthorAssociations(repoCfg)
		if !config.IsAuthorAllowed(env.Issue.AuthorAssociation, allowed) {
			h.logger.Info("issue author not in allowlist; ignoring",
				"repo", base.RepoFullName, "issue", base.IssueNumber,
				"association", env.Issue.AuthorAssociation)
			h.incMetric("issues", "author_blocked")
			w.WriteHeader(http.StatusAccepted)
			return
		}
		active, err := h.store.HasActiveIssueJob(r.Context(), base.RepoFullName, base.IssueNumber)
		if err == nil && active {
			h.incMetric("issues", "already_active")
			w.WriteHeader(http.StatusAccepted)
			return
		}
		base.Trigger = "opened"
		h.enqueueAndRespond(r, w, store.KindIssueCode, base)

	case "labeled":
		triggerLabel := h.cfg.Security.TriggerLabel
		if triggerLabel == "" || env.Label == nil || env.Label.Name != triggerLabel {
			h.incMetric("issues", "label_ignored")
			w.WriteHeader(http.StatusAccepted)
			return
		}
		base.LabelName = env.Label.Name
		allowedUsers := h.cfg.EffectiveTriggerLabelUsers(repoCfg)
		if !config.IsUserAllowed(env.Sender.Login, allowedUsers) {
			h.logger.Warn("unauthorized user applied trigger label; queuing removal",
				"repo", base.RepoFullName, "issue", base.IssueNumber,
				"sender", env.Sender.Login, "label", env.Label.Name)
			h.incMetric("issues", "label_unauthorized")
			h.enqueueAndRespond(r, w, store.KindRemoveUnauthorizedLabel, base)
			return
		}
		active, err := h.store.HasActiveIssueJob(r.Context(), base.RepoFullName, base.IssueNumber)
		if err == nil && active {
			h.logger.Info("issue already has active job; ignoring duplicate label trigger",
				"repo", base.RepoFullName, "issue", base.IssueNumber)
			h.incMetric("issues", "already_active")
			w.WriteHeader(http.StatusAccepted)
			return
		}
		base.Trigger = "label"
		h.enqueueAndRespond(r, w, store.KindIssueCode, base)

	default:
		h.incMetric("issues", "action_ignored")
		w.WriteHeader(http.StatusAccepted)
	}
}

func (h *Handler) handlePullRequest(r *http.Request, w http.ResponseWriter, env rawEnvelope, base JobPayload) {
	if env.PullRequest == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if env.Action != "opened" && env.Action != "synchronize" && env.Action != "reopened" {
		h.incMetric("pull_request", "action_ignored")
		w.WriteHeader(http.StatusAccepted)
		return
	}
	base.PRNumber = env.PullRequest.Number
	base.PRHeadSHA = env.PullRequest.Head.SHA
	base.PRHeadRef = env.PullRequest.Head.Ref
	base.PRBaseRef = env.PullRequest.Base.Ref
	h.enqueueAndRespond(r, w, store.KindPRReview, base)
}

func (h *Handler) handlePullRequestReview(r *http.Request, w http.ResponseWriter, env rawEnvelope, base JobPayload) {
	if env.PullRequest == nil || env.Review == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if env.Action != "submitted" && env.Action != "edited" && env.Action != "dismissed" {
		h.incMetric("pull_request_review", "action_ignored")
		w.WriteHeader(http.StatusAccepted)
		return
	}
	base.PRNumber = env.PullRequest.Number
	base.PRHeadSHA = env.PullRequest.Head.SHA
	base.PRHeadRef = env.PullRequest.Head.Ref
	base.PRBaseRef = env.PullRequest.Base.Ref
	base.ReviewState = env.Review.State
	base.ReviewBody = env.Review.Body

	payloadBytes, _ := json.Marshal(base)
	_, err := h.store.Enqueue(r.Context(), store.Job{
		Kind:           store.KindReviewOrderEval,
		Repo:           base.RepoFullName,
		IssueNumber:    base.IssueNumber,
		PRNumber:       base.PRNumber,
		HeadSHA:        base.PRHeadSHA,
		InstallationID: base.InstallationID,
		PayloadJSON:    string(payloadBytes),
		MaxAttempts:    h.cfg.Limits.MaxRetries,
	})
	if err != nil {
		h.logger.Error("enqueue review_order failed", "err", err)
		http.Error(w, "enqueue failed", http.StatusInternalServerError)
		return
	}

	if h.cfg.Review.IterateOnRequestChanges &&
		env.Action == "submitted" &&
		strings.EqualFold(env.Review.State, "changes_requested") {
		_, _ = h.store.Enqueue(r.Context(), store.Job{
			Kind:           store.KindPRIterate,
			Repo:           base.RepoFullName,
			PRNumber:       base.PRNumber,
			HeadSHA:        base.PRHeadSHA,
			InstallationID: base.InstallationID,
			PayloadJSON:    string(payloadBytes),
			MaxAttempts:    h.cfg.Limits.MaxRetries,
		})
	}
	h.incMetric("pull_request_review", "enqueued")
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) handleCheckRun(r *http.Request, w http.ResponseWriter, env rawEnvelope, base JobPayload) {
	if env.CheckRun == nil || env.Action != "completed" || env.CheckRun.Name != h.cfg.Review.CheckRunName {
		h.incMetric("check_run", "ignored")
		w.WriteHeader(http.StatusAccepted)
		return
	}
	for _, pr := range env.CheckRun.PullRequests {
		p := base
		p.PRNumber = pr.Number
		p.PRHeadSHA = env.CheckRun.HeadSHA
		payloadBytes, _ := json.Marshal(p)
		_, _ = h.store.Enqueue(r.Context(), store.Job{
			Kind:           store.KindReviewOrderEval,
			Repo:           base.RepoFullName,
			PRNumber:       pr.Number,
			HeadSHA:        env.CheckRun.HeadSHA,
			InstallationID: base.InstallationID,
			PayloadJSON:    string(payloadBytes),
			MaxAttempts:    h.cfg.Limits.MaxRetries,
		})
	}
	h.incMetric("check_run", "enqueued")
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) enqueueAndRespond(r *http.Request, w http.ResponseWriter, kind store.JobKind, p JobPayload) {
	payloadBytes, _ := json.Marshal(p)
	_, err := h.store.Enqueue(r.Context(), store.Job{
		Kind:           kind,
		Repo:           p.RepoFullName,
		IssueNumber:    p.IssueNumber,
		PRNumber:       p.PRNumber,
		HeadSHA:        p.PRHeadSHA,
		InstallationID: p.InstallationID,
		PayloadJSON:    string(payloadBytes),
		MaxAttempts:    h.cfg.Limits.MaxRetries,
	})
	if err != nil {
		h.logger.Error("enqueue job failed", "kind", kind, "err", err)
		http.Error(w, "enqueue failed", http.StatusInternalServerError)
		return
	}
	h.incMetric(string(kind), "enqueued")
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) incMetric(event, result string) {
	if h.metrics != nil {
		h.metrics.IncWebhook(event, result)
	}
}

// HealthHandler serves /healthz.
func HealthHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
}
