#!/bin/bash
set -e

# ── Helpers ──────────────────────────────────────────────
ORCHARD_URL="http://orchard:3000"
BOLD='\033[1m'
DIM='\033[2m'
GREEN='\033[32m'
YELLOW='\033[33m'
CYAN='\033[36m'
RED='\033[31m'
RESET='\033[0m'

timer_start() { START_NS=$(date +%s%N 2>/dev/null || echo 0); }
timer_end() {
    END_NS=$(date +%s%N 2>/dev/null || echo 0)
    if [ "$START_NS" = "0" ] || [ "$END_NS" = "0" ]; then
        echo "?"
        return
    fi
    ELAPSED_MS=$(( (END_NS - START_NS) / 1000000 ))
    if [ "$ELAPSED_MS" -ge 1000 ]; then
        SECS=$((ELAPSED_MS / 1000))
        FRAC=$((ELAPSED_MS % 1000))
        printf "%d.%03ds" "$SECS" "$FRAC"
    else
        printf "%dms" "$ELAPSED_MS"
    fi
}

section() { printf "\n${BOLD}${CYAN}── %s ──${RESET}\n" "$1"; }
info() { printf "${DIM}  %s${RESET}\n" "$1"; }
ok() { printf "${GREEN}  ✓ %s${RESET}\n" "$1"; }
fail() { printf "${RED}  ✗ %s${RESET}\n" "$1"; exit 1; }

# Raw HTTP POST via bash /dev/tcp
http_post() {
    local host="orchard"
    local port="3000"
    local path="$1"
    local body="$2"
    local auth_header="$3"
    local content_length=${#body}

    exec 3<>/dev/tcp/$host/$port
    printf "POST %s HTTP/1.1\r\nHost: %s:%s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n" \
        "$path" "$host" "$port" "$content_length" >&3
    if [ -n "$auth_header" ]; then
        printf "Authorization: Bearer %s\r\n" "$auth_header" >&3
    fi
    printf "Connection: close\r\n\r\n%s" "$body" >&3

    local response=""
    while IFS= read -r -t 5 line; do
        response+="$line"
    done <&3
    exec 3>&-
    echo "$response"
}

# Extract JSON field (simple grep-based)
json_field() {
    echo "$1" | grep -o "\"$2\":\"[^\"]*\"" | head -1 | cut -d'"' -f4
}

# ── Wait for orchard to be ready ─────────────────────────
section "Waiting for orchard server"
for i in $(seq 1 30); do
    if bash -c 'echo > /dev/tcp/orchard/3000' 2>/dev/null; then
        ok "Server reachable"
        break
    fi
    if [ "$i" = "30" ]; then
        fail "Server not reachable after 30 attempts"
    fi
    sleep 1
done

# ── Bootstrap user + repo ────────────────────────────────
section "Bootstrap: register user + create repo"

RESP=$(http_post "/api/v1/auth/register" '{"username":"testbot","email":"test@example.com"}')
TOKEN=$(json_field "$RESP" "token")

if [ -z "$TOKEN" ]; then
    info "Register response: $RESP"
    fail "Could not get auth token from register"
fi
ok "Registered + authenticated"

RESP=$(http_post "/api/v1/repos" '{"name":"gotreesitter","description":"test"}' "$TOKEN")
info "Create repo: $(json_field "$RESP" "name")"

RESP=$(http_post "/api/v1/user/agent-tokens" '{"name":"graft-push","agent_type":"custom","scopes":"*"}' "$TOKEN")
AGENT_TOKEN=$(json_field "$RESP" "token")
if [ -z "$AGENT_TOKEN" ]; then
    info "Using session token for push"
    AGENT_TOKEN="$TOKEN"
fi
ok "Push token ready"

# ── Prepare workspace ────────────────────────────────────
section "Prepare: copy source to workspace"

WORKSPACE="/workspace/gotreesitter"
rm -rf "$WORKSPACE"
mkdir -p "$WORKSPACE"

timer_start
cd /src/gotreesitter
# Copy only the top-level items that graft would actually add
for item in *; do
    case "$item" in
        harness_out|parity_out|.worktrees) continue ;;
        *) cp -a "$item" "$WORKSPACE/" ;;
    esac
done
# Copy dotfiles we need
for item in .graftignore .gitignore; do
    [ -f "$item" ] && cp -a "$item" "$WORKSPACE/"
done
COPY_TIME=$(timer_end)

FILE_COUNT=$(find "$WORKSPACE" -type f | wc -l)
WORKSPACE_SIZE=$(du -sh "$WORKSPACE" | cut -f1)
ok "Copied to workspace ($COPY_TIME)"
info "Files: $FILE_COUNT, Size: $WORKSPACE_SIZE"

# ── Phase 1: graft init ─────────────────────────────────
section "Phase 1: graft init"
cd "$WORKSPACE"

# No .git here, so plain init (no gitbridge)
timer_start
graft init 2>&1
INIT_TIME=$(timer_end)
ok "graft init ($INIT_TIME)"

# ── Phase 2: graft add . ────────────────────────────────
section "Phase 2: graft add ."
info "Adding $FILE_COUNT files..."

timer_start
graft add . 2>&1
ADD_TIME=$(timer_end)
ok "graft add . ($ADD_TIME)"

OBJECTS_COUNT=$(find .graft/objects -type f 2>/dev/null | wc -l)
OBJECTS_SIZE=$(du -sh .graft/objects/ 2>/dev/null | cut -f1)
INDEX_SIZE=$(ls -lh .graft/index 2>/dev/null | awk '{print $5}')
info "Objects: $OBJECTS_COUNT files ($OBJECTS_SIZE), Index: $INDEX_SIZE"

# ── Phase 3: graft commit ───────────────────────────────
section "Phase 3: graft commit"

timer_start
graft commit -m "initial import of gotreesitter" --author "testbot <test@example.com>" --no-sign 2>&1
COMMIT_TIME=$(timer_end)
ok "graft commit ($COMMIT_TIME)"

# ── Phase 4: graft push ─────────────────────────────────
section "Phase 4: graft push"

REMOTE_URL="${ORCHARD_URL}/graft/testbot/gotreesitter"
graft remote add origin "$REMOTE_URL" 2>&1 || true
info "Remote: $REMOTE_URL"

export GRAFT_TOKEN="$AGENT_TOKEN"

timer_start
graft push origin main 2>&1
PUSH_TIME=$(timer_end)
ok "graft push ($PUSH_TIME)"

# ── Summary ──────────────────────────────────────────────
section "Results"
echo ""
printf "  %-20s %s\n" "Files:" "$FILE_COUNT"
printf "  %-20s %s\n" "Workspace size:" "$WORKSPACE_SIZE"
printf "  %-20s %s\n" "Object count:" "$OBJECTS_COUNT"
printf "  %-20s %s\n" "Object store:" "$OBJECTS_SIZE"
printf "  %-20s %s\n" "Index file:" "$INDEX_SIZE"
echo ""
printf "  %-20s %s\n" "Copy:" "$COPY_TIME"
printf "  %-20s %s\n" "Init:" "$INIT_TIME"
printf "  %-20s %s\n" "Add:" "$ADD_TIME"
printf "  %-20s %s\n" "Commit:" "$COMMIT_TIME"
printf "  %-20s %s\n" "Push:" "$PUSH_TIME"
echo ""
ok "All phases complete"
