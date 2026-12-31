# syntax=docker/dockerfile:1

FROM golang:1.27.3-bookworm AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=0.1.0
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/issue-factory ./cmd/issue-factory

FROM debian:bookworm-slim
LABEL org.opencontainers.image.licenses="AGPL-3.0-only"
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates \
      git \
      curl \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --create-home --home-dir /home/issuefactory --uid 10001 issuefactory

WORKDIR /app
COPY --from=builder /out/issue-factory /usr/local/bin/issue-factory

RUN mkdir -p /data /workdirs && chown -R issuefactory:issuefactory /data /workdirs /app
USER issuefactory

EXPOSE 8080 9090
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8080/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/issue-factory"]
CMD ["serve", "--config", "/etc/issue-factory/issue-factory.yaml"]
