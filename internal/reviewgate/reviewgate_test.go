package reviewgate

import (
	"testing"
	"time"
)

func TestReviewOrderGateEdgeCases(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	sha := "abcdef1234567"
	oldSHA := "0000000111111"
	bot := "issue-factory[bot]"
	humans := []string{"cjbrown822"}

	cases := []struct {
		name    string
		checks  []CheckRun
		reviews []Review
		want    bool
	}{
		{
			name:    "no ai-review yet",
			checks:  nil,
			reviews: []Review{{ID: 1, Author: "cjbrown822", State: "APPROVED", CommitID: sha, SubmittedAt: t0}},
			want:    false,
		},
		{
			name:    "ai-review failed",
			checks:  []CheckRun{{Name: "ai-review", Status: "completed", Conclusion: "failure", CompletedAt: t0}},
			reviews: []Review{{ID: 1, Author: "cjbrown822", State: "APPROVED", CommitID: sha, SubmittedAt: t0.Add(time.Minute)}},
			want:    false,
		},
		{
			name:    "human approved BEFORE ai-review",
			checks:  []CheckRun{{Name: "ai-review", Status: "completed", Conclusion: "success", CompletedAt: t0.Add(time.Minute)}},
			reviews: []Review{{ID: 1, Author: "cjbrown822", State: "APPROVED", CommitID: sha, SubmittedAt: t0}},
			want:    false,
		},
		{
			name:    "human approved at EXACT same timestamp as ai-review",
			checks:  []CheckRun{{Name: "ai-review", Status: "completed", Conclusion: "success", CompletedAt: t0}},
			reviews: []Review{{ID: 1, Author: "cjbrown822", State: "APPROVED", CommitID: sha, SubmittedAt: t0}},
			want:    false,
		},
		{
			name:    "human approved strictly AFTER ai-review",
			checks:  []CheckRun{{Name: "ai-review", Status: "completed", Conclusion: "success", CompletedAt: t0}},
			reviews: []Review{{ID: 1, Author: "cjbrown822", State: "APPROVED", CommitID: sha, SubmittedAt: t0.Add(time.Second)}},
			want:    true,
		},
		{
			name: "second ai-review invalidates earlier human approval on same SHA",
			checks: []CheckRun{
				{Name: "ai-review", Status: "completed", Conclusion: "success", CompletedAt: t0},
				{Name: "ai-review", Status: "completed", Conclusion: "success", CompletedAt: t0.Add(2 * time.Minute)},
			},
			reviews: []Review{{ID: 1, Author: "cjbrown822", State: "APPROVED", CommitID: sha, SubmittedAt: t0.Add(time.Minute)}},
			want:    false,
		},
		{
			name:    "human approval on older commit SHA does not count",
			checks:  []CheckRun{{Name: "ai-review", Status: "completed", Conclusion: "success", CompletedAt: t0}},
			reviews: []Review{{ID: 1, Author: "cjbrown822", State: "APPROVED", CommitID: oldSHA, SubmittedAt: t0.Add(time.Minute)}},
			want:    false,
		},
		{
			name:   "human approval superseded by later REQUEST_CHANGES",
			checks: []CheckRun{{Name: "ai-review", Status: "completed", Conclusion: "success", CompletedAt: t0}},
			reviews: []Review{
				{ID: 1, Author: "cjbrown822", State: "APPROVED", CommitID: sha, SubmittedAt: t0.Add(time.Minute)},
				{ID: 2, Author: "cjbrown822", State: "CHANGES_REQUESTED", CommitID: sha, SubmittedAt: t0.Add(2 * time.Minute)},
			},
			want: false,
		},
		{
			name:   "human approval followed by plain COMMENTED still passes",
			checks: []CheckRun{{Name: "ai-review", Status: "completed", Conclusion: "success", CompletedAt: t0}},
			reviews: []Review{
				{ID: 1, Author: "cjbrown822", State: "APPROVED", CommitID: sha, SubmittedAt: t0.Add(time.Minute)},
				{ID: 2, Author: "cjbrown822", State: "COMMENTED", CommitID: sha, SubmittedAt: t0.Add(2 * time.Minute)},
			},
			want: true,
		},
		{
			name:    "bot own approval ignored",
			checks:  []CheckRun{{Name: "ai-review", Status: "completed", Conclusion: "success", CompletedAt: t0}},
			reviews: []Review{{ID: 1, Author: bot, State: "APPROVED", CommitID: sha, SubmittedAt: t0.Add(time.Minute)}},
			want:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := Evaluate(sha, "ai-review", bot, humans, tc.checks, tc.reviews)
			if res.Pass != tc.want {
				t.Errorf("got pass=%v (summary=%q), want %v", res.Pass, res.Summary, tc.want)
			}
		})
	}
}
