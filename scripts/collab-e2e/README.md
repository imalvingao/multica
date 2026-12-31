# Collab v1 real-backend E2E fixture

Reproducible, disposable fixture for running the collab frontend integration
suites against a real collab v1 Go backend and PostgreSQL database in one
command.

```bash
pnpm install --frozen-lockfile   # once per checkout
bash scripts/collab-e2e/run.sh   # builds harness, starts PostgreSQL + harness, runs vitest, prints snapshot summary
```

The fixture is test-only. It mounts the real `collabv1` routes and PostgreSQL
stores at a temporary git worktree (it does not modify the product server). It
runs the real collab migrations, seeds a deterministic synthetic fixture, starts
the harness in Docker, runs the frontend suites with `COLLAB_E2E_URL`, and
always removes its containers, network, temporary worktree and temp files
(unless `COLLAB_E2E_KEEP=1`).

## Requirements

- Docker (linux containers) and access to the default images:
  `postgres:16-alpine` and `golang:1.27.4-alpine` (override with
  `COLLAB_E2E_DB_IMAGE` / `COLLAB_E2E_GO_IMAGE`).
- Node.js + pnpm with the repository dependencies installed
  (`pnpm install --frozen-lockfile`).
- Git worktree support in the checkout. The build reuses `~/go/pkg/mod` when
  present so most Go dependencies do not need to be downloaded again.

## Backend revision

The harness imports `server/internal/collab/trace/options.go` (dictionary and
option-label endpoints) and the collab v1 route wiring, which live on the
backend delivery branch `agent/mini/a38b7c8b5e4d` (or a tree that has merged
it).

- Default: current `HEAD` when it contains
  `server/internal/collab/trace/options.go`; otherwise
  `origin/agent/mini/a38b7c8b5e4d` (fetched if missing).
- Override: `COLLAB_E2E_SERVER_REF=<ref>` to point at the backend delivery
  branch or the merged integration tree.
- The script fails early with a clear message if the chosen ref does not
  contain the backend dictionary/options endpoints. No backend workaround is
  needed once the backend branch is merged; until then the default falls back
  to the backend branch automatically.

## Environment overrides

| Variable | Default | Meaning |
| --- | --- | --- |
| `COLLAB_E2E_SERVER_REF` | auto (`HEAD` or `origin/agent/mini/a38b7c8b5e4d`) | Backend git ref built into the harness. |
| `COLLAB_E2E_TEST_FILES` | `collab/t08/collab.integration.test.tsx collab/collab-real-backend.integration.test.tsx` | Space-separated vitest paths relative to `packages/views`. |
| `COLLAB_E2E_PORT` | free localhost port | Host port for the harness (`COLLAB_E2E_URL`). |
| `COLLAB_E2E_DB_PORT` | free localhost port | Host port for PostgreSQL. |
| `COLLAB_E2E_DB_IMAGE` | `postgres:16-alpine` | PostgreSQL image. |
| `COLLAB_E2E_GO_IMAGE` | `golang:1.27.4-alpine` | Go image used to build/run the harness. |
| `COLLAB_E2E_KEEP=1` | unset | Leave containers, network, temp worktree and build output for inspection. Print the `COLLAB_E2E_URL` and clean up manually afterwards. |

Run a single suite:

```bash
COLLAB_E2E_TEST_FILES=collab/collab-real-backend.integration.test.tsx bash scripts/collab-e2e/run.sh
```

Debug a failure:

```bash
COLLAB_E2E_KEEP=1 bash scripts/collab-e2e/run.sh
# then inspect:
docker logs <collab-e2e-harness-...>
curl http://127.0.0.1:<port>/__test/config
curl http://127.0.0.1:<port>/__test/snapshot
```

## Fixture data

`GET /__test/config` returns the stable IDs, users and tokens:

