#!/bin/sh
set -e

if ! getent group issue-factory >/dev/null 2>&1; then
  groupadd --system issue-factory
fi
if ! getent passwd issue-factory >/dev/null 2>&1; then
  useradd --system --gid issue-factory --home-dir /var/lib/issue-factory --no-create-home --shell /usr/sbin/nologin issue-factory
fi
