# issue-factory — Implementation Plan

## Goal
Build `issue-factory`, a self-hosted Go GitHub App service that turns GitHub issues into reviewed pull requests with a strict two-stage review gate: automated AI review first (`ai-review`), then human review (`review-order`), always in that order.

## Scope & Architecture

### Packages
- `cmd/issue-factory/` — Cobra CLI (`serve`, `config check`, `jobs list`, `jobs retry`, `completion`), Viper settings loader (flags > env > `.env` > config file > defaults), slog JSON logging.
- `internal/config/` — Typed YAML configuration, defaults, validation, secret loading from env or files, per-repo enable list and allowlists.
- `internal/store/` — Pure-Go SQLite (`modernc.org/sqlite`) durable job queue with delivery-ID idempotency, retries, exponential backoff, dead-letter state, active-job dedup, and per-repo/global concurrency enforcement.
- `internal/github/` — GitHub App RS256 JWT auth, installation token cache, HMAC-SHA256 webhook signature verification, and REST API client (issues, comments, labels, refs, PRs, reviews, check runs).
- `internal/classify/` — Deterministic issue classification (`fix`, `feat`, `docs`, `chore`) from labels and title prefixes, optional off-by-default LLM fallback, and ASCII hyphenated branch slugging with collision handling.
- `internal/workspace/` — Isolated per-job git workdirs with path-traversal guards, `.git` write protection, exact-argv command allowlist (no shell interpolation), secret-scrubbed env, service-side authenticated push, and an optional `ContainerWorkspace` (`--network none`).
- `internal/openrouter/` — OpenAI-compatible `/chat/completions` client with tool calling, token usage tracking, and cost calculation.
- `internal/runner/` — Pluggable `Runner` interface + `OpenRouterRunner` for coding and PR review loops with hard step/token/cost/wall-time limits and untrusted-data prompt delimiting.
- `internal/reviewgate/` — `review-order` gate evaluating that a human `APPROVED` review on the current head SHA was submitted strictly after the latest passing `ai-review` check run.
- `internal/metrics/` — Prometheus text-format `/metrics` registry (jobs, durations, tokens, cost, review outcomes).
- `internal/webhook/` — Fast-ack HTTP webhook handler (`/webhooks/github`), `/healthz`, HMAC verification, delivery dedup, self-event ignore, `issues.opened`, `issues.labeled` (private `factory:run` trigger), `pull_request`, `pull_request_review`, and `check_run` routing.
- `internal/orchestrator/` — Worker pool, idempotent trigger-label auto-creation, end-to-end job handlers (`issue_code`, `pr_review`, `pr_iterate`, `review_order_eval`, `remove_unauthorized_label`).

### Milestones
1. Scaffold Go module, `PLAN.md`, `DECISIONS.md`, `CONTRIBUTING.md`, `.github/` templates, `.env.example`, `issue-factory.example.yaml`.
2. Implement `config`, `store`, `classify`, `metrics`, and `reviewgate` with unit tests.
3. Implement `github`, `openrouter`, `workspace`, and `runner` with mocked HTTP and sandbox tests.
4. Implement `webhook`, `orchestrator`, and `cmd/issue-factory` CLI + end-to-end fake-flow integration test.
5. Add Docker (`Dockerfile`, `compose.yml`), ruleset script (`scripts/apply-ruleset.sh`), and operator docs (`README.md`, `docs/github-app-setup.md`, `docs/ruleset.md`, `docs/deployment.md`, `docs/cost-controls.md`).
6. Verify with `gofmt`, `go vet`, `go test -race ./...`, `go build ./...`, transfer to artimus `/Volumes/External/Projects/issue-factory`, run tests + `docker build`, and make clean local commits.

## License

Licensed under `AGPL-3.0-only` (copyright APEX Nerd Labs). See [LICENSE](LICENSE) and [NOTICE](NOTICE).

## Milestone 6: Google ADK Go v2 Loop Runner

- Default `ADKRunner` (`runner.kind: adk`, fallback `openrouter`) using `google.golang.org/adk/v2` (`v2.11.0`) and `openaimodel` in Chat Completions mode against OpenRouter.
- Three-stage `LoopAgent` (coder -> deterministic non-LLM verifier -> gated AI reviewer) with code-enforced `exit_loop` escalation.
- Pre-call cost cap (`BeforeModelCallback`), `max_iterations` (default `5`), `wall_timeout`, `factory:needs-human` escalation with no PR, and Prometheus loop metrics.
