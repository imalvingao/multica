#!/usr/bin/env bash
# Runs the Collab v1 frontend integration test against a real Go backend and
# PostgreSQL database in disposable Docker containers.
#
# Usage:
#   bash scripts/collab-e2e/run.sh
#
# Environment overrides:
#   COLLAB_E2E_SERVER_REF   Git commit/ref with server/internal/collabv1
#                           (default: the T-08a server commit 99f93c6e...)
#   COLLAB_E2E_PORT         Host port for the harness (default: free port)
#   COLLAB_E2E_DB_PORT      Host port for PostgreSQL (default: free port)
#   COLLAB_E2E_DB_IMAGE     PostgreSQL image (default: postgres:16-alpine)
#   COLLAB_E2E_GO_IMAGE     Go image (default: golang:1.27.4-alpine)
#   COLLAB_E2E_KEEP=1       Leave containers/worktree for inspection
#
# The script creates a temporary git worktree at COLLAB_E2E_SERVER_REF, copies
# scripts/collab-e2e/harness/main.go into its server module, builds it, starts
# a disposable PostgreSQL container, starts the harness (which runs migrations
# and seeds the confirmed baseline), runs the vitest integration test with
# COLLAB_E2E_URL, prints the sanitized DB snapshot summary, and cleans up.
set -euo pipefail

REPO_ROOT="$(git rev-parse --show-toplevel)"
cd "$REPO_ROOT"

SERVER_REF="${COLLAB_E2E_SERVER_REF:-99f93c6e87b52b3d6e008f475f8a96006bd8a972}"
DB_IMAGE="${COLLAB_E2E_DB_IMAGE:-postgres:16-alpine}"
GO_IMAGE="${COLLAB_E2E_GO_IMAGE:-golang:1.27.4-alpine}"
DB_PORT="${COLLAB_E2E_DB_PORT:-}"
HARNESS_PORT="${COLLAB_E2E_PORT:-}"

free_port() {
  node -e 'const net=require("net");const s=net.createServer();s.listen(0,"127.0.0.1",()=>{const {port}=s.address();s.close(()=>console.log(port));});'
}

if [ -z "$DB_PORT" ]; then DB_PORT="$(free_port)"; fi
if [ -z "$HARNESS_PORT" ]; then HARNESS_PORT="$(free_port)"; fi

SUFFIX="$$-${RANDOM}"
DB_NAME="collab-e2e-db-${SUFFIX}"
HARNESS_NAME="collab-e2e-harness-${SUFFIX}"
NETWORK="collab-e2e-net-${SUFFIX}"
TMP="${REPO_ROOT}/.collab-e2e-${SUFFIX}"
WORKTREE="${TMP}/server-src"
OUT_DIR="${TMP}/out"
GOCACHE_DIR="${TMP}/gocache"
SNAPSHOT_FILE="${TMP}/snapshot.json"

cleanup() {
  local status=$?
  set +e
  if [ "${COLLAB_E2E_KEEP:-0}" = "1" ]; then
    echo "COLLAB_E2E_KEEP=1: leaving ${TMP}, ${HARNESS_NAME}, ${DB_NAME}, ${NETWORK}" >&2
    return "$status"
  fi
  if [ -n "${HARNESS_NAME:-}" ]; then docker rm -f "$HARNESS_NAME" >/dev/null 2>&1; fi
  if [ -n "${DB_NAME:-}" ]; then docker rm -f "$DB_NAME" >/dev/null 2>&1; fi
  if [ -n "${NETWORK:-}" ]; then docker network rm "$NETWORK" >/dev/null 2>&1; fi
  if [ -d "${WORKTREE:-}" ]; then git worktree remove --force "$WORKTREE" >/dev/null 2>&1; fi
  if [ -d "${TMP:-}" ]; then rm -rf "$TMP"; fi
  exit "$status"
}
trap cleanup EXIT

mkdir -p "$OUT_DIR" "$GOCACHE_DIR"
git worktree add --detach "$WORKTREE" "$SERVER_REF" >/dev/null
mkdir -p "$WORKTREE/server/cmd/collab-e2e"
cp "$REPO_ROOT/scripts/collab-e2e/harness/main.go" "$WORKTREE/server/cmd/collab-e2e/main.go"

