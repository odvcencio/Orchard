#!/usr/bin/env bash
set -euo pipefail

# Orchard single-binary deployment script (GoSX UI + API + Graft/Git + MCP)
# Usage:
#   ./scripts/deploy.sh          # build, push, and roll out orchard-api
#   ./scripts/deploy.sh deploy   # build, push, and roll out orchard-api
#   ./scripts/deploy.sh status   # show current cluster & database state

NAMESPACE="${ORCHARD_NAMESPACE:-orchard}"
REGISTRY="${ORCHARD_REGISTRY:?set ORCHARD_REGISTRY (e.g. ORCHARD_REGISTRY=ghcr.io/your-org/orchard)}"
API_IMAGE="${REGISTRY}/api:latest"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT_DIR="$(dirname "$SCRIPT_DIR")"

red()    { printf "\033[0;31m%s\033[0m\n" "$*"; }
green()  { printf "\033[0;32m%s\033[0m\n" "$*"; }
bold()   { printf "\033[1m%s\033[0m\n" "$*"; }

preflight() {
    local fail=0
    for cmd in docker kubectl; do
        if ! command -v "$cmd" &>/dev/null; then
            red "missing: $cmd"
            fail=1
        fi
    done

    local driver
    driver=$(kubectl get deployment orchard-api -n "$NAMESPACE" \
        -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="ORCHARD_DB_DRIVER")].value}' 2>/dev/null || true)
    if [[ "$driver" != "postgres" ]]; then
        red "ABORT: ORCHARD_DB_DRIVER is '${driver:-unset}', expected 'postgres'"
        exit 1
    fi

    if ! kubectl exec statefulset/orchard-postgres -n "$NAMESPACE" -- pg_isready -U orchard &>/dev/null; then
        red "ABORT: PostgreSQL is not reachable"
        exit 1
    fi

    if [[ $fail -ne 0 ]]; then exit 1; fi
    green "pre-flight OK (postgres confirmed)"
}

build_and_push() {
    local sha
    sha=$(git -C "$ROOT_DIR" rev-parse --short HEAD 2>/dev/null || echo "dev")
    bold "building single-binary Orchard image (${sha})..."
    docker build -t "$API_IMAGE" -t "${REGISTRY}/api:${sha}" "$ROOT_DIR"
    bold "pushing ${API_IMAGE} and ${REGISTRY}/api:${sha}..."
    docker push "$API_IMAGE"
    docker push "${REGISTRY}/api:${sha}"
}

rollout() {
    bold "rolling out deployment/orchard-api..."
    kubectl rollout restart deployment/orchard-api -n "$NAMESPACE"
    kubectl rollout status deployment/orchard-api -n "$NAMESPACE" --timeout=120s

    local ready
    ready=$(kubectl get deployment orchard-api -n "$NAMESPACE" -o jsonpath='{.status.readyReplicas}' 2>/dev/null || echo "0")
    if [[ "$ready" == "1" ]]; then
        green "Orchard deployed and healthy"
    else
        red "Orchard rollout may have issues — check: kubectl logs deployment/orchard-api -n $NAMESPACE"
        exit 1
    fi
}

show_status() {
    bold "=== Orchard Status ==="
    local driver
    driver=$(kubectl get deployment orchard-api -n "$NAMESPACE" \
        -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="ORCHARD_DB_DRIVER")].value}' 2>/dev/null || echo "unset")
    [[ "$driver" == "postgres" ]] && green "DB driver: postgres" || red "DB driver: $driver"
    kubectl exec statefulset/orchard-postgres -n "$NAMESPACE" -- pg_isready -U orchard &>/dev/null \
        && green "PostgreSQL: healthy" || red "PostgreSQL: unreachable"
    echo ""
    bold "Pods:"
    kubectl get pods -n "$NAMESPACE" --no-headers | grep -v backup | sed 's/^/  /'
    echo ""
    bold "Ingress:"
    kubectl get ingress -n "$NAMESPACE"
}

case "${1:-deploy}" in
    deploy|api|all)
        preflight
        build_and_push
        rollout
        ;;
    status)
        show_status
        ;;
    *)
        echo "Usage: $0 {deploy|status}"
        exit 1
        ;;
esac
