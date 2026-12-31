package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// JobKind identifies the type of queued work.
type JobKind string

const (
	KindIssueCode               JobKind = "issue_code"
	KindPRReview                JobKind = "pr_review"
	KindPRIterate               JobKind = "pr_iterate"
	KindReviewOrderEval         JobKind = "review_order_eval"
	KindRemoveUnauthorizedLabel JobKind = "remove_unauthorized_label"
)

// JobStatus tracks durable queue state.
type JobStatus string

const (
	StatusQueued     JobStatus = "queued"
	StatusRunning    JobStatus = "running"
	StatusCompleted  JobStatus = "completed"
	StatusDeadLetter JobStatus = "dead_letter"
)

// Job is a persisted queue item.
type Job struct {
	ID             int64
	Kind           JobKind
	Repo           string
	IssueNumber    int
	PRNumber       int
	HeadSHA        string
	InstallationID int64
	PayloadJSON    string
	Status         JobStatus
	Attempts       int
	MaxAttempts    int
	NextRunAt      time.Time
	LastError      string
	CommentID      int64
	BranchName     string
	Iteration      int
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Store wraps SQLite persistence for deliveries, jobs, and repo state.
type Store struct {
	db *sql.DB
}

// Open initializes the SQLite database in WAL mode and runs migrations.
func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("sqlite pragma %s: %w", pragma, err)
		}
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS deliveries (
	delivery_id TEXT PRIMARY KEY,
	event       TEXT NOT NULL,
	received_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS jobs (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	kind            TEXT NOT NULL,
	repo            TEXT NOT NULL,
	issue_number    INTEGER NOT NULL DEFAULT 0,
	pr_number       INTEGER NOT NULL DEFAULT 0,
	head_sha        TEXT NOT NULL DEFAULT '',
	installation_id INTEGER NOT NULL DEFAULT 0,
	payload_json    TEXT NOT NULL DEFAULT '{}',
	status          TEXT NOT NULL,
	attempts        INTEGER NOT NULL DEFAULT 0,
	max_attempts    INTEGER NOT NULL DEFAULT 3,
	next_run_at     TEXT NOT NULL,
	last_error      TEXT NOT NULL DEFAULT '',
	comment_id      INTEGER NOT NULL DEFAULT 0,
	branch_name     TEXT NOT NULL DEFAULT '',
	iteration       INTEGER NOT NULL DEFAULT 0,
	created_at      TEXT NOT NULL,
	updated_at      TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_jobs_status_next ON jobs(status, next_run_at);
CREATE INDEX IF NOT EXISTS idx_jobs_repo_issue ON jobs(repo, issue_number, status);

CREATE TABLE IF NOT EXISTS repo_state (
	repo          TEXT PRIMARY KEY,
	label_ensured INTEGER NOT NULL DEFAULT 0,
	updated_at    TEXT NOT NULL
);
`
	_, err := s.db.Exec(schema)
	return err
}

// RecordDelivery inserts a delivery ID. Returns duplicate=true if already seen.
func (s *Store) RecordDelivery(ctx context.Context, deliveryID, event string) (duplicate bool, err error) {
	if deliveryID == "" {
		return false, errors.New("delivery_id is empty")
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO deliveries (delivery_id, event, received_at) VALUES (?, ?, ?)`,
		deliveryID, event, time.Now().UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 0, nil
}

// HasActiveIssueJob reports whether an issue_code job is queued or running for repo#issue.
func (s *Store) HasActiveIssueJob(ctx context.Context, repo string, issueNum int) (bool, error) {
	var cnt int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM jobs WHERE repo = ? AND issue_number = ? AND kind = ? AND status IN (?, ?)`,
		repo, issueNum, string(KindIssueCode), string(StatusQueued), string(StatusRunning),
	).Scan(&cnt)
	return cnt > 0, err
}

// Enqueue inserts a new queued job.
func (s *Store) Enqueue(ctx context.Context, j Job) (int64, error) {
	now := time.Now().UTC()
	if j.MaxAttempts <= 0 {
		j.MaxAttempts = 3
	}
	if j.NextRunAt.IsZero() {
		j.NextRunAt = now
	}
	if j.PayloadJSON == "" {
		j.PayloadJSON = "{}"
	}
	res, err := s.db.ExecContext(ctx, `
INSERT INTO jobs (kind, repo, issue_number, pr_number, head_sha, installation_id, payload_json, status, attempts, max_attempts, next_run_at, last_error, comment_id, branch_name, iteration, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, '', ?, ?, ?, ?, ?)
`,
		string(j.Kind), j.Repo, j.IssueNumber, j.PRNumber, j.HeadSHA, j.InstallationID, j.PayloadJSON,
		string(StatusQueued), j.MaxAttempts, j.NextRunAt.UTC().Format(time.RFC3339Nano),
		j.CommentID, j.BranchName, j.Iteration,
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ClaimNext atomically claims the next eligible queued job respecting global and per-repo concurrency limits.
func (s *Store) ClaimNext(ctx context.Context, globalLimit, perRepoLimit int) (*Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var globalRunning int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM jobs WHERE status = ?`, string(StatusRunning)).Scan(&globalRunning); err != nil {
		return nil, err
	}
	if globalLimit > 0 && globalRunning >= globalLimit {
		return nil, nil
	}

	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	rows, err := tx.QueryContext(ctx, `
SELECT id, kind, repo, issue_number, pr_number, head_sha, installation_id, payload_json, status, attempts, max_attempts, next_run_at, last_error, comment_id, branch_name, iteration, created_at, updated_at
FROM jobs
WHERE status = ? AND next_run_at <= ?
ORDER BY id ASC
LIMIT 32
`, string(StatusQueued), nowStr)
	if err != nil {
		return nil, err
	}
	var candidates []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		candidates = append(candidates, j)
	}
	_ = rows.Close()

	for i := range candidates {
		c := candidates[i]
		if perRepoLimit > 0 {
			var repoRunning int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM jobs WHERE status = ? AND repo = ?`, string(StatusRunning), c.Repo).Scan(&repoRunning); err != nil {
				return nil, err
			}
			if repoRunning >= perRepoLimit {
				continue
			}
		}
		c.Attempts++
		c.Status = StatusRunning
		c.UpdatedAt = time.Now().UTC()
		if _, err := tx.ExecContext(ctx,
			`UPDATE jobs SET status = ?, attempts = ?, updated_at = ? WHERE id = ?`,
			string(c.Status), c.Attempts, c.UpdatedAt.Format(time.RFC3339Nano), c.ID,
		); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return &c, nil
	}
	return nil, nil
}

// Complete marks a job completed.
func (s *Store) Complete(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status = ?, last_error = '', updated_at = ? WHERE id = ?`,
		string(StatusCompleted), time.Now().UTC().Format(time.RFC3339Nano), id,
	)
	return err
}

