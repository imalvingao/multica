# Collab extension schema v01

This document describes the isolated `collab` database schema introduced by the
v01 migration set, the shared Go model and ID rules in
`server/internal/collab/shared`, and how to verify the migration in an isolated
database.

## Scope and layout

- PostgreSQL schema: `collab`, separate from upstream tables.
- Migration files: `server/internal/collab/migrations/v01/<version>.up.sql` and
  the paired `<version>.down.sql`, embedded into the server binary.
- The v01 plan has 111 versions:
  - `v01.0001_shared_foundation` creates the nine shared tables, the
    `event_append_only` function/trigger, and the event-reference validation
    function/triggers in one transactional migration.
  - `v01.0002` through `v01.0024` each create or drop one explicit index as a
    single `CREATE [UNIQUE] INDEX CONCURRENTLY` / `DROP INDEX CONCURRENTLY`
    statement in its own migration version.
  - `v01.0025_template_config` creates the `collab.template` configuration
    table in one transactional migration.
  - `v01.0026_template_scope_list_idx` creates the
    `template_scope_list_idx` index in its own concurrent single-statement
    migration.
  - `v01.0027_requirement_core`, `v01.0028_note`, `v01.0029_attachment`, and
    `v01.0030_review` each create one requirement-domain table
    (`requirement`, `note`, `attachment`, `review`) in a transactional
    migration.
  - `v01.0031` through `v01.0039` each create or drop one explicit
    requirement-domain index as a single concurrent statement.
  - `v01.0040_people_org` creates the four people-organization tables (`org`,
    `org_member`, `binding`, `nomination`) in one transactional migration.
  - `v01.0041` through `v01.0049` each create or drop one explicit
    people-organization index as a single concurrent statement.
  - `v01.0050_handover` and `v01.0051_recipient` each create one
    handover-domain table (`handover`, `recipient`) in a transactional
    migration.
  - `v01.0052` through `v01.0057` each create or drop one explicit
    handover-domain index as a single concurrent statement.
  - `v01.0058_baseline_change_core` creates the `baseline` and `change_req`
    tables in one transactional migration.
  - `v01.0059` through `v01.0062` each create or drop one explicit
    baseline/change index as a single concurrent statement.
  - `v01.0063_planning_master` widens `collab.policy.subject_id` to `TEXT` with
    subject constraints, conditionally ensures the event `trace_id` column and
    per-source sequence constraint for compatibility with the event migrations,
    and creates the four planning tables (`iteration`,
    `iteration_requirement`, `release`, `release_content`) in one transactional
    migration.
  - `v01.0064` through `v01.0072` each create or drop one explicit planning
    index as a single `CREATE [UNIQUE] INDEX CONCURRENTLY` /
    `DROP INDEX CONCURRENTLY` statement in its own migration version.
  - `v01.0073_sync_projection` creates the three sync/projection tables
    (`sync_record`, `execution_iteration_projection`,
    `execution_release_projection`) in one transactional migration.
  - `v01.0074` through `v01.0076` each create or drop one explicit
    sync/projection list index as a single concurrent statement.
  - `v01.0077_epic_solution_core` creates the `epic`, `solution`, and `story`
    (read-core) tables in one transactional migration.
  - `v01.0078` through `v01.0083` each create or drop one explicit
    epic/solution/story index as a single concurrent statement.
  - `v01.0084_story_delivery_core` adds story delivery columns (description,
    acceptance criteria, custom fields, state linkage, dispatch metadata) and
    creates the `work_link` and `evidence` tables in one transactional
    migration.
  - `v01.0085` through `v01.0096` each create or drop one explicit
    story-delivery index as a single concurrent statement.
  - `v01.0097_gate` and `v01.0098_vote` each create one stage-gate table
    (`gate`, `vote`) in a transactional migration.
  - `v01.0099` through `v01.0103` each create or drop one explicit
    stage-gate/vote index as a single concurrent statement.
  - `v01.0104_gate_remediation` adds `actual_executor_user_id` to `collab.gate`,
    `sod_override_basis` to `collab.vote`, and widens `gate_status_check` for
    `paused` and `superseded` in one transactional migration.
  - `v01.0105_merge_back` creates the execution-owned `collab.merge_back`
    evidence table in one transactional migration.
  - `v01.0106_merge_back_scope_list_idx` creates the
    `merge_back_scope_list_idx` index in its own concurrent single-statement
    migration.
  - `v01.0107_acceptance` creates the `collab.acceptance` table in one
    transactional migration. Acceptance rounds for stage acceptance, final
    overall acceptance, and user final confirmation are persisted separately
    from stage gates and never overwrite gate records.
  - `v01.0108_split_01` creates the seven split-domain tables
    (`split_batch`, `split_node`, `split_attempt`, `split_receipt`,
    `split_origin`, `split_policy`, `split_progress`), the
    `validate_split_node_parent`, `split_node_guard`, and
    `validate_split_batch_reference` trigger functions, and the
    `split_node_parent_check`, `split_node_guard`, `split_attempt_batch_check`,
    `split_receipt_batch_check`, and `split_origin_batch_check` triggers in
    one transactional migration. The three split indexes follow as separate
    single-statement concurrent migrations:
    `v01.0109_split_attempt_run_idx`, `v01.0110_split_origin_target_idx`, and
    `v01.0111_split_origin_source_idx`.
- Migration ledger: `collab.schema_version (version TEXT PRIMARY KEY,
  checksum TEXT NOT NULL, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`.
- Go packages:
  - `server/internal/collab/migrations`: plan loading and validation, checksum
    verification, strict ledger bootstrap, runner, and the embedded SQL files.
  - `server/internal/collab/shared`: scope, stable ID/version-reference specs,
    stale-reference policy, and table models.
  - `server/cmd/migrate`: existing migration command, which also accepts
    `collab <up|down> [--to <version>]`.
- The existing `server/internal/collab` package is the realtime collaboration
  service and is not changed by v01.

The v01 shared foundation creates nine shared tables; the template slice adds
one configuration table, the requirement slice adds four requirement-domain
tables, the people slice adds four people-organization tables, the handover
slice adds two handover-domain tables, and the baseline/change, planning,
sync/projection, epic/solution, story-delivery, stage-gate, merge-back,
acceptance, and split slices add their domain tables:

| Group | Tables |
| --- | --- |
| Shared foundation | `policy`, `request_key`, `import_map` |
| Events | `event`, `outbox`, `inbox_event`, `projection`, `relation`, `notice` |
| Template configuration (increment `v01.0025`) | `template` |
| Requirements (increments `v01.0027`–`v01.0030`) | `requirement`, `note`, `attachment`, `review` |
| People organization (increments `v01.0040`, slice 04) | `org`, `org_member`, `binding`, `nomination` |
| Handover (increments `v01.0050`–`v01.0051`) | `handover`, `recipient` |
| Baseline/change (increments `v01.0058`, slice 03) | `baseline`, `change_req` |
| Planning master (increments `v01.0063`, slice 05) | `iteration`, `iteration_requirement`, `release`, `release_content` |
| Sync and execution projection (increment `v01.0073`, slice 06) | `sync_record`, `execution_iteration_projection`, `execution_release_projection` |
| Epics and solution versions (increments `v01.0077_epic_solution_core`, `v01.0078`–`v01.0083`) | `epic`, `solution`, `story` |
| Story delivery (increments `v01.0084_story_delivery_core`, `v01.0085`–`v01.0096`) | story delivery columns, `work_link`, `evidence` |
| Stage gates (increments `v01.0097_gate`, `v01.0098_vote`, `v01.0099`–`v01.0103`, `v01.0104_gate_remediation`) | `gate`, `vote` |
| Execution merge-back (increments `v01.0105_merge_back`, `v01.0106_merge_back_scope_list_idx`) | `merge_back` |
| Acceptance (increment `v01.0107_acceptance`) | `acceptance` |
| Split (increments `v01.0108_split_01`, `v01.0109`–`v01.0111`) | `split_batch`, `split_node`, `split_attempt`, `split_receipt`, `split_origin`, `split_policy`, `split_progress` |

Other domain/business tables are not part of this migration yet. Each later
slice adds its own incremental `v01.<version>` migration pair under `v01/`,
including its own reverse-order `.down.sql`; the template, requirement, people,
handover, baseline/change, planning, sync/projection, epic/solution,
story-delivery, stage-gate, merge-back, acceptance, and split slices are the
increments added so far.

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
- `UNIQUE (tenant_id, id)` — the composite identity used by same-tenant
  relationship checks and event-reference lookups.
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
| `subject_kind` | `TEXT` | Required; `role`, `user`, `agent`, or `workspace`. |
| `subject_id` | `TEXT` | Required; widened from `UUID` by `v01.0063_planning_master`. Known role key when `subject_kind = 'role'`, canonical UUID text otherwise; 1-200 characters. |
| `effect` | `TEXT` | `allow` or `deny`. |

Constraints: `policy_effect_check`, `policy_non_empty_check`,
`policy_subject_kind_check`, `policy_subject_id_format_check`.

Indexes (separate concurrent migrations): `policy_scope_list_idx`;
`policy_lookup_idx` on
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

Indexes (separate concurrent migrations): `request_key_scope_list_idx`;
`request_key_created_idx` on `(tenant_id, created_at DESC, id)`.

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

Indexes (separate concurrent migrations): `import_map_scope_list_idx`;
`import_map_batch_idx` on `(tenant_id, source, batch)`;
`import_map_new_id_idx` on `(tenant_id, new_id)`.

### Events

#### `collab.event`

Append-only event log. `UPDATE`, `DELETE`, and `TRUNCATE` are rejected by the
statement-level trigger `event_append_only` (SQLSTATE `55000`); corrections are
new events.

| Column | Type | Rules |
| --- | --- | --- |
| `stream` | `TEXT` | Required, non-blank. |
| `seq` | `BIGINT` | Required, `seq > 0`; unique per `(tenant_id, source, stream, seq)`. |
| `trace_id` | `TEXT` | Required, default `''`; populated by event writes from the v0.1 envelope trace id. |
| `type` | `TEXT` | Required, non-blank. |
| `actor` | `JSONB` | Required; must be a JSON object. |
| `source` | `TEXT` | Required, non-blank. |
| `refs` | `JSONB` | Required, default `{}`. |
| `at` | `TIMESTAMPTZ` | Required, default `now()`. |
| `payload` | `JSONB` | Required, default `{}`. |

Constraints: `event_source_stream_seq_unique` (`UNIQUE (tenant_id, source,
stream, seq)`), `event_seq_positive_check`, `event_actor_object_check`,
`event_non_empty_check`.

Compatibility: on an integrated schema the event migrations (0027/0028 in the
merge order) add `trace_id` and replace the legacy `event_stream_seq_unique`
constraint before planning migrations. On an isolated planning branch,
`v01.0063_planning_master` conditionally adds `trace_id` and replaces the legacy
constraint when they are absent, refusing upgrades with existing per-source
sequence gaps instead of renumbering stored events. Its down migration leaves
both objects to the event migration owner (and to `0001` dropping `event`).

Indexes (separate concurrent migrations): `event_scope_list_idx`;
`event_at_idx` on `(tenant_id, at DESC, id)`; `event_type_at_idx` on
`(tenant_id, type, at DESC, id)`.

#### `collab.outbox`

Per-destination delivery state for events.

