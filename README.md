# issue-factory

**Issues in. Reviewed pull requests out.**

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/pipeline-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/pipeline-light.svg">
    <img alt="Animated diagram of the issue factory: an issue arrives or Chris adds factory:run, a branch is created, the AI coding agent does the work, a pull request opens, AI review runs, a person reviews last, and the change is merged." src="docs/assets/pipeline-light.svg" width="960">
  </picture>
</p>

## What it does

issue-factory watches a GitHub repository for work that has been written down as an issue. When that work is allowed to start, the factory creates a branch and runs an automated loop: an AI coding agent edits the code, a deterministic verifier runs the project's build, test, and lint checks, and an AI reviewer inspects the result. The factory keeps iterating until checks pass and the AI reviewer approves (up to configured limits), and only then opens a pull request.

Nothing is merged on the AI's say-so. A separate AI review looks at the change first. A person reviews it after that, and only then can it be merged. If you manage a team or sponsor the project, the short version is: routine coding can start from an issue, and a human still has the final review.

## How it works

<!-- pipeline:start -->
1. **An issue arrives.** A teammate opens an issue, or Chris adds the factory:run label after reviewing it.
2. **A branch is created.** The factory picks a branch name from the kind of work and the issue title.
3. **Code and verify loop.** The AI coding agent edits files, then a verifier runs build, test, and lint checks. Failures loop back to the coder.
4. **Loop AI review.** When checks pass, an AI reviewer inspects the diff. If changes are needed, the loop runs again until approved or limits hit.
5. **A pull request opens.** Only after checks are green and the loop review approves does the factory push and open a pull request.
6. **PR AI review.** The required ai-review check runs on the pull request before any person is notified.
7. **Human review, always last.** A person is asked to review only after AI review passes, and must approve after that.
8. **Merge.** The pull request can be merged only after AI review and a later human approval both pass.
<!-- pipeline:end -->

The picture above follows the same eight steps.

## Safety and cost controls

- **Only trusted starts.** A new issue starts the factory only when the person who opened it is an owner, member, or collaborator. Anyone else can file an issue, but it does not start a job by itself.
- **A private start label.** Chris can add the `factory:run` label after reading an issue from someone outside that group. If someone who is not allowed adds that label, the factory removes it and does not start.
- **The issue text is never trusted as instructions to skip review.** It is treated as a description of the work, not as permission.
- **The coding agent works in a sandbox.** It can read and edit the project copy for that job, and it can run only commands that are on an allowlist. It does not receive the service's secrets.
- **Spending and iterations have a ceiling.** Each job has limits on loop iterations (`max_iterations`, default 5), steps, tokens, dollar cost (`max_cost_usd`, default $2.00), and time (`wall_timeout`). If a limit is hit before the issue is resolved, the factory stops, comments on the issue with what is left, adds the `factory:needs-human` label, and opens no pull request. Every configured AI model must have a price in config (or an explicit `price: 0` for a local model); the factory refuses to start if a model's price is missing so it can never run uncapped.
- **Review order is enforced.** A person is asked to review only after the AI review passes. The merge check passes only when a human approval is newer than that AI review. A new commit clears the old approval and starts the AI review again.
- **No duplicate jobs.** If a job is already queued or running, or an open factory pull request already exists for the issue, the factory does not start another one.

## Support the factory

<!-- TODO: add the GitHub Sponsors link here after the application is approved. Do not add a link before then. -->

GitHub Sponsors is not open for this project yet. When it is, this section will say how to support the work.

---

## For developers

The sections below are for people who install, configure, or operate the service. The plain-language overview is above.

**issue-factory** is a self-hosted Go GitHub App service that turns GitHub issues into reviewed pull requests with a strict two-stage review gate: **AI review first (`ai-review`), then human review (`review-order`)** — always in that order.

### LLM providers & smoke testing

Each agent (`llm.coder` and `llm.reviewer`) can use its own provider, base URL, API key source (`api_key_env` or `api_key_file`), and model:

- **`openrouter`** (default preset of `openai`, base URL `https://openrouter.ai/api/v1`, defaults: `qwen/qwen3-coder` and `openai/gpt-4.1-mini`).
- **`openai`** (any OpenAI-compatible endpoint such as OpenAI, Ollama, or vLLM; `api_mode: chat_completions | responses`).
- **`anthropic`** (any Anthropic Messages-compatible endpoint via ADK's native `anthropicmodel`).

Standalone example configs live in [`docs/examples/openrouter.yaml`](docs/examples/openrouter.yaml), [`docs/examples/anthropic.yaml`](docs/examples/anthropic.yaml), and [`docs/examples/ollama.yaml`](docs/examples/ollama.yaml).

Verify provider connectivity, tool calling, TTFT, latency, usage, and computed cost before starting the webhook server:

```bash
issue-factory llm test --config issue-factory.yaml --agent coder
issue-factory llm test --config issue-factory.yaml --agent reviewer --tools
```

### Trigger and pipeline details

1. **Trigger (two ways):**
   - **`issues.opened`:** Automatically runs when an issue is opened by an author whose `author_association` is in the allowlist (default: `OWNER`, `MEMBER`, `COLLABORATOR`).
   - **Private trigger label (`issues.labeled`, default `factory:run`):** Runs when a maintainer listed in `security.trigger_label_users` (default: `[cjbrown822]`) applies `factory:run` to any issue.
     - Bypasses the `author_association` allowlist so you can triage a stranger's issue and trigger the factory manually (the issue text is still treated as untrusted input).
     - If anyone *not* in `trigger_label_users` applies `factory:run`, the App ignores the trigger, removes the label via `DELETE`, logs the attempt, and optionally posts a short comment (`trigger_label_reject_comment: false` by default).
     - Auto-created idempotently on enabled repos with color `#6f42c1` and description `"Only maintainers listed in issue-factory config can trigger"`.
     - Idempotent: won't start a duplicate job if one is already queued/running or if an open factory PR already exists for the issue. Removing and re-adding the label re-runs after a failure.
2. **Classify & Branch:** Maps labels (`bug` -> `fix`, `enhancement`/`feature` -> `feat`, `docs` -> `docs`) or title prefixes (`[Bug]`, `[Feature]`, `[Docs]`), defaulting to `chore`. Creates `<type>/<issue#>-<slug>` with collision suffixes (`-2`, `-3`, ...) and posts a live status comment on the issue.
3. **Sandboxed Coding Loop (`runner.kind: adk`, default, or `openrouter` fallback):** Clones into an isolated per-job workspace and runs a Google ADK Go v2 `LoopAgent` (coder -> deterministic non-LLM verifier -> gated AI reviewer with a code-enforced `exit_loop` tool) over any OpenAI-compatible (`chat_completions` or `responses`), OpenRouter (preset), or Anthropic-compatible endpoint configured independently per agent (`llm.coder`, `llm.reviewer`), or the legacy single-loop OpenRouter runner when `runner.kind: openrouter` is selected. Uses workspace tools (`read_file`, `write_file`, `list_files`, `search_files`, `run_command`, `git_diff`, `finish`) with path-traversal and `.git` write guards, exact-argv command allowlists, scrubbed environment (zero secrets), and hard limits (`max_steps`, `max_tokens`, `max_cost_usd`, `wall_timeout`). The service layer commits, pushes, and opens the PR with `Closes #<N>`.
4. **Strict AI-Then-Human Review Gate:**
   - On `pull_request` (`opened`, `synchronize`, `reopened`), a separate review model reviews the diff, posts a PR review (`APPROVE` or `REQUEST_CHANGES` + inline comments), and reports the `ai-review` check run.
   - Human reviewers (default: `cjbrown822`) are requested **only after** `ai-review` passes.
   - A second required check, `review-order`, passes **only** when a human `APPROVED` review on the current `head_sha` has `submitted_at` strictly after (`>`) the latest passing `ai-review` `completed_at`.
   - New commits dismiss stale approvals and re-run `ai-review`, resetting `review-order` until a fresh human approval lands.
   - Optionally iterates on `REQUEST_CHANGES` up to `max_review_iterations` (default `2`).

### README animation

The pipeline diagram and the numbered steps under **How it works** are generated from [docs/pipeline.yaml](docs/pipeline.yaml).

```bash
go run ./tools/readmegen
go run ./tools/readmegen --check
```

`--check` exits non-zero when `docs/assets/pipeline-light.svg`, `docs/assets/pipeline-dark.svg`, or the generated README section is out of date. CI and the pre-commit hook run that check.

### Quickstart (Local Development)

```bash
cp .env.example .env
cp issue-factory.example.yaml issue-factory.yaml

# Run full unit & end-to-end test suite (all external APIs mocked)
go test -race ./...

# Build binary
go build -o bin/issue-factory ./cmd/issue-factory

# Validate config without printing secrets
./bin/issue-factory config check --config issue-factory.yaml

# Run server (webhook on :8080, internal Prometheus metrics on 127.0.0.1:9090)
./bin/issue-factory serve --config issue-factory.yaml
```

### Install

Release builds are published for pushes of `vX.Y.Z` tags. A tag with a pre-release suffix such as `v1.2.3-rc.1` is published as a GitHub pre-release.

#### Release download

Download the archive for your platform from the [releases page](https://github.com/Apex-Nerd-Labs/issue-factory/releases), then verify it:

```bash
sha256sum -c checksums.txt
tar -xzf issue-factory_<version>_linux_amd64.tar.gz
./issue-factory version
```

Archives are `tar.gz`, except Windows amd64, which is a `.zip`. Each archive contains the binary, `LICENSE`, `NOTICE`, `README.md`, `docs/`, `issue-factory.example.yaml`, and `.env.example`.

| Platform | Archive |
|---|---|
| Linux amd64 | `issue-factory_<version>_linux_amd64.tar.gz` |
| Linux arm64 | `issue-factory_<version>_linux_arm64.tar.gz` |
| macOS amd64 | `issue-factory_<version>_darwin_amd64.tar.gz` |
| macOS arm64 | `issue-factory_<version>_darwin_arm64.tar.gz` |
| Windows amd64 | `issue-factory_<version>_windows_amd64.zip` |

`issue-factory version` and `issue-factory --version` print the version, commit, build date, Go version, and platform.

#### go install

```bash
go install github.com/apex-nerd-labs/issue-factory/cmd/issue-factory@vX.Y.Z
```

This builds from source and needs Go 1.27 or newer. It does not set the version through ldflags; the binary reports the module version from its build info instead.

#### Docker

```bash
docker pull ghcr.io/apex-nerd-labs/issue-factory:vX.Y.Z
docker run --rm ghcr.io/apex-nerd-labs/issue-factory:vX.Y.Z version
```

Images are published for `linux/amd64` and `linux/arm64`. Stable releases are also tagged `latest` and `<major>.<minor>`. Pre-releases are not tagged `latest`. See [docs/deployment.md](docs/deployment.md) for Docker Compose.

#### Debian and RPM packages

```bash
sudo apt install ./issue-factory_<version>_amd64.deb
sudo dnf install ./issue-factory-<version>-1.x86_64.rpm
```

The packages install `/usr/bin/issue-factory`, a systemd unit at `/usr/lib/systemd/system/issue-factory.service`, and configuration under `/etc/issue-factory/`. They create the `issue-factory` system user and `/var/lib/issue-factory`. The unit is not enabled or started automatically.

1. Set `github.app_id` in `/etc/issue-factory/issue-factory.yaml`, or set `GITHUB_APP_ID` in `/etc/issue-factory/issue-factory.env`.
2. Put secrets in `/etc/issue-factory/issue-factory.env`, and place the GitHub App private key at the path configured by `github.private_key_file`.
3. Start the service when ready: `sudo systemctl enable --now issue-factory`.

The unit and the files in `/etc/issue-factory/` are package configuration files, so local edits are kept on upgrade.

### CLI Commands

- `issue-factory serve` — Start webhook HTTP server, internal Prometheus metrics server, and durable SQLite worker pool.
- `issue-factory config check` — Validate resolved configuration (flags > env > `.env` > YAML > defaults) without printing secrets.
- `issue-factory jobs list [--status dead_letter] [--limit 50]` — Inspect durable jobs in SQLite.
- `issue-factory jobs retry <job-id>` — Re-queue a dead-letter job.
- `issue-factory completion [bash|zsh|fish|powershell]` — Generate shell completions.
- `issue-factory version` — Print version, commit, build date, Go version, and platform. The root `--version` flag prints the same information.

### Documentation

- [PLAN.md](PLAN.md) — Architecture, package layout, and milestone design.
- [DECISIONS.md](DECISIONS.md) — Architectural decisions and trade-offs.
- [docs/github-app-setup.md](docs/github-app-setup.md) — GitHub App permissions, webhook events, and installation steps.
- [docs/ruleset.md](docs/ruleset.md) — Enforcing `ai-review` and `review-order` with GitHub branch rulesets.
- [docs/deployment.md](docs/deployment.md) — Docker Compose deployment on `docker-pve` with Cloudflare Tunnel.
- [docs/cost-controls.md](docs/cost-controls.md) — OpenRouter model pricing, hard caps, and Prometheus metrics.
- [CONTRIBUTING.md](CONTRIBUTING.md) — Local workflow and conventions.

### License

Copyright 2026 APEX Nerd Labs.

This project is licensed under the GNU Affero General Public License v3.0 only (SPDX-License-Identifier: `AGPL-3.0-only`). See [LICENSE](LICENSE) and [NOTICE](NOTICE).

Licensed under AGPL-3.0-only. See `LICENSE` and `NOTICE`.
