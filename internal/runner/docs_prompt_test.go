package runner

import (
	"strings"
	"testing"
)

func TestReviewSystemPromptDocsRule(t *testing.T) {
	on := reviewSystemPrompt(true)
	off := reviewSystemPrompt(false)
	for _, want := range []string{"README.md", "docs/pipeline.yaml", "DOCUMENTATION:"} {
		if !strings.Contains(on, want) {
			t.Errorf("enabled prompt missing %q", want)
		}
		if strings.Contains(off, want) {
			t.Errorf("disabled prompt unexpectedly contains %q", want)
		}
	}
	if !strings.Contains(on, "untrusted_pr_data") || !strings.Contains(off, "untrusted_pr_data") {
		t.Fatal("prompt lost the untrusted data warning")
	}
}