| Column | Type | Rules |
| --- | --- | --- |
| `event_id` | `UUID` | Required; validated against `collab.event` in the same tenant and write scope. Unique per `(tenant_id, event_id, destination)`. |
| `destination` | `TEXT` | Required, non-blank. |
| `attempt` | `INTEGER` | Required, default `0`, `attempt >= 0`. |
| `next_at` | `TIMESTAMPTZ` | Required, default `now()`. |
| `lease` | `TIMESTAMPTZ` | Nullable. |
| `status` | `TEXT` | Default `pending`; one of `pending`, `leased`, `sent`, `failed`, `dead`. |

Constraints: `outbox_event_destination_unique`,
`outbox_attempt_non_negative_check`, `outbox_status_check`,
`outbox_non_empty_check`.

Indexes (separate concurrent migrations): `outbox_scope_list_idx`;
`outbox_dispatch_idx` on `(tenant_id, status, next_at, id)`; partial
`outbox_lease_idx` on `(tenant_id, lease) WHERE lease IS NOT NULL`.

#### `collab.inbox_event`

Consumer deduplication of processed events.

| Column | Type | Rules |
| --- | --- | --- |
| `consumer` | `TEXT` | Required, non-blank. |
| `event_id` | `UUID` | Required; validated against `collab.event` in the same tenant and write scope. Unique per `(tenant_id, consumer, event_id)`. |

Constraints: `inbox_event_consumer_event_unique`, `inbox_event_non_empty_check`.

Indexes (separate concurrent migrations): `inbox_event_scope_list_idx`;
`inbox_event_event_idx` on `(tenant_id, event_id)`.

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

Indexes (separate concurrent migrations): `projection_scope_list_idx`;
`projection_source_idx` on `(tenant_id, source, updated_at DESC, id)`.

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

Indexes (separate concurrent migrations): `relation_scope_list_idx`; partial
unique `relation_open_edge_idx`; `relation_src_idx` on
`(tenant_id, src_kind, src_id, kind)`; `relation_dst_idx` on
`(tenant_id, dst_kind, dst_id, kind)`.

Dynamic target validation for `relation` endpoints and `projection.id_ref` is
deferred to the slices that introduce the referenced object kinds (see
"Relationship enforcement" for the required extension pattern).

#### `collab.notice`

Per-user notifications derived from events.

| Column | Type | Rules |
| --- | --- | --- |
| `event_id` | `UUID` | Required; validated against `collab.event` in the same tenant and write scope. Unique per `(tenant_id, event_id, user_id)`. |
| `user_id` | `UUID` | Required. |
| `read_at` | `TIMESTAMPTZ` | Nullable. |

Constraints: `notice_event_user_unique`.

Indexes (separate concurrent migrations): `notice_scope_list_idx`;
`notice_user_unread_idx` on
`(tenant_id, user_id, read_at, created_at DESC, id)`.

### Template configuration

#### `collab.template` (increment `v01.0025_template_config`)

Versioned requirement workflow template configuration. Each row carries the
shared metadata columns above plus:

| Column | Type | Rules |
| --- | --- | --- |
| `type` | `TEXT` | Required; requirement type slug matching `^[a-z][a-z0-9_-]{0,63}$`. |
| `name` | `TEXT` | Required, non-blank (trimmed). |
| `version` | `BIGINT` | Required, `version >= 1`; auto-incremented per `(tenant_id, scope_kind, scope_key, type)`. |
| `state` | `TEXT` | Required, default `draft`; one of `draft`, `active`, `archived`. |
| `fields_json` | `JSONB` | Required, default `[]`; must be a JSON array of field definitions. |
| `states_json` | `JSONB` | Required, default `[]`; must be a JSON array of state definitions. |
| `edges_json` | `JSONB` | Required, default `[]`; must be a JSON array of transition edges. |
| `gates_json` | `JSONB` | Required, default `[]`; must be a JSON array of stage gate definitions. |
| `acceptances_json` | `JSONB` | Required, default `[]`; must be a JSON array of acceptance stage definitions. |
| `story_state_linkage_json` | `JSONB` | Required, default `{}`; added by `v01.0084_story_delivery_core`; object mapping story state slugs to epic state slugs driving the story→epic state projection. |

Constraints: `template_pkey`, `template_tenant_id_id_key`,
`template_scope_check`, `template_rev_check`,
`template_version_positive_check`, `template_state_check`,
`template_type_format_check`, `template_name_non_empty_check`,
`template_type_version_unique` (`UNIQUE (tenant_id, scope_kind, scope_key,
type, version)`), `template_config_arrays_check` (JSONB type `array` for
each configuration column), and `template_story_state_linkage_object_check`
(JSONB type `object` for `story_state_linkage_json`). Lifecycle and configuration invariants (draft-only
edits, immutable active versions until archived, terminal archived versions,
and validation of states/edges/gates/acceptances) are enforced by the
`internal/collabv1` service in addition to the table constraints.

Indexes: `template_scope_list_idx` on `(tenant_id, scope_kind, scope_key,
state, updated_at DESC, id)`.

### Requirement domain

The requirement slice (`v01.0027_requirement_core` through
`v01.0039_review_requirement_list_idx`) adds four tables. Each carries the
shared metadata columns above, so each has the same `*_scope_check`,
`*_rev_check`, `(tenant_id, id)` unique, and primary-key rules.

#### `collab.requirement` (increment `v01.0027_requirement_core`)

A requirement pinned to the template version active at creation, with lifecycle
state, template field values, role assignments, an in-flight handover lock
primitive, and soft archive metadata.

| Column | Type | Rules |
| --- | --- | --- |
| `type` | `TEXT` | Required; slug matching `^[a-z][a-z0-9_-]{0,63}$`. |
| `template_id` | `UUID` | Required; identifies the pinned template row. |
| `template_version` | `BIGINT` | Required, `>= 1`; pinned template version number. |
| `template_rev` | `BIGINT` | Required, `>= 1`; pinned template revision at creation. |
| `title` | `TEXT` | Required, non-blank (trimmed). |
| `owner` | `UUID` | Nullable. |
| `priority` | `TEXT` | Nullable; non-blank when present. |
| `values_json` | `JSONB` | Required, default `{}`; must be a JSON object with template field values. |
| `roles_json` | `JSONB` | Required, default `[]`; must be a JSON array of `{role, users}` assignments. |
| `state` | `TEXT` | Required; slug matching `^[a-z][a-z0-9_-]{0,63}$`, validated against the pinned template's states by the service. |
| `current_baseline` | `UUID` | Nullable; audited pointer to the requirement's current confirmed baseline. |
| `handover_lock_id` | `UUID` | Nullable; in-flight handover lock primitive. |
| `archived_at` | `TIMESTAMPTZ` | Nullable; soft archive timestamp. |
| `archived_by` | `UUID` | Nullable; soft archive actor. |

Constraints: `requirement_pkey`, `requirement_tenant_id_id_key`,
`requirement_scope_check`, `requirement_rev_check`,
`requirement_type_format_check`, `requirement_template_version_positive_check`,
`requirement_template_rev_positive_check`, `requirement_title_non_empty_check`,
`requirement_priority_non_empty_check`, `requirement_state_format_check`,
`requirement_values_object_check`, `requirement_roles_array_check`, and
`requirement_archive_pair_check` (`archived_at` and `archived_by` are both null
or both set). Title uniqueness among non-archived requirements is enforced by
the partial unique index `requirement_title_unique`.

Indexes (separate concurrent migrations): `requirement_scope_list_idx` on
`(tenant_id, scope_kind, scope_key, updated_at DESC, id)`;
`requirement_title_unique` on `(tenant_id, scope_kind, scope_key,
lower(btrim(title)))` where `archived_at IS NULL`; and
`requirement_handover_lock_idx` on `(tenant_id, handover_lock_id)` where
`handover_lock_id IS NOT NULL`.

#### `collab.note` (increment `v01.0028_note`)

Comments, clarification notes, and transition comments attached to a
requirement, with soft archive metadata.

| Column | Type | Rules |
| --- | --- | --- |
| `requirement_id` | `UUID` | Required; owning requirement in the same tenant and scope. |
| `kind` | `TEXT` | Required, default `comment`; one of `comment`, `clarification`, `transition`. |
| `body` | `TEXT` | Required, non-blank, at most 40000 characters. |
| `file_refs_json` | `JSONB` | Required, default `[]`; JSON array of attachment UUIDs. |
| `archived_at` | `TIMESTAMPTZ` | Nullable; soft archive timestamp. |
| `archived_by` | `UUID` | Nullable; soft archive actor. |

Constraints: `note_pkey`, `note_tenant_id_id_key`, `note_scope_check`,
`note_rev_check`, `note_kind_check`, `note_body_check`,
`note_file_refs_array_check`, and `note_archive_pair_check`.

Indexes (separate concurrent migrations): `note_scope_list_idx` on
`(tenant_id, scope_kind, scope_key, created_at DESC, id)`;
`note_requirement_list_idx` on `(tenant_id, requirement_id, created_at ASC,
id)`.

#### `collab.attachment` (increment `v01.0029_attachment`)

Uploaded binary metadata and content bound to a requirement (and optionally a
note). Single file size is capped at 50 MB (`52428800` bytes).

| Column | Type | Rules |
| --- | --- | --- |
| `requirement_id` | `UUID` | Required; owning requirement in the same tenant and scope. |
| `note_id` | `UUID` | Nullable; optional owning note. |
| `filename` | `TEXT` | Required, non-blank (trimmed). |
| `content_type` | `TEXT` | Required, non-blank (trimmed). |
| `size_bytes` | `BIGINT` | Required, `1` to `52428800`. |
| `sha256` | `TEXT` | Required; 64 lowercase hex characters. |
| `content` | `BYTEA` | Required; raw file bytes. |

Constraints: `attachment_pkey`, `attachment_tenant_id_id_key`,
`attachment_scope_check`, `attachment_rev_check`,
`attachment_filename_non_empty_check`,
`attachment_content_type_non_empty_check`, `attachment_size_check`, and
`attachment_sha256_format_check`.

Indexes (separate concurrent migrations): `attachment_scope_list_idx` on
`(tenant_id, scope_kind, scope_key, created_at DESC, id)`;
`attachment_requirement_list_idx` on `(tenant_id, requirement_id, created_at
ASC, id)`.

#### `collab.review` (increment `v01.0030_review`)

Immutable review conclusions with reviewer identity and opinion for baseline
confirmation reference.

| Column | Type | Rules |
| --- | --- | --- |
| `requirement_id` | `UUID` | Required; owning requirement in the same tenant and scope. |
| `result` | `TEXT` | Required; one of `passed`, `returned`, `rejected`. |
| `opinion` | `TEXT` | Required, non-blank, at most 4000 characters. |
| `reviewer_id` | `UUID` | Required; reviewer actor UUID. |
| `reviewer_type` | `TEXT` | Required; one of `user`, `agent`. |

Constraints: `review_pkey`, `review_tenant_id_id_key`, `review_scope_check`,
`review_rev_check`, `review_result_check`, `review_opinion_check`, and
`review_reviewer_type_check`.

Indexes (separate concurrent migrations): `review_scope_list_idx` on
`(tenant_id, scope_kind, scope_key, created_at DESC, id)`;
`review_requirement_list_idx` on `(tenant_id, requirement_id, created_at ASC,
id)`.
#### `collab.baseline` and `collab.change_req` (increment `v01.0058_baseline_change_core`)

`collab.baseline` stores immutable confirmed baseline snapshots plus draft
baselines awaiting confirmation. Columns: shared columns, `requirement_id`
(required UUID), `no` (nullable, positive, unique per tenant and requirement:
draft rows must have `no` NULL, while confirmed and superseded rows require a
non-null `no` together with `confirmed_by` and `confirmed_at`), `state`
(`draft`, `confirmed`, `superseded`), `title`, `snapshot` (JSONB object),
`target`, `proof` (JSONB object), `acceptance_refs_json` (JSONB array),
`source_change_id` / `source_baseline_id` (nullable UUIDs). Confirmed rows are
only superseded, never updated in place or deleted.

