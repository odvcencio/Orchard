#!/bin/bash
set -e

ORCHARD_URL="https://orchard.m31labs.dev"
BOLD='\033[1m'
DIM='\033[2m'
GREEN='\033[32m'
CYAN='\033[36m'
RED='\033[31m'
RESET='\033[0m'

timer_start() { START_NS=$(date +%s%N 2>/dev/null || echo 0); }
timer_end() {
    END_NS=$(date +%s%N 2>/dev/null || echo 0)
    ELAPSED_MS=$(( (END_NS - START_NS) / 1000000 ))
    if [ "$ELAPSED_MS" -ge 1000 ]; then
        printf "%d.%03ds" "$((ELAPSED_MS / 1000))" "$((ELAPSED_MS % 1000))"
    else
        printf "%dms" "$ELAPSED_MS"
    fi
}

section() { printf "\n${BOLD}${CYAN}── %s ──${RESET}\n" "$1"; }
info() { printf "${DIM}  %s${RESET}\n" "$1"; }
ok() { printf "${GREEN}  ✓ %s${RESET}\n" "$1"; }
fail() { printf "${RED}  ✗ %s${RESET}\n" "$1"; exit 1; }

# ── Prepare workspace ────────────────────────────────────
section "Prepare: copy source to workspace"

WORKSPACE="/workspace/gotreesitter"
rm -rf "$WORKSPACE"
mkdir -p "$WORKSPACE"

timer_start
cd /src/gotreesitter
for item in *; do
    case "$item" in
        harness_out|parity_out|.worktrees) continue ;;
        *) cp -a "$item" "$WORKSPACE/" ;;
    esac
done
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

timer_start
graft init 2>&1
INIT_TIME=$(timer_end)
ok "graft init ($INIT_TIME)"

# ── Phase 2: graft add . ────────────────────────────────
section "Phase 2: graft add . (with entities)"
info "Adding $FILE_COUNT files with entity extraction..."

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
graft commit -m "initial import of gotreesitter" --author "odvcencio <odvcencio@users.noreply.orchard>" --no-sign 2>&1
COMMIT_TIME=$(timer_end)
ok "graft commit ($COMMIT_TIME)"

# ── Phase 4: graft push to prod ─────────────────────────
section "Phase 4: graft push (prod: $ORCHARD_URL)"

REMOTE_URL="${ORCHARD_URL}/graft/odvcencio/gotreesitter"
graft remote add origin "$REMOTE_URL" 2>&1 || true
info "Remote: $REMOTE_URL"

# Use token from mounted graftconfig
export GRAFT_TOKEN="$(cat /root/.graftconfig 2>/dev/null | grep -o '"token":"[^"]*"' | head -1 | cut -d'"' -f4)"
if [ -z "$GRAFT_TOKEN" ]; then
    info "No token found, push may fail auth"
fi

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
printf "  %-20s %s\n" "Init:" "$INIT_TIME"
printf "  %-20s %s\n" "Add:" "$ADD_TIME"
printf "  %-20s %s\n" "Commit:" "$COMMIT_TIME"
printf "  %-20s %s\n" "Push:" "$PUSH_TIME"
echo ""
ok "All phases complete — gotreesitter pushed to prod"
