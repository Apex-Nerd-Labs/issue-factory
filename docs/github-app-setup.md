# GitHub App Setup

Create a GitHub App under your organization (or personal account) at **GitHub Settings -> Developer settings -> GitHub Apps -> New GitHub App**.

## Basic Settings

- **GitHub App name:** `issue-factory` (or org-scoped name like `apex-issue-factory`)
- **Webhook URL:** `https://factory.apexnerdlabs.com/webhooks/github` (via Cloudflare Tunnel; see [docs/deployment.md](deployment.md))
- **Webhook secret:** Generate a strong random secret (`openssl rand -hex 32`) and save it to `secrets/github-webhook-secret` (never commit it).

## Repository Permissions

Grant **only** the permissions listed below:

| Permission | Access | Why |
|---|---|---|
| **Contents** | Read & write | Clone repo, create branches, push commits |
| **Issues** | Read & write | Post/update status comments, auto-create `factory:run` label, remove unauthorized `factory:run` labels |
| **Pull requests** | Read & write | Open PRs, read diffs, post reviews, dismiss stale approvals, request human reviewers |
| **Checks** | Read & write | Create and update `ai-review` and `review-order` check runs |
| **Metadata** | Read-only | Required by GitHub for all Apps |

## Subscribe to Events

Enable these four webhook events:

- **Issues** (`issues` — covers both `opened` and `labeled`, including the private `factory:run` trigger label)
- **Pull requests** (`pull_request` — `opened`, `synchronize`, `reopened`)
- **Pull request reviews** (`pull_request_review` — `submitted`, `edited`, `dismissed`)
- **Check runs** (`check_run` — `completed`, used to re-evaluate `review-order` immediately after `ai-review` completes)

## Private Key & Installation

1. After creating the App, note the **App ID** and generate a **Private key (.pem)**.
2. Save the PEM file to `secrets/github-app-private-key.pem` with `chmod 600`.
3. Install the App on the specific repositories you want automated.
4. Add each repository to `repos:` in `issue-factory.yaml` with `enabled: true` and an explicit `allowed_commands` allowlist.
5. On the first webhook event for an enabled repo, `issue-factory` automatically creates the `factory:run` label (color `#6f42c1`, description `"Only maintainers listed in issue-factory config can trigger"`) if it is missing.
6. Apply the branch ruleset to each enabled repo using `./scripts/apply-ruleset.sh <owner/repo>` (see [docs/ruleset.md](ruleset.md)).
