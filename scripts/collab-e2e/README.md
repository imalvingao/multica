# Collab v1 integration fixture

Reproducible real-backend fixture for the frontend Collab v1 epic/solution
slice. It builds a Go harness from a fixed server commit, starts disposable
PostgreSQL and harness containers, runs the frontend integration test against
real HTTP/PG, prints a sanitized database snapshot summary, and removes all
temporary resources.

The harness mounts the real `internal/collabv1` routes and PG stores, runs the
collab migrations, seeds one confirmed baseline fixture, and adds test-only
helpers used by `packages/views/collab/collab.integration.test.tsx`:

- `GET /__test/config` — synthetic tenant/workspace/user/requirement/baseline IDs.
- `POST /__test/stories` — inserts a story referencing solution versions through the real PG story store.
- `GET /__test/snapshot` — synthetic summary of persisted epics, solutions, stories and attachment count.

## Run

Requirements: Docker with the `postgres:16-alpine` and `golang:1.27.4-alpine`
images (or set `COLLAB_E2E_DB_IMAGE` / `COLLAB_E2E_GO_IMAGE`), Node/pnpm, and a
checkout that contains the server commit below. The default harness build uses
the host Go module cache at `~/go/pkg/mod` when present.

```bash
bash scripts/collab-e2e/run.sh
```

What it does:

1. Creates a temporary detached git worktree at `COLLAB_E2E_SERVER_REF`
   (default `99f93c6e87b52b3d6e008f475f8a96006bd8a972`, the T-08a server slice)
   and copies `scripts/collab-e2e/harness/main.go` into
   `server/cmd/collab-e2e/main.go`.
2. Builds the harness with `golang:1.27.4-alpine` and starts it on a free host
   port. On startup the harness runs `collab` migrations up and seeds the
   confirmed baseline fixture.
3. Starts disposable PostgreSQL 16 on a free host port and a private Docker
   network.
4. Runs:
   ```bash
   COLLAB_E2E_URL=http://127.0.0.1:<port> \
     pnpm --filter @multica/views exec vitest run collab/collab.integration.test.tsx
   ```
5. Fetches `/__test/snapshot` and prints counts plus the synthetic per-row
   summary (IDs are random UUIDs generated in the disposable DB, titles are
   `E2E ...` fixtures, no credentials or production data).
6. Removes the harness and DB containers, Docker network, worktree and temp
   directory (also on failure via `EXIT` trap).

Useful overrides:

| Variable | Default | Purpose |
| --- | --- | --- |
| `COLLAB_E2E_SERVER_REF` | `99f93c6e87b52b3d6e008f475f8a96006bd8a972` | Server commit/ref with `internal/collabv1` routes |
| `COLLAB_E2E_PORT` | free port | Fixed host port for the harness |
| `COLLAB_E2E_DB_PORT` | free port | Fixed host port for PostgreSQL |
| `COLLAB_E2E_DB_IMAGE` | `postgres:16-alpine` | PostgreSQL image |
| `COLLAB_E2E_GO_IMAGE` | `golang:1.27.4-alpine` | Go image used to build/run the harness |
| `COLLAB_E2E_KEEP=1` | unset | Leave containers/worktree for inspection |

The run is self-contained against the disposable database; run it only on a
workstation or CI runner where Docker is permitted. It does not touch any
existing database, server, or the checked-out working tree.

## Coverage

`collab.integration.test.tsx` covers the C01/C02 joint flow through the real
API client and pages (epic creation from a baseline, product/technical
uploads with multipart attachments, activation, stale story references,
downloads, archive rules, persisted DB snapshot) plus the remediation
assertions: baseline display in list/detail, technical-group upload default
type, and archived epic detail landing with upload entries closed and no
persisted solution changes.
