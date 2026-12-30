#!/usr/bin/env bash
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
GUARD_SCRIPT="$SCRIPT_DIR/go-test-with-agent-cli-guard.sh"

usage() {
  echo "usage: $0 [--race] [--only regular|handler|migrate|agent|collab] [--packages-file <path>]" >&2
}

# The regular group runs ordinary packages, the migrate group runs migration
# tests with bounded parallelism, the agent group runs with its own limits, and
# the collab group runs the PostgreSQL integration packages one at a time, each
# against a freshly created collab_*_test database. `--only` selects one group
# for CI, where internal/handler (the slowest package) also gets a group of its
# own so it can run on a separate runner. `--packages-file` optionally narrows
# PR runs to the affected packages computed by scripts/go-affected-packages.mjs
# (or `ALL` to run the full group). Merge queue, main pushes, and local runs
# omit it and execute everything except the collab database group, which needs
# an explicit `--only collab` and a database it may create and drop.
go_test_args=(test)
only=all
race=false
packages_file=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --race)
      go_test_args+=(-race)
      race=true
      shift
      ;;
    --only)
      case "${2:-}" in
        regular|handler|migrate|agent|collab) only=$2 ;;
        *)
          usage
          exit 2
          ;;
      esac
      shift 2
      ;;
    --packages-file)
      if [ -z "${2:-}" ]; then
        usage
        exit 2
      fi
      packages_file=$2
      shift 2
      ;;
    *)
      usage
      exit 2
      ;;
  esac
done

# A -race binary sleeps atexit_sleep_ms (1s by default) on every clean exit:
# each package's test binary, and every helper process a test re-executes
# from it, which inherits the race runtime. cmd/multica alone spends minutes
# there. Append rather than replace so a caller's GORACE options still apply.
if [ "$race" = true ]; then
  export GORACE="${GORACE:+$GORACE }atexit_sleep_ms=0"
fi

# When --packages-file is supplied and does not contain "ALL", load the newline-
# separated allowlist of affected package import paths.
filter_mode=all
allowed_packages=""
if [ -n "$packages_file" ]; then
  if [ ! -f "$packages_file" ]; then
    echo "packages file not found: $packages_file" >&2
    exit 2
  fi
  if ! grep -qx 'ALL' "$packages_file"; then
    filter_mode=subset
    allowed_packages=$(cat "$packages_file")
  fi
fi

package_allowed() {
  [ "$filter_mode" = all ] && return 0
  printf '%s\n' "$allowed_packages" | grep -Fqx "$1"
}

# Packages whose tests reset the collab schema or create fixture tables in an
# isolated collab_*_test database. They must not run in the regular group
# against the shared DATABASE_URL, and they run one package at a time because
# each package owns its database. Fields: import path | ./relative path | db.
COLLAB_DB_PACKAGES='
github.com/multica-ai/multica/server/internal/collab/migrations|./internal/collab/migrations|collab_migrations_test
github.com/multica-ai/multica/server/internal/collab/notice|./internal/collab/notice|collab_notice_test
github.com/multica-ai/multica/server/internal/collab/trace|./internal/collab/trace|collab_trace_test
github.com/multica-ai/multica/server/internal/collabimport|./internal/collabimport|collab_import_test
github.com/multica-ai/multica/server/internal/collabv1|./internal/collabv1|collab_v1_test'
# Keep the trailing newline above out of the literal table.
COLLAB_DB_PACKAGES=${COLLAB_DB_PACKAGES#?}

collab_db_package() {
  case "$1" in
    */internal/collab/migrations|*/internal/collab/notice|*/internal/collab/trace|*/internal/collabimport|*/internal/collabv1) return 0 ;;
  esac
  return 1
}

