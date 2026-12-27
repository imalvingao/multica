# Collab extension schema v01

This document describes the isolated `collab` database schema introduced by the
v01 migration set, the shared Go model and ID rules in
`server/internal/collab/shared`, and how to verify the migration in an isolated
database.

## Scope and layout

- PostgreSQL schema: `collab`, separate from upstream tables.
- Migration files: `server/internal/collab/migrations/v01/<version>.up.sql` and
  the paired `<version>.down.sql`, embedded into the server binary.
- Migration ledger: `collab.schema_version (version TEXT PRIMARY KEY,
  checksum TEXT NOT NULL, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`.
- Go packages:
  - `server/internal/collab/migrations`: plan loading, checksum verification,
    runner, and the embedded SQL files.
  - `server/internal/collab/shared`: scope, stable ID/version-reference specs,
    and table models.
  - `server/cmd/migrate`: existing migration command, which also accepts
    `collab <up|down> [--to <version>]`.
- The existing `server/internal/collab` package is the realtime collaboration
  service and is not changed by v01.

The v01 shared foundation creates nine tables:

| Group | Tables |
| --- | --- |
| Shared foundation | `policy`, `request_key`, `import_map` |
| Events | `event`, `outbox`, `inbox_event`, `projection`, `relation`, `notice` |

Domain/business tables are not part of this migration. Each slice adds its own
incremental `v01.<version>` migration pair under `v01/`, including its own
reverse-order `.down.sql`.

## Columns shared by every table

Every v01 table, and every later collab table, carries these columns first:

| Column | Type | Rules |
| --- | --- | --- |
| `id` | `UUID` | Primary key, default `gen_random_uuid()`. Stable identifier, never derived from display fields. |
| `tenant_id` | `UUID` | Required. |
| `scope_kind` | `TEXT` | One of `tenant`, `workspace`, `project`. |
| `workspace_id` | `UUID` | Nullable; required by the scope CHECK for workspace/project scopes. |
| `project_id` | `UUID` | Nullable; required by the scope CHECK for project scope. |
| `scope_key` | `UUID` | Required; equals the finest ID (`tenant_id`, `workspace_id`, or `project_id`). |
| `rev` | `BIGINT` | Required, default `1`, CHECK `rev >= 1`; optimistic concurrency version. |
| `created_by` | `UUID` | Required actor UUID (human or agent). |
| `updated_by` | `UUID` | Required actor UUID (human or agent). |
| `created_at` | `TIMESTAMPTZ` | Required, default `now()`. |
| `updated_at` | `TIMESTAMPTZ` | Required, default `now()`. |

Each table has:

- `PRIMARY KEY (id)`.
- `UNIQUE (tenant_id, id)` — the composite identity used by application-level,
  same-tenant relationship checks.
- `<table>_scope_check`:

  ```sql
  (scope_kind = 'tenant'    AND workspace_id IS NULL     AND project_id IS NULL     AND scope_key = tenant_id)
  OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL     AND scope_key = workspace_id)
  OR (scope_kind = 'project'   AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
  ```

- `<table>_rev_check`: `rev >= 1`.
- `<table>_scope_list_idx` on
  `(tenant_id, scope_kind, scope_key, updated_at DESC, id)` for scoped,
  recency-ordered lists.

The Go mirror is `shared.RecordMeta`, `shared.Scope`, `shared.NewRecordMeta`,
and `shared.Scope.Contains`.

## Table details

### Shared foundation

#### `collab.policy`

Permission support rules.

| Column | Type | Rules |
| --- | --- | --- |
| `action` | `TEXT` | Required, non-blank. |
| `subject_kind` | `TEXT` | Required, non-blank. |
| `subject_id` | `UUID` | Required. |
| `effect` | `TEXT` | `allow` or `deny`. |

Constraints: `policy_effect_check`, `policy_non_empty_check`.

Indexes: `policy_scope_list_idx`; `policy_lookup_idx` on
`(tenant_id, scope_kind, scope_key, action, subject_kind, subject_id)`.

#### `collab.request_key`

Idempotent request results keyed per tenant, actor, and request key.

| Column | Type | Rules |
| --- | --- | --- |
| `actor` | `UUID` | Required. |
| `key` | `TEXT` | Required, non-blank. |
| `hash` | `TEXT` | Required, non-blank. |
| `result` | `JSONB` | Required, default `{}`; must be JSON. |

Constraints: `UNIQUE (tenant_id, actor, key)` (`request_key_actor_key_unique`),
`request_key_non_empty_check`.

