#!/usr/bin/env bash
# support-access-smoke.sh — Re-runnable live check of admin support access
# against the local Tilt deployment (leaflab-ui + leaflab-api with
# GRPC_AUTH_MODE=none and a declared LEAFLAB_DEV_WEB_CLIENT_ID).
#
# Usage:
#   ./leaflab/scripts/support-access-smoke.sh
#
# Environment:
#   LEAFLAB_UI_URL       UI base URL (default: http://localhost:8080)
#   LEAFLAB_NAMESPACE    Tilt namespace (default: leaflab-local-dev)
#   LEAFLAB_PG_POD       Postgres pod (default: postgres-dev-0)
#   ADMIN_SUB            admin oidc_sub (default: dev-user)
#   ADMIN_COOKIE         UI dev-user selector for the admin (derived from ADMIN_SUB)
#   TARGET_SUB           target oidc_sub (default: ADMIN_SUB, whose emulator
#                        boards exist on a fresh Tilt deploy)
#   TARGET_COOKIE        UI dev-user selector for the owner (derived from TARGET_SUB)
#   BOARD_ID             board id to open in the support view (default: first
#                        board owned by TARGET_SUB)
#   UNENTITLED_SUB       non-admin dev user (default: dev-friend)
#   UNENTITLED_COOKIE    UI dev-user selector for that user
#
# See leaflab/SUPPORT-ACCESS.md for the manual walkthrough.

set -euo pipefail

UI_URL="${LEAFLAB_UI_URL:-http://localhost:8080}"
NAMESPACE="${LEAFLAB_NAMESPACE:-leaflab-local-dev}"
PG_POD="${LEAFLAB_PG_POD:-postgres-dev-0}"
ADMIN_SUB="${ADMIN_SUB:-dev-user}"
TARGET_SUB="${TARGET_SUB:-$ADMIN_SUB}"
UNENTITLED_SUB="${UNENTITLED_SUB:-dev-friend}"
REASON="${SUPPORT_REASON:-local Tilt smoke check}"

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "$WORK_DIR"' EXIT

usage_selector() {
    case "$1" in
        dev-friend) echo friend ;;
        *) echo "$1" ;;
    esac
}
ADMIN_COOKIE="${ADMIN_COOKIE:-$(usage_selector "$ADMIN_SUB")}"
TARGET_COOKIE="${TARGET_COOKIE:-$(usage_selector "$TARGET_SUB")}"
UNENTITLED_COOKIE="${UNENTITLED_COOKIE:-$(usage_selector "$UNENTITLED_SUB")}"

