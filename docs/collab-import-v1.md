# Collaboration v1 Authorized Sample Mapping, Import, and Reverse Reconciliation

This document describes the server implementation of the authorized legacy
sample mapping, staged import, reverse reconciliation, cutover, fallback, and
rollback slice implemented in `server/internal/collabimport` and exposed by the
`collab-import` command in `server/cmd/collab-import`.

The import reuses upstream tenant, workspace, project, and user master data and
the collaboration v01 tables. It does not create a second set of master-data
tables, does not add a schema migration, and does not modify upstream master
data or collaboration history.

## Current source-format status

The production legacy source format and sample have not been delivered yet.
The importer therefore accepts a documented canonical synthetic format
(`collab_import_v1` sample plus `collab_import_authorization_v1` manifest) and
is exercised against an isolated PostgreSQL database with simulated
identities. A real legacy import and cutover must remain paused until the
upstream source format and an authorized sample are provided and mapped into
this canonical shape. Missing sample or authorization input always pauses
before any database write.

## Inputs

### Sample (`collab_import_v1`)

The sample contains only data on the authorized migration list:

- `teams`: legacy organizations with `old_id`, `name`, optional `scope_ref`
  (`tenant`, `workspace`, or `project`), `members`, and `bindings`.
- `members`: legacy member records carrying `user_ref`, `legacy_role`, `rank`,
  and `primary`.
- `bindings`: legacy team-role bindings carrying `legacy_role`, `mode`
  (`primary`, `all`, `any`, or `sequential`), and optional `scope_ref`. An
  omitted `scope_ref` inherits the owning team's resolved scope rather than
  widening the binding to tenant scope.
- `requirements`: legacy requirements with `old_id`, `project_ref`, `type`,
  `title`, `priority`, `owner_ref`, `state`, `values`, and nested `notes`,
  `reviews`, `baselines`, and `changes`.
- `edges`: requirement-to-requirement relations.
- `files`: attachment metadata and base64 `content_base64`.

Unknown JSON fields, malformed JSON, duplicate source old IDs, or format
mismatches block the run.

### Authorization manifest (`collab_import_authorization_v1`)

The manifest is the authorized migration list and real target-ID mapping. It
requires:

- `format`, `source`, `batch`, `operator_user_id`.
- `approved_by`, `approved_at`, `authorization_ref`, and `backup_ref`. Missing
  approval, authorization, or backup reference pauses the run before any write.
- `target`: `tenant_id`, `default_tenant_old_id`, real `workspaces[]` and
  `projects[]` mappings. The preflight verifies that every real ID exists,
  belongs to the target tenant, and that each project is contained in its
  mapped workspace.
- `users[]`: real user ID mapping. Each mapped user must exist and have active
  membership in the target tenant.
- `role_map`: explicit manual mapping from legacy roles to target role names.
  Legacy roles with no map entry quarantine their member/binding item and grant
  no permission. Known legacy role families (product, technical, development,
  test) are covered by this manual map rather than hardcoded.
- `authorized[]`: the only source objects eligible for import. Source objects
  outside this list are skipped and counted as unauthorized.
- `resolutions[]`: administrator adjudication for ambiguous mappings
  (`action: "map"` with `workspace_id`, `project_id`, or `user_id`) or removal
  from the authorized set (`action: "exclude"`). Excluded items are counted and
  imported without granting permission.
- optional `sample_sha256`: when present, the sample bytes must match.

The operator must be an active tenant admin. The preflight also runs the
`tenantmigrate` conflict inventory for the target tenant; any unresolved
conflict blocks the run before writes.

## Deterministic identity and preserved legacy keys

- Run identity: UUIDv5 over
  `collab-import/run/<tenant_id>/<source>/<batch>`.
- Imported object identity: UUIDv5 over
  `collab-import/object/<tenant_id>/<source>/<kind>/<old_id>`. Display fields
  are never part of the identity.
- Every imported object keeps its legacy key as
  `collab.import_map.old_id = "<kind>:<old_id>"`, preserving legacy
  project/team/object keys for idempotent reruns, reconciliation, and reverse
  mapping. Real project and workspace mapping keys stay in the authorization
  manifest and the immutable audit/event metadata.

## Staged import order

`apply` executes one transaction in the mandated order:

1. Organization (`team` -> `collab.org`).
2. People and roles (`member` -> `collab.org_member`).
3. Bindings (`binding` -> `collab.binding`).
4. Requirements and history (`requirement`, then `baseline`,
   `current_baseline`, `note`, `review`, `change`).
5. Edges and files (`edge` -> `collab.relation`, `file` ->
   `collab.attachment`).

The order is covered by tests that assert parent rows exist when children are
inserted. Non-unique scope or user mappings quarantine the dependent item for
administrator adjudication instead of guessing. Unknown roles, missing
templates, invalid states, invalid references, and rejected files quarantine
the item rather than creating partial permissions.

File checks require non-empty base64, at most 50 MB, matching declared size and
SHA-256, no SVG filename, declared media type, or actual SVG content
(regardless of extension, a generic `application/octet-stream` declaration, or
UTF-16/UTF-32 encoding), and a declared content type compatible with sniffed
content. SVG inspection streams the full decoded content, so long XML
declarations, comments, or whitespace cannot hide the root element. Valid
UTF-16/UTF-32 text is recognized for declared `text/*` types even when generic
sniffing reports `application/octet-stream`, while binary mismatches remain
rejected.