- Tenant `11111111-1111-4111-8111-111111111111`
- Workspace `aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa`
- Project `cccccccc-cccc-4ccc-8ccc-cccccccccccc`
- Admin `bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb` (`owner-token` / `e2e-token`)
- Lead `bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbc` (`lead-token`)
- Member `bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbd` (`member-token`)
- Guest `bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbe` (`guest-token`)
- Seed requirement `33333333-3333-4333-8333-333333333333` (`史诗与方案版本管理需求`)
- Seed confirmed baseline `22222222-2222-4222-8222-222222222222` (no. 1, current baseline)
- Seed requirement template `44444444-4444-4444-8444-444444444444`

The seeded requirement template is `type=requirement`, states `draft`/`done`
(the UI creates its own `feature` templates with gates/acceptances in tests).
The seed baseline is confirmed and linked as the requirement's current
baseline. Unknown bearer tokens fall back to the admin fixture;
`X-Test-User: <uuid>` selects a fixture identity explicitly for direct fetch
calls. `POST /__test/stories` creates a workspace-scoped story for a given epic
(`{"epic": "<uuid>", "title": "...", "solution_refs": []}`).
`GET /__test/snapshot` returns a sanitized summary/rows of test-relevant DB
state (`epics`, `solutions`, `stories`, `attachments`).

The harness also serves minimal workspace REST fixtures used by the real page
pickers: `/api/tenants`, `/api/workspaces`,
`/api/workspaces/{id}/members`, `/api/agents`, `/api/projects`,
`/api/projects/{id}`, `/api/issues/search`, `/api/issues`. `GET /healthz` is the
readiness probe.

## What the suites cover

Both suites are skipped when `COLLAB_E2E_URL` is unset, so normal unit test
runs stay offline. With the fixture:

- `packages/views/collab/t08/collab.integration.test.tsx` (J3, page-level):
  baseline -> epic creation through the real list page -> solution versions
  with real attachment upload/download/activation/stale references/archive
  rules -> story references -> archived epic detail read-only behavior.
- `packages/views/collab/collab-real-backend.integration.test.tsx` (J1-J4
  joint scenarios against real routes/stores):
  - J1a: create requirement through the real create page (real template and
    owner pickers).
  - J1b: transition a requirement through the real detail page with bound
    template edges.
  - J1c: submit a stage gate, vote through real role resolution, create an
    acceptance round and decide it as the assigned acceptor (switching fixture
    identities).
  - J2: nominate a requirement role, read the confirmed baseline, compute a
    baseline diff, create and list a change request with impact assessment.
  - J3: dispatch a story into an iteration and a release through the real
    planning APIs.
  - J4: query events by entity, audit entries by target, event/audit option
    labels, time truncation (`until`), context pack, and nomination revocation.

QA can add more page-level tests against the same fixture by gating on
`COLLAB_E2E_URL`, loading `/__test/config`, and using the existing fixture
identities/tokens. For real-browser or Playwright checks, start the fixture
with `COLLAB_E2E_KEEP=1` and point the app at the printed harness URL.

## Harness notes and limitations

- The harness uses `collabv1.Mount` plus the real PostgreSQL stores and real
  collab migrations from the selected backend ref; only identity/tenant
  directory data (memberships, workspace, project, users), the workspace REST
  picker endpoints and the event/audit query sink are fixture-backed. Event
  storage is PostgreSQL (`trace.NewPGEventStore`); audit entries are captured
  in-memory and served by the real `/audit` and `/audit/options` handlers, so
  the shared `audit_event` table is not required.
- Release content validation uses a minimal fixture reader for `story`,
  `baseline` and `change` rows (`content.go`), mirroring the owning-domain
  reader contract without requiring the full platform server.
- The harness logs migration progress and event-append errors to the
  container log; `sha`-free synthetic titles include timestamps so repeated
  runs in one database do not collide.
- The fixture is isolated per run (fresh containers and DB). It never touches
  the developer's real database or the shared repository checkout; the
  temporary worktree lives under `.collab-e2e-$$-$RANDOM/` and is removed by
  the cleanup trap (and `git worktree prune` runs after removal).