pass() { echo "ok: $*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }

db_query() {
    kubectl exec -n "$NAMESPACE" "$PG_POD" -- \
        psql -U postgres -d leaflab -tAc "$1" | tr -d '[:space:]'
}

# get <cookie-selector> <path> <out-file> -> HTTP status code
get() {
    curl -sS -o "$3" -w '%{http_code}' -H "Cookie: htmxauth_dev_user=$1" "$UI_URL$2"
}

# post <cookie-selector> <path> <expected-status> [curl form args...]
post() {
    local selector="$1" path="$2" want="$3"
    shift 3
    local code
    code="$(curl -sS -o "$WORK_DIR/post.out" -w '%{http_code}' -X POST \
        -H "Cookie: htmxauth_dev_user=$selector" "$@" "$UI_URL$path")"
    [[ "$code" == "$want" ]] || fail "POST $path returned $code, want $want: $(head -c 200 "$WORK_DIR/post.out")"
}

body_has() {
    local file="$1" needle="$2" why="$3"
    grep -qF -- "$needle" "$file" || fail "$why (missing '$needle' in $file)"
}

echo "Support access smoke check against $UI_URL"

# 1. Confirm the admin role and target user exist in the local database.
db_query "INSERT INTO leaflab_user_role (leaflab_user_id, role)
SELECT leaflab_user_id, 'admin' FROM leaflab_user WHERE oidc_sub = '$ADMIN_SUB'
ON CONFLICT DO NOTHING" >/dev/null
TARGET_ID="$(db_query "SELECT leaflab_user_id FROM leaflab_user WHERE oidc_sub = '$TARGET_SUB'")"
[[ -n "$TARGET_ID" ]] || fail "no leaflab_user row for $TARGET_SUB (wait for leaflab-dev-user)"
TARGET_USERNAME="$(db_query "SELECT preferred_username FROM leaflab_user WHERE leaflab_user_id = $TARGET_ID")"
pass "admin $ADMIN_SUB has the admin role; target $TARGET_SUB is user $TARGET_ID"

# 2. GET /admin/support renders for the dev admin; clear any stale active access.
code="$(get "$ADMIN_COOKIE" "/admin/support" "$WORK_DIR/admin.html")"
[[ "$code" == "200" ]] || fail "GET /admin/support as admin returned $code"
body_has "$WORK_DIR/admin.html" "Support Access" "admin support page did not render"
if STALE_ID="$(grep -oE '/admin/support/[0-9]+/end' "$WORK_DIR/admin.html" | head -n1 | grep -oE '[0-9]+')"; then
    post "$ADMIN_COOKIE" "/admin/support/$STALE_ID/end" 303
    pass "ended leftover support access $STALE_ID"
fi
pass "GET /admin/support renders for $ADMIN_SUB"

# 3. Load the target owner's trail notice before opening and before clearing.
code="$(get "$TARGET_COOKIE" "/boards" "$WORK_DIR/owner-before.html")"
[[ "$code" == "200" ]] || fail "GET /boards as owner returned $code"
grep -qF -- "/support-trail" "$WORK_DIR/owner-before.html" || pass "no previous support notice yet"

# 4. Start a support access through the UI.
code="$(get "$ADMIN_COOKIE" "/admin/support?q=$TARGET_USERNAME" "$WORK_DIR/search.html")"
[[ "$code" == "200" ]] || fail "GET /admin/support?q=$TARGET_USERNAME returned $code"
body_has "$WORK_DIR/search.html" "name=\"target_user_id\"" "user search found no target row"
post "$ADMIN_COOKIE" "/admin/support" 303 \
    --data-urlencode "target_user_id=$TARGET_ID" \
    --data-urlencode "reason=$REASON" \
    --data "confirm=1"
code="$(get "$ADMIN_COOKIE" "/admin/support" "$WORK_DIR/active.html")"
[[ "$code" == "200" ]] || fail "GET /admin/support after start returned $code"
body_has "$WORK_DIR/active.html" "Active support access" "started access is not shown on the admin page"
ACCESS_ID="$(grep -oE '/admin/support/[0-9]+/end' "$WORK_DIR/active.html" | head -n1 | grep -oE '[0-9]+')"
[[ -n "$ACCESS_ID" ]] || fail "could not read the new support access id"
pass "started and found active support access $ACCESS_ID"

# 5. Support-view pages render read-only with the banner.
code="$(get "$ADMIN_COOKIE" "/support/$ACCESS_ID/boards" "$WORK_DIR/boards.html")"
[[ "$code" == "200" ]] || fail "GET /support/$ACCESS_ID/boards returned $code"
body_has "$WORK_DIR/boards.html" "Support view:" "support boards page lacks the support banner"
body_has "$WORK_DIR/boards.html" "View-only" "support boards page does not say view-only"
pass "GET /support/$ACCESS_ID/boards renders view-only"

if [[ -z "${BOARD_ID:-}" ]]; then
    BOARD_ID="$(db_query "SELECT b.board_id FROM board b
        JOIN board_owner_history h ON h.board_id = b.board_id AND h.valid_to IS NULL
        WHERE h.leaflab_user_id = $TARGET_ID ORDER BY b.board_id LIMIT 1")"
fi
if [[ -n "${BOARD_ID:-}" ]]; then
    code="$(get "$ADMIN_COOKIE" "/support/$ACCESS_ID/boards/$BOARD_ID" "$WORK_DIR/board.html")"
    [[ "$code" == "200" ]] || fail "GET /support/$ACCESS_ID/boards/$BOARD_ID returned $code"
    body_has "$WORK_DIR/board.html" "Support view:" "support board detail lacks the support banner"
    pass "GET /support/$ACCESS_ID/boards/$BOARD_ID renders view-only"
else
    pass "no board owned by $TARGET_SUB; set TARGET_SUB=dev-user or BOARD_ID=<id> to cover board detail"
fi

# 6. The owner sees the new-visit notice, then their own trail; opening clears it.
code="$(get "$TARGET_COOKIE" "/boards" "$WORK_DIR/owner-notice.html")"
[[ "$code" == "200" ]] || fail "GET /boards as owner returned $code"
body_has "$WORK_DIR/owner-notice.html" "An admin looked at your content" "owner notice did not render"
code="$(get "$TARGET_COOKIE" "/support-trail" "$WORK_DIR/trail.html")"
[[ "$code" == "200" ]] || fail "GET /support-trail as owner returned $code"
body_has "$WORK_DIR/trail.html" "$REASON" "owner trail does not show the support reason"
body_has "$WORK_DIR/trail.html" "Support trail" "owner trail page did not render"
code="$(get "$TARGET_COOKIE" "/boards" "$WORK_DIR/owner-after.html")"
[[ "$code" == "200" ]] || fail "GET /boards after opening trail returned $code"
if grep -qF -- "An admin looked at your content" "$WORK_DIR/owner-after.html"; then
    fail "owner notice still shows after opening /support-trail"
fi
pass "owner notice renders and /support-trail lists the access and clears the notice"

# 7. End the support access; its view answers not-found.
post "$ADMIN_COOKIE" "/admin/support/$ACCESS_ID/end" 303
code="$(get "$ADMIN_COOKIE" "/support/$ACCESS_ID/boards" "$WORK_DIR/ended.html")"
[[ "$code" == "404" ]] || fail "GET ended support view returned $code, want 404"
pass "ended support access $ACCESS_ID and its view now answers 404"

# 8. An unentitled dev user is still refused the admin support page.
code="$(get "$UNENTITLED_COOKIE" "/admin/support" "$WORK_DIR/unentitled.html")"
[[ "$code" == "404" ]] || fail "GET /admin/support as $UNENTITLED_SUB returned $code, want 404"
pass "$UNENTITLED_SUB without the admin role is refused"

echo "support-access smoke check passed"
