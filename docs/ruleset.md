# Enforcing AI-First, Human-Second Review Order

GitHub branch protection natively requires status checks and approving reviews, but it does **not** enforce *when* a human approval happened relative to a check run. A human could click **Approve** before the AI reviewer finishes, bypassing the AI review gate.

**issue-factory** closes this gap with two required status checks plus a GitHub branch ruleset:

1. **`ai-review`** — Created as `in_progress` when a PR opens or receives new commits, updated to `success` only when the review model returns `APPROVE`. Human reviewers are requested **only after** `ai-review` succeeds.
2. **`review-order`** — Re-evaluated on every `pull_request_review` and `check_run` (`ai-review` completed) event. Passes **only** when:
   - A passing `ai-review` check run exists on the current `head_sha`, **and**
   - At least one non-bot human reviewer's latest decisive review on that exact `head_sha` is `APPROVED`, **and**
   - That review's `submitted_at` timestamp is **strictly after** (`>`) the latest passing `ai-review` `completed_at` timestamp.

Any new push (`pull_request.synchronize`) dismisses stale approvals on older SHAs and re-runs `ai-review`, resetting `review-order` to `failure` until a fresh human approval lands after the new `ai-review`.

## Applying the Ruleset

Run the idempotent helper script (requires `gh` CLI with repo admin permissions):

```bash
./scripts/apply-ruleset.sh Apex-Nerd-Labs/<repo-name> main
```

This creates (or updates) a branch ruleset named `issue-factory-review-gate` on `main` with:

- Require a pull request before merging
- **Required approving reviews:** `1`
- **Dismiss stale pull request approvals when new commits are pushed:** enabled
- **Require approval of the most recent reviewable push:** enabled
- **Require conversation resolution before merging:** enabled
- **Require status checks to pass (strict / up-to-date branch):**
  - `ai-review`
  - `review-order`
- Block branch deletion and force pushes
