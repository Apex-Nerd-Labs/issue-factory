package reviewgate

import (
	"fmt"
	"strings"
	"time"
)

// CheckRun represents a GitHub check run on a commit SHA.
type CheckRun struct {
	Name        string
	Status      string // "completed", "in_progress", "queued"
	Conclusion  string // "success", "failure", etc.
	CompletedAt time.Time
}

// Review represents a GitHub pull request review.
type Review struct {
	ID          int64
	Author      string
	State       string // "APPROVED", "CHANGES_REQUESTED", "COMMENTED", "DISMISSED"
	CommitID    string
	SubmittedAt time.Time
}

// Result describes the review-order check outcome.
type Result struct {
	Pass          bool
	Summary       string
	AIReviewAt    time.Time
	HumanApprover string
	HumanAt       time.Time
}

// Evaluate enforces that:
//  1. A passing check run named aiCheckName exists on headSHA.
//  2. At least one non-bot human reviewer (in allowedHumans if non-empty) has their
//     latest non-comment review on headSHA in state APPROVED, with submitted_at
//     strictly after the latest passing ai-review completed_at.
func Evaluate(headSHA, aiCheckName, botLogin string, allowedHumans []string, checks []CheckRun, reviews []Review) Result {
	var latestAI time.Time
	foundAI := false
	for _, c := range checks {
		if c.Name != aiCheckName || c.Status != "completed" || c.Conclusion != "success" || c.CompletedAt.IsZero() {
			continue
		}
		if !foundAI || c.CompletedAt.After(latestAI) {
			latestAI = c.CompletedAt
			foundAI = true
		}
	}
	if !foundAI {
		return Result{
			Pass:    false,
			Summary: fmt.Sprintf("Waiting for a passing %q check run on %s before human approval can count.", aiCheckName, shortSHA(headSHA)),
		}
	}

	// Track each human reviewer's latest decisive review on headSHA.
	latestByUser := map[string]Review{}
	for _, rv := range reviews {
		if rv.Author == "" || strings.EqualFold(rv.Author, botLogin) {
			continue
		}
		if rv.CommitID != headSHA {
			continue
		}
		if len(allowedHumans) > 0 && !containsFold(allowedHumans, rv.Author) {
			continue
		}
		// Ignore plain comments so a follow-up comment doesn't erase an approval or rejection.
		if rv.State == "COMMENTED" || rv.State == "PENDING" {
			continue
		}
		key := strings.ToLower(rv.Author)
		prev, ok := latestByUser[key]
		if !ok || rv.SubmittedAt.After(prev.SubmittedAt) || (rv.SubmittedAt.Equal(prev.SubmittedAt) && rv.ID > prev.ID) {
			latestByUser[key] = rv
		}
	}

	var earliestInvalid *Review
	for _, rv := range latestByUser {
		if rv.State != "APPROVED" {
			continue
		}
		if rv.SubmittedAt.After(latestAI) {
			return Result{
				Pass:          true,
				Summary:       fmt.Sprintf("Approved by @%s at %s, after passing %s at %s.", rv.Author, rv.SubmittedAt.UTC().Format(time.RFC3339), aiCheckName, latestAI.UTC().Format(time.RFC3339)),
				AIReviewAt:    latestAI,
				HumanApprover: rv.Author,
				HumanAt:       rv.SubmittedAt,
			}
		}
		cp := rv
		earliestInvalid = &cp
	}

	if earliestInvalid != nil {
		return Result{
			Pass:       false,
			AIReviewAt: latestAI,
			Summary: fmt.Sprintf("Human approval by @%s (%s) was not strictly after latest passing %s (%s). Please re-approve.",
				earliestInvalid.Author, earliestInvalid.SubmittedAt.UTC().Format(time.RFC3339), aiCheckName, latestAI.UTC().Format(time.RFC3339)),
		}
	}

	return Result{
		Pass:       false,
		AIReviewAt: latestAI,
		Summary:    fmt.Sprintf("%s passed at %s; waiting for human approval on %s.", aiCheckName, latestAI.UTC().Format(time.RFC3339), shortSHA(headSHA)),
	}
}

func containsFold(list []string, target string) bool {
	for _, x := range list {
		if strings.EqualFold(x, target) {
			return true
		}
	}
	return false
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
