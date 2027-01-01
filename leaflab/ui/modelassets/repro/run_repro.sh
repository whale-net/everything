#!/usr/bin/env bash
# Runs one headless-Chrome repro scenario for the model viewer. Arguments 1-7
# are rlocation paths set by the sh_binary args; argument 8 is the scenario.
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

MODEL_VIEWER_REPRO_HARNESS="$(rlocation "$1")"
MODEL_VIEWER_JS="$(rlocation "$2")"
THREE_MODULE_JS="$(rlocation "$3")"
THREE_CORE_JS="$(rlocation "$4")"
STL_LOADER_JS="$(rlocation "$5")"
ORBIT_CONTROLS_JS="$(rlocation "$6")"
DAISYUI_CSS="$(rlocation "$7")"
export MODEL_VIEWER_REPRO_HARNESS
export MODEL_VIEWER_JS
export THREE_MODULE_JS
export THREE_CORE_JS
export STL_LOADER_JS
export ORBIT_CONTROLS_JS
export DAISYUI_CSS
scenario="${8:-}"

if [[ -z "$scenario" ]]; then
  echo "usage: bazel run //leaflab/ui/modelassets/repro:repro -- <normal|no-webgl|module-load-fail|stale-version|switch-while-loading|phone-width>" >&2
  exit 2
fi
if ! command -v node >/dev/null 2>&1; then
  echo "node (v22 or newer) is required" >&2
  exit 2
fi

exec node "$MODEL_VIEWER_REPRO_HARNESS" "$scenario"