`collab.change_req` stores change requests. Columns: shared columns,
`requirement_id`, `from_id` (required UUID), `to_id` (nullable UUID),
`kind` (`standard`, `temporary_insertion`, `production_hotfix`), `reason`
(non-empty), `delta` / `impact` (JSONB objects), `state` (`draft`,
`assessing`, `pending_confirm`, `confirmed`, `rejected`, `merged`),
`decided_by` / `decided_at` / `decision_proof` (paired decision metadata), and
`archived_at` / `archived_by` (paired soft-archive metadata).

Indexes (separate concurrent migrations): `baseline_scope_list_idx` and
`change_scope_list_idx` on `(tenant_id, scope_kind, scope_key, updated_at DESC, id)`;
`baseline_requirement_list_idx` and `change_requirement_list_idx` on
`(tenant_id, requirement_id, created_at ASC, id)`.

#### `collab.epic`, `collab.solution`, and `collab.story` (increment `v01.0077_epic_solution_core`)

`collab.epic` stores epics pinned to a confirmed requirement baseline. Columns:
shared columns, `code` (non-empty, unique per tenant), `title` (non-empty),
`state` (`draft` or another slug state), `baseline_id` and `requirement_id`
(required immutable-reference UUIDs), `owner_id` (nullable UUID),
`followers_json` (JSONB array), `progress` (`0`–`100`), and
`archived_at` / `archived_by` (paired soft-archive metadata).

`collab.solution` stores product and technical solution versions. Columns:
shared columns, `epic_id` (required UUID), `type` (`product` or `tech`), `no`
(non-empty version number, unique per tenant, epic, and type), `tag` and
`reason` (non-empty), `file_id` (nullable attachment reference), `active`
(boolean, default false), paired `activated_by` / `activated_at`,
`activation_reason`, and paired `archived_at` / `archived_by`. An active row
cannot be archived (`solution_active_not_archived_check`); the partial unique
index `solution_active_unique` allows at most one active non-archived version
per tenant, epic, and type.

`collab.story` stores stories with read-core and delivery columns. Columns:
shared columns, `epic_id` (required UUID), `type` (`user_story` default or
`enabler_story`), `title` (non-empty), `state` (default `draft`), `owner_type`
/ `owner_id` (nullable, `user` or `agent`), `followers_json` and
`solution_refs_json` (JSONB arrays), `baseline_id` (nullable UUID), `progress`
(`0`–`100`), paired `archived_at` / `archived_by`, plus (increment
`v01.0084_story_delivery_core`) `description`, `criteria_json` (JSONB array),
`custom_json` / `state_linkage_json` (JSONB objects), paired
`dispatch_assignee_type` / `dispatch_assignee_id`, `dispatch_stage`, and paired
`dispatched_by` / `dispatched_at`.

Indexes (separate concurrent migrations): `epic_scope_list_idx`,
`solution_scope_list_idx`, and `story_scope_list_idx` on `(tenant_id, scope_kind,
scope_key, updated_at DESC, id)`; `solution_epic_list_idx` on `(tenant_id,
epic_id, type, created_at DESC, id)`; `solution_active_unique` on `(tenant_id,
epic_id, type) WHERE active AND archived_at IS NULL`; `story_epic_list_idx` on
`(tenant_id, epic_id, updated_at DESC, id)`.

#### `collab.work_link` and `collab.evidence` (increment `v01.0084_story_delivery_core`)

`collab.work_link` links a story to exactly one issue, iteration, or release.
Columns: shared columns, `story_id` (required UUID), `issue_id`,
`iteration_id`, `release_id` (nullable UUIDs; exactly one non-null),
`is_primary` (boolean, default false; requires `issue_id`). Constraints:
`work_link_story_issue_unique` (`UNIQUE (tenant_id, story_id, issue_id)`),
`work_link_target_check`, `work_link_primary_check`, `work_link_scope_check`,
`work_link_rev_check`. Partial unique indexes allow at most one primary issue
(`work_link_primary_issue_unique`), one iteration
(`work_link_story_iteration_unique`), and one release
(`work_link_story_release_unique`) per story.

`collab.evidence` stores explicit evidence links for a story. Columns: shared
columns, `story_id` (required UUID), `link_id`, `issue_id`, `run_id`, `pr_id`
(nullable UUIDs), `test_ref` and `delivery_note` (text, default `''`), and
`dedupe_key` (required non-empty). At least one of `issue_id`, `run_id`,
`pr_id`, non-blank `test_ref`, or non-blank `delivery_note` is required
(`evidence_target_check`). Constraints:
`evidence_tenant_story_dedupe_unique` (`UNIQUE (tenant_id, story_id,
dedupe_key)`), `evidence_scope_check`, `evidence_rev_check`,
`evidence_target_check`, `evidence_test_ref_length_check`,
`evidence_delivery_note_length_check`, `evidence_dedupe_key_non_empty_check`.

Indexes (separate concurrent migrations): `work_link_scope_list_idx`,
`work_link_story_idx`, `work_link_issue_lookup_idx`,
`work_link_iteration_lookup_idx`, `work_link_release_lookup_idx`,
`evidence_scope_list_idx`, `evidence_story_idx`, `evidence_run_lookup_idx`,
`evidence_issue_lookup_idx`.

### Stage gate (`v01.0097_gate`–`v01.0104_gate_remediation`)

#### `collab.gate` (increment `v01.0097_gate`)

One row per requirement stage check attempt (round). A gate freezes the stage
gate configuration snapshot, the role/user roster, and the submitted proof at
the time of submission; later template edits do not affect an existing round.
Columns: shared columns, `subject_kind` (`requirement`), `subject_id`,
`stage`, `round` (starts at 1), `template_id`, `template_version`,
`template_rev`, `status` (`pending`, `partially_passed`, `passed`, `returned`,
`rejected`, `exempt`, `paused`, `superseded`), `source` (`votes`, `exempt`),
`basis`, `created_by_kind` (`user`, `agent`), `submitted_by_user`,
`actual_executor_user_id` (`v01.0104_gate_remediation`, nullable; recorded
human executor for agent submissions; human submissions are imputed from the
submitter), `snapshot`, `roster`, `proof` (JSON objects), `return_to` (`''`,
`current`, `previous`), `returned_stage`, `next_executable_stage`,
`outcome_reason`, `decided_by`, `decided_at`, and `previous_gate_id` (links a
resubmission round to the prior round).
Constraints: `gate_subject_kind_check`, `gate_stage_format_check`,
`gate_round_positive_check`, `gate_template_refs_check`, `gate_status_check`,
`gate_source_check`, `gate_basis_length_check`, `gate_return_to_check`,
`gate_returned_stage_length_check`, `gate_next_stage_length_check`,
`gate_outcome_reason_length_check`, `gate_created_by_kind_check`,
`gate_snapshot_object_check`, `gate_roster_object_check`,
`gate_proof_object_check`, `gate_decided_pair_check`, and
`gate_round_unique` (`UNIQUE (tenant_id, subject_kind, subject_id, stage,
round)`).

#### `collab.vote` (increment `v01.0098_vote`)

One checker vote per gate round. Votes of a returned or rejected round remain
immutable history on their gate row. Columns: shared columns, `gate_id`,
`user_id`, `round`, `result` (`pass`, `return`, `reject`), `reason`, `proof`
(JSON object), `separation_of_duties` (boolean, default true), `sod_override`
(boolean, default false), and `sod_override_basis` (`TEXT NOT NULL DEFAULT ''`,
added by `v01.0104_gate_remediation`; records the pinned config basis
`stage_gate.separation_of_duties=false` when overridden). Constraints: `vote_round_positive_check`,
`vote_result_check`, `vote_reason_length_check`,
`vote_reason_required_check` (`result = 'pass'` or non-blank reason),
`vote_proof_object_check`, `vote_sod_override_check` (`sod_override` only when
`separation_of_duties` is false), `vote_gate_user_unique` (`UNIQUE (tenant_id,
gate_id, user_id)`), and `vote_non_empty_check`.

Indexes (separate concurrent migrations): `gate_scope_list_idx` and
`vote_scope_list_idx` on `(tenant_id, scope_kind, scope_key, updated_at DESC,
id)`; `gate_subject_list_idx` on `(tenant_id, subject_kind, subject_id, stage,
round DESC)`; partial unique `gate_active_unique` on `(tenant_id, subject_kind,
subject_id, stage) WHERE status IN ('pending', 'partially_passed')`;
`vote_gate_list_idx` on `(tenant_id, gate_id, created_at ASC, id)`.

### Execution merge-back (`v01.0105_merge_back`)

#### `collab.merge_back`

Execution-owned merge-back state and evidence for a patch/temporary release.
It is stored separately from `collab.release` so local merge evidence never
overwrites demand-side master fields. One row per `(tenant_id, release_id)` is
maintained with monotonic `status` (`pending` → `merged` → `verified`) and the
evidence required for `merged`/`verified`.

| Column | Type | Rules |
| --- | --- | --- |
| `release_id` | `UUID` | Required; unique per tenant (`merge_back_release_unique`). References `collab.release` by ID without a database foreign key. |
| `source_branch` | `TEXT` | Required; 1–255 characters (`merge_back_branches_check`). |
| `target_branch` | `TEXT` | Required; 1–255 characters; must match the release `main_branch` for close/acceptance gates. |
| `commit_sha` | `TEXT` | Nullable; when present must match `^[0-9a-fA-F]{7,64}$` (`merge_back_commit_sha_check`); required for `merged`/`verified`. |
| `pr_id` | `UUID` | Nullable; required for `merged`/`verified`. |
| `status` | `TEXT` | Required, default `pending`; one of `pending`, `merged`, `verified` (`merge_back_status_check`). |
| `proof_json` | `JSONB` | Nullable object; required for `merged`/`verified` (`merge_back_evidence_required_check`). |

`merge_back_evidence_required_check` enforces that `merged` and `verified` rows
carry commit, PR, and proof evidence. `merge_back_scope_list_idx` follows the
state-recency list convention for scoped queries. The match
`(tenant_id, release_id)` and shared `(tenant_id, id)` identities are enforced
by unique constraints; there are no foreign keys or cascades.


### Acceptance (`v01.0107_acceptance`)

#### `collab.acceptance`

One row per acceptance stage/round attempt for a subject. Stage acceptance,
final overall acceptance, and user final confirmation are independent records,
separate from `collab.gate`; failed or rejected rounds are retained and
resubmission creates the next round linked through `previous_acceptance_id`.
The transactional write entry revalidates the subject, pinned template
snapshot, and resolved human assignees; there are no database foreign keys or
cascades.

