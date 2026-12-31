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
