#!/bin/bash
set -euo pipefail

rloc() {
  local path="$1"
  if [ -n "${RUNFILES_DIR:-}" ] && [ -e "$RUNFILES_DIR/$path" ]; then
    printf '%s\n' "$RUNFILES_DIR/$path"
    return
  fi
  if [ -n "${RUNFILES_MANIFEST_FILE:-}" ]; then
    local found
    found="$(awk -v p="$path" 'index($0, p " ") == 1 { print substr($0, length(p) + 2); exit }' "$RUNFILES_MANIFEST_FILE")"
    if [ -n "$found" ]; then
      printf '%s\n' "$found"
      return
    fi
  fi
  if [ -e "${TEST_SRCDIR:-}/$path" ]; then
    printf '%s\n' "${TEST_SRCDIR:-}/$path"
    return
  fi
  echo "ERROR: runfile not found: $path" >&2
  exit 1
}

if [ -n "${TEST_SHARD_STATUS_FILE:-}" ]; then
  touch "$TEST_SHARD_STATUS_FILE"
fi

NODE="$(rloc "$1")"
OPENSCAD_JS="$(rloc "$2")"
TEST_MJS="$(rloc "$3")"
SCRIPTS_DIR="$(dirname "$TEST_MJS")/scripts"
WORK="${TEST_TMPDIR:-$(mktemp -d)}/param_render"
mkdir -p "$WORK"
trap 'rm -rf "$WORK"' EXIT

NODE="$NODE" OPENSCAD_JS="$OPENSCAD_JS" SCRIPTS_DIR="$SCRIPTS_DIR" WORK_DIR="$WORK" "$NODE" "$TEST_MJS"