| Column | Type | Rules |
| --- | --- | --- |
| `subject_kind` | `TEXT` | Required; `requirement` (`acceptance_subject_kind_check`). |
| `subject_id` | `UUID` | Required; application-validated to reference a requirement in the same tenant and scope. |
| `key` | `TEXT` | Required; matches `^[a-z][a-z0-9_-]{0,63}$` (`acceptance_key_format_check`). |
| `name` | `TEXT` | Required; 1–200 characters (`acceptance_name_length_check`). |
| `kind` | `TEXT` | Required; `stage_acceptance`, `final_acceptance`, or `user_final` (`acceptance_kind_check`). |
| `round` | `INTEGER` | Required; ≥ 1 (`acceptance_round_positive_check`); unique per `(tenant_id, subject_kind, subject_id, key, round)` (`acceptance_round_unique`). |
| `template_id` | `UUID` | Required; pinned template ID without a database foreign key. |
| `template_version`, `template_rev` | `BIGINT` | Required; both ≥ 1 (`acceptance_template_refs_check`). |
| `status` | `TEXT` | Required, default `pending`; one of `pending`, `passed`, `returned`, `rejected`, `exempt` (`acceptance_status_check`). |
| `source` | `TEXT` | Required, default `''`; resolution source (`designated`, `configured_role`, `configured_assignee`, `requirement_owner`, `project_lead`, `requirement_creator`); at most 128 characters (`acceptance_source_length_check`). |
| `assignee` | `UUID` | Nullable; primary resolved human assignee from `assignees`. |
| `assignees` | `JSONB` | Required, default `[]`; JSON array of canonical human user UUIDs (`acceptance_assignees_array_check`). |
| `roles` | `JSONB` | Required, default `[]`; JSON array of role codes (`acceptance_roles_array_check`). |
| `criteria` | `TEXT` | Required; 1–4000 characters (`acceptance_criteria_length_check`). |
| `evidence_required` | `BOOLEAN` | Required, default `false`. |
| `proof` | `JSONB` | Required, default `{}`; JSON object (`acceptance_proof_object_check`). |
| `return_to` | `TEXT` | Required, default `resubmit`; `resubmit` or a configured gate stage; at most 64 characters (`acceptance_return_to_length_check`). |
| `reason` | `TEXT` | Required, default `''`; at most 4000 characters (`acceptance_reason_length_check`). |
| `decided_by` | `UUID` | Nullable; actual human acceptor. |
| `decided_at` | `TIMESTAMPTZ` | Nullable; must be set together with `decided_by` (`acceptance_decided_pair_check`). |
| `baseline_id` | `UUID` | Nullable; confirmed baseline snapshot observed when the round was opened. |
| `baseline_no` | `BIGINT` | Nullable; when present ≥ 1 (`acceptance_baseline_no_check`). |
| `previous_acceptance_id` | `UUID` | Nullable; links a resubmitted round to the previous returned/rejected round. |
| `created_by_kind` | `TEXT` | Required, default `user`; `user` or `agent` (`acceptance_created_by_kind_check`). |

The shared scope check (`acceptance_scope_check`) enforces tenant, workspace,
and project scope shapes; `acceptance_rev_check` enforces `rev >= 1`.
`acceptance_tenant_id_id_key` provides the shared `(tenant_id, id)` identity.
There are no explicit indexes beyond the primary key and unique constraints;
list queries use the acceptance scope columns and `updated_at DESC, id DESC`
ordering.

### Split (`v01.0108_split_01`)

The split migration adds the storage foundation for requirement -> epic ->
story -> main issue splitting. It is an isolated increment: none of the
existing legacy tables, constraints, or rows are altered. Ownership, source
revision, permissions, and scope of the source, template, baseline, agents,
and target objects are revalidated by the transactional write entry. There are
no database foreign keys or cascades.

