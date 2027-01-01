package github

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Client is a GitHub App REST API client with installation token caching.
type Client struct {
	appID      int64
	privateKey *rsa.PrivateKey
	baseURL    string
	httpClient *http.Client
	now        func() time.Time

	mu     sync.Mutex
	tokens map[int64]cachedToken
}

type cachedToken struct {
	token     string
	expiresAt time.Time
}

func NewClient(appID int64, key *rsa.PrivateKey, baseURL string, hc *http.Client) *Client {
	if baseURL == "" {
		baseURL = "https://api.github.com"
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{
		appID:      appID,
		privateKey: key,
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: hc,
		now:        func() time.Time { return time.Now().UTC() },
		tokens:     make(map[int64]cachedToken),
	}
}

// InstallationToken returns a cached or freshly minted installation access token.
func (c *Client) InstallationToken(ctx context.Context, installationID int64) (string, error) {
	c.mu.Lock()
	if tok, ok := c.tokens[installationID]; ok && tok.expiresAt.After(c.now().Add(2*time.Minute)) {
		c.mu.Unlock()
		return tok.token, nil
	}
	c.mu.Unlock()

	jwtTok, err := GenerateAppJWT(c.appID, c.privateKey, c.now())
	if err != nil {
		return "", err
	}
	endpoint := fmt.Sprintf("%s/app/installations/%d/access_tokens", c.baseURL, installationID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+jwtTok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("request installation token: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("installation token status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("decode installation token: %w", err)
	}
	c.mu.Lock()
	c.tokens[installationID] = cachedToken{token: out.Token, expiresAt: out.ExpiresAt}
	c.mu.Unlock()
	return out.Token, nil
}

func (c *Client) doJSON(ctx context.Context, installationID int64, method, path, accept string, reqBody any, out any) (int, error) {
	tok, err := c.InstallationToken(ctx, installationID)
	if err != nil {
		return 0, err
	}
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return 0, err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if accept == "" {
		accept = "application/vnd.github+json"
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return resp.StatusCode, fmt.Errorf("github %s %s: status %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil {
		if strOut, ok := out.(*string); ok {
			b, err := io.ReadAll(resp.Body)
			if err != nil {
				return resp.StatusCode, err
			}
			*strOut = string(b)
			return resp.StatusCode, nil
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

type Comment struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
}

func (c *Client) CreateIssueComment(ctx context.Context, instID int64, owner, repo string, issueNum int, body string) (*Comment, error) {
	var out Comment
	_, err := c.doJSON(ctx, instID, http.MethodPost,
		fmt.Sprintf("/repos/%s/%s/issues/%d/comments", owner, repo, issueNum),
		"", map[string]string{"body": body}, &out)
	return &out, err
}

func (c *Client) UpdateIssueComment(ctx context.Context, instID int64, owner, repo string, commentID int64, body string) (*Comment, error) {
	var out Comment
	_, err := c.doJSON(ctx, instID, http.MethodPatch,
		fmt.Sprintf("/repos/%s/%s/issues/comments/%d", owner, repo, commentID),
		"", map[string]string{"body": body}, &out)
	return &out, err
}

// AddIssueLabel applies a label to an issue.
func (c *Client) AddIssueLabel(ctx context.Context, instID int64, owner, repo string, issueNum int, label string) error {
	_, err := c.doJSON(ctx, instID, http.MethodPost,
		fmt.Sprintf("/repos/%s/%s/issues/%d/labels", owner, repo, issueNum),
		"", map[string][]string{"labels": {label}}, nil)
	return err
}

// RemoveIssueLabel removes a label from an issue (ignores 404).
func (c *Client) RemoveIssueLabel(ctx context.Context, instID int64, owner, repo string, issueNum int, label string) error {
	escaped := url.PathEscape(label)
	status, err := c.doJSON(ctx, instID, http.MethodDelete,
		fmt.Sprintf("/repos/%s/%s/issues/%d/labels/%s", owner, repo, issueNum, escaped),
		"", nil, nil)
	if status == http.StatusNotFound {
		return nil
	}
	return err
}

// EnsureRepoLabel creates a label on a repo if it does not already exist (idempotent).
func (c *Client) EnsureRepoLabel(ctx context.Context, instID int64, owner, repo, name, color, description string) (created bool, err error) {
	escaped := url.PathEscape(name)
	status, err := c.doJSON(ctx, instID, http.MethodGet,
		fmt.Sprintf("/repos/%s/%s/labels/%s", owner, repo, escaped),
		"", nil, nil)
	if err == nil {
		return false, nil
	}
	if status != http.StatusNotFound {
		return false, err
	}
	status, err = c.doJSON(ctx, instID, http.MethodPost,
		fmt.Sprintf("/repos/%s/%s/labels", owner, repo),
		"", map[string]string{
			"name":        name,
			"color":       strings.TrimPrefix(color, "#"),
			"description": description,
		}, nil)
	if status == http.StatusUnprocessableEntity {
		// Race with another worker creating the same label; treat as idempotent.
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (c *Client) BranchExists(ctx context.Context, instID int64, owner, repo, branch string) (bool, error) {
	status, err := c.doJSON(ctx, instID, http.MethodGet,
		fmt.Sprintf("/repos/%s/%s/git/ref/heads/%s", owner, repo, url.PathEscape(branch)),
		"", nil, nil)
	if err == nil {
		return true, nil
	}
	if status == http.StatusNotFound {
		return false, nil
	}
	return false, err
}

type PullRequest struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	State   string `json:"state"`
	HTMLURL string `json:"html_url"`
	Head    struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

type CreatePRRequest struct {
	Title string `json:"title"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Body  string `json:"body"`
}

func (c *Client) CreatePullRequest(ctx context.Context, instID int64, owner, repo string, req CreatePRRequest) (*PullRequest, error) {
	var out PullRequest
	_, err := c.doJSON(ctx, instID, http.MethodPost,
		fmt.Sprintf("/repos/%s/%s/pulls", owner, repo),
		"", req, &out)
	return &out, err
}

func (c *Client) GetPullRequest(ctx context.Context, instID int64, owner, repo string, number int) (*PullRequest, error) {
	var out PullRequest
	_, err := c.doJSON(ctx, instID, http.MethodGet,
		fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, repo, number),
		"", nil, &out)
	return &out, err
}

func (c *Client) ListOpenPullRequests(ctx context.Context, instID int64, owner, repo string) ([]PullRequest, error) {
	var out []PullRequest
	_, err := c.doJSON(ctx, instID, http.MethodGet,
		fmt.Sprintf("/repos/%s/%s/pulls?state=open&per_page=100", owner, repo),
		"", nil, &out)
	return out, err
}

func (c *Client) GetPullRequestDiff(ctx context.Context, instID int64, owner, repo string, number int) (string, error) {
	var diff string
	_, err := c.doJSON(ctx, instID, http.MethodGet,
		fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, repo, number),
		"application/vnd.github.v3.diff", nil, &diff)
	return diff, err
}

type ReviewCommentInput struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Side string `json:"side,omitempty"`
	Body string `json:"body"`
}

type CreateReviewRequest struct {
	CommitID string               `json:"commit_id,omitempty"`
	Body     string               `json:"body"`
	Event    string               `json:"event"` // APPROVE, REQUEST_CHANGES, COMMENT
	Comments []ReviewCommentInput `json:"comments,omitempty"`
}

type PRReview struct {
	ID          int64     `json:"id"`
	State       string    `json:"state"`
	CommitID    string    `json:"commit_id"`
	SubmittedAt time.Time `json:"submitted_at"`
	User        struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
}

func (c *Client) CreatePullRequestReview(ctx context.Context, instID int64, owner, repo string, prNum int, req CreateReviewRequest) (*PRReview, error) {
	var out PRReview
	_, err := c.doJSON(ctx, instID, http.MethodPost,
		fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews", owner, repo, prNum),
		"", req, &out)
	return &out, err
}

func (c *Client) ListPullRequestReviews(ctx context.Context, instID int64, owner, repo string, prNum int) ([]PRReview, error) {
	var out []PRReview
	_, err := c.doJSON(ctx, instID, http.MethodGet,
		fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews?per_page=100", owner, repo, prNum),
		"", nil, &out)
	return out, err
}

func (c *Client) DismissPullRequestReview(ctx context.Context, instID int64, owner, repo string, prNum int, reviewID int64, message string) error {
	_, err := c.doJSON(ctx, instID, http.MethodPut,
		fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews/%d/dismissals", owner, repo, prNum, reviewID),
		"", map[string]string{"message": message}, nil)
	return err
}

func (c *Client) RequestReviewers(ctx context.Context, instID int64, owner, repo string, prNum int, reviewers []string) error {
	if len(reviewers) == 0 {
		return nil
	}
	_, err := c.doJSON(ctx, instID, http.MethodPost,
		fmt.Sprintf("/repos/%s/%s/pulls/%d/requested_reviewers", owner, repo, prNum),
		"", map[string][]string{"reviewers": reviewers}, nil)
	return err
}

type CheckRunOutput struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Text    string `json:"text,omitempty"`
}

type CheckRunRequest struct {
	Name        string          `json:"name"`
	HeadSHA     string          `json:"head_sha"`
	Status      string          `json:"status"` // queued, in_progress, completed
	Conclusion  string          `json:"conclusion,omitempty"`
	StartedAt   string          `json:"started_at,omitempty"`
	CompletedAt string          `json:"completed_at,omitempty"`
	Output      *CheckRunOutput `json:"output,omitempty"`
}

type CheckRun struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	HeadSHA     string     `json:"head_sha"`
	Status      string     `json:"status"`
	Conclusion  string     `json:"conclusion"`
	CompletedAt *time.Time `json:"completed_at"`
}

func (c *Client) CreateCheckRun(ctx context.Context, instID int64, owner, repo string, req CheckRunRequest) (*CheckRun, error) {
	var out CheckRun
	_, err := c.doJSON(ctx, instID, http.MethodPost,
		fmt.Sprintf("/repos/%s/%s/check-runs", owner, repo),
		"", req, &out)
	return &out, err
}

func (c *Client) UpdateCheckRun(ctx context.Context, instID int64, owner, repo string, checkRunID int64, req CheckRunRequest) (*CheckRun, error) {
	var out CheckRun
	_, err := c.doJSON(ctx, instID, http.MethodPatch,
		fmt.Sprintf("/repos/%s/%s/check-runs/%d", owner, repo, checkRunID),
		"", req, &out)
	return &out, err
}

func (c *Client) ListCheckRuns(ctx context.Context, instID int64, owner, repo, ref string) ([]CheckRun, error) {
	var out struct {
		CheckRuns []CheckRun `json:"check_runs"`
	}
	_, err := c.doJSON(ctx, instID, http.MethodGet,
		fmt.Sprintf("/repos/%s/%s/commits/%s/check-runs?per_page=100", owner, repo, url.PathEscape(ref)),
		"", nil, &out)
	return out.CheckRuns, err
}