if [ ! -d "${HOME}/go/pkg/mod" ]; then
  echo "warning: ${HOME}/go/pkg/mod not found; the Go container will need network access to fetch modules" >&2
fi
GO_MOD_ARGS=()
if [ -d "${HOME}/go/pkg/mod" ]; then
  GO_MOD_ARGS+=(-v "${HOME}/go/pkg/mod:/go/pkg/mod" -e GOMODCACHE=/go/pkg/mod)
fi

echo "==> Building collabv1 harness at ${SERVER_REF}"
docker run --rm \
  -v "${WORKTREE}/server:/src:ro" \
  -v "${OUT_DIR}:/out" \
  -v "${GOCACHE_DIR}:/root/.cache/go-build" \
  "${GO_MOD_ARGS[@]}" \
  -w /src \
  -e CGO_ENABLED=0 \
  "$GO_IMAGE" \
  go build -o /out/collab-e2e-harness ./cmd/collab-e2e

echo "==> Starting disposable PostgreSQL 16 (${DB_NAME} on 127.0.0.1:${DB_PORT})"
docker network create "$NETWORK" >/dev/null
docker run -d --name "$DB_NAME" --network "$NETWORK" \
  -e POSTGRES_USER=multica \
  -e POSTGRES_PASSWORD=multica \
  -e POSTGRES_DB=collab_e2e_test \
  -p "127.0.0.1:${DB_PORT}:5432" \
  "$DB_IMAGE" >/dev/null

DB_READY=0
for _ in $(seq 1 60); do
  if docker exec "$DB_NAME" pg_isready -U multica -d collab_e2e_test >/dev/null 2>&1; then
    DB_READY=1
    break
  fi
  sleep 0.5
done
if [ "$DB_READY" != "1" ]; then
  echo "PostgreSQL did not become ready" >&2
  docker logs "$DB_NAME" >&2 || true
  exit 1
fi

echo "==> Starting harness on 127.0.0.1:${HARNESS_PORT}"
docker run -d --name "$HARNESS_NAME" --network "$NETWORK" \
  -e "DATABASE_URL=postgres://multica:multica@${DB_NAME}:5432/collab_e2e_test?sslmode=disable" \
  -e ADDR=:8080 \
  -p "127.0.0.1:${HARNESS_PORT}:8080" \
  -v "${OUT_DIR}/collab-e2e-harness:/app/harness:ro" \
  "$GO_IMAGE" /app/harness >/dev/null

HARNESS_READY=0
for _ in $(seq 1 60); do
  if curl -fsS "http://127.0.0.1:${HARNESS_PORT}/healthz" >/dev/null 2>&1; then
    HARNESS_READY=1
    break
  fi
  sleep 0.5
done
if [ "$HARNESS_READY" != "1" ]; then
  echo "Harness did not become ready" >&2
  docker logs "$HARNESS_NAME" >&2 || true
  exit 1
fi

echo "==> Running frontend integration test (C01/C02 + T-08b regression)"
COLLAB_E2E_URL="http://127.0.0.1:${HARNESS_PORT}" \
  pnpm --filter @multica/views exec vitest run collab/collab.integration.test.tsx

echo "==> Sanitized DB snapshot summary"
curl -fsS "http://127.0.0.1:${HARNESS_PORT}/__test/snapshot" > "$SNAPSHOT_FILE"
node - "$SNAPSHOT_FILE" <<'NODE'
const fs = require("node:fs");
const snapshot = JSON.parse(fs.readFileSync(process.argv[2], "utf8"));
const summary = {
  counts: {
    epics: snapshot.epics.length,
    solutions: snapshot.solutions.length,
    stories: snapshot.stories.length,
    attachments: snapshot.attachments,
  },
  epics: snapshot.epics,
  solutions: snapshot.solutions,
  stories: snapshot.stories,
};
console.log(JSON.stringify(summary, null, 2));
NODE

echo "==> Done"
