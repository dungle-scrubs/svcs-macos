#!/usr/bin/env bash
# svcs wrapper for service "secret-svc"
# DO NOT EDIT — regenerated on every `svcs apply`.
set -euo pipefail

# Secrets: op:// references exported as literals; `op run` below
# resolves them into the child environment, never into this file.
export SOME_TOKEN='op://Services/some-tool/token'

if command -v opchain >/dev/null 2>&1; then
  exec opchain primary --read op run -- '/opt/homebrew/bin/some-tool' 'start'
else
  exec op run -- '/opt/homebrew/bin/some-tool' 'start'
fi