// Fail records a job failure, scheduling exponential backoff or transitioning to dead_letter.
func (s *Store) Fail(ctx context.Context, id int64, errMsg string, baseBackoff time.Duration) (deadLetter bool, err error) {
	var attempts, maxAttempts int
	if err := s.db.QueryRowContext(ctx, `SELECT attempts, max_attempts FROM jobs WHERE id = ?`, id).Scan(&attempts, &maxAttempts); err != nil {
		return false, err
	}
	now := time.Now().UTC()
	if attempts >= maxAttempts {
		_, err = s.db.ExecContext(ctx,
			`UPDATE jobs SET status = ?, last_error = ?, updated_at = ? WHERE id = ?`,
			string(StatusDeadLetter), errMsg, now.Format(time.RFC3339Nano), id,
		)
		return true, err
	}
	if baseBackoff <= 0 {
		baseBackoff = 10 * time.Second
	}
	backoff := baseBackoff << (attempts - 1)
	nextRun := now.Add(backoff)
	_, err = s.db.ExecContext(ctx,
		`UPDATE jobs SET status = ?, last_error = ?, next_run_at = ?, updated_at = ? WHERE id = ?`,
		string(StatusQueued), errMsg, nextRun.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), id,
	)
	return false, err
}

// UpdateProgress stores branch_name and comment_id on a running job.
func (s *Store) UpdateProgress(ctx context.Context, id int64, branchName string, commentID int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET branch_name = ?, comment_id = ?, updated_at = ? WHERE id = ?`,
		branchName, commentID, time.Now().UTC().Format(time.RFC3339Nano), id,
	)
	return err
}

// ListJobs returns recent jobs, optionally filtered by status.
func (s *Store) ListJobs(ctx context.Context, status string, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	if status != "" {
		rows, err = s.db.QueryContext(ctx, `
SELECT id, kind, repo, issue_number, pr_number, head_sha, installation_id, payload_json, status, attempts, max_attempts, next_run_at, last_error, comment_id, branch_name, iteration, created_at, updated_at
FROM jobs WHERE status = ? ORDER BY id DESC LIMIT ?
`, status, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `
SELECT id, kind, repo, issue_number, pr_number, head_sha, installation_id, payload_json, status, attempts, max_attempts, next_run_at, last_error, comment_id, branch_name, iteration, created_at, updated_at
FROM jobs ORDER BY id DESC LIMIT ?
`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, nil
}

// RetryDeadLetter resets a dead-letter job back to queued.
func (s *Store) RetryDeadLetter(ctx context.Context, id int64) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status = ?, attempts = 0, next_run_at = ?, last_error = '', updated_at = ? WHERE id = ? AND status = ?`,
		string(StatusQueued), now, now, id, string(StatusDeadLetter),
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("job %d not found in dead_letter state", id)
	}
	return nil
}

