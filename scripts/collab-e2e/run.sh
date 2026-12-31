#!/usr/bin/env bash
# Runs the Collab v1 frontend real-backend integration suites against a real
# Go backend and disposable PostgreSQL database in Docker containers.
#
# Usage:
#   bash scripts/collab-e2e/run.sh [vitest test file ...]
#
# Environment overrides:
#   COLLAB_E2E_SERVER_REF   Git commit/ref containing the collab v1 backend
#                           (default: current HEAD when it already includes the
#                           collab v1 dictionary/options backend, otherwise the
#                           backend delivery branch)
#   COLLAB_E2E_PORT         Host port for the harness (default: free port)
#   COLLAB_E2E_DB_PORT      Host port for PostgreSQL (default: free port)
#   COLLAB_E2E_DB_IMAGE     PostgreSQL image (default: postgres:16-alpine)
#   COLLAB_E2E_GO_IMAGE     Go image (default: golang:1.27.4-alpine)
#   COLLAB_E2E_TEST_FILES   Space-separated vitest paths relative to
#                           packages/views (default: collab/t08/collab.integration.test.tsx
#                           collab/collab-real-backend.integration.test.tsx)
#   COLLAB_E2E_KEEP=1       Leave containers/worktree for inspection
#
# The script creates a temporary git worktree at COLLAB_E2E_SERVER_REF, copies
# scripts/collab-e2e/harness into its server module, builds the harness, starts
# a disposable PostgreSQL container, starts the harness (which runs the collab
# migrations and seeds the synthetic fixture), runs the vitest suites with
# COLLAB_E2E_URL, prints the sanitized database snapshot summary, and cleans up
# containers, worktree and temporary files even on failure.
set -euo pipefail

REPO_ROOT="$(git rev-parse --show-toplevel)"
cd "$REPO_ROOT"

if [ -n "${COLLAB_E2E_SERVER_REF:-}" ]; then
  SERVER_REF="$COLLAB_E2E_SERVER_REF"
elif [ -f "$REPO_ROOT/server/internal/collab/trace/options.go" ]; then
  SERVER_REF="HEAD"
else
  SERVER_REF=""
  for candidate in \
    origin/agent/mini/a38b7c8b5e4d \
    agent/mini/a38b7c8b5e4d; do
    if git rev-parse --verify --quiet "${candidate}^{commit}" >/dev/null; then
      SERVER_REF="$candidate"
      break
    fi
  done
  if [ -z "$SERVER_REF" ] && git fetch --quiet origin refs/heads/agent/mini/a38b7c8b5e4d:refs/remotes/origin/agent/mini/a38b7c8b5e4d 2>/dev/null; then
    SERVER_REF="origin/agent/mini/a38b7c8b5e4d"
  fi
  if [ -z "$SERVER_REF" ]; then
    echo "error: this checkout does not include the collab v1 options backend and the backend delivery branch origin/agent/mini/a38b7c8b5e4d is not available." >&2
    echo "       Merge the backend branch into this tree, or set COLLAB_E2E_SERVER_REF to a ref that contains it." >&2
    exit 1
  fi
fi

if ! git cat-file -e "${SERVER_REF}:server/internal/collab/trace/options.go" 2>/dev/null; then
  echo "error: ${SERVER_REF} does not contain server/internal/collab/trace/options.go;" >&2
  echo "       point COLLAB_E2E_SERVER_REF at the backend delivery branch or a merged tree." >&2
  exit 1
fi

DB_IMAGE="${COLLAB_E2E_DB_IMAGE:-postgres:16-alpine}"
GO_IMAGE="${COLLAB_E2E_GO_IMAGE:-golang:1.27.4-alpine}"
DB_PORT="${COLLAB_E2E_DB_PORT:-}"
HARNESS_PORT="${COLLAB_E2E_PORT:-}"
TEST_FILES="${COLLAB_E2E_TEST_FILES:-collab/t08/collab.integration.test.tsx collab/collab-real-backend.integration.test.tsx}"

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
  git worktree prune >/dev/null 2>&1
  exit "$status"
}
trap cleanup EXIT

mkdir -p "$OUT_DIR" "$GOCACHE_DIR"
git worktree add --detach "$WORKTREE" "$SERVER_REF" >/dev/null
mkdir -p "$WORKTREE/server/cmd/collab-e2e"
cp "$REPO_ROOT/scripts/collab-e2e/harness/"*.go "$WORKTREE/server/cmd/collab-e2e/"

GO_MOD_ARGS=()
if [ -d "${HOME}/go/pkg/mod" ]; then
  GO_MOD_ARGS+=(-v "${HOME}/go/pkg/mod:/go/pkg/mod" -e GOMODCACHE=/go/pkg/mod)
fi

echo "==> Building collabv1 harness at ${SERVER_REF} ($(git rev-parse --short "${SERVER_REF}"))"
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
for _ in $(seq 1 120); do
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

echo "==> Running frontend real-backend integration suites (${TEST_FILES})"
COLLAB_E2E_URL="http://127.0.0.1:${HARNESS_PORT}" \
  pnpm --filter @multica/views exec vitest run $TEST_FILES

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
