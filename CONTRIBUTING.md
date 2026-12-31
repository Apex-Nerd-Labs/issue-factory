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

## License

This project is licensed under the GNU Affero General Public License v3.0 only (`AGPL-3.0-only`). See [LICENSE](LICENSE) and [NOTICE](NOTICE). By submitting a contribution, you agree that it is licensed under `AGPL-3.0-only`. Keep the copyright notice in `NOTICE`.