// IsLabelEnsured returns whether the trigger label has been ensured on repo.
func (s *Store) IsLabelEnsured(ctx context.Context, repo string) (bool, error) {
	var v int
	err := s.db.QueryRowContext(ctx, `SELECT label_ensured FROM repo_state WHERE repo = ?`, repo).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return v != 0, err
}

// MarkLabelEnsured records that the trigger label was ensured on repo.
func (s *Store) MarkLabelEnsured(ctx context.Context, repo string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO repo_state (repo, label_ensured, updated_at) VALUES (?, 1, ?)
ON CONFLICT(repo) DO UPDATE SET label_ensured = 1, updated_at = excluded.updated_at
`, repo, now)
	return err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanJob(r rowScanner) (Job, error) {
	var j Job
	var kind, status, nextStr, createdStr, updatedStr string
	if err := r.Scan(
		&j.ID, &kind, &j.Repo, &j.IssueNumber, &j.PRNumber, &j.HeadSHA, &j.InstallationID,
		&j.PayloadJSON, &status, &j.Attempts, &j.MaxAttempts, &nextStr, &j.LastError,
		&j.CommentID, &j.BranchName, &j.Iteration, &createdStr, &updatedStr,
	); err != nil {
		return Job{}, err
	}
	j.Kind = JobKind(kind)
	j.Status = JobStatus(status)
	j.NextRunAt, _ = time.Parse(time.RFC3339Nano, nextStr)
	j.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	j.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
	return j, nil
}

// CountPRIterations returns how many pr_iterate jobs have completed for repo#pr.
func (s *Store) CountPRIterations(ctx context.Context, repo string, prNum int) (int, error) {
	var cnt int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM jobs WHERE repo = ? AND pr_number = ? AND kind = ? AND status = ?`,
		repo, prNum, string(KindPRIterate), string(StatusCompleted),
	).Scan(&cnt)
	return cnt, err
}