## Commands

`collab-import` uses `DATABASE_URL` pointing at the isolated target database.

| Command | Purpose |
| --- | --- |
| `plan --manifest F --sample F` | Read-only mapping preview and preflight. No rows, mappings, events, audit, or state are written. |
| `apply --manifest F --sample F` | Staged transactional import plus reverse reconciliation, trace event, audit record, and persisted state. |
| `reconcile --manifest F --sample F` | Read-only reverse reconciliation against the database; records a trace event and audit record and flags drift. |
| `cutover --close-writes` | Stops writes at the import boundary; old read path stays active. |
| `cutover --switch` | Runs incremental reconciliation and switches reads to the new path, or fails over to the old path. |
| `fallback` | Forces the failure path: writes closed, queue frozen, old read path active, new writes and audit preserved for replay. |
| `rollback --isolated-db` or `rollback --verified-backup` | Deletes imported rows in reverse dependency order only when no post-apply writes exist. |

Common flags: `--report-dir DIR` writes `import-report.json` and
`import-report.md`; `--json` prints the JSON report; `--sample-limit N` limits
attachment download verification; `--build-sha SHA` records the build identity.

Exit codes: `0` for planned/applied/reconciled/writes_closed/new_read/rolled_back,
`2` for paused (for example missing sample), and `1` for blocked, failed
reconciliation, fallback, or execution errors.

## Reconciliation invariants

Every batch report evaluates:

- `source_accounting`: per kind, `source_total = success + quarantined +
  unauthorized_skipped + excluded`; `authorized_total = success + quarantined`.
- `authorized_set`: every manifest authorization entry exists in the sample and
  the authorization diff passed.
- `no_privilege_escalation`: actual `collab.org_member` and `collab.binding`
  grants equal the expected mapped grants. Any extra grant or missing grant
  fails the check.
- `orphan_zero`: every `import_map` target exists, every mapping matches a
  source object, and every imported child points at an imported parent.
- `sample_download`: re-reads imported attachment bytes and compares filename,
  content type, size, SHA-256, and bytes with the authorized sample.
- `rerun_zero_new`: rerunning the same batch against an applied import creates
  zero new objects.
- `quarantine_zero`: no unresolved quarantined item remains.
- `tenant_preflight`: target verification and `tenantmigrate` conflicts are
  clean.
- `db_consistent`: authorized objects are present in the database.

The report is stored in `collab.projection` (`source = collab_import_state`),
import mappings in `collab.import_map`, actions as append-only
`collab.event` events on stream `collab_import_run:<run_id>`, and audit rows in
`audit_event` with category `collab_import`. The full report includes counts,
quarantine and exclusion lists, authorization diff, orphan report, sample
download results, tenant preflight, cutover state, checks, and lists of imported
row IDs per kind.

## Cutover, fallback, and rollback

Cutover is two-phase:

1. `cutover --close-writes` records `writes_closed` with `read_path = old`.
   Writes are refused from this point.
2. `cutover --switch` runs an incremental reconciliation inside a savepoint. On
   passing checks it commits any incremental rows and activates `new_read`
   (`read_path = new`, writes reopened). On any failing check or preflight
   failure the savepoint is rolled back and the fallback state is recorded:
   `writes_closed = true`, `queue_frozen = true`, `read_path = old`,
   `new_writes_preserved = true`, `replay_required = true`. Existing rows,
   events, and audit records are preserved for replay.

The persisted cutover state is the write-gate/queue contract for the runtime;
the isolated importer itself does not drain or mutate external queues.

Rollback refuses to run without `--isolated-db` or `--verified-backup`, refuses
while the new read path is active, and refuses when any imported table has a
row created or updated after `applied_at` (preserving post-import writes for
replay). When allowed it clears requirement baseline links and deletes in
reverse dependency order: file, edge, change, review, note, baseline,
requirement, binding, member, team, then `import_map`. Upstream master data,
`collab.event`, and `audit_event` are never deleted.

## Verification

Unit tests cover input pause/validation rules, role mapping, ambiguity and
resolution handling, deterministic IDs, report rendering, and service guard
rails.

Integration tests require an isolated PostgreSQL database whose name matches
`collab_*_test` and inject a controllable tenantmigrate conflict checker; all
other modules (real migrations, collab tables, trace event store, audit sink)
run against PostgreSQL. They cover missing-sample pause with zero writes, plan
and apply, zero-new rerun, read-only reconcile, no-privilege-escalation
detection, quarantine with zero grants, ambiguous mapping quarantine and
resolution, cutover success, cutover failure fallback with preserved data,
rollback safety and reverse cleanup, and preflight conflict/non-admin/target
blocking.

```sh
cd server
export COLLAB_TEST_DATABASE_URL='postgres://postgres:postgres@127.0.0.1:55417/collab_t17_test?sslmode=disable'
go test ./internal/collabimport -count=1
```

## Known limitations

- Production legacy source format and authorized sample are pending upstream;
  live import and cutover stay paused until provided. The canonical synthetic
  fixture proves the mapping, import, reconciliation, and cutover behavior in
  isolation only.
- Integration tests use a controllable injected conflict checker rather than
  building the full upstream tenantmigrate schema; the default checker calls
  `tenantmigrate.Inventory` directly and is intended for environments that
  already carry the upstream schema.
- The test suite verifies simulated identities and synthetic data only. No
  production database or real credentials are used.