Indexes: `request_key_scope_list_idx`; `request_key_created_idx` on
`(tenant_id, created_at DESC, id)`.

#### `collab.import_map`

Maps an imported/legacy identifier to a new stable collab ID.

| Column | Type | Rules |
| --- | --- | --- |
| `source` | `TEXT` | Required, non-blank. |
| `old_id` | `TEXT` | Required, non-blank. |
| `new_id` | `UUID` | Required. |
| `batch` | `TEXT` | Required, non-blank. |

Constraints: `UNIQUE (tenant_id, source, old_id)`
(`import_map_source_old_id_unique`), `import_map_non_empty_check`.

Indexes: `import_map_scope_list_idx`; `import_map_batch_idx` on
`(tenant_id, source, batch)`; `import_map_new_id_idx` on `(tenant_id, new_id)`.

### Events

#### `collab.event`

Append-only event log. `UPDATE`, `DELETE`, and `TRUNCATE` are rejected by the
statement-level trigger `event_append_only` (SQLSTATE `55000`); corrections are
new events.

| Column | Type | Rules |
| --- | --- | --- |
| `stream` | `TEXT` | Required, non-blank. |
| `seq` | `BIGINT` | Required, `seq > 0`; unique per `(tenant_id, stream, seq)`. |
| `type` | `TEXT` | Required, non-blank. |
| `actor` | `JSONB` | Required; must be a JSON object. |
| `source` | `TEXT` | Required, non-blank. |
| `refs` | `JSONB` | Required, default `{}`. |
| `at` | `TIMESTAMPTZ` | Required, default `now()`. |
| `payload` | `JSONB` | Required, default `{}`. |

Constraints: `event_stream_seq_unique`, `event_seq_positive_check`,
`event_actor_object_check`, `event_non_empty_check`.

Indexes: `event_scope_list_idx`; `event_at_idx` on
`(tenant_id, at DESC, id)`; `event_type_at_idx` on
`(tenant_id, type, at DESC, id)`.

#### `collab.outbox`

Per-destination delivery state for events.

| Column | Type | Rules |
| --- | --- | --- |
| `event_id` | `UUID` | Required; unique per `(tenant_id, event_id, destination)`. |
| `destination` | `TEXT` | Required, non-blank. |
| `attempt` | `INTEGER` | Required, default `0`, `attempt >= 0`. |
| `next_at` | `TIMESTAMPTZ` | Required, default `now()`. |
| `lease` | `TIMESTAMPTZ` | Nullable. |
| `status` | `TEXT` | Default `pending`; one of `pending`, `leased`, `sent`, `failed`, `dead`. |

Constraints: `outbox_event_destination_unique`,
`outbox_attempt_non_negative_check`, `outbox_status_check`,
`outbox_non_empty_check`.

Indexes: `outbox_scope_list_idx`; `outbox_dispatch_idx` on
`(tenant_id, status, next_at, id)`; partial `outbox_lease_idx` on
`(tenant_id, lease) WHERE lease IS NOT NULL`.

#### `collab.inbox_event`

Consumer deduplication of processed events.

| Column | Type | Rules |
| --- | --- | --- |
| `consumer` | `TEXT` | Required, non-blank. |
| `event_id` | `UUID` | Required; unique per `(tenant_id, consumer, event_id)`. |

Constraints: `inbox_event_consumer_event_unique`, `inbox_event_non_empty_check`.

Indexes: `inbox_event_scope_list_idx`; `inbox_event_event_idx` on
`(tenant_id, event_id)`.

#### `collab.projection`

Materialized read model checkpoint and data per source/object.

| Column | Type | Rules |
| --- | --- | --- |
| `source` | `TEXT` | Required, non-blank. |
| `id_ref` | `UUID` | Required; unique per `(tenant_id, source, id_ref)`. |
| `last_seq` | `BIGINT` | Required, default `0`, `last_seq >= 0`. |
| `data` | `JSONB` | Required, default `{}`. |

Constraints: `projection_source_id_ref_unique`,
`projection_last_seq_non_negative_check`, `projection_non_empty_check`.

Indexes: `projection_scope_list_idx`; `projection_source_idx` on
`(tenant_id, source, updated_at DESC, id)`.

#### `collab.relation`

Temporal relation edges between collab objects.

| Column | Type | Rules |
| --- | --- | --- |
| `src_kind` | `TEXT` | Required, non-blank. |
| `src_id` | `UUID` | Required. |
| `dst_kind` | `TEXT` | Required, non-blank. |
| `dst_id` | `UUID` | Required. |
| `kind` | `TEXT` | Required, non-blank. |
| `valid_from` | `TIMESTAMPTZ` | Required, default `now()`. |
| `valid_to` | `TIMESTAMPTZ` | Nullable; when set, must be after `valid_from`. |

