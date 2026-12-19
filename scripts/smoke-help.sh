#!/usr/bin/env bash
# Smoke test: verify `svcs --help` exits 0 and lists all 8 commands.
set -euo pipefail

BIN=${BIN:-./svcs}
EXPECTED=(apply diff status restart stop logs destroy doctor)

if [[ ! -x "$BIN" ]]; then
  echo "smoke: binary not found at $BIN — run 'make build' first" >&2
  exit 2
fi

OUTPUT=$("$BIN" --help)
EXIT=$?
if [[ $EXIT -ne 0 ]]; then
  echo "smoke: --help exited $EXIT" >&2
  exit 1
fi

MISSING=()
for cmd in "${EXPECTED[@]}"; do
  if ! grep -qE "^[[:space:]]+${cmd}[[:space:]]" <<<"$OUTPUT"; then
    MISSING+=("$cmd")
  fi
done

if (( ${#MISSING[@]} > 0 )); then
  echo "smoke: missing commands in --help: ${MISSING[*]}" >&2
  echo "--- output ---" >&2
  echo "$OUTPUT" >&2
  exit 1
fi

echo "smoke: --help OK (${#EXPECTED[@]}/${#EXPECTED[@]} commands present)"
