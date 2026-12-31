#!/usr/bin/env bash
# Fail if any tracked or untracked (non-ignored) Go file needs formatting.
set -euo pipefail

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

git ls-files -z --cached --others --exclude-standard -- '*.go' |
  while IFS= read -r -d '' file; do
    if [ -f "$file" ]; then
      printf '%s\0' "$file"
    fi
  done > "$tmp/files"

if [ -s "$tmp/files" ]; then
  if ! xargs -0 -n 100 gofmt -l < "$tmp/files" > "$tmp/unformatted"; then
    echo "gofmt failed" >&2
    exit 1
  fi
fi

if [ -s "$tmp/unformatted" ]; then
  echo "The following Go files need formatting (run gofmt -w on them):" >&2
  cat "$tmp/unformatted" >&2
  exit 1
fi