Constraints: `relation_valid_window_check`, `relation_non_empty_check`.
At most one open edge (`valid_to IS NULL`) may exist per
`(tenant_id, src_kind, src_id, dst_kind, dst_id, kind)`.

Indexes: `relation_scope_list_idx`; partial unique `relation_open_edge_idx`;
`relation_src_idx` on `(tenant_id, src_kind, src_id, kind)`;
`relation_dst_idx` on `(tenant_id, dst_kind, dst_id, kind)`.

#### `collab.notice`

Per-user notifications derived from events.

| Column | Type | Rules |
| --- | --- | --- |
| `event_id` | `UUID` | Required; unique per `(tenant_id, event_id, user_id)`. |
| `user_id` | `UUID` | Required. |
| `read_at` | `TIMESTAMPTZ` | Nullable. |

Constraints: `notice_event_user_unique`.

Indexes: `notice_scope_list_idx`; `notice_user_unread_idx` on
`(tenant_id, user_id, read_at, created_at DESC, id)`.

## Relationship enforcement

The SQL files intentionally declare no `FOREIGN KEY` or `ON DELETE CASCADE`
constraints. Relationships between collab rows are validated in application
code within the same transaction, using `(tenant_id, id)` to prove that a
referenced row belongs to the same tenant. Cross-scope references additionally
re-check containment (`tenant` contains `workspace` and `project`, `workspace`
contains its projects, `project` contains only itself) and workspace/project
membership. Upstream identifiers are read-only references; ownership and
workspace membership are re-checked in the transaction, and stale references
are marked unavailable rather than cascade-deleted.

The v01 tables are new tables created in an empty namespace, so their indexes
are ordinary `CREATE INDEX` statements executed inside the migration runner's
per-migration transaction. Future migrations that add indexes to existing
populated tables should follow the repository migration-safety rules
(including concurrent index creation and cleanup registration where required).

## Stable ID and version-reference specification

Normative data lives in `shared/ids.go`; callers use `shared.SpecFor`,
`shared.AllObjectSpecs`, and `shared.VersionRefFor` instead of duplicating
field rules.

Rules:

- Collab-owned objects use an opaque UUID stable ID (`id`) allocated once by
  `shared.NewStableID()` and never derived from titles, codes, or other
  editable fields. `shared.ValidateStableID` / `shared.ParseStableID` reject
  nil or malformed values.
- Upstream Multica objects are referenced by their upstream UUID
  (`issue_id`, `run_id`, `comment_id`, `attachment_id`). These IDs are
  `read_only`: local writes must not change them, and ownership/workspace
  membership is re-checked in the transaction.
- A `fixed` version reference pins a specific version/ID and is never
  auto-replaced by a newer version. A `current_pointer` may move only through
  an explicit audited action, while its pinned fields remain immutable once
  set. A `read_only_snapshot` records upstream version fields as observed.
- `ImmutableFieldSet()` lists the stable ID plus every field pinned by
  `fixed` and `read_only_snapshot` references, and every pinned field of a
  `current_pointer` reference (the pointer field itself is not included for a
  current pointer).

| Object | Owner | Stable ID field / policy | Version reference fields (mode; pinned fields) |
| --- | --- | --- | --- |
| `template` | collab | `id` / immutable | `version` (fixed; `template_id`, `type`, `version`) |
| `requirement` | collab | `id` / immutable | `template_rev` (fixed; `template_rev`); `current_baseline` (current_pointer; `baseline_id`, `baseline_no`, `baseline_snapshot`) |
| `baseline` | collab | `id` / immutable | `snapshot` (fixed; `requirement_id`, `no`, `snapshot`, `confirmed_by`, `confirmed_at`, `proof`) |
| `epic` | collab | `id` / immutable | `baseline` (fixed; `requirement_id`, `baseline_id`, `baseline_no`) |
| `solution` | collab | `id` / immutable | `baseline` (fixed; `requirement_id`, `baseline_id`, `baseline_no`); `version` (fixed; `solution_id`, `epic_id`, `no`, `tag`) |
| `story` | collab | `id` / immutable | `solution_refs` (fixed; `solution_id`, `no`, `tag`) |
| `document` | collab | `id` / immutable | `version_ref` (fixed; `document_id`, `version`, `file_ref`) |
| `issue` | upstream_read_only | `issue_id` / read_only | `issue_ref` (read_only_snapshot; `issue_id`, `issue_updated_at`) |
| `run` | upstream_read_only | `run_id` / read_only | `run_ref` (read_only_snapshot; `run_id`, `issue_id`, `started_at`) |
| `comment` | upstream_read_only | `comment_id` / read_only | `comment_ref` (read_only_snapshot; `comment_id`, `issue_id`, `created_at`) |
| `attachment` | upstream_read_only | `attachment_id` / read_only | `attachment_ref` (read_only_snapshot; `attachment_id`, `file_ref`, `checksum`) |

