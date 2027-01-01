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

- `limits.max_iterations` (default `5`) — Maximum coder -> verifier -> reviewer iterations in the ADK loop (`runner.kind: adk`).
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

## ADK Loop Spend Enforcement & `factory:needs-human`

When running with the default Google ADK runner (`runner.kind: adk`), token usage is read from ADK's `UsageMetadata` on every model response (via `AfterModelCallback`) and priced against `openrouter.model_pricing`. Before each new LLM call starts (`BeforeModelCallback`), the runner checks cumulative spend against `limits.max_cost_usd` (default `$2.00`), cumulative tokens against `limits.max_tokens`, and the context deadline against `limits.wall_timeout`.

If the loop stops without resolving (cost cap, max iterations, timeout, or error):

- No branch is pushed and **no pull request is opened**.
- The factory posts a summary comment on the issue with the exit reason, iterations used, estimated cost, last verifier output, and any unresolved review feedback.
- The `factory:needs-human` label is auto-created idempotently on the repository and applied to the issue.

Loop telemetry is exported to Prometheus as `issue_factory_loop_exits_total`, `issue_factory_loop_iterations_total`, and `issue_factory_loop_cost_usd_total`.

## Per-Provider Pricing & Fail-Closed Cap

Every agent (`llm.coder` and `llm.reviewer`, plus any per-repo model overrides) can point to its own `openrouter`, `openai`, or `anthropic` endpoint. Pricing is configured per `<provider>/<model>` under `llm.pricing` (with backward-compatible fallback to `openrouter.model_pricing`):

```yaml
llm:
  pricing:
    "anthropic/claude-sonnet-4-6":
      prompt_per_1m: 3.00
      completion_per_1m: 15.00
    "openai/qwen2.5-coder:32b":
      price: 0 # explicit opt-in for free/local models such as Ollama
```

- **Fail closed:** If any configured model has no price entry, `issue-factory serve`, `issue-factory config check`, `issue-factory llm test`, and the ADK runner refuse to start with an error naming the exact missing `<provider>/<model>` key. The factory never runs uncapped or guesses an unknown model's price.
- **Explicit zero for local models:** Set `price: 0` (or `prompt_per_1m: 0` and `completion_per_1m: 0`) so local endpoints like Ollama are a deliberate choice. Negative prices are rejected.
- **Smoke-test cost and latency:** Run `issue-factory llm test --agent coder [--tools]` or `--agent reviewer` to verify connectivity, time to first token (TTFT), total latency, token usage, and computed USD cost before enabling webhooks.
