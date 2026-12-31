#!/bin/sh
set -e

# Stop the service on uninstall. Package upgrades pass "upgrade" (deb) or "1" (rpm).
case "$1" in
  remove|0)
    if command -v systemctl >/dev/null 2>&1; then
      systemctl stop issue-factory.service >/dev/null 2>&1 || true
      systemctl disable issue-factory.service >/dev/null 2>&1 || true
    fi
    ;;
esac
exit 0
