# Deployment on docker-pve

This guide deploys **issue-factory** on `docker-pve` (`192.168.0.236`) using Docker Compose and a Cloudflare Tunnel so no inbound router ports are opened.

## 1. Prepare Host Directory & Secrets

```bash
mkdir -p /opt/issue-factory/secrets
cd /opt/issue-factory

# Copy your config and populate secrets (never commit secrets)
cp issue-factory.example.yaml issue-factory.yaml
chmod 700 secrets
# Place:
#   secrets/github-app-private-key.pem (chmod 600)
#   secrets/github-webhook-secret      (chmod 600)
#   secrets/openrouter-api-key         (chmod 600)
```

## 2. Start Services

```bash
# Export GITHUB_APP_ID (and CLOUDFLARE_TUNNEL_TOKEN if using the tunnel profile) in .env
docker compose build
docker compose up -d

# Or with the bundled cloudflared tunnel sidecar:
docker compose --profile tunnel up -d
```

## 3. Cloudflare Tunnel & Access Configuration

- **Public hostname:** `factory.apexnerdlabs.com`
- **Service target:** `http://issue-factory:8080` (or `http://127.0.0.1:8080` if running host-level `cloudflared`)
- **Webhook URL configured in GitHub App:** `https://factory.apexnerdlabs.com/webhooks/github`
- **Cloudflare Access:** If you put Cloudflare Access in front of `factory.apexnerdlabs.com`, add a **Bypass** policy specifically for path `/webhooks/github` so GitHub's webhook deliveries are not blocked by an interactive login page. Authenticity is enforced on every request via `X-Hub-Signature-256` HMAC-SHA256 verification.
- **Metrics isolation:** `/metrics` listens on a separate port (`127.0.0.1:9090`) and must **never** be routed through the Cloudflare Tunnel. Scrape it internally from your Prometheus instance on the LAN/overlay network.

## 4. Health & Operations

```bash
# Health check
curl -fsS http://127.0.0.1:8080/healthz

# Prometheus metrics (internal only)
curl -fsS http://127.0.0.1:9090/metrics | head -n 30

# Inspect durable jobs / retry dead-letter jobs
docker compose exec issue-factory issue-factory jobs list --config /etc/issue-factory/issue-factory.yaml
docker compose exec issue-factory issue-factory jobs retry <id> --config /etc/issue-factory/issue-factory.yaml
```
