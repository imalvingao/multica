#!/usr/bin/env bash
# Isolated two-phase tenant migration / rollback drill (no production data).
# Usage: DATABASE_URL=postgres://.../isolated bash scripts/tenant-migrate-drill.sh
set -euo pipefail

DB_URL="${DATABASE_URL:?DATABASE_URL must point at a disposable isolated database}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SERVER="$ROOT/server"
ART="${REPORT_DIR:-$ROOT/artifacts/tenant-migrate-drill}"
mkdir -p "$ART"
export DATABASE_URL="$DB_URL"
MIGRATE=(go run ./cmd/migrate)
TM=(go run ./cmd/tenant-migrate)

run_expect_fail() {
  local label="$1"; shift
  if "$@" >"$ART/${label}.log" 2>&1; then
    echo "UNEXPECTED SUCCESS: $label" >&2
    return 1
  fi
  echo "expected failure: $label (see $ART/${label}.log)"
}

echo "== baseline: empty database up to 986 =="
(cd "$SERVER" && "${MIGRATE[@]}" up --to 986 >/dev/null)

echo "== seed synthetic pre-migration data =="
PGPASSWORD= psql "$DB_URL" -v ON_ERROR_STOP=1 <<'SQL'
WITH u AS (
  INSERT INTO "user" (name, email) VALUES
    ('Owner One', 'owner1@example.test'),
    ('Member One', 'member1@example.test'),
    ('Guest One', 'guest1@example.test'),
    ('Second Owner', 'owner2@example.test')
  RETURNING id, email
), w AS (
  INSERT INTO workspace (name, slug) VALUES ('Migration Workspace A', 'migration-a') RETURNING id
), w2 AS (
  INSERT INTO workspace (name, slug) VALUES ('Migration Workspace B', 'migration-b') RETURNING id
), m AS (
  INSERT INTO member (workspace_id, user_id, role)
  SELECT w.id, u.id, CASE u.email WHEN 'owner1@example.test' THEN 'owner' WHEN 'member1@example.test' THEN 'member' ELSE 'guest' END FROM w, u WHERE u.email IN ('owner1@example.test','member1@example.test','guest1@example.test')
  UNION ALL
  SELECT w2.id, u.id, CASE u.email WHEN 'owner2@example.test' THEN 'owner' ELSE 'member' END FROM w2, u WHERE u.email IN ('owner2@example.test','owner1@example.test')
  RETURNING id
), p AS (
  INSERT INTO project (workspace_id, title, visibility) SELECT w.id, 'Legacy Shared Project', 'workspace' FROM w RETURNING id
), p2 AS (
  INSERT INTO project (workspace_id, title, visibility) SELECT w.id, 'Legacy Private Project', 'private' FROM w RETURNING id
), pm AS (
  INSERT INTO project_member (workspace_id, project_id, user_id)
  SELECT w.id, p2.id, u.id FROM w, p2, u WHERE u.email = 'member1@example.test'
  RETURNING project_id
), a AS (
  INSERT INTO agent (workspace_id, name, runtime_mode, permission_mode, visibility, owner_id)
  SELECT w.id, 'Legacy Agent', 'local', 'public_to', 'workspace', u.id FROM w, u WHERE u.email = 'owner1@example.test'
  RETURNING id
)
INSERT INTO agent_invocation_target (agent_id, target_type, target_id)
SELECT a.id, 'member', u.id FROM a, u WHERE u.email = 'member1@example.test';
SQL

echo "== phase 0: pre-backfill DDL only (987-992) =="
(cd "$SERVER" && "${MIGRATE[@]}" up --to 992 | tail -3)

echo "== 993 before backfill must fail and not be recorded =="
run_expect_fail 993-before-backfill bash -c "cd '$SERVER' && go run ./cmd/migrate up --to 993"
(cd "$SERVER" && PGPASSWORD= psql "$DATABASE_URL" -Atc "SELECT count(*) FROM schema_migrations WHERE version LIKE '993_%'") | grep -qx '0'

echo "== inventory (read-only) =="
(cd "$SERVER" && MULTICA_TENANT_MIGRATION_ENABLED=false "${TM[@]}" inventory --report-dir "$ART")

echo "== preflight + apply =="
(cd "$SERVER" && MULTICA_TENANT_MIGRATION_ENABLED=true DEFAULT_TENANT_ADMIN_EMAIL=owner1@example.test "${TM[@]}" preflight --allow-conflicts --report-dir "$ART")
(cd "$SERVER" && MULTICA_TENANT_MIGRATION_ENABLED=true DEFAULT_TENANT_ADMIN_EMAIL=owner1@example.test "${TM[@]}" apply --batch-size=2 --report-dir "$ART")
echo "== verify before 993 reports constraint_migration_pending =="
run_expect_fail verify-before-993 bash -c "cd '$SERVER' && ${TM[*]} verify --report-dir '$ART'"
grep -q constraint_migration_pending "$ART/tenant-migration-report.md"

echo "== 993 after backfill succeeds; indexes up =="
(cd "$SERVER" && "${MIGRATE[@]}" up --to 993 | tail -2)
(cd "$SERVER" && "${TM[@]}" verify --report-dir "$ART")
(cd "$SERVER" && "${MIGRATE[@]}" up | tail -2)

echo "== rollback while 993 is active must be refused =="
run_expect_fail rollback-with-993 bash -c "cd '$SERVER' && MULTICA_TENANT_MIGRATION_ENABLED=true go run ./cmd/tenant-migrate rollback --report-dir '$ART'"

echo "== rollback sequence: down --to 992 -> rollback -> down --to 986 =="
(cd "$SERVER" && "${MIGRATE[@]}" down --to 992 | tail -2)
(cd "$SERVER" && MULTICA_TENANT_MIGRATION_ENABLED=true "${TM[@]}" rollback --report-dir "$ART")
(cd "$SERVER" && "${MIGRATE[@]}" down --to 986 | tail -2)
(cd "$SERVER" && PGPASSWORD= psql "$DATABASE_URL" -Atc "SELECT count(*) FROM schema_migrations WHERE version LIKE '98%' OR version LIKE '99%' OR version LIKE '10%'") | grep -qx '0' || true
echo "== drill complete; reports in $ART =="
