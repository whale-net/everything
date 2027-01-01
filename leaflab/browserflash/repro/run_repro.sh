#!/usr/bin/env bash
# Runs one headless-Chrome repro scenario against the real browserflash wasm and
# browser_flash.js, with a fake esptool. Arguments 1-4 are rlocation paths set by
# the sh_binary args; argument 5 is the scenario (see harness.mjs).
set -euo pipefail

if [[ -n "${RUNFILES_DIR:-}" ]]; then
  RF="$RUNFILES_DIR"
else
  RF="$0.runfiles"
fi
rlocation() {
  if [[ -e "$RF/$1" ]]; then
    echo "$RF/$1"
  else
    echo "$RF/_main/$1"
  fi
}

export BROWSERFLASH_WASM
export WASM_EXEC_JS
export ADAPTER_JS
BROWSERFLASH_WASM="$(rlocation "$1")"
WASM_EXEC_JS="$(rlocation "$2")"
ADAPTER_JS="$(rlocation "$3")"
harness="$(rlocation "$4")"
scenario="${5:-}"

if [[ -z "$scenario" ]]; then
  echo "usage: bazel run //leaflab/browserflash/repro:repro -- <stall-retry|reenrol-swap|normal|stall-then-flash|release-502|part-502|enrol-502|connect-network|connect-not-found|reenrol-erase-fail|settings-error|long-wifi-password|incompatible-release|reenrol-twice|verify-readback|reenrol-erase-throw>" >&2
  exit 2
fi
if ! command -v node >/dev/null 2>&1; then
  echo "node (v22 or newer, for the global WebSocket) is required" >&2
  exit 2
fi

exec node "$harness" "$scenario"