# Replace the database name in a PostgreSQL URL, preserving scheme, authority
# and query parameters. Returns nonzero when the URL has no authority.
database_url_with_db() {
  case "$1" in
    *://*) ;;
    *) return 1 ;;
  esac
  scheme=${1%%://*}
  rest=${1#*://}
  query=""
  case "$rest" in
    *\?*) query="?${rest#*\?}"; rest=${rest%%\?*} ;;
  esac
  authority=${rest%%/*}
  if [ -z "$scheme" ] || [ -z "$authority" ]; then
    return 1
  fi
  printf '%s://%s/%s%s' "$scheme" "$authority" "$2" "$query"
}

cd "$REPO_ROOT/server"

if [ "$only" = all ] || [ "$only" = regular ]; then
  packages=$(go list ./...)
  regular_packages=()
  for package in $packages; do
    case "$package" in
      */cmd/migrate|*/pkg/agent|*/pkg/agent/*) ;;
      */internal/handler)
        if [ "$only" != regular ] && package_allowed "$package"; then
          regular_packages+=("$package")
        fi
        ;;
      *)
        if collab_db_package "$package"; then
          :
        elif package_allowed "$package"; then
          regular_packages+=("$package")
        fi
        ;;
    esac
  done
  if [ "${#regular_packages[@]}" -gt 0 ]; then
    "$GUARD_SCRIPT" -- go "${go_test_args[@]}" "${regular_packages[@]}"
  else
    echo "No affected regular packages for this PR; skipping (full suite runs in Merge Queue)."
  fi
fi

if [ "$only" = handler ]; then
  if package_allowed "github.com/multica-ai/multica/server/internal/handler"; then
    "$GUARD_SCRIPT" -- go "${go_test_args[@]}" ./internal/handler
  else
    # Keep the repo-wide raw-SQL fence check running on every backend PR even
    # when internal/handler itself is unaffected.
    echo "internal/handler unaffected by this PR; running repo-wide SQL fence guard only (full suite runs in Merge Queue)."
    "$GUARD_SCRIPT" -- go "${go_test_args[@]}" -run '^TestWorkspaceScopedTablesHaveNoRawInserts$' ./internal/handler
  fi
fi

if [ "$only" = all ] || [ "$only" = migrate ]; then
  if package_allowed "github.com/multica-ai/multica/server/cmd/migrate"; then
    # Parallel migration fixtures each hold admin and schema pools, and index
    # cleanup hooks open additional connections. Keep them within the shared
    # Postgres budget without reducing the explicit concurrent-runner tests.
    "$GUARD_SCRIPT" -- go "${go_test_args[@]}" -parallel 2 ./cmd/migrate
  else
    echo "cmd/migrate unaffected by this PR; skipping (full suite runs in Merge Queue)."
  fi
fi

