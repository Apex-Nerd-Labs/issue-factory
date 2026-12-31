package classify

import (
	"context"
	"testing"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		name   string
		title  string
		labels []string
		want   IssueType
	}{
		{"bug label", "Something broke", []string{"bug"}, TypeFix},
		{"enhancement label", "Add dark mode", []string{"enhancement"}, TypeFeat},
		{"docs label", "Update guide", []string{"documentation"}, TypeDocs},
		{"bug prefix", "[Bug]: Crash on startup", nil, TypeFix},
		{"feature prefix", "[Feature]: Add metrics", nil, TypeFeat},
		{"docs prefix", "[Docs] Fix typo", nil, TypeDocs},
		{"fallback chore", "Clean up scripts", nil, TypeChore},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Classify(context.Background(), tc.title, "", tc.labels, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClassifyLLMFallback(t *testing.T) {
	called := false
	got, err := Classify(context.Background(), "Ambiguous title", "body", nil, func(ctx context.Context, title, body string) (IssueType, error) {
		called = true
		return TypeFeat, nil
	})
	if err != nil || !called || got != TypeFeat {
		t.Fatalf("fallback failed: got=%q called=%v err=%v", got, called, err)
	}
}

func TestBranchNameAndCollision(t *testing.T) {
	got := BranchName(TypeFix, 42, "[Bug]: Handle Café & Weird   Spaces --- in URLs!!")
	if got != "fix/42-handle-caf-weird-spaces-in-urls" {
		t.Errorf("unexpected branch name: %q", got)
	}
	long := BranchName(TypeFeat, 7, "A very very very very very very very very very long issue title that exceeds forty characters easily")
	if len(long) > len("feat/7-")+40 {
		t.Errorf("branch name too long (%d): %q", len(long), long)
	}

	taken := map[string]bool{"fix/42-crash": true, "fix/42-crash-2": true}
	resolved, err := ResolveBranchName("fix/42-crash", func(name string) (bool, error) {
		return taken[name], nil
	})
	if err != nil || resolved != "fix/42-crash-3" {
		t.Fatalf("collision resolution failed: got=%q err=%v", resolved, err)
	}
}