## Migration runner behavior

- Plan versions are derived from the SQL path under the migration root with
  `/` replaced by `.` (for example `v01.0001_shared_foundation`) and applied in
  lexicographic order.
- Every `.up.sql` must have a matching `.down.sql`; missing pairs, orphan down
  files, and empty plans are errors.
- `checksum` is the SHA-256 of `upSQL || 0x00 || downSQL`. Applied versions
  must form a prefix of the current plan with matching checksums, otherwise the
  run fails before changing anything.
- A dedicated session advisory lock (`0x434f4c4c41423031`) serializes collab
  migrations. It is separate from the core migration lock.
- Each migration SQL file and its `collab.schema_version` insert/delete commit
  in one transaction.
- `up --to <version>` applies through `<version>`; `down --to <version>` rolls
  back versions newer than `<version>`.
- Rolling back `v01.0001_shared_foundation` drops the nine tables and the
  `event_append_only` trigger/function in reverse dependency order. It keeps
  the `collab` schema and the `schema_version` ledger as migration metadata.

## Verification

All commands below target an isolated test database. Never run `collab down`
against a database with production data.

### Unit and migration tests

From `server/`:

```sh
go test ./internal/collab/shared -count=1
go test ./internal/collab/migrations -run 'TestEmbeddedPlan|TestLoadPlan|TestV01UpSQL' -count=1
go test ./cmd/migrate -run TestParseCollabArgs -count=1
```

The SQL integration tests run only when `COLLAB_TEST_DATABASE_URL` (or
`DATABASE_URL` when it names a `collab_*_test` database) is set; otherwise they
are skipped. The test helper refuses to run against a database whose name does
not match `collab_*_test`. Each test drops and recreates only the `collab`
schema in that isolated database.

```sh
COLLAB_TEST_DATABASE_URL='postgres://user:pass@localhost:5432/collab_local_test?sslmode=disable' \
  go test ./internal/collab/migrations -count=1
```

The integration suite verifies:

1. `up` creates the expected tables, columns, constraints, indexes, trigger,
   function, and ledger row, and is idempotent.
2. Scope shapes, `rev`, and table-specific checks and unique constraints reject
   invalid rows and accept valid rows.
3. `event` rejects `UPDATE`, `DELETE`, and `TRUNCATE` with SQLSTATE `55000`.
4. `down` removes the nine tables and trigger/function, leaves the ledger empty
   (schema retained), is repeatable, and can be followed by a fresh `up`.
5. A modified applied migration checksum or an unknown applied version blocks
   `up` and `down`.
6. Concurrent `up` runs serialize under the advisory lock.

### CLI up/down smoke check

From `server/` with an isolated database URL:

```sh
export DATABASE_URL='postgres://user:pass@localhost:5432/collab_local_test?sslmode=disable'

go run ./cmd/migrate collab up
# expected: collab migration up complete: applied=1 rolled_back=0

psql "$DATABASE_URL" -Atc "
  SELECT table_name FROM information_schema.tables
  WHERE table_schema = 'collab' ORDER BY table_name;"
# expected: event, import_map, inbox_event, notice, outbox, policy,
#           projection, relation, request_key, schema_version

psql "$DATABASE_URL" -Atc "
  SELECT version, length(checksum), applied_at IS NOT NULL
  FROM collab.schema_version;"
# expected: v01.0001_shared_foundation|64|t

go run ./cmd/migrate collab down
# expected: collab migration down complete: applied=0 rolled_back=1

psql "$DATABASE_URL" -Atc "
  SELECT count(*) FROM information_schema.tables
  WHERE table_schema = 'collab' AND table_name <> 'schema_version';"
# expected: 0

psql "$DATABASE_URL" -Atc "SELECT count(*) FROM collab.schema_version;"
# expected: 0

psql "$DATABASE_URL" -c "DROP SCHEMA IF EXISTS collab CASCADE;"
```

`go run ./cmd/migrate collab up --to v01.0001_shared_foundation` and the
equivalent `down --to v01.0001_shared_foundation` should be no-ops once the
database is at that version.