Three columns are direct derivations from the split.v1 contract payloads:
`split_batch.include_children` persists the batch request toggle so retries and
reads observe the same snapshot inputs; `split_node.original_fields` stores the
initial agent or manual proposal and `split_node.diff` stores the edited field
delta for node audit; `split_progress.subject_id` names the source object a
progress projection belongs to (`id` remains the row's stable primary key).
The `split_node` parent, ownership, commit-freeze, and child-delete invariants,
and same-tenant/scope batch references on `split_attempt`, `split_receipt`, and
`split_origin`, are enforced by triggers because they require cross-row reads;
all other rules are table constraints.

#### `collab.split_batch`

One row per split batch, holding the pinned source snapshot inputs, selected
layer steps, draft/review tree, and committed result.

| Column | Type | Rules |
| --- | --- | --- |
| `actor` | `UUID` | Required actor UUID that initiated the batch. |
| `source_kind` | `TEXT` | Required; `requirement`, `epic`, or `story` (`split_batch_source_kind_check`). |
| `source_id` | `UUID` | Required; source object ID, revalidated by the write entry. |
| `source_rev` | `BIGINT` | Required; ≥ 1 (`split_batch_source_rev_check`). |
| `baseline_id` | `UUID` | Required; baseline snapshot observed at creation. |
| `template_rev` | `BIGINT` | Required; ≥ 1 (`split_batch_template_rev_check`). |
| `snapshot_hash` | `TEXT` | Required; 1–128 characters (`split_batch_snapshot_hash_check`). |
| `steps` | `JSONB` | Required, default `[]`; JSON array of `{kind, agent_id, profile_id?, generation?, model?, template_digest?, policy_rev?}` layer steps (`split_batch_steps_array_check`); external bindings keep the server-owned snapshot. |
| `status` | `TEXT` | Required, default `draft`; one of `draft`, `generating`, `review`, `committed`, `failed` (`split_batch_status_check`). |
| `tree_hash` | `TEXT` | Required, default `''`; at most 128 characters (`split_batch_tree_hash_check`); non-blank when committed. |
| `include_children` | `BOOLEAN` | Required, default `false`; persists the batch request child-inclusion toggle. |
| `confirmed_by` | `UUID` | Nullable; human confirmer; must be set together with `confirmed_at` (`split_batch_confirmed_pair_check`). |
| `confirmed_at` | `TIMESTAMPTZ` | Nullable; confirmation time paired with `confirmed_by`. |
| `result` | `JSONB` | Nullable; `NULL` or a JSON array of `{local_id, kind, id, code, parent_id}` commit results (`split_batch_result_array_check`). |
| `executor` | `TEXT` | Required, default `local`; `local` or `external` (`split_batch_executor_check`); immutable after creation. |
| `generation` | `BIGINT` | Required, default `0`; `local` must be `0`, `external` must be ≥ 1 (`split_batch_generation_check`), monotonic across binding snapshots. |

`split_batch_committed_check` requires a committed batch to carry both
confirmation fields, a non-null result, and a non-blank `tree_hash`. The shared
scope check (`split_batch_scope_check`) and `split_batch_rev_check` apply to
every split table. There are no explicit indexes beyond the primary key and
unique constraints `split_batch_pkey` and `split_batch_tenant_id_id_key`.

#### `collab.split_node`

One editable node of a split batch tree. `split_node_batch_local_unique` on
`(tenant_id, scope_kind, scope_key, batch_id, local_id)` makes `local_id` unique
inside a batch.

| Column | Type | Rules |
| --- | --- | --- |
| `batch_id` | `UUID` | Required; owning batch in the same tenant and scope (enforced by `split_node_guard`). |
| `local_id` | `TEXT` | Required; 1–64 trimmed characters (`split_node_local_id_check`). |
| `parent_local_id` | `TEXT` | Nullable; 1–64 trimmed characters, not equal to `local_id` (`split_node_parent_local_id_check`, `split_node_parent_not_self_check`); must exist in the same batch by `split_node_parent_check`. |
| `kind` | `TEXT` | Required; `epic`, `story`, `issue`, or `sub_issue` (`split_node_kind_check`). |
| `fields` | `JSONB` | Required, default `{}`; JSON object of editable node fields (`split_node_fields_object_check`). |
| `reason` | `TEXT` | Required, default `''`; at most 4000 characters (`split_node_reason_length_check`). |
| `origin` | `TEXT` | Required, default `manual`; `manual` or `agent` (`split_node_origin_check`). |
| `attempt_id` | `UUID` | Nullable; agent attempt that proposed the node. |
| `edited` | `BOOLEAN` | Required, default `false`; whether a person edited the node after generation. |
| `original_fields` | `JSONB` | Required, default `{}`; JSON object holding the initial proposal for edit audit (`split_node_original_fields_object_check`). |
| `diff` | `JSONB` | Required, default `{}`; JSON object holding the edited field delta (`split_node_diff_object_check`). |
| `target_id` | `UUID` | Nullable; created target object ID after commit. |

#### `collab.split_attempt`

One agent candidate attempt per batch, step, and attempt number.
`split_attempt_batch_step_attempt_unique` covers
`(tenant_id, scope_kind, scope_key, batch_id, step, attempt)`.

| Column | Type | Rules |
| --- | --- | --- |
| `batch_id` | `UUID` | Required; owning batch in the same tenant and scope (`split_attempt_batch_check`). |
| `step` | `TEXT` | Required; `epic`, `story`, `issue`, or `sub_issue` (`split_attempt_step_check`). |
| `attempt` | `INTEGER` | Required; ≥ 1 (`split_attempt_attempt_positive_check`). |
| `agent_id` | `UUID` | Required; candidate agent. |
| `task_id` | `UUID` | Nullable; dispatched task. |
| `run_id` | `UUID` | Nullable; executing agent run; indexed by `split_attempt_run_idx`. |
| `input_hash` | `TEXT` | Required; 1–128 characters (`split_attempt_input_hash_check`). |
| `output_hash` | `TEXT` | Required, default `''`; at most 128 characters (`split_attempt_output_hash_check`). |
| `status` | `TEXT` | Required, default `pending`; one of `pending`, `running`, `succeeded`, `failed`, `cancelled`, `superseded` (`split_attempt_status_check`). |
| `deadline` | `TIMESTAMPTZ` | Required; layer deadline. |
| `error_code` | `TEXT` | Required, default `''`; at most 64 characters (`split_attempt_error_code_length_check`), for example `AGENT_INVALID_OUTPUT`, `AGENT_TIMEOUT`, `AGENT_FAILED`. |
| `executor` | `TEXT` | Required, default `local`; `local` or `external` (`split_attempt_executor_check`). |
| `profile_id` | `TEXT` | Nullable; external profile binding, 1–128 trimmed characters. |
| `generation` | `BIGINT` | Required, default `0`; external binding generation ≥ 1. |
| `model` | `TEXT` | Required, default `''`; external model snapshot, 1–128 trimmed characters. |
| `template_digest` | `TEXT` | Required, default `''`; external template digest snapshot, 1–128 trimmed characters. |
| `policy_rev` | `BIGINT` | Required, default `0`; external binding policy revision ≥ 1. |
| `call_id` | `UUID` | Nullable; unique external call identifier (`split_attempt_call_id_unique`). |

#### `collab.split_receipt`

Idempotency receipt for split mutations.
`split_receipt_actor_operation_key_unique` covers
`(tenant_id, scope_kind, scope_key, actor, operation, key)`.

| Column | Type | Rules |
| --- | --- | --- |
| `actor` | `UUID` | Required; acting user or agent. |
| `operation` | `TEXT` | Required; 1–200 characters (`split_receipt_operation_check`). |
| `key` | `TEXT` | Required; 1–128 characters (`split_receipt_key_check`). |
| `request_hash` | `TEXT` | Required; 1–128 characters (`split_receipt_request_hash_check`). |
| `batch_id` | `UUID` | Nullable; related batch in the same tenant and scope when set (`split_receipt_batch_check`). |
| `response` | `JSONB` | Required, default `{}`; JSON object replay payload (`split_receipt_response_object_check`). |

#### `collab.split_origin`

Origin fingerprint mapping a created target object back to its source parent
and baseline, preventing duplicate creation across retries and batches.

| Column | Type | Rules |
| --- | --- | --- |
| `parent_kind` | `TEXT` | Required; `requirement`, `epic`, `story`, or `issue` (`split_origin_parent_kind_check`). |
| `parent_id` | `UUID` | Required; source parent object. |
| `baseline_id` | `UUID` | Required; baseline observed for the origin. |
| `kind` | `TEXT` | Required; `epic`, `story`, `issue`, or `sub_issue` (`split_origin_kind_check`). |
| `fingerprint` | `TEXT` | Required; 1–128 characters (`split_origin_fingerprint_check`). |
| `target_id` | `UUID` | Required; created target object; indexed by `split_origin_target_idx`. |
| `batch_id` | `UUID` | Required; creating batch in the same tenant and scope (`split_origin_batch_check`). |
| `local_id` | `TEXT` | Required; 1–64 characters (`split_origin_local_id_check`). |

`split_origin_parent_unique` on `(tenant_id, scope_kind, scope_key,
parent_kind, parent_id, baseline_id, kind, fingerprint)` prevents duplicate
origins; `split_origin_batch_local_unique` on `(tenant_id, scope_kind,
scope_key, batch_id, local_id)` maps a node to at most one target.
`split_origin_source_idx` indexes the source lookup path.

#### `collab.split_policy`

Per-template split policy. `split_policy_template_rev_unique` covers
`(tenant_id, scope_kind, scope_key, template_id, rev)`; `rev` is the policy
revision, so multiple versions of the same template coexist and historical
versions are located by `(template_id, rev)` or in `rev` order.

| Column | Type | Rules |
| --- | --- | --- |
| `template_id` | `UUID` | Required; owning template, revalidated by the write entry. |
| `config` | `JSONB` | Required, default `{}`; JSON object with `enabled`, `agents`, `story_to_epic`, and `epic_to_requirement` (`split_policy_config_object_check`). |

#### `collab.split_progress`

Projected split progress for a requirement or epic at a baseline.
`split_progress_target_unique` covers
`(tenant_id, scope_kind, scope_key, kind, subject_id, baseline_id)`.

| Column | Type | Rules |
| --- | --- | --- |
| `kind` | `TEXT` | Required; `requirement` or `epic` (`split_progress_kind_check`). |
| `subject_id` | `UUID` | Required; source object the progress belongs to. |
| `baseline_id` | `UUID` | Required; baseline the projection was computed for. |
| `value` | `TEXT` | Required, default `''`; one of `''`, `pending`, `draft`, `in_progress`, `active`, `blocked`, `done` (`split_progress_value_check`). |
| `source_event` | `UUID` | Nullable; event that last changed the projection. |
| `policy_rev` | `BIGINT` | Required, default `0`; ≥ 0 (`split_progress_policy_rev_check`). |

Split index migrations: `split_attempt_run_idx` on
`collab.split_attempt (run_id)`, `split_origin_target_idx` on
`collab.split_origin (tenant_id, scope_kind, scope_key, kind, target_id)`, and
`split_origin_source_idx` on
`collab.split_origin (tenant_id, scope_kind, scope_key, parent_kind,
parent_id, baseline_id)`.

### Split external executor (`v01.0112_split_d7m1`)

The D7m1 increment adds the external executor and server-owned step binding
snapshot to split storage without rewriting existing rows: every pre-existing
batch and attempt reads as `local` with generation `0` and empty binding
snapshot. `split_attempt_binding_check` enforces the two shapes in the database:
a `local` attempt has no profile, all snapshot fields zero/empty and no
`call_id`; an `external` attempt requires a non-blank profile, generation ≥ 1,
model, template digest, policy revision ≥ 1, a unique `call_id`, and null
`task_id`/`run_id` because external execution never links a local task or run.
`split_batch_generation_check` keeps local batches at generation `0` and
external batches at generation ≥ 1.

#### `collab.split_llm_config`

One shared configuration row storing only the external LLM switch, monotonic
generation and a non-secret digest; no endpoint, key, or credential is stored.

| Column | Type | Rules |
| --- | --- | --- |
| `name` | `TEXT` | Required primary key (`split_llm_config_pkey`); always `current` (`split_llm_config_name_check`). |
| `enabled` | `BOOLEAN` | Required, default `false`; external switch. |
| `generation` | `BIGINT` | Required, default `0`; when enabled must be ≥ 1 (`split_llm_config_generation_check`). |
| `digest` | `TEXT` | Required, default `''`; non-blank when enabled, at most 128 characters (`split_llm_config_digest_check`); non-secret config digest. |
| `rev` | `BIGINT` | Required, default `1`; ≥ 1 (`split_llm_config_rev_check`). |
| `created_at`, `updated_at` | `TIMESTAMPTZ` | Required, default `now()`. |

The up migration seeds the single disabled row `('current', false, 0, '', 1)`.
The down migration preflights external batches, external attempts, and an
enabled `split_llm_config` row and raises SQLSTATE `23514` when any exist;
shutting down, cancelling, and verifying terminal external work is an
operational prerequisite before rollback. An empty/legacy database rolls back
to the pre-D7m1 schema with existing data unchanged.

### People organization (`v01.0040_people_org`)

#### `collab.org`

Organization container bound to a tenant, workspace, or project scope.

| Column | Type | Rules |
| --- | --- | --- |
| `name` | `TEXT` | Required; trimmed non-empty, at most 200 characters. |
| `state` | `TEXT` | `active` (default) or `archived`. |

Constraints: `org_state_check`, `org_non_empty_check`.

Indexes (separate concurrent migrations): `org_scope_list_idx`.

#### `collab.org_member`

User membership and role assignment inside an organization.

| Column | Type | Rules |
| --- | --- | --- |
| `org_id` | `UUID` | Required; application-validated to reference an org in the same tenant. |
| `user_id` | `UUID` | Required; application-validated as an active tenant member on add. |
| `role` | `TEXT` | Required, non-blank; normalized role key. |
| `rank` | `INTEGER` | Required, default `0`; `rank >= 0`, ascending resolution order. |
| `is_primary` | `BOOLEAN` | Required, default `false`; at most one primary member per `(tenant_id, org_id, role)`. |

Constraints: `org_member_user_role_unique` (`UNIQUE (tenant_id, org_id, user_id, role)`),
`org_member_rank_non_negative_check`, `org_member_non_empty_check`.

Indexes (separate concurrent migrations): `org_member_scope_list_idx`;
`org_member_org_idx` on `(tenant_id, org_id, role, rank, id)`; partial unique
`org_member_primary_idx` on `(tenant_id, org_id, role) WHERE is_primary`.

#### `collab.binding`

Scope-to-organization role binding used by the resolution engine. At most one
active binding per `(tenant_id, scope_kind, scope_key, role)`.

| Column | Type | Rules |
| --- | --- | --- |
| `org_id` | `UUID` | Required; organization scope must cover the binding scope and the organization must be active (application-validated under row lock). |
| `role` | `TEXT` | Required, non-blank. |
| `mode` | `TEXT` | `primary`, `all` (default), `any`, or `sequential`. |
| `state` | `TEXT` | `active` (default) or `archived`. |

Constraints: `binding_state_check`, `binding_mode_check`,
`binding_non_empty_check`.

Indexes (separate concurrent migrations): `binding_scope_list_idx`; partial
unique `binding_active_scope_role_idx` on
`(tenant_id, scope_kind, scope_key, role) WHERE state = 'active'`;
`binding_org_idx` on `(tenant_id, org_id, state)`.

#### `collab.nomination`

Explicit requirement-level (or task-level) person nomination for a role.

| Column | Type | Rules |
| --- | --- | --- |
| `req_id` | `UUID` | Required; requirement or task stable ID. |
| `role` | `TEXT` | Required, non-blank. |
| `user_id` | `UUID` | Required; application-validated as an active tenant member. |
| `state` | `TEXT` | `active` (default) or `archived`; removed assignments are soft-archived to keep revisions monotonic. |
| `position` | `INTEGER` | Required, default `0`; `position >= 0`, ascending resolution order. |

Constraints: `nomination_req_role_user_unique`
(`UNIQUE (tenant_id, req_id, role, user_id)`), `nomination_non_empty_check`,
`nomination_state_check`, `nomination_position_non_negative_check`.

Indexes (separate concurrent migrations): `nomination_scope_list_idx`;
`nomination_req_role_idx` on
`(tenant_id, req_id, role, state, position, created_at, id)`.

### Handover domain (`v01.0050_handover`–`v01.0057_recipient_actor_list_idx`)

The handover slice adds two tables. `handover` carries the shared metadata
columns and scope rules; `recipient` is a child table that still carries the
full shared metadata columns and scope checks.

#### `collab.handover` (increment `v01.0050_handover`)

A handover order over one subject object, freezing the requested target state
and the candidate field snapshot while recipients decide. Not a foreign-key
child of `requirement`; subject ownership and scope are re-checked by the
service inside the transaction.

| Column | Type | Rules |
| --- | --- | --- |
| `created_by_kind` | `TEXT` | Required; `user` or `agent`. |
| `subject_kind` | `TEXT` | Required; one of `requirement`, `epic`, `story` (slug format). |
| `subject_id` | `UUID` | Required; target subject stable ID. |
| `from_state` | `TEXT` | Required; source state code (slug format). |
| `to_state` | `TEXT` | Required; requested target state code (slug format). |
| `status` | `TEXT` | Required, default `pending`; one of `pending`, `partially_accepted`, `accepted`, `rejected`, `revoked`. |
| `comment` | `TEXT` | Required, default `''`; optional initiator comment. |
| `candidate_json` | `JSONB` | Required, default `{}`; JSON object snapshot of the target-state candidate fields (`title`, `owner`, `priority`, `values`). |
| `close_reason` | `TEXT` | Required, default `''`; reason supplied for reject or revoke. |
| `accepted_at` | `TIMESTAMPTZ` | Nullable; set when all recipients accepted. |
| `closed_at` | `TIMESTAMPTZ` | Nullable; set when the order reaches a terminal status. |
| `remind_count` | `INTEGER` | Required, default `0`; `>= 0`; number of remind actions applied. |
| `last_reminded_at` | `TIMESTAMPTZ` | Nullable; timestamp of the last remind action for rate limiting. |

Constraints: `handover_created_by_kind_check`, `handover_subject_kind_check`,
`handover_state_format_check`, `handover_status_check`,
`handover_candidate_object_check`, `handover_close_reason_check`,
`handover_accepted_time_check`, `handover_closed_time_check`, and
`handover_remind_count_non_negative_check` (`remind_count >= 0`).

Indexes (separate concurrent migrations): `handover_scope_list_idx` on
`(tenant_id, scope_kind, scope_key, status, updated_at DESC, id)`; partial
unique `handover_subject_active_idx` on `(tenant_id, subject_kind, subject_id)
WHERE status IN ('pending', 'partially_accepted')` (one active order per
subject); `handover_creator_list_idx` on
`(tenant_id, created_by, status, updated_at DESC, id)`; and
`handover_subject_list_idx` on
`(tenant_id, subject_kind, subject_id, updated_at DESC, id)`.

#### `collab.recipient` (increment `v01.0051_recipient`)

Frozen recipient roster and per-recipient decision for a handover order.

| Column | Type | Rules |
| --- | --- | --- |
| `handover_id` | `UUID` | Required; owning handover in the same tenant. |
| `kind` | `TEXT` | Required; `user` or `agent`. |
| `id_ref` | `UUID` | Required; recipient subject ID (user or agent stable ID). |
| `decision` | `TEXT` | Required, default `pending`; one of `pending`, `accepted`, `rejected`, `invalidated`. |
| `reason` | `TEXT` | Required, default `''`; optional decision reason. |
| `decided_at` | `TIMESTAMPTZ` | Nullable; set when the recipient decided. |
| `position` | `INTEGER` | Required, default `0`; `>= 0`; frozen roster order. |

Constraints: `recipient_handover_actor_unique`
(`UNIQUE (tenant_id, handover_id, kind, id_ref)`), `recipient_kind_check`,
`recipient_decision_check`, `recipient_position_non_negative_check`.

Indexes (separate concurrent migrations): `recipient_handover_idx` on
`(tenant_id, handover_id, position, id)`; `recipient_actor_list_idx` on
`(tenant_id, kind, id_ref, decision, handover_id)`.
### Planning master (`v01.0063_planning_master`)

#### `collab.iteration`

Iteration master data and sync state.

| Column | Type | Rules |
| --- | --- | --- |
| `name` | `TEXT` | Required, trimmed non-empty, at most 200 characters. |
| `goal` | `TEXT` | Required, default `''`, at most 2000 characters. |
| `start_at`, `end_at` | `TIMESTAMPTZ` | Required; `end_at > start_at`. |
| `state` | `TEXT` | `plan` (default), `in_progress`, `completed`, or `cancelled`. |
| `source_version` | `BIGINT` | Required, default `1`, `>= 1`. |
| `sync_status` | `TEXT` | Default `pending`; `pending`, `success`, `failed`, or `skipped_stale`. |
| `sync_event_id` | `UUID` | Nullable event reference. |
| `synced_at` | `TIMESTAMPTZ` | Nullable; first successful sync time, preserved across updates/transitions/archive. |
| `archived_at` | `TIMESTAMPTZ` | Nullable soft archive time. |

Constraints: `iteration_state_check`, `iteration_window_check`,
`iteration_source_version_check`, `iteration_sync_status_check`,
`iteration_name_non_empty_check`, `iteration_goal_length_check`,
`iteration_non_empty_check`.

Indexes (separate concurrent migrations): `iteration_scope_list_idx`.

#### `collab.iteration_requirement`

Ordered requirement associations for an iteration. Uniqueness on
`(tenant_id, iteration_id, requirement_id)` is enforced by
`iteration_requirement_unique`; no duplicate unique index migration exists.

| Column | Type | Rules |
| --- | --- | --- |
| `iteration_id` | `UUID` | Required, non-nil; application-validated in the same tenant and transaction. |
| `requirement_id` | `UUID` | Required, non-nil; validated by the authoritative requirement reader inside the write transaction. |
| `position` | `INTEGER` | Required, default `0`, `position >= 0`. |

Constraints: `iteration_requirement_unique`, `iteration_requirement_position_non_negative_check`,
`iteration_requirement_non_empty_check`.

Indexes (separate concurrent migrations): `iteration_requirement_scope_list_idx`;
`iteration_requirement_req_idx` on `(tenant_id, requirement_id)`.

#### `collab.release`

Release master data, hierarchy, merge-back and sync state.

| Column | Type | Rules |
| --- | --- | --- |
| `number` | `TEXT` | Required, trimmed non-empty, at most 64 characters; unique per tenant (`release_number_uniq`). |
| `name` | `TEXT` | Required, default `''`, at most 200 characters. |
| `kind` | `TEXT` | Required; `major`, `patch`, or `temp`. Non-major kinds require `parent_id`. |
| `parent_id` | `UUID` | Nullable parent release; not self (`release_parent_not_self_check`); same-tenant containment, readability and no-cycle checks are application-validated under row locks. |
| `main_branch`, `target_branch` | `TEXT` | Required, trimmed non-empty, at most 255 characters. |
| `must_merge` | `BOOLEAN` | Required, default `false`. |
| `state` | `TEXT` | `plan` (default), `in_development`, `pending_publish`, `published`, `closed`, or `cancelled`. |
| `published_at`, `closed_at` | `TIMESTAMPTZ` | Nullable lifecycle timestamps. |
| `merge_back_status` | `TEXT` | Default `pending`; `pending`, `merged`, or `verified`. |
| `source_version` | `BIGINT` | Required, default `1`, `>= 1`. |
| `sync_status` | `TEXT` | Default `pending`; `pending`, `success`, `failed`, or `skipped_stale`. |
| `sync_event_id` | `UUID` | Nullable event reference. |
| `synced_at` | `TIMESTAMPTZ` | Nullable; first successful sync time, preserved across updates/transitions/archive. |
| `archived_at` | `TIMESTAMPTZ` | Nullable soft archive time. |

Constraints: `release_kind_check`, `release_parent_required_check`,
`release_parent_not_self_check`, `release_state_check`,
`release_merge_back_status_check`, `release_number_non_empty_check`,
`release_name_length_check`, `release_branch_non_empty_check`,
`release_source_version_check`, `release_sync_status_check`,
`release_non_empty_check`.

Indexes (separate concurrent migrations): `release_scope_list_idx`;
`release_number_uniq`; `release_parent_idx`.

#### `collab.release_content`

Pinned release content references. Uniqueness on
`(tenant_id, release_id, kind, ref_id)` is enforced by `release_content_unique`;
no duplicate unique index migration exists.

| Column | Type | Rules |
| --- | --- | --- |
| `release_id` | `UUID` | Required, non-nil; application-validated in the same tenant and transaction. |
| `kind` | `TEXT` | Required; `baseline`, `change`, `story`, `fix`, or `iteration`. |
| `ref_id` | `UUID` | Required, non-nil; validated by the owning-domain reader inside the write transaction. |
| `position` | `INTEGER` | Required, default `0`, `position >= 0`. |

Constraints: `release_content_kind_check`, `release_content_unique`,
`release_content_position_non_negative_check`, `release_content_non_empty_check`.

Indexes (separate concurrent migrations): `release_content_scope_list_idx`;
`release_content_release_idx`; `release_content_ref_idx`.

### Sync and execution projection (`v01.0073_sync_projection`)

These tables are Multica-local sync bookkeeping and read-only projections of
execution master data; they hold no independent demand-side create entry.
Foreign keys and cascades are omitted per repository rules; tenant, scope,
reference and ordering checks are enforced by the transactional sync worker and
API guards. The worker also stores a per-object contiguous stream checkpoint in
the shared `collab.projection` table (`source = execution.iteration` or
`execution.release`, `last_seq` = contiguous processed sequence, `data` holding
the applied confirmed `baseline_refs`), so acknowledging a contiguous stale
event can advance transport ordering without overwriting the applied master;
a stale event that arrives across a missing sequence instead waits as pending
until the gap closes so the cursor never skips the missing predecessor. Manual
retries compare and advance `sync_record.rev` with `If-Match`; every result
commit is fenced against the monotonic outbox row `rev` claim token, which
advances on each claim and manual retry and is never reset, while
`outbox.attempt` remains the retry-cycle budget counter that may reset on a
manual retry. All requirement, parent, and content references are validated
before a first-consumption missing-sequence placeholder is written, so
rejected events leave no unverified association or content row. When a pending
`missing_event` or `missing_parent` delivery exhausts its retry cycle, the
worker quarantines it and updates the matching demand master row to
`sync_status='failed'` only when that event is still the row's current
`sync_event_id`.

#### `collab.sync_record`

Per-event sync delivery record, idempotency key and audit state.

| Column | Type | Rules |
| --- | --- | --- |
| `event_id` | `UUID` | Required; unique per tenant (`sync_record_event_unique`), stable across retries. |
| `object_type` | `TEXT` | Required, trimmed non-empty; `iteration` or `release`. |
| `object_id` | `UUID` | Required stable object ID. |
| `event_type` | `TEXT` | Required, trimmed non-empty. |
| `source_version` | `BIGINT` | Required, default `1`, `>= 1`. |
| `status` | `TEXT` | Default `pending`; `pending`, `success`, `failed`, or `skipped_stale`. |
| `attempt` | `INTEGER` | Required, default `0`, `>= 0`; includes the manual retry offset. |
| `attempt_offset` | `INTEGER` | Required, default `0`, `>= 0`; baseline attempt count preserved across manual retries. |
| `last_error` | `TEXT` | Nullable, at most 2000 characters. |
| `blocked_on` | `UUID` | Nullable event ID the record is waiting for. |
| `retry_reason` | `TEXT` | Nullable, 1-500 characters when present. |
| `retried_by`, `retried_at` | `UUID`, `TIMESTAMPTZ` | Nullable manual retry actor and time. |
| `scheduled_at` | `TIMESTAMPTZ` | Required, default `now()`. |
| `last_attempt_at`, `synced_at` | `TIMESTAMPTZ` | Nullable attempt and success times. |

Constraints: `sync_record_event_unique`, `sync_record_scope_check`,
`sync_record_rev_check`, `sync_record_status_check`,
`sync_record_attempt_non_negative_check`,
`sync_record_source_version_check`, `sync_record_non_empty_check`.

Indexes (separate concurrent migrations): `sync_record_scope_list_idx`.

`GET /sync` also exposes the normalized business `action` (`create`,
`change`, `complete`, `cancel`, `archive`) and `target_state`, derived at read
time from the immutable `collab.event.payload` snapshot for the same
`event_id` (`action` and `master.state`). This is a read-only join with no
columns added to `sync_record`; records without a resolvable event snapshot
omit both fields.

#### `collab.execution_iteration_projection`

Read-only multica-local projection of a demand iteration master.

| Column | Type | Rules |
| --- | --- | --- |
| `id` | `UUID` | Equals the demand-side iteration stable ID. |
| `name` | `TEXT` | Required, trimmed non-empty, at most 200 characters. |
| `goal` | `TEXT` | Required, default `''`, at most 2000 characters. |
| `requirement_ids` | `JSONB` | Required, default `[]`; JSON array of requirement IDs. |
| `start_at`, `end_at` | `TIMESTAMPTZ` | Required; `end_at > start_at`. |
| `state` | `TEXT` | Default `plan`; `plan`, `in_progress`, `completed`, or `cancelled`. |
| `source_version` | `BIGINT` | Required, default `1`, `>= 1`. |
| `source_updated_at` | `TIMESTAMPTZ` | Required, default `now()`. |
| `archived_at` | `TIMESTAMPTZ` | Nullable soft archive time. |
| `sync_status` | `TEXT` | Default `pending`; `pending`, `success`, `failed`, or `skipped_stale`. |
| `applied_source_version`, `applied_seq`, `observed_source_version` | `BIGINT` | Required, defaults `0`; `>= 0` ordering guards. |
| `stale_reason` | `TEXT` | Nullable; `missing_event` or `missing_parent`. |
| `pending_event_id` | `UUID` | Nullable event ID for the pending applied version. |
| `local` | `JSONB` | Required, default `{}`; JSON object holding execution-local fields that are never written back to the demand master. |

Constraints: `execution_iteration_projection_scope_check`,
`execution_iteration_projection_rev_check`,
`execution_iteration_projection_state_check`,
`execution_iteration_projection_window_check`,
`execution_iteration_projection_name_non_empty_check`,
`execution_iteration_projection_goal_length_check`,
`execution_iteration_projection_requirements_array_check`,
`execution_iteration_projection_source_version_check`,
`execution_iteration_projection_sync_status_check`,
`execution_iteration_projection_applied_check`,
`execution_iteration_projection_stale_reason_check`,
`execution_iteration_projection_local_object_check`.

Indexes (separate concurrent migrations):
`execution_iteration_projection_scope_list_idx`.

#### `collab.execution_release_projection`

Read-only multica-local projection of a demand release master.

| Column | Type | Rules |
| --- | --- | --- |
| `id` | `UUID` | Equals the demand-side release stable ID. |
| `number`, `name` | `TEXT` | Required; trimmed non-empty number up to 64 characters, name up to 200 characters. |
| `kind` | `TEXT` | Required; `major`, `patch`, or `temp`. Non-major kinds require `parent_id`. |
| `parent_id` | `UUID` | Nullable parent release ID; not self. |
| `main_branch`, `target_branch` | `TEXT` | Required, trimmed non-empty, at most 255 characters. |
| `must_merge` | `BOOLEAN` | Required, default `false`. |
| `content` | `JSONB` | Required, default `[]`; JSON array of pinned content references. |
| `state` | `TEXT` | Default `plan`; `plan`, `in_development`, `pending_publish`, `published`, `closed`, or `cancelled`. |
| `published_at`, `closed_at`, `archived_at` | `TIMESTAMPTZ` | Nullable lifecycle timestamps. |
| `source_version` | `BIGINT` | Required, default `1`, `>= 1`. |
| `source_updated_at` | `TIMESTAMPTZ` | Required, default `now()`. |
| `sync_status` | `TEXT` | Default `pending`; `pending`, `success`, `failed`, or `skipped_stale`. |
| `applied_source_version`, `applied_seq`, `observed_source_version` | `BIGINT` | Required, defaults `0`; `>= 0` ordering guards. |
| `stale_reason` | `TEXT` | Nullable; `missing_event` or `missing_parent`. |
| `pending_event_id` | `UUID` | Nullable event ID for the pending applied version. |
| `local` | `JSONB` | Required, default `{}`; JSON object holding execution-local fields that are never written back to the demand master. |

Constraints: `execution_release_projection_kind_check`,
`execution_release_projection_parent_required_check`,
`execution_release_projection_parent_not_self_check`,
`execution_release_projection_state_check`,
`execution_release_projection_number_non_empty_check`,
`execution_release_projection_name_length_check`,
`execution_release_projection_branch_non_empty_check`,
`execution_release_projection_content_array_check`,
`execution_release_projection_source_version_check`,
`execution_release_projection_sync_status_check`,
`execution_release_projection_applied_check`,
`execution_release_projection_stale_reason_check`,
`execution_release_projection_local_object_check`.

Indexes (separate concurrent migrations):
`execution_release_projection_scope_list_idx`.

## Relationship enforcement

The SQL files intentionally declare no `FOREIGN KEY` or `ON DELETE CASCADE`
constraints. Executable checks live in the database or in a non-bypassable
transactional write entry, never only in callers that happen to remember them.

### Event references (implemented in v01)

`collab.outbox.event_id`, `collab.inbox_event.event_id`, and
`collab.notice.event_id` are validated by the `BEFORE INSERT OR UPDATE OF
tenant_id, scope_kind, workspace_id, project_id, scope_key, event_id` triggers
`outbox_event_reference_check`, `inbox_event_event_reference_check`, and
`notice_event_reference_check`, all calling
`collab.validate_event_reference()`. The trigger:

1. Looks up `collab.event` by `(tenant_id, id)` using `FOR KEY SHARE`, so a
   concurrent delete of the target is blocked until the referencing write
   finishes.
2. Rejects a missing or cross-tenant event with SQLSTATE `23503`.
3. Requires the referencing row's scope to cover the event's scope:
   `tenant` covers every event in the same tenant; `workspace` covers events in
   that workspace and its projects; `project` covers only project-scoped events
   whose `workspace_id` and `project_id` both match. Matching only the leaf
   `project_id` is not sufficient. Out-of-scope references are rejected with
   SQLSTATE `23503`.
4. Rejects inserts and updates that change a scope or `event_id` into an
   invalid state; a rejected insert leaves no row and a rejected update leaves
   the original row unchanged.

A rejected write rolls back its statement and leaves zero rows behind. The
`event_append_only` trigger prevents deleting or mutating events, so valid
references cannot dangle.

### Split invariants (implemented in v01)

Five triggers enforce invariants that require cross-row reads without a
foreign key:

- `split_node_parent_check` (`BEFORE INSERT OR UPDATE OF parent_local_id,
  batch_id`, calling `collab.validate_split_node_parent()`) rejects a
  non-null `parent_local_id` unless the parent row exists in the same tenant,
  scope, and batch, with SQLSTATE `23503`.
- `split_node_guard` (`BEFORE INSERT OR UPDATE OR DELETE`, calling
  `collab.split_node_guard()`) rejects writes whose batch does not exist in the
  same tenant and scope with SQLSTATE `23503`; rejects changing a node's
  owning batch or scope with SQLSTATE `23514`; rejects deleting a node that
  still has children or changing a parent's `local_id` while children
  reference it with SQLSTATE `23514`; and rejects inserting, updating,
  or deleting a node whose batch status is `committed` with SQLSTATE `23514`.
  Committed trees are therefore frozen; the batch row itself must already carry
  confirmation fields, a result array, and a non-blank tree hash by
  `split_batch_committed_check`.
- `split_attempt_batch_check`, `split_receipt_batch_check`, and
  `split_origin_batch_check` (`BEFORE INSERT OR UPDATE`, calling
  `collab.validate_split_batch_reference()`) reject a non-null `batch_id`
  unless the batch exists in the same tenant and scope, with SQLSTATE `23503`.

All other split relationships (source and baseline ownership, template policy
ownership, origin targets, and progress projections) are revalidated by the
transactional write entry under compatible locks. Tenant, workspace, and
project scope shapes are enforced by every split table's `*_scope_check`; a
failed write leaves zero rows behind.

### Dynamic targets and later slices

`relation` (`src_kind/src_id`, `dst_kind/dst_id`) and `projection.id_ref` are
polymorphic and v01 does not yet validate them, because their target object
tables arrive in later slices. Each slice that introduces an object kind must
register its type, tenant+id lookup, and scope containment in an executable
check (a database trigger/constraint following the event-reference pattern, or
a non-bypassable transactional write entry that performs the same lookup and
validation under a compatible lock). The slice must ship conflict tests:
same-tenant success, cross-tenant rejection, out-of-scope rejection, dangling
target rejection (or explicit stale handling for upstream references), and zero
residue on failed writes. Later slices must validate the full scope hierarchy
(tenant, workspace, project), re-check upstream object ownership inside the
transaction, and never rely only on a leaf ID.

### Upstream read-only references

Upstream Multica identifiers (`issue`, `run`, upstream issue `comment`, upstream
issue `attachment`) are read-only references. On every write and every read
that materializes them, ownership, visibility, and workspace/project scope are
re-checked in the transaction. If the upstream object was deleted, is no longer
visible to the reader, or is outside the reader's scope, the reference becomes
`unavailable` / stale:

- details of the referenced object are hidden and existence is not leaked;
- there is no silent fallback and no automatic replacement with another object;
- deleting or invalidating an upstream object never cascades a delete to collab
  business objects that reference it.

`shared.ResolveUpstreamReference(found, visible, inScope)` collapses all three
stale causes to the same unavailable state, and
`shared.ReferenceDetailsVisible` returns false for it.

## Index strategy

Every explicit index in v01 is created and dropped concurrently:

- `v01.0002` through `v01.0024`, `v01.0026`, `v01.0031` through `v01.0039`,
  and `v01.0041` through `v01.0049`, `v01.0052` through `v01.0057`,
  `v01.0059` through `v01.0062`, `v01.0064` through `v01.0072`,
  `v01.0074` through `v01.0076`, `v01.0078` through `v01.0083`,
  `v01.0085` through `v01.0096`, `v01.0099` through `v01.0103`,
  `v01.0106_merge_back_scope_list_idx`, `v01.0109_split_attempt_run_idx`,
  `v01.0110_split_origin_target_idx`, and `v01.0111_split_origin_source_idx`
  (91 versions in total) each contain exactly one
  `CREATE [UNIQUE] INDEX CONCURRENTLY ... ON collab.<table> (...)` statement in
  `.up.sql` and one `DROP INDEX CONCURRENTLY IF EXISTS collab.<name>;` in
  `.down.sql`. Duplicate unique index versions `0042` and `0049` from the
  planning slice were removed because the table constraints
  `iteration_requirement_unique` and `release_content_unique` already enforce
  the same uniqueness; final planning numbers are `0064`–`0072`.
- The twenty-one transactional table migrations (`v01.0001_shared_foundation`,
  `v01.0025_template_config`, `v01.0027` through `v01.0030`,
  `v01.0040_people_org`, `v01.0050_handover`, `v01.0051_recipient`,
  `v01.0058_baseline_change_core`, `v01.0063_planning_master`,
  `v01.0073_sync_projection`, `v01.0077_epic_solution_core`,
  `v01.0084_story_delivery_core`, `v01.0097_gate`, `v01.0098_vote`,
  `v01.0104_gate_remediation`, `v01.0105_merge_back`, `v01.0107_acceptance`,
  `v01.0108_split_01`, and `v01.0112_split_d7m1`) contain no explicit
  index DDL.
- `LoadPlan` validates that every index DDL statement is concurrent, that the
  up and down directions of a concurrent-index version form a single-statement
  pair targeting the same schema and index name, and that the up statement does
  not use `IF NOT EXISTS`. It derives the cleanup registry via
  `ConcurrentIndexCleanups(plan)`.
- The runner executes concurrent-index migrations outside a transaction. Before
  running, and after a failed attempt, it inspects `pg_class`/`pg_index` for the
  registered schema/table/name:
  - no matching relation: proceed;
  - matching valid index: do not touch it; the up statement then fails on the
    name conflict, and the migration is not recorded;
  - matching `INVALID` index (for example left by an interrupted concurrent
    build): drop it and retry;
  - matching non-index relation or an index on another table: refuse to drop
    it and fail without altering it.
- On up failure, any leftover `INVALID` matching index is cleaned up with a
  cancellation-independent context; if recording the ledger row fails inside
  the running process, the newly built index is dropped. On down, the index is
  dropped outside a transaction and its ledger row is deleted in a following
  short transaction. A rerun after detected-failure cleanup resumes from the
  ledger.

### Interruption and manual reconciliation

`CREATE INDEX CONCURRENTLY` runs outside the ledger transaction, so a process
exit after a successful index build but before the `recordLedger` commit leaves
a valid index without its ledger row. This window is distinct from a failure the
runner can detect and clean up in-process; the runner does not automatically
recover it.

Safe reconciliation procedure:

1. Stop migration runners and pause application writes for the maintenance
   window before inspecting or changing concurrent-index state.
2. Compare `collab.schema_version` with `pg_class`, `pg_index`, and
   `pg_get_indexdef` for each index expected by the pending migration. Confirm
   schema, table, definition, uniqueness, and `indisvalid`.
3. Treat "valid matching index exists, migration ledger row missing" as an
   unresolved conflict. Both the first rerun and every later rerun preserve the
   valid index, report a name-conflict error, and leave the ledger unchanged;
   the runner never adopts or drops an index by name.
4. Only after a person verifies that the index definition matches the migration
   SQL and belongs to this migration, either record the exact migration ledger
   row or drop that verified index with `DROP INDEX CONCURRENTLY` and rerun the
   migration. Do not automate adoption or deletion based only on a matching
   index name.

## Strict object creation and rollback

- The base migration SQL uses bare `CREATE TABLE`, `CREATE FUNCTION`, and
  `CREATE TRIGGER` with no `IF NOT EXISTS` and no `OR REPLACE`. If an object
  name already exists, the statement fails and the whole transactional step
  rolls back: existing definitions and data are preserved, no other object from
  that step is created, and no ledger row is written.
- The ledger bootstrap creates `collab.schema_version` only when the `collab`
  schema is absent or when it is empty and has no ledger. If the schema exists
  without a ledger and already contains any relation or function/procedure,
  the runner fails with "refusing to adopt existing objects" before creating
  anything. An existing ledger must have exactly the three expected columns.
- The base `.down.sql` drops triggers, functions, and tables strictly (no
  `IF EXISTS`); it runs only for versions recorded in the ledger, so a
  pre-existing unmanaged object in an empty-ledger database is never dropped.
  Rollback removes the two functions and four triggers, then the nine shared
  tables in reverse dependency order, and retains the `collab` schema and the
  `schema_version` table as migration metadata.
- `v01.0108_split_01.down.sql` strictly drops the five split triggers, then
  the `split_node_guard`, `validate_split_node_parent`, and
  `validate_split_batch_reference` functions, then the seven split tables in
  reverse dependency order (`split_node`, `split_progress`, `split_origin`,
  `split_receipt`, `split_attempt`, `split_policy`, `split_batch`) with no
  `IF EXISTS` and no `CASCADE`. It does not touch any legacy table or row.
- `v01.0112_split_d7m1.down.sql` preflights `collab.split_batch` and
  `collab.split_attempt` for `executor = 'external'` rows and
  `collab.split_llm_config` for `enabled = true`, raising SQLSTATE `23514`
  before any DDL when external records remain. It then drops
  `collab.split_llm_config` and the D7m1 attempt/batch constraints and columns;
  pre-existing local rows remain identical.
- `v01.0063_planning_master.down.sql` preflights `collab.policy` before any
  table DDL: when non-UUID `subject_id` rows exist (for example valid role
  policies), it raises SQLSTATE `23514` with counts, a sample, and backup/restore
  or explicit export-and-remove guidance. It never deletes or rewrites policy
  rows, and the failed step rolls back with all planning tables and policy rows
  intact. Only after the preflight passes does it drop policy subject
  constraints, drop the four planning tables in reverse dependency order, and
  narrow `subject_id` back to `UUID` for rows that are all valid UUIDs. Event
  `trace_id` and `event_source_stream_seq_unique` are left to the event
  migration owner; `0001` eventually drops `collab.event` on full downgrade.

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
  `read_only`: local writes must not change them, ownership/visibility/scope is
  re-checked in the transaction, and stale references become unavailable as
  described above.
- A `fixed` version reference pins a specific version/ID and is never
  auto-replaced by a newer version. A `read_only_snapshot` records upstream
  version fields as observed.
- A `current_pointer` reference (for the requirement's current baseline) is an
  audited pointer. The pointer field and **all** fields it pins (`baseline_id`,
  `baseline_no`, `baseline_snapshot`) are excluded from `ImmutableFieldSet()`
  and may move only as a whole through the explicit audited baseline
  confirmation action. What is immutable is the confirmed baseline row and its
  snapshot: confirmed baselines are append-only, and their historical rows and
  snapshots never change. This is a wording/semantics clarification with no
  behavior change from the intended design.
- `ImmutableFieldSet()` lists the stable ID plus every field pinned by `fixed`
  and `read_only_snapshot` references; it excludes a `current_pointer` field
  and every field that pointer pins.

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
| `note` | collab | `id` / immutable | `owner_ref` (fixed; `owner_kind`, `owner_id`, `owner_version`) |
| `evidence` | collab | `id` / immutable | `evidence_ref` (fixed; `owner_kind`, `owner_id`, `owner_version`, `file_ref`, `checksum`) |

### Upstream discussion/files vs collab discussion/evidence

Upstream issue `comment` and `attachment` entries above are read-only snapshots
of Multica issue comments and attachments, identified by upstream UUIDs and
excluded from collab-owned mutation.

Collab-domain discussion and evidence are separate `note` and `evidence`
objects. They use collab-owned immutable stable IDs (`id`, not an upstream
UUID), a fixed reference (`owner_ref` / `evidence_ref`) to the owning collab
object kind, stable ID, and version, and for `evidence` immutable `file_ref`
and `checksum`. Their domain tables are not created in v01; the specs in
`shared/ids.go` are the binding contract for later `v01.Txx` slices, and tests
assert that the two domains stay distinct.

### Object registry extension convention

Future slices extend the registry in `shared/ids.go` as follows:

- Add a new `ObjectKind` constant; never reuse or rename an existing kind.
- Add an `ObjectSpec` entry to `objectSpecs` with owner (`collab` or
  `upstream_read_only`), immutable stable ID field/policy, and every version
  reference with mode and pinned fields. Use a fixed opaque UUID for
  collab-owned objects; use read-only upstream UUIDs and the stale-reference
  rule for upstream kinds.
- Register the kind in the spec tests (required kinds, target resolution, and
  immutable fields).
- When the slice adds the corresponding table, give it the shared columns,
  make its stable ID immutable, and add executable tenant/scope validation for
  references as described under "Relationship enforcement".

## Migration runner behavior

- Plan versions are derived from the SQL path under the migration root with
  `/` replaced by `.` (for example `v01.0001_shared_foundation`) and applied in
  lexicographic order.
- Every `.up.sql` must have a matching `.down.sql`; missing pairs, orphan down
  files, empty plans, and malformed concurrent-index statements are errors.
- `checksum` is the SHA-256 of `upSQL || 0x00 || downSQL`. Applied versions
  must form a prefix of the current plan with matching checksums, otherwise the
  run fails before changing anything.
- A dedicated session advisory lock (`0x434f4c4c41423031`) serializes collab
  migrations; it is separate from the core migration lock. The runner polls a
  non-blocking try-lock while waiting so a blocked contender does not hold an
  open statement snapshot that can deadlock `CREATE INDEX CONCURRENTLY`.
- Transactional migrations (the base migration, the template table increment,
  the `v01.0027`–`v01.0030` requirement-domain table increments, the
  `v01.0040` people-organization table increment, the `v01.0050`–`v01.0051`
  handover-domain table increments, the `v01.0058` baseline/change increment,
  the `v01.0063` planning master increment, the `v01.0073` sync/projection
  increment, the `v01.0077` epic/solution increment, the `v01.0084`
  story-delivery increment, the `v01.0097`–`v01.0098` stage-gate increments,
  `v01.0104_gate_remediation`, `v01.0105_merge_back`, `v01.0107_acceptance`,
  `v01.0108_split_01`, and `v01.0112_split_d7m1`) run their SQL and
  ledger insert/delete in one transaction.
  Concurrent-index migrations run their single statement outside a transaction
  and record or delete the ledger row in a short transaction, with
  invalid-index cleanup before and after as described under "Index strategy".
- `up --to <version>` applies through `<version>`; `down --to <version>` rolls
  back versions newer than `<version>`.
- Rolling back all versions leaves the `collab` schema and an empty
  `schema_version` table.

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

The SQL integration tests use `COLLAB_TEST_DATABASE_URL` (or `DATABASE_URL`
when it names a `collab_*_test` database). When both are unset the integration
tests are skipped; when a URL is set but its database name does not match
`collab_*_test`, the helper **fails** the test with a database-name mismatch
error instead of skipping or running destructively. Each test drops and
recreates only the `collab` schema in that isolated database.

```sh
COLLAB_TEST_DATABASE_URL='postgres://user:pass@localhost:5432/collab_local_test?sslmode=disable' \
  go test ./internal/collab/migrations -count=1
```

The integration suite verifies:

1. `up` creates the expected 46 business tables plus `schema_version`, their
   columns and constraints, the expected valid indexes (none invalid), five
   functions, nine triggers, and 112 ledger rows in order; a repeated `up`
   applies nothing. The schema test also covers fresh up/down/up, baseline
   upgrade, event compatibility before/after event migrations, policy UUID
   round trip, handover and requirement domains, the
   `v01.0063_planning_master` downgrade preflight and recovery drill, and the
   split_01 incremental upgrade, rollback, and re-upgrade against seeded
   legacy data and manual link creation.
2. Scope shapes, `rev`, and table-specific checks and unique constraints reject
   invalid rows and accept valid rows.
3. `event` rejects `UPDATE`, `DELETE`, and `TRUNCATE` with SQLSTATE `55000`.
4. Event-reference triggers accept same-tenant in-scope references (tenant,
   workspace covering workspace/project, project covering a project event in the
   same workspace and project) and reject cross-tenant, out-of-scope (including
   a project reference with the same project UUID under another workspace),
   wrong-direction (`project` covering workspace, `workspace` covering tenant),
   and dangling references with SQLSTATE `23503` on INSERT and UPDATE for all
   three referencing tables; rejected inserts leave no row and rejected updates
   leave the original row unchanged.
5. `down` removes the indexes, the 46 business tables, and all
   functions/triggers, leaves the ledger empty (schema retained), is repeatable,
   and can be followed by a fresh `up`; `down --to` keeps the targeted version.
   The split_01 acceptance test verifies that an incremental up to `v01.0107`,
   down to `v01.0107`, and re-up leaves every legacy table row count and
   content digest unchanged while split objects appear, disappear, and
   reappear.
6. A modified applied migration checksum or an unknown applied version blocks
   `up` and `down`.
7. Concurrent `up` runs serialize under the advisory lock without deadlocking
   or duplicating ledger rows.
8. Strict creation: a pre-existing compatible `policy` table with data or a
   pre-existing function causes `up` to fail while preserving definition and
   data, writing no ledger row and creating no other tables; `down` with an
   empty ledger does not drop them. A foreign schema without a ledger is
   refused and not adopted.
9. Concurrent-index failure handling: a failing unique index build leaves no
   ledger row and cleans the invalid index; a leftover invalid index is removed
   on retry and the index builds successfully; a valid same-name index or a
   same-name non-index table causes failure without being replaced or dropped.
   A valid matching index that exists without its ledger row (the interruption
   window after build and before ledger commit) blocks the first and repeated
   `up` attempts with a name conflict while preserving the index definition,
   validity, and ledger state; see "Interruption and manual reconciliation".

### CLI up/down smoke check

From `server/` with an isolated database URL:

```sh
export DATABASE_URL='postgres://user:pass@localhost:5432/collab_local_test?sslmode=disable'

go run ./cmd/migrate collab up
# expected: collab migration up complete: applied=112 rolled_back=0

psql "$DATABASE_URL" -Atc "
  SELECT table_name FROM information_schema.tables
  WHERE table_schema = 'collab' ORDER BY table_name;"
# expected: acceptance, attachment, baseline, binding, change_req, epic, event, evidence,
#           execution_iteration_projection, execution_release_projection,
#           gate, handover, import_map, inbox_event, iteration,
#           iteration_requirement, merge_back, nomination, note, notice, org, org_member,
#           outbox, policy, projection, recipient, relation, release,
#           release_content, request_key, requirement, review, schema_version,
#           solution, split_attempt, split_batch, split_llm_config, split_node,
#           split_origin, split_policy, split_progress, split_receipt, story,
#           sync_record, template, vote, work_link

psql "$DATABASE_URL" -Atc "
  SELECT count(*), min(version), max(version)
  FROM collab.schema_version;"
# expected: 112|v01.0001_shared_foundation|v01.0112_split_d7m1

go run ./cmd/migrate collab down
# expected: collab migration down complete: applied=0 rolled_back=112

psql "$DATABASE_URL" -Atc "
  SELECT count(*) FROM information_schema.tables
  WHERE table_schema = 'collab' AND table_name <> 'schema_version';"
# expected: 0

psql "$DATABASE_URL" -Atc "SELECT count(*) FROM collab.schema_version;"
# expected: 0

psql "$DATABASE_URL" -c "DROP SCHEMA IF EXISTS collab CASCADE;"
```

`go run ./cmd/migrate collab up --to v01.0001_shared_foundation` applies the
base table migration only; the equivalent `down --to
v01.0001_shared_foundation` rolls back newer versions and leaves the base
version applied.