if [ "$only" = all ] || [ "$only" = agent ]; then
  if [ "$filter_mode" = all ]; then
    # Subprocess-backed agent tests have hard deadlines. Limit both package and
    # within-package parallelism so race builds do not starve their parent loops.
    "$GUARD_SCRIPT" -- go "${go_test_args[@]}" -p 2 -parallel 2 ./pkg/agent/...
  else
    packages=$(go list ./...)
    agent_packages=()
    for package in $packages; do
      case "$package" in
        */pkg/agent|*/pkg/agent/*)
          if package_allowed "$package"; then
            agent_packages+=("$package")
          fi
          ;;
      esac
    done
    if [ "${#agent_packages[@]}" -gt 0 ]; then
      "$GUARD_SCRIPT" -- go "${go_test_args[@]}" -p 2 -parallel 2 "${agent_packages[@]}"
    else
      echo "pkg/agent/... unaffected by this PR; skipping (full suite runs in Merge Queue)."
    fi
  fi
fi

if [ "$only" = collab ]; then
  collab_selected=0
  while IFS='|' read -r pkg_import pkg_rel collab_db; do
    [ -n "$pkg_import" ] || continue
    if package_allowed "$pkg_import"; then
      collab_selected=1
    fi
  done <<EOF
$COLLAB_DB_PACKAGES
EOF

  if [ "$collab_selected" -eq 0 ]; then
    echo "No affected collab database packages for this PR; skipping (full suite runs in Merge Queue)."
  else
    if [ -z "${DATABASE_URL:-}" ]; then
      echo "collab group requires DATABASE_URL pointing at a PostgreSQL server where the test role can CREATE/DROP DATABASE" >&2
      exit 2
    fi
    if ! command -v psql >/dev/null 2>&1; then
      echo "collab group requires psql on PATH to create and drop its temporary databases" >&2
      exit 2
    fi
    if ! collab_admin_url=$(database_url_with_db "$DATABASE_URL" postgres); then
      echo "cannot derive an admin URL from DATABASE_URL" >&2
      exit 2
    fi

    collab_log=$(mktemp "${TMPDIR:-/tmp}/multica-collab-tests.XXXXXX")
    active_collab_db=""
    cleanup_collab() {
      if [ -n "$active_collab_db" ]; then
        psql "$collab_admin_url" -X -q -v ON_ERROR_STOP=1 \
          -c "DROP DATABASE IF EXISTS $active_collab_db WITH (FORCE)" >/dev/null 2>&1 || true
        active_collab_db=""
      fi
    }
    trap 'cleanup_collab; rm -f "$collab_log"' EXIT

    while IFS='|' read -r pkg_import pkg_rel collab_db; do
      [ -n "$pkg_import" ] || continue
      package_allowed "$pkg_import" || continue

      active_collab_db=$collab_db
      psql "$collab_admin_url" -X -q -v ON_ERROR_STOP=1 \
        -c "DROP DATABASE IF EXISTS $collab_db WITH (FORCE)" >/dev/null
      psql "$collab_admin_url" -X -q -v ON_ERROR_STOP=1 \
        -c "CREATE DATABASE $collab_db" >/dev/null
      collab_url=$(database_url_with_db "$DATABASE_URL" "$collab_db") || {
        echo "cannot derive a test URL for $collab_db from DATABASE_URL" >&2
        exit 2
      }

      echo "collab_tests package=$pkg_rel database=$collab_db starting"
      : >"$collab_log"
      set +e
      COLLAB_TEST_DATABASE_URL="$collab_url" "$GUARD_SCRIPT" -- \
        go "${go_test_args[@]}" -v "$pkg_rel" 2>&1 | tee "$collab_log"
      test_status=${PIPESTATUS[0]}
      set -e

      passed=$(grep -cE '^[[:space:]]*--- PASS:' "$collab_log" || true)
      skipped=$(grep -cE '^[[:space:]]*--- SKIP:' "$collab_log" || true)
      failed=$(grep -cE '^[[:space:]]*--- FAIL:' "$collab_log" || true)

      sessions=$(psql "$collab_admin_url" -X -tA -v ON_ERROR_STOP=1 \
        -c "SELECT count(*) FROM pg_stat_activity WHERE datname = '$collab_db'" | tr -d '[:space:]')
      attempts=0
      while [ "$sessions" != "0" ] && [ "$attempts" -lt 10 ]; do
        sleep 0.5
        sessions=$(psql "$collab_admin_url" -X -tA -v ON_ERROR_STOP=1 \
          -c "SELECT count(*) FROM pg_stat_activity WHERE datname = '$collab_db'" | tr -d '[:space:]')
        attempts=$((attempts + 1))
      done

      psql "$collab_admin_url" -X -q -v ON_ERROR_STOP=1 \
        -c "DROP DATABASE IF EXISTS $collab_db WITH (FORCE)" >/dev/null
      remaining=$(psql "$collab_admin_url" -X -tA -v ON_ERROR_STOP=1 \
        -c "SELECT count(*) FROM pg_database WHERE datname = '$collab_db'" | tr -d '[:space:]')
      active_collab_db=""

      echo "collab_tests package=$pkg_rel passed=$passed skipped=$skipped failed=$failed"
      echo "collab_cleanup package=$pkg_rel database=$collab_db sessions_after=$sessions database_remaining=$remaining"

      if [ "$test_status" -ne 0 ] || [ "$skipped" -ne 0 ] || [ "$passed" -eq 0 ] || \
         [ "$sessions" != "0" ] || [ "$remaining" != "0" ]; then
        echo "collab group failed for $pkg_rel (status=$test_status passed=$passed skipped=$skipped failed=$failed sessions_after=$sessions database_remaining=$remaining)" >&2
        exit 1
      fi
    done <<EOF
$COLLAB_DB_PACKAGES
EOF
  fi
fi
