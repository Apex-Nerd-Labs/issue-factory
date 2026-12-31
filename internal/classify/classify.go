package classify

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// IssueType is one of fix, feat, docs, chore.
type IssueType string

const (
	TypeFix   IssueType = "fix"
	TypeFeat  IssueType = "feat"
	TypeDocs  IssueType = "docs"
	TypeChore IssueType = "chore"
)

// FallbackFunc optionally classifies an issue when rules do not match.
type FallbackFunc func(ctx context.Context, title, body string) (IssueType, error)

// Classify determines the branch type from labels, title prefixes, or an optional LLM fallback.
func Classify(ctx context.Context, title, body string, labels []string, fallback FallbackFunc) (IssueType, error) {
	for _, l := range labels {
		switch strings.ToLower(strings.TrimSpace(l)) {
		case "bug", "fix", "defect":
			return TypeFix, nil
		case "enhancement", "feature", "feat":
			return TypeFeat, nil
		case "docs", "documentation":
			return TypeDocs, nil
		}
	}

	lt := strings.ToLower(strings.TrimSpace(title))
	switch {
	case strings.HasPrefix(lt, "[bug]"), strings.HasPrefix(lt, "bug:"):
		return TypeFix, nil
	case strings.HasPrefix(lt, "[feature]"), strings.HasPrefix(lt, "feat:"), strings.HasPrefix(lt, "feature:"):
		return TypeFeat, nil
	case strings.HasPrefix(lt, "[docs]"), strings.HasPrefix(lt, "[documentation]"), strings.HasPrefix(lt, "docs:"):
		return TypeDocs, nil
	}

	if fallback != nil {
		t, err := fallback(ctx, title, body)
		if err != nil {
			return TypeChore, err
		}
		switch t {
		case TypeFix, TypeFeat, TypeDocs, TypeChore:
			return t, nil
		}
	}
	return TypeChore, nil
}

var prefixRe = regexp.MustCompile(`^\s*\[(?:bug|feature|docs|documentation|chore)\]\s*:?\s*`)

// Slugify converts an issue title to a lowercase ASCII hyphenated slug capped at maxLen.
func Slugify(title string, maxLen int) string {
	if maxLen <= 0 {
		maxLen = 40
	}
	s := strings.ToLower(strings.TrimSpace(title))
	s = prefixRe.ReplaceAllString(s, "")

	var b strings.Builder
	lastDash := true
	for _, r := range s {
		if r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > maxLen {
		out = strings.TrimRight(out[:maxLen], "-")
	}
	if out == "" {
		return "issue"
	}
	return out
}

// BranchName returns <type>/<issue#>-<slug>.
func BranchName(kind IssueType, issueNum int, title string) string {
	slug := Slugify(title, 40)
	return fmt.Sprintf("%s/%d-%s", kind, issueNum, slug)
}

// ResolveBranchName returns base if unused, otherwise base-2, base-3, ...
func ResolveBranchName(base string, exists func(name string) (bool, error)) (string, error) {
	ok, err := exists(base)
	if err != nil {
		return "", err
	}
	if !ok {
		return base, nil
	}
	for i := 2; i <= 50; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		ok, err := exists(cand)
		if err != nil {
			return "", err
		}
		if !ok {
			return cand, nil
		}
	}
	return "", fmt.Errorf("too many branch collisions for %s", base)
}
