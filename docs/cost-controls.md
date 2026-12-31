# Cost Controls & OpenRouter Pricing

**issue-factory** enforces multiple independent layers of cost protection so a runaway issue or review loop cannot burn through your OpenRouter balance.

## Verified OpenRouter Pricing (as of Dec 31, 2026)

| Role | Default / Option | OpenRouter Model ID | Input / 1M | Output / 1M | Cache Read / 1M |
|---|---|---|---|---|---|
| Coding (default) | Qwen3 Coder | `qwen/qwen3-coder` | $0.30 | $1.00 | $0.10 |
| Review (default) | GPT-4.1 Mini | `openai/gpt-4.1-mini` | $0.40 | $1.60 | $0.10 |
| Escalation (optional) | Claude Sonnet 4.5 | `anthropic/claude-sonnet-4.5` | $3.00 | $15.00 | $0.30 |

*Source: OpenRouter model pages verified Dec 31, 2026 (`openrouter.ai/qwen/qwen3-coder`, `openrouter.ai/openai/gpt-4.1-mini`, `openrouter.ai/anthropic/claude-sonnet-4.5`).*

## Hard Limits in `issue-factory.yaml`

Every coding and review run enforces:

- `limits.max_steps` (default `25`) — Maximum tool-calling turns per issue run.
- `limits.max_tokens` (default `150000`) — Maximum cumulative prompt + completion tokens per run.
- `limits.max_cost_usd` (default `2.00`) — Aborts immediately if estimated or OpenRouter-reported run cost exceeds the cap.
- `limits.wall_timeout` (default `15m`) — Hard context deadline per run.
- `limits.max_review_iterations` (default `2`) — Caps automated fix commits after `REQUEST_CHANGES`.
- `limits.global_concurrency` (default `4`) & `limits.per_repo_concurrency` (default `1`) — Bounds parallel spend.

## Recommended OpenRouter Key Hygiene

- Use a dedicated **regular OpenRouter API key** (never a management/provisioning key) for `OPENROUTER_API_KEY`.
- Set a **hard monthly credit limit** on that key inside the OpenRouter dashboard as a backstop outside the application.
- Monitor `issue_factory_tokens_total` and `issue_factory_cost_usd_total` in Prometheus/Grafana.
