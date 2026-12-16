#!/usr/bin/env bash
# Run the e2e suite end to end: provision the compose stack, build and start
# the service, run the requested tiers, and tear everything down.
#
# Usage: hack/e2e-run.sh [tier1|tier2|tier3|all]   (default: all)
#
# The tiers share one stack and clean it between packages, so they always run
# one at a time (-p 1).
#
# KEEP_E2E_STACK=1 leaves Postgres, Redis, and the service running after the
# run — useful when iterating on a failing test.
set -euo pipefail

tier="${1:-all}"
case "$tier" in
    all) pkgs=(./e2e-tests/tier1/ ./e2e-tests/tier2/ ./e2e-tests/tier3/) ;;
    tier1 | tier2 | tier3) pkgs=("./e2e-tests/${tier}/") ;;
    *)
        echo "unknown tier: $tier (expected tier1|tier2|tier3|all)" >&2
        exit 2
        ;;
esac

repo_root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

export METERING_SERVICE_URL="${METERING_SERVICE_URL:-http://localhost:8080}"

work_dir="$(mktemp -d "${TMPDIR:-/tmp}/metering-e2e.XXXXXX")"
service_pid=""

cleanup() {
    local status=$?
    if [[ -n "$service_pid" ]] && kill -0 "$service_pid" 2>/dev/null; then
        kill "$service_pid" 2>/dev/null || true
        wait "$service_pid" 2>/dev/null || true
    fi
    if [[ "$status" -ne 0 && -f "$work_dir/service.log" ]]; then
        echo "--- service log (last 40 lines) ---" >&2
        tail -n 40 "$work_dir/service.log" >&2 || true
    fi
    if [[ "${KEEP_E2E_STACK:-0}" != "1" ]]; then
        docker compose -f deploy/compose.yaml down -v >/dev/null 2>&1 || true
    fi
    rm -rf "$work_dir"
    exit "$status"
}
trap cleanup EXIT

mkdir -p .local
[[ -f .local/config.yaml ]] || cp deploy/local-config.yaml.example .local/config.yaml

echo "starting the e2e stack..."
docker compose -f deploy/compose.yaml up -d --wait

echo "building the service..."
go build -o "$work_dir/metering-service" ./cmd/metering-service

echo "starting the service on $METERING_SERVICE_URL"
"$work_dir/metering-service" --config-dir .local --debug >"$work_dir/service.log" 2>&1 &
service_pid=$!

for _ in $(seq 1 60); do
    curl -sf "${METERING_SERVICE_URL}/health" >/dev/null && break
    if ! kill -0 "$service_pid" 2>/dev/null; then
        echo "service exited during startup" >&2
        exit 1
    fi
    sleep 1
done
if ! curl -sf "${METERING_SERVICE_URL}/health" >/dev/null; then
    echo "service did not become healthy within 60s" >&2
    exit 1
fi

echo "running e2e: $tier"
go test -p 1 -count=1 -v "${pkgs[@]}"
