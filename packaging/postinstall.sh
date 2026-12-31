#!/bin/sh
set -e

if [ -d /etc/issue-factory ]; then
  chown root:issue-factory /etc/issue-factory || true
  chmod 0750 /etc/issue-factory || true
  for f in /etc/issue-factory/issue-factory.yaml /etc/issue-factory/issue-factory.env; do
    if [ -f "$f" ]; then
      chown root:issue-factory "$f" || true
      chmod 0640 "$f" || true
    fi
  done
fi
if [ -d /var/lib/issue-factory ]; then
  chown -R issue-factory:issue-factory /var/lib/issue-factory || true
fi
if command -v systemctl >/dev/null 2>&1; then
  systemctl daemon-reload >/dev/null 2>&1 || true
fi
# The service is installed but not enabled or started.
exit 0
