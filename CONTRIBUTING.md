# Contributing to issue-factory

## Development Prerequisites

- Go 1.27+
- Git
- Docker (optional, for container workspace mode or building the container image)

## Running Tests Locally

All external GitHub and OpenRouter calls are mocked in tests. No API keys are required:

```bash
gofmt -l .
go vet ./...
go test -race ./...
go build ./cmd/issue-factory
```

## Architecture Conventions

- Configuration precedence follows Cobra/Viper conventions: CLI flags > environment variables > `.env` (unset vars only) > YAML config file > built-in defaults.
- Never commit secrets, real webhook tokens, or private keys.
- Every pull request must pass `ai-review` before human review, enforced by the `review-order` required check.
- Record non-trivial architectural choices in `DECISIONS.md`.

## Git hooks

Install the tools on macOS:

~~~bash
brew install pre-commit
brew install --cask betterleaks/tap/betterleaks
~~~

On other systems, install pre-commit with `pipx install pre-commit`. Betterleaks can also be installed with `go install github.com/betterleaks/betterleaks/v2@v2.0.3` or from a [release](https://github.com/betterleaks/betterleaks/releases). The commit hook builds its own pinned copy of Betterleaks on first use; the local binary is useful for manual scans.

Enable the hooks once per clone:

~~~bash
pre-commit install
pre-commit install --hook-type pre-push
~~~

Commit normally after installing them. Git worktrees share Git hooks by default.

| Hook | When | What it does |
|---|---|---|
| `betterleaks` | pre-commit | Scans staged changes for secrets and redacts findings in its output. Exit code 0 is clean. Findings exit with 1, and scanner errors use 1 or other nonzero codes. Any nonzero result blocks the commit. |
| `trailing-whitespace`, `end-of-file-fixer` | pre-commit | Removes trailing whitespace and normalizes the end of files. Markdown hard line breaks are preserved. `LICENSE` and test fixture files are excluded from these two hooks. |
| `check-yaml`, `check-merge-conflict`, `check-added-large-files` | pre-commit | Checks YAML syntax, leftover merge-conflict markers, and newly added files larger than 500 KB. |
| `gofmt` | pre-commit | Fails if any Go file is not formatted. Fix with `gofmt -w <file>`. |
| `go-mod-tidy` | pre-commit | Runs `go mod tidy -diff` and fails if `go.mod` or `go.sum` is out of date, without changing files. |
| `go-vet`, `go-build`, `go-test` | pre-commit | Run `go vet ./...`, `go build ./...`, and `go test ./...`. |
| `go-test-race` | pre-push | Runs `go test -race ./...`. |

The commit-time Go hooks run when a commit changes Go files, `go.mod`, or `go.sum`. Run all commit hooks manually with `pre-commit run --all-files` and the race tests with `pre-commit run --hook-stage pre-push --all-files`.

### False positives

If Betterleaks reports a real secret, unstage and remove it. If the secret was ever committed or shared, rotate it.

If a finding is a false positive, add or edit a top-level `filter` in `.betterleaks.toml`, matching both the exact file path and the exact value. Keep `[extend]` so the default rules remain active:

~~~toml
filter = '''
(attributes["path"] ?? "") == "path/to/file_test.go"
&& finding.secret == "synthetic-test-value"
'''

[extend]
useDefault = true
~~~

Do not exclude whole directories. After creating the file, pass `args: ['--config', '.betterleaks.toml']` to the `betterleaks` hook in `.pre-commit-config.yaml`, and pass `--config .betterleaks.toml` to the Betterleaks step in `.github/workflows/ci.yml`.

Betterleaks does not load this configuration automatically. Scan the repository history manually with `betterleaks git . --redact`.

## Releases

Releases are built by [`.github/workflows/release.yml`](.github/workflows/release.yml) when a SemVer tag is pushed:

```bash
git tag v0.1.0
git push origin v0.1.0
```

- Tags must match `vX.Y.Z`. A suffix such as `v0.2.0-rc.1` publishes a pre-release.
- GoReleaser v2.20.7 runs through `goreleaser/goreleaser-action@v7`. Do not use `go run` for GoReleaser in CI or the release workflow: that build requires a newer Go toolchain than `go.mod` pins.
- The project is pure Go, so one Ubuntu runner cross-compiles with `CGO_ENABLED=0` for linux amd64/arm64, darwin amd64/arm64, and windows amd64.
- The workflow publishes archives, `checksums.txt`, `.deb` and `.rpm` packages, build provenance attestations, and the multi-arch image `ghcr.io/apex-nerd-labs/issue-factory`.
- Release notes are grouped from Conventional Commit subjects: features, bug fixes, documentation, and other.

Local snapshot, without publishing:

```bash
go run github.com/goreleaser/goreleaser/v2@v2.20.7 check
go run github.com/goreleaser/goreleaser/v2@v2.20.7 release --snapshot --clean
```

The snapshot writes `dist/`, which is gitignored. GoReleaser 2.20.7 needs Go 1.27.5 or newer to build from source, so a local `go run` may download that toolchain.

## README and pipeline docs

The README animation and the numbered "How it works" steps are generated from `docs/pipeline.yaml`. After editing that file, run `go run ./tools/readmegen` and commit the generated SVG files and README section. `go run ./tools/readmegen --check` fails when those outputs are stale. The same check runs in pre-commit and CI.

If a pull request changes `internal/orchestrator`, `internal/reviewgate`, `internal/classify`, `internal/config`, or `internal/webhook`, it must also change `README.md` or `docs/pipeline.yaml`, unless the pull request has the `docs-not-needed` label. The AI review prompt also flags behavior changes that leave those docs unchanged, unless `review.flag_missing_docs` is set to false.

## License

This project is licensed under the GNU Affero General Public License v3.0 only (`AGPL-3.0-only`). See [LICENSE](LICENSE) and [NOTICE](NOTICE). By submitting a contribution, you agree that it is licensed under `AGPL-3.0-only`. Keep the copyright notice in `NOTICE`.
