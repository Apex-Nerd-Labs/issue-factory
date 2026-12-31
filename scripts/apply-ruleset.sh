#!/usr/bin/env bash
# Apply the issue-factory branch ruleset (strict AI-then-human review order) to a GitHub repo.
# Usage: ./scripts/apply-ruleset.sh <owner/repo> [branch]
# Requires: gh CLI authenticated with repo admin permissions.

set -euo pipefail

if [[ $# -lt 1 ]]; then
  echo "Usage: $0 <owner/repo> [default-branch]" >&2
  exit 1
fi

REPO="$1"
BRANCH="${2:-main}"
RULESET_NAME="issue-factory-review-gate"

PAYLOAD=$(cat <<EOF
{
  "name": "${RULESET_NAME}",
  "target": "branch",
  "enforcement": "active",
  "conditions": {
    "ref_name": {
      "include": ["refs/heads/${BRANCH}"],
      "exclude": []
    }
  },
  "rules": [
    { "type": "deletion" },
    { "type": "non_fast_forward" },
    {
      "type": "pull_request",
      "parameters": {
        "required_approving_review_count": 1,
        "dismiss_stale_reviews_on_push": true,
        "require_code_owner_review": false,
        "require_last_push_approval": true,
        "required_review_thread_resolution": true
      }
    },
    {
      "type": "required_status_checks",
      "parameters": {
        "strict_required_status_checks_policy": true,
        "required_status_checks": [
          { "context": "ai-review" },
          { "context": "review-order" }
        ]
      }
    }
  ]
}
EOF
)

EXISTING_ID=$(gh api "repos/${REPO}/rulesets" --jq ".[] | select(.name == \"${RULESET_NAME}\") | .id" 2>/dev/null || true)

if [[ -n "${EXISTING_ID}" ]]; then
  echo "Updating existing ruleset ${RULESET_NAME} (id=${EXISTING_ID}) on ${REPO}..."
  echo "${PAYLOAD}" | gh api --method PUT "repos/${REPO}/rulesets/${EXISTING_ID}" --input - >/dev/null
else
  echo "Creating ruleset ${RULESET_NAME} on ${REPO}..."
  echo "${PAYLOAD}" | gh api --method POST "repos/${REPO}/rulesets" --input - >/dev/null
fi

echo "Done. Verify in GitHub: https://github.com/${REPO}/settings/rules"
