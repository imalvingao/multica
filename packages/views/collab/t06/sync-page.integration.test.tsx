import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import { createIdempotencyKey } from "@multica/core/collab/t06/mutations";
import { renderWithI18n } from "../../test/i18n";
import { CollabSyncPage, type CollabSyncPageProps } from "./sync-page";

/**
 * T-06b real-backend integration tests (T-06-C01@06b-J .. T-06-C05@06b-J).
 *
 * These tests run only when COLLAB_J_BASE_URL points at an isolated T-06a
 * harness backed by a throwaway PostgreSQL database:
 *
 *   COLLAB_J_BASE_URL=http://127.0.0.1:18080 \
 *     pnpm --filter @multica/views exec vitest run collab/sync-page.integration.test.tsx
 *
 * Without the env var the suite is skipped so default `pnpm test` never
 * requires a backend. The harness starts from synthetic fixture IDs and is
 * reset before every test.
 */

const J_BASE_URL = (process.env.COLLAB_J_BASE_URL ?? "").replace(/\/+$/, "");

type Json = Record<string, unknown>;

interface FixtureScope {
  kind: string;
  tenant_id: string;
  workspace_id?: string;
  project_id?: string;
}

interface Fixture {
  tenant_a: string;
  tenant_b: string;
  tenant_s: string;
  workspace_a1: string;
  workspace_a2: string;
  workspace_b1: string;
  project_a: string;
  project_a2: string;
  project_priv: string;
  project_b: string;
  admin_a: string;
  member_a: string;
  guest_a: string;
  lead_a: string;
  restricted_guest_a: string;
  outsider_b: string;
  non_member_a: string;
  platform_admin: string;
  req_a: string;
  req_priv: string;
  req_a2: string;
  req_b: string;
  scopes: Record<string, FixtureScope>;
}

interface CapturedCall {
  method: string;
  path: string;
  idempotencyKey?: string;
  ifMatch?: string;
  body?: string;
}

interface RawResponse {
  status: number;
  headers: Headers;
  body: Json | null;
  text: string;
}

interface SyncRecordState extends Json {
  event_id: string;
  rev: number;
  status: string;
  attempt: number;
  attempt_offset: number;
  last_error: string | null;
  retry_reason: string | null;
  retried_by: string | null;
  retried_at: string | null;
  scheduled_at: string | null;
  synced_at: string | null;
  event_type: string;
  object_id: string;
  object_type: string;
  source_version: number;
}

interface OutboxState extends Json {
  status: string;
  attempt: number;
  rev: number;
  next_at: string;
}

interface EventState extends Json {
  id: string;
  type: string;
  seq: number;
  payload: Json;
  refs: Json;
}

interface StateEventResponse {
  sync_record: SyncRecordState | null;
  outbox: OutboxState | null;
  event: EventState | null;
}

interface StateObjectResponse {
  iteration: Json | null;
  release: Json | null;
  iteration_projection: Json | null;
  release_projection: Json | null;
  sync_records: SyncRecordState[];
  outboxes: OutboxState[];
  events: EventState[];
}

interface AuditItem extends Json {
  action: string;
  actor_id: string;
  result: string;
  reason_code: string | null;
  target_id: string | null;
  metadata: Json;
}

interface CreatedIteration extends Json {
  id: string;
  rev: number;
  source_version: number;
  sync_event_id: string;
  sync_status: string;
  state: string;
}

interface CreatedRelease extends Json {
  id: string;
  rev: number;
  source_version: number;
  sync_event_id: string;
  sync_status: string;
}

let realFetch: typeof fetch;
let fixture: Fixture;

function asRecord(value: unknown): Json {
  return value !== null && typeof value === "object" ? (value as Json) : {};
}

function dataOf(res: RawResponse): Json {
  return asRecord(asRecord(res.body).data);
}

function itemsOf(res: RawResponse): Json[] {
  const items = asRecord(res.body).items;
  return Array.isArray(items) ? items.map((item) => asRecord(item)) : [];
}

async function ctrl<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await realFetch(`${J_BASE_URL}${path}`, {
    method,
    headers: body !== undefined ? { "Content-Type": "application/json" } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  if (!res.ok) {
    throw new Error(`harness control ${method} ${path} -> ${res.status}: ${text}`);
  }
  return (text ? JSON.parse(text) : {}) as T;
}

async function apiCall(
  method: string,
  path: string,
  user: string,
  opts: { body?: unknown; idempotencyKey?: string; ifMatch?: string } = {},
): Promise<RawResponse> {
  const headers = new Headers();
  headers.set("Authorization", `Bearer ${user}`);
  if (opts.body !== undefined) headers.set("Content-Type", "application/json");
  if (opts.idempotencyKey) headers.set("Idempotency-Key", opts.idempotencyKey);
  if (opts.ifMatch !== undefined) headers.set("If-Match", opts.ifMatch);
  const res = await realFetch(`${J_BASE_URL}${path}`, {
    method,
    headers,
    body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
  });
  const text = await res.text();
  let body: Json | null = null;
  try {
    body = text ? (JSON.parse(text) as Json) : null;
  } catch {
    body = null;
  }
  return { status: res.status, headers: res.headers, body, text };
}

type FetchWrapper = (
  base: typeof fetch,
  input: RequestInfo | URL,
  init?: RequestInit,
) => Promise<Response>;

/** Only page/API-client requests are recorded; harness control calls use realFetch. */
function installRecordingFetch(wrap?: FetchWrapper): CapturedCall[] {
  const calls: CapturedCall[] = [];
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const rawUrl =
      typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const url = new URL(rawUrl, J_BASE_URL || "http://127.0.0.1");
    const headers = new Headers(init?.headers);
    calls.push({
      method: (init?.method ?? "GET").toUpperCase(),
      path: `${url.pathname}${url.search}`,
      idempotencyKey: headers.get("Idempotency-Key") ?? undefined,
      ifMatch: headers.get("If-Match") ?? undefined,
      body: typeof init?.body === "string" ? init.body : undefined,
    });
    return wrap ? wrap(realFetch, input, init) : realFetch(input, init);
  }) as typeof fetch;
  vi.stubGlobal("fetch", fetchImpl);
  return calls;
}

function syncQuery(params: Record<string, string> = {}): string {
  const search = new URLSearchParams({
    scope_kind: "project",
    tenant_id: fixture.tenant_a,
    workspace_id: fixture.workspace_a1,
    project_id: fixture.project_a,
    ...params,
  });
  return `/api/collab/v1/sync?${search.toString()}`;
}

function iterationBody(name = "J Iter"): Json {
  return {
    scope: { ...fixture.scopes.project_a },
    name,
    start_at: "2026-12-28T00:00:00Z",
    requirement_ids: [fixture.req_a],
  };
}

function releaseBody(number = "1.0.0", name = "J Rel"): Json {
  return {
    scope: { ...fixture.scopes.project_a },
    number,
    name,
    kind: "major",
    main: "main",
    target: `release/${number}`,
    content: [],
  };
}

async function createIteration(user = fixture.admin_a, name = "J Iter"): Promise<CreatedIteration> {
  const res = await apiCall("POST", "/api/collab/v1/iterations", user, {
    idempotencyKey: createIdempotencyKey(),
    body: iterationBody(name),
  });
  expect(res.status).toBe(201);
  return dataOf(res) as CreatedIteration;
}

async function createRelease(user = fixture.admin_a): Promise<CreatedRelease> {
  const res = await apiCall("POST", "/api/collab/v1/releases", user, {
    idempotencyKey: createIdempotencyKey(),
    body: releaseBody(),
  });
  expect(res.status).toBe(201);
  return dataOf(res) as CreatedRelease;
}

async function patchIteration(
  id: string,
  rev: number,
  body: Json,
  user = fixture.admin_a,
): Promise<CreatedIteration> {
  const res = await apiCall("PATCH", `/api/collab/v1/iterations/${id}`, user, {
    idempotencyKey: createIdempotencyKey(),
    ifMatch: String(rev),
    body,
  });
  expect(res.status).toBe(200);
  return dataOf(res) as CreatedIteration;
}

async function transitionIteration(
  id: string,
  rev: number,
  to: string,
  user = fixture.admin_a,
): Promise<CreatedIteration> {
  const res = await apiCall("POST", `/api/collab/v1/iterations/${id}/transition`, user, {
    idempotencyKey: createIdempotencyKey(),
    ifMatch: String(rev),
    body: { to },
  });
  expect(res.status).toBe(200);
  return dataOf(res) as CreatedIteration;
}

async function archiveRelease(
  id: string,
  rev: number,
  user = fixture.admin_a,
): Promise<CreatedRelease> {
  const res = await apiCall("DELETE", `/api/collab/v1/releases/${id}`, user, {
    idempotencyKey: createIdempotencyKey(),
    ifMatch: String(rev),
  });
  expect(res.status).toBe(200);
  return dataOf(res) as CreatedRelease;
}

async function retryEventRaw(
  eventId: string,
  user: string,
  opts: { reason?: string; ifMatch?: string; idempotencyKey?: string } = {},
): Promise<RawResponse> {
  return apiCall("POST", `/api/collab/v1/sync/${eventId}/retry`, user, {
    idempotencyKey: opts.idempotencyKey ?? createIdempotencyKey(),
    ifMatch: opts.ifMatch,
    body: { reason: opts.reason ?? "Integration retry" },
  });
}

async function createPolicy(body: Json, idempotencyKey: string): Promise<{ id: string; rev: number }> {
  const res = await apiCall("POST", "/api/collab/v1/policies", fixture.admin_a, {
    idempotencyKey,
    body,
  });
  expect(res.status).toBe(201);
  const data = dataOf(res);
  return { id: String(data.id), rev: Number(data.rev ?? 1) };
}

async function deletePolicy(id: string, rev: number, idempotencyKey: string): Promise<void> {
  const res = await apiCall("DELETE", `/api/collab/v1/policies/${id}`, fixture.admin_a, {
    idempotencyKey,
    ifMatch: String(rev),
  });
  expect(res.status).toBe(200);
}

function retryAllowPolicyForMember(): Json {
  return {
    scope: { ...fixture.scopes.project_a },
    action: "sync.retry",
    subject_kind: "user",
    subject_id: fixture.member_a,
    effect: "allow",
  };
}

function retryDenyRolePolicy(): Json {
  return {
    scope: { ...fixture.scopes.project_a },
    action: "sync.retry",
    subject_kind: "role",
    subject_id: "member",
    effect: "deny",
  };
}

function readDenyRolePolicy(): Json {
  return {
    scope: { ...fixture.scopes.project_a },
    action: "sync.read",
    subject_kind: "role",
    subject_id: "member",
    effect: "deny",
  };
}

async function workerRun(body: { advance_seconds?: number; advance_to_next?: boolean } = {}) {
  return ctrl<{ processed: number; now: string }>("POST", "/__j/worker/run", body);
}

async function stateForEvent(eventId: string): Promise<StateEventResponse> {
  return ctrl<StateEventResponse>("GET", `/__j/state?event_id=${eventId}`);
}

async function stateForObject(objectId: string): Promise<StateObjectResponse> {
  return ctrl<StateObjectResponse>("GET", `/__j/state?object_id=${objectId}`);
}

async function fetchAudit(params: {
  tenant_id?: string;
  action?: string;
  result?: string;
  target_id?: string;
}): Promise<AuditItem[]> {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value) search.set(key, value);
  }
  const res = await ctrl<{ items: AuditItem[] }>("GET", `/__j/audit?${search.toString()}`);
  return res.items ?? [];
}

function renderPage(
  user: string,
  props: Partial<CollabSyncPageProps> = {},
  existingClient?: QueryClient,
) {
  const client = new ApiClient(J_BASE_URL);
  client.setToken(user);
  setApiInstance(client);
  const queryClient =
    existingClient ??
    new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
  const utils = renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <CollabSyncPage
        workspaceId={fixture.workspace_a1}
        tenantId={fixture.tenant_a}
        projectId={fixture.project_a}
        userId={user}
        {...props}
      />
    </QueryClientProvider>,
  );
  return { queryClient, ...utils };
}

function rowFor(eventId: string): HTMLElement {
  return screen.getByTestId(`sync-row-${eventId}`);
}

function detailValue(label: string): string {
  const detail = screen.getByTestId("sync-detail");
  const dt = within(detail).getByText(label, { selector: "dt" });
  return dt.nextElementSibling?.textContent ?? "";
}

function evidence(caseId: string, payload: Json) {
  console.info(`[${caseId}@06b-J]`, JSON.stringify(payload));
}

beforeEach(async () => {
  realFetch = globalThis.fetch.bind(globalThis);
  await ctrl("POST", "/__j/reset");
  fixture = await ctrl<Fixture>("GET", "/__j/fixture");
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe.skipIf(!J_BASE_URL)("T-06-C01@06b-J: no execution-side create entry and read-only source", () => {
  it("renders the real empty scope with only read-only GET /sync traffic and rejects sync writes", async () => {
    const calls = installRecordingFetch();
    renderPage(fixture.admin_a);

    expect(await screen.findByText("No sync records")).toBeInTheDocument();
    expect(screen.getByTestId("read-only-source")).toBeInTheDocument();
    expect(screen.getByTestId("read-only-notice")).toHaveTextContent(
      "Multica does not provide create entries for iterations or releases",
    );

    const buttonNames = screen.getAllByRole("button").map((button) => button.textContent ?? "");
    expect(buttonNames.some((name) => /create|new|add/i.test(name))).toBe(false);
    expect(calls.length).toBeGreaterThan(0);
    expect(calls.every((call) => call.method === "GET")).toBe(true);
    expect(calls.every((call) => call.path.startsWith("/api/collab/v1/sync"))).toBe(true);

    const postSync = await apiCall("POST", "/api/collab/v1/sync", fixture.admin_a, { body: {} });
    const patchSync = await apiCall("PATCH", "/api/collab/v1/sync", fixture.admin_a, { body: {} });
    expect(postSync.status).toBe(405);
    expect(patchSync.status).toBe(405);

    evidence("T-06-C01", {
      get_status: 200,
      page_methods: [...new Set(calls.map((call) => call.method))],
      post_sync: postSync.status,
      patch_sync: patchSync.status,
      empty_rows: 0,
    });
  });

  it("shows a demand-side created iteration as pending without create entries and denies member writes", async () => {
    const iter = await createIteration();
    const calls = installRecordingFetch();
    renderPage(fixture.admin_a);

    const row = await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    expect(within(row).getByText("Pending")).toBeInTheDocument();
    expect(within(row).getByText("Iteration")).toBeInTheDocument();
    expect(within(row).getByTitle(iter.id)).toBeInTheDocument();
    const buttonNames = screen.getAllByRole("button").map((button) => button.textContent ?? "");
    expect(buttonNames.some((name) => /create|new|add/i.test(name))).toBe(false);
    expect(calls.every((call) => call.method === "GET")).toBe(true);

    const deniedIter = await apiCall("POST", "/api/collab/v1/iterations", fixture.member_a, {
      idempotencyKey: createIdempotencyKey(),
      body: iterationBody("Member Iter"),
    });
    const deniedRel = await apiCall("POST", "/api/collab/v1/releases", fixture.member_a, {
      idempotencyKey: createIdempotencyKey(),
      body: releaseBody(),
    });
    expect(deniedIter.status).toBe(403);
    expect(asRecord(deniedIter.body).code).toBe("DENIED");
    expect(deniedRel.status).toBe(403);
    expect(asRecord(deniedRel.body).code).toBe("DENIED");

    const deniedAudit = await fetchAudit({ tenant_id: fixture.tenant_a, result: "denied" });
    expect(deniedAudit.map((item) => item.action)).toEqual(
      expect.arrayContaining(["iteration.create", "release.create"]),
    );
    expect(
      deniedAudit
        .filter((item) => item.action === "iteration.create" || item.action === "release.create")
        .every(
          (item) =>
            item.actor_id === fixture.member_a &&
            item.reason_code === "DENIED" &&
            item.result === "denied",
        ),
    ).toBe(true);

    evidence("T-06-C01", {
      created_event: iter.sync_event_id,
      created_status: "pending",
      page_methods: [...new Set(calls.map((call) => call.method))],
      member_iteration_create: deniedIter.status,
      member_release_create: deniedRel.status,
      denied_audits: deniedAudit.length,
    });
  });
});

describe.skipIf(!J_BASE_URL)("T-06-C02@06b-J: demand create -> sync -> read-only projection -> change -> resync", () => {
  it("projects created iterations/releases, keeps stable IDs, and syncs later state and archive changes", async () => {
    const iter = await createIteration();
    const rel = await createRelease();
    expect(iter.source_version).toBe(1);
    expect(iter.sync_status).toBe("pending");
    expect(rel.source_version).toBe(1);
    expect(rel.sync_status).toBe("pending");

    const calls = installRecordingFetch();
    renderPage(fixture.admin_a);

    const iterRow = await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    const relRow = await screen.findByTestId(`sync-row-${rel.sync_event_id}`);
    expect(within(iterRow).getByText("Pending")).toBeInTheDocument();
    expect(within(iterRow).getByText("Iteration · Create")).toBeInTheDocument();
    expect(within(relRow).getByText("Pending")).toBeInTheDocument();
    expect(within(relRow).getByText("Release · Create")).toBeInTheDocument();

    const run1 = await workerRun();
    expect(run1.processed).toBe(2);

    const syncedIterEvent = await stateForEvent(iter.sync_event_id);
    expect(syncedIterEvent.sync_record).toMatchObject({
      event_type: "planning.iteration.changed",
      object_type: "iteration",
      object_id: iter.id,
      status: "success",
      attempt: 1,
      rev: 1,
      source_version: 1,
    });
    expect(syncedIterEvent.outbox).toMatchObject({ status: "sent" });
    const syncedIterObj = await stateForObject(iter.id);
    expect(syncedIterObj.iteration_projection).toMatchObject({
      id: iter.id,
      applied_source_version: 1,
      applied_seq: 1,
      observed_source_version: 1,
      sync_status: "success",
      rev: 1,
    });
    expect(syncedIterObj.iteration_projection?.requirement_ids).toEqual([fixture.req_a]);
    expect(syncedIterObj.events).toHaveLength(1);
    expect(asRecord(syncedIterObj.events[0]?.payload).action).toBe("created");

    const syncedRelObj = await stateForObject(rel.id);
    expect(syncedRelObj.release_projection).toMatchObject({
      id: rel.id,
      applied_source_version: 1,
      applied_seq: 1,
      observed_source_version: 1,
      sync_status: "success",
      rev: 1,
    });
    expect(syncedRelObj.events).toHaveLength(1);
    expect(asRecord(syncedRelObj.events[0]?.payload).action).toBe("created");

    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(within(rowFor(iter.sync_event_id)).getByText("Synced")).toBeInTheDocument();
      expect(within(rowFor(rel.sync_event_id)).getByText("Synced")).toBeInTheDocument();
    });

    fireEvent.click(within(rowFor(iter.sync_event_id)).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    expect(detailValue("Event ID")).toBe(iter.sync_event_id);
    expect(detailValue("Object stable ID")).toBe(`Iteration · ${iter.id}`);
    expect(detailValue("Business action")).toBe("Create");
    expect(detailValue("Event type")).toBe("planning.iteration.changed");
    expect(detailValue("Source version")).toBe("1");
    expect(detailValue("Attempts")).toBe("1");
    expect(detailValue("Last error")).toBe("No error");
    expect(
      screen.getByText(
        "Master fields come from demand management and cannot be edited in Multica.",
      ),
    ).toBeInTheDocument();
    expect(screen.getAllByTestId("read-only-source").length).toBeGreaterThan(0);

    // A second worker pass does not duplicate delivery or projection work.
    const runNoop = await workerRun();
    expect(runNoop.processed).toBe(0);
    const afterNoop = await stateForObject(iter.id);
    expect(afterNoop.events).toHaveLength(1);
    expect(afterNoop.sync_records).toHaveLength(1);
    expect(afterNoop.iteration_projection).toMatchObject({ applied_seq: 1, rev: 1 });

    // Demand-side changes and lifecycle transitions produce new source versions
    // and new events while keeping the stable object ID.
    const patched = await patchIteration(iter.id, iter.rev, { name: "J Iter v2" });
    expect(patched.id).toBe(iter.id);
    expect(patched.rev).toBe(2);
    expect(patched.source_version).toBe(2);
    expect(patched.sync_event_id).not.toBe(iter.sync_event_id);

    // Advance the isolated clock so the next event on the same iteration stream
    // has a strictly later outbox schedule and claims in sequence.
    await ctrl("POST", "/__j/clock", { advance_seconds: 1 });
    const cancelled = await transitionIteration(iter.id, patched.rev, "cancelled");
    expect(cancelled.id).toBe(iter.id);
    expect(cancelled.rev).toBe(3);
    expect(cancelled.source_version).toBe(3);
    expect(cancelled.state).toBe("cancelled");
    expect(cancelled.sync_event_id).not.toBe(patched.sync_event_id);

    const archived = await archiveRelease(rel.id, rel.rev);
    expect(archived.id).toBe(rel.id);
    expect(archived.rev).toBe(2);
    expect(archived.source_version).toBe(2);
    expect(archived.sync_event_id).not.toBe(rel.sync_event_id);

    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    for (const eventId of [
      patched.sync_event_id,
      cancelled.sync_event_id,
      archived.sync_event_id,
    ]) {
      expect(await screen.findByTestId(`sync-row-${eventId}`)).toBeInTheDocument();
    }
    // Earlier records stay in sync history.
    expect(screen.getByTestId(`sync-row-${iter.sync_event_id}`)).toBeInTheDocument();
    expect(screen.getByTestId(`sync-row-${rel.sync_event_id}`)).toBeInTheDocument();

    const run2 = await workerRun();
    expect(run2.processed).toBe(3);

    const finalIterObj = await stateForObject(iter.id);
    expect(finalIterObj.sync_records).toHaveLength(3);
    expect(finalIterObj.events).toHaveLength(3);
    expect(finalIterObj.iteration_projection).toMatchObject({
      id: iter.id,
      applied_source_version: 3,
      applied_seq: 3,
      observed_source_version: 3,
      state: "cancelled",
      sync_status: "success",
      rev: 3,
    });
    const cancelledEventState = await stateForEvent(cancelled.sync_event_id);
    expect(cancelledEventState.sync_record).toMatchObject({
      status: "success",
      object_id: iter.id,
      source_version: 3,
    });
    expect(asRecord(cancelledEventState.event?.payload).action).toBe("state_changed");

    const finalRelObj = await stateForObject(rel.id);
    expect(finalRelObj.sync_records).toHaveLength(2);
    expect(finalRelObj.events).toHaveLength(2);
    expect(finalRelObj.release_projection).toMatchObject({
      id: rel.id,
      applied_source_version: 2,
      applied_seq: 2,
      observed_source_version: 2,
      sync_status: "success",
      rev: 2,
    });
    const archivedEventState = await stateForEvent(archived.sync_event_id);
    expect(archivedEventState.sync_record).toMatchObject({
      status: "success",
      object_id: rel.id,
      source_version: 2,
    });
    expect(asRecord(archivedEventState.event?.payload).action).toBe("archived");

    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      for (const eventId of [
        patched.sync_event_id,
        cancelled.sync_event_id,
        archived.sync_event_id,
      ]) {
        expect(within(rowFor(eventId)).getByText("Synced")).toBeInTheDocument();
      }
    });
    expect(within(rowFor(iter.sync_event_id)).getByText("Iteration · Create")).toBeInTheDocument();
    expect(within(rowFor(patched.sync_event_id)).getByText("Iteration · Change")).toBeInTheDocument();
    expect(within(rowFor(cancelled.sync_event_id)).getByText("Iteration · Cancel")).toBeInTheDocument();
    expect(within(rowFor(rel.sync_event_id)).getByText("Release · Create")).toBeInTheDocument();
    expect(within(rowFor(archived.sync_event_id)).getByText("Release · Archive")).toBeInTheDocument();

    // The real GET /sync items carry normalized action and target_state from the
    // immutable event snapshot, and earlier rows keep their original action.
    const actionList = itemsOf(await apiCall("GET", syncQuery(), fixture.admin_a));
    const actionFor = (eventId: string) => actionList.find((item) => item.event_id === eventId);
    expect(actionFor(iter.sync_event_id)).toMatchObject({
      event_type: "planning.iteration.changed",
      action: "create",
      target_state: "plan",
    });
    expect(actionFor(patched.sync_event_id)).toMatchObject({
      event_type: "planning.iteration.changed",
      action: "change",
    });
    expect(typeof actionFor(patched.sync_event_id)?.target_state).toBe("string");
    expect(actionFor(cancelled.sync_event_id)).toMatchObject({
      event_type: "planning.iteration.changed",
      action: "cancel",
      target_state: "cancelled",
    });
    expect(actionFor(rel.sync_event_id)).toMatchObject({
      event_type: "planning.release.changed",
      action: "create",
      target_state: "plan",
    });
    expect(actionFor(archived.sync_event_id)).toMatchObject({
      event_type: "planning.release.changed",
      action: "archive",
    });
    expect(typeof actionFor(archived.sync_event_id)?.target_state).toBe("string");

    fireEvent.click(within(rowFor(cancelled.sync_event_id)).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    expect(detailValue("Object stable ID")).toBe(`Iteration · ${iter.id}`);
    expect(detailValue("Business action")).toBe("Cancel");
    expect(detailValue("Event type")).toBe("planning.iteration.changed");
    expect(detailValue("Source version")).toBe("3");
    expect(detailValue("Last error")).toBe("No error");

    fireEvent.click(within(rowFor(archived.sync_event_id)).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    expect(detailValue("Object stable ID")).toBe(`Release · ${rel.id}`);
    expect(detailValue("Business action")).toBe("Archive");
    expect(detailValue("Event type")).toBe("planning.release.changed");
    expect(detailValue("Source version")).toBe("2");
    expect(detailValue("Last error")).toBe("No error");

    evidence("T-06-C02", {
      iteration_object: iter.id,
      release_object: rel.id,
      worker_runs: [run1.processed, runNoop.processed, run2.processed],
      iteration_events: finalIterObj.events.length,
      iteration_applied_source_version: 3,
      iteration_projection_rev: 3,
      iteration_state: "cancelled",
      iteration_actions: ["create", "change", "cancel"],
      release_events: finalRelObj.events.length,
      release_applied_source_version: 2,
      release_projection_rev: 2,
      release_event_action: "archived",
      release_actions: ["create", "archive"],
      client_requests: calls.length,
    });
  });
});

describe.skipIf(!J_BASE_URL)("T-06-C03@06b-J: stale events are visible while lifecycle history is retained", () => {
  it("records a real duplicate-delivery skipped_stale event and keeps cancel/archive records", async () => {
    const rel = await createRelease();
    expect((await workerRun()).processed).toBe(1);

    const retry = await retryEventRaw(rel.sync_event_id, fixture.admin_a, {
      reason: "Re-deliver already synced release event",
      ifMatch: "1",
    });
    expect(retry.status).toBe(202);
    expect(dataOf(retry)).toMatchObject({
      event_id: rel.sync_event_id,
      status: "pending",
      attempt: 2,
    });

    expect((await workerRun()).processed).toBe(1);
    const staleState = await stateForEvent(rel.sync_event_id);
    expect(staleState.sync_record).toMatchObject({
      event_id: rel.sync_event_id,
      object_id: rel.id,
      status: "skipped_stale",
      attempt: 2,
      attempt_offset: 1,
      rev: 2,
      source_version: 1,
      last_error: "duplicate event delivery acknowledged without overwrite",
    });
    const staleProjection = await stateForObject(rel.id);
    expect(staleProjection.release_projection).toMatchObject({
      applied_source_version: 1,
      applied_seq: 1,
      sync_status: "success",
      rev: 1,
    });
    expect(staleProjection.sync_records).toHaveLength(1);

    const filteredStale = await apiCall(
      "GET",
      syncQuery({ status: "skipped_stale" }),
      fixture.admin_a,
    );
    expect(filteredStale.status).toBe(200);
    const staleItems = itemsOf(filteredStale);
    expect(staleItems).toHaveLength(1);
    expect(staleItems[0]).toMatchObject({
      event_id: rel.sync_event_id,
      object_id: rel.id,
      status: "skipped_stale",
      source_version: 1,
      attempt: 2,
      last_error: "duplicate event delivery acknowledged without overwrite",
    });
    const filteredSuccess = await apiCall(
      "GET",
      syncQuery({ status: "success" }),
      fixture.admin_a,
    );
    expect(filteredSuccess.status).toBe(200);
    expect(itemsOf(filteredSuccess)).toHaveLength(0);
    const filteredInvalid = await apiCall(
      "GET",
      syncQuery({ status: "not-a-status" }),
      fixture.admin_a,
    );
    expect(filteredInvalid.status).toBe(400);
    expect(filteredInvalid.body).toMatchObject({
      code: "INVALID_FIELD",
      field: "status",
    });

    // Archiving the same release advances source_version while the earlier
    // stale record stays in history.
    const archived = await archiveRelease(rel.id, rel.rev);
    expect(archived.source_version).toBe(2);
    expect((await workerRun()).processed).toBe(1);

    const iter = await createIteration();
    expect((await workerRun()).processed).toBe(1);
    const patched = await patchIteration(iter.id, iter.rev, { name: "J C03 Iter v2" });
    expect(patched.id).toBe(iter.id);
    expect(patched.source_version).toBe(2);
    await ctrl("POST", "/__j/clock", { advance_seconds: 1 });
    const cancelled = await transitionIteration(iter.id, patched.rev, "cancelled");
    expect(cancelled.source_version).toBe(3);
    expect((await workerRun()).processed).toBe(2);

    const relHistory = await stateForObject(rel.id);
    expect(relHistory.events).toHaveLength(2);
    expect(relHistory.sync_records).toHaveLength(2);
    const archivedEvent = relHistory.events.find((event) => event.id === archived.sync_event_id);
    expect(asRecord(archivedEvent?.payload).action).toBe("archived");
    expect(relHistory.release_projection).toMatchObject({
      applied_source_version: 2,
      applied_seq: 2,
      sync_status: "success",
      rev: 2,
    });
    const iterHistory = await stateForObject(iter.id);
    expect(iterHistory.events).toHaveLength(3);
    expect(iterHistory.sync_records).toHaveLength(3);
    const patchedEvent = iterHistory.events.find((event) => event.id === patched.sync_event_id);
    expect(asRecord(patchedEvent?.payload).action).toBe("updated");
    const cancelledEvent = iterHistory.events.find((event) => event.id === cancelled.sync_event_id);
    expect(asRecord(cancelledEvent?.payload).action).toBe("state_changed");
    expect(iterHistory.iteration_projection).toMatchObject({
      applied_source_version: 3,
      applied_seq: 3,
      state: "cancelled",
      rev: 3,
    });

    // Real GET /sync exposes normalized action + target_state per event snapshot:
    // same object versions distinguish change, cancel and archive, while older
    // rows keep the action they were recorded with.
    const actionList = itemsOf(await apiCall("GET", syncQuery(), fixture.admin_a));
    const actionFor = (eventId: string) => actionList.find((item) => item.event_id === eventId);
    expect(actionFor(rel.sync_event_id)).toMatchObject({
      event_type: "planning.release.changed",
      action: "create",
      target_state: "plan",
      status: "skipped_stale",
    });
    expect(actionFor(archived.sync_event_id)).toMatchObject({
      event_type: "planning.release.changed",
      action: "archive",
    });
    expect(actionFor(iter.sync_event_id)).toMatchObject({
      event_type: "planning.iteration.changed",
      action: "create",
      target_state: "plan",
    });
    expect(actionFor(patched.sync_event_id)).toMatchObject({
      event_type: "planning.iteration.changed",
      action: "change",
    });
    expect(typeof actionFor(patched.sync_event_id)?.target_state).toBe("string");
    expect(actionFor(cancelled.sync_event_id)).toMatchObject({
      event_type: "planning.iteration.changed",
      action: "cancel",
      target_state: "cancelled",
    });

    installRecordingFetch();
    renderPage(fixture.admin_a);

    const staleRow = await screen.findByTestId(`sync-row-${rel.sync_event_id}`);
    expect(within(staleRow).getByText("Skipped (stale)")).toBeInTheDocument();
    expect(within(staleRow).getByText("Release · Create")).toBeInTheDocument();
    expect(
      within(staleRow).getByText("duplicate event delivery acknowledged without overwrite"),
    ).toBeInTheDocument();
    expect(within(staleRow).queryByRole("button", { name: /Retry|Resend/ })).not.toBeInTheDocument();
    expect(await screen.findByTestId(`sync-row-${archived.sync_event_id}`)).toBeInTheDocument();
    expect(within(rowFor(archived.sync_event_id)).getByText("Synced")).toBeInTheDocument();
    expect(within(rowFor(archived.sync_event_id)).getByText("Release · Archive")).toBeInTheDocument();
    expect(await screen.findByTestId(`sync-row-${iter.sync_event_id}`)).toBeInTheDocument();
    expect(within(rowFor(iter.sync_event_id)).getByText("Iteration · Create")).toBeInTheDocument();
    expect(await screen.findByTestId(`sync-row-${patched.sync_event_id}`)).toBeInTheDocument();
    expect(within(rowFor(patched.sync_event_id)).getByText("Iteration · Change")).toBeInTheDocument();
    expect(await screen.findByTestId(`sync-row-${cancelled.sync_event_id}`)).toBeInTheDocument();
    expect(within(rowFor(cancelled.sync_event_id)).getByText("Synced")).toBeInTheDocument();
    expect(within(rowFor(cancelled.sync_event_id)).getByText("Iteration · Cancel")).toBeInTheDocument();
    expect(
      within(rowFor(cancelled.sync_event_id)).queryByRole("button", { name: /Retry|Resend/ }),
    ).not.toBeInTheDocument();

    fireEvent.click(within(staleRow).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    expect(detailValue("Event ID")).toBe(rel.sync_event_id);
    expect(detailValue("Object stable ID")).toBe(`Release · ${rel.id}`);
    expect(detailValue("Business action")).toBe("Create");
    expect(detailValue("Event type")).toBe("planning.release.changed");
    expect(detailValue("Source version")).toBe("1");
    expect(detailValue("Attempts")).toBe("2");
    expect(detailValue("Last error")).toBe(
      "duplicate event delivery acknowledged without overwrite",
    );
    expect(within(screen.getByTestId("sync-detail")).getAllByText("Skipped (stale)").length).toBeGreaterThan(0);
    expect(
      within(screen.getByTestId("sync-detail")).getByText(
        "Skipped stale events are kept for history and cannot be resent.",
      ),
    ).toBeInTheDocument();

    fireEvent.click(within(rowFor(archived.sync_event_id)).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    expect(detailValue("Event ID")).toBe(archived.sync_event_id);
    expect(detailValue("Object stable ID")).toBe(`Release · ${rel.id}`);
    expect(detailValue("Business action")).toBe("Archive");
    expect(detailValue("Event type")).toBe("planning.release.changed");
    expect(detailValue("Source version")).toBe("2");

    fireEvent.click(within(rowFor(cancelled.sync_event_id)).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    expect(detailValue("Object stable ID")).toBe(`Iteration · ${iter.id}`);
    expect(detailValue("Business action")).toBe("Cancel");
    expect(detailValue("Event type")).toBe("planning.iteration.changed");
    expect(detailValue("Source version")).toBe("3");

    evidence("T-06-C03", {
      stale_event: rel.sync_event_id,
      stale_status: "skipped_stale",
      stale_attempt: 2,
      stale_rev: 2,
      projection_rev_after_duplicate: 2,
      filtered_stale_count: staleItems.length,
      filtered_success_count: 0,
      invalid_status_code: filteredInvalid.status,
      release_history_records: relHistory.sync_records.length,
      release_actions: ["create", "archive"],
      iteration_history_records: iterHistory.sync_records.length,
      iteration_actions: ["create", "change", "cancel"],
      archive_event: archived.sync_event_id,
      cancel_event: cancelled.sync_event_id,
      change_event: patched.sync_event_id,
    });
  });
});

describe.skipIf(!J_BASE_URL)("T-06-C04@06b-J: failed record retry, preconditions and recovery", () => {
  it("retries a real failed sync with If-Match and reason, then recovers after clearing the fault", async () => {
    const faultMessage = "simulated execution consumer outage";
    await ctrl("POST", "/__j/fault", { enabled: true, message: faultMessage });
    const iter = await createIteration();
    expect((await workerRun()).processed).toBe(1);

    const failedState = await stateForEvent(iter.sync_event_id);
    expect(failedState.sync_record).toMatchObject({
      status: "failed",
      attempt: 1,
      attempt_offset: 0,
      rev: 1,
      last_error: faultMessage,
      source_version: 1,
    });
    expect(failedState.outbox).toMatchObject({ status: "pending", attempt: 1 });

    const calls = installRecordingFetch();
    renderPage(fixture.admin_a);

    const failedRow = await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    expect(within(failedRow).getByText("Failed")).toBeInTheDocument();
    expect(within(failedRow).getByText(faultMessage)).toBeInTheDocument();

    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");

    // Client-side validation never sends a request.
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    expect(within(dialog).getByRole("alert")).toHaveTextContent(
      "Enter a reason between 1 and 500 characters.",
    );
    expect(calls.filter((call) => call.method === "POST")).toHaveLength(0);

    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "x".repeat(501) },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    expect(within(dialog).getByRole("alert")).toHaveTextContent(
      "The reason must be 500 characters or fewer.",
    );
    expect(calls.filter((call) => call.method === "POST")).toHaveLength(0);

    const reason = "Consumer outage cleared for retry";
    fireEvent.change(within(dialog).getByLabelText("Reason"), { target: { value: reason } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));

    await within(dialog).findByTestId("sync-retry-result");
    expect(within(dialog).getByText("Retry accepted")).toBeInTheDocument();
    expect(within(dialog).getByText(/was re-queued as attempt 2\./)).toBeInTheDocument();
    expect(within(dialog).getByText(iter.sync_event_id)).toBeInTheDocument();

    const retryPosts = calls.filter(
      (call) =>
        call.method === "POST" &&
        call.path === `/api/collab/v1/sync/${iter.sync_event_id}/retry`,
    );
    expect(retryPosts).toHaveLength(1);
    const retryCall = retryPosts[0];
    if (!retryCall) throw new Error("missing captured retry request");
    expect(retryCall.ifMatch).toBe("1");
    expect(retryCall.idempotencyKey).toBeTruthy();
    expect(JSON.parse(retryCall.body ?? "{}")).toEqual({ reason });

    const afterRetry = await stateForEvent(iter.sync_event_id);
    expect(afterRetry.sync_record).toMatchObject({
      status: "pending",
      attempt: 2,
      attempt_offset: 1,
      rev: 2,
      retry_reason: reason,
      retried_by: fixture.admin_a,
      last_error: faultMessage,
    });
    expect(afterRetry.sync_record?.retried_at).toBeTruthy();
    expect(afterRetry.sync_record?.scheduled_at).toBeTruthy();
    expect(afterRetry.outbox).toMatchObject({ status: "pending", attempt: 0 });

    const retryAudit = await fetchAudit({
      tenant_id: fixture.tenant_a,
      action: "sync.retry",
      result: "success",
      target_id: iter.sync_event_id,
    });
    expect(retryAudit).toHaveLength(1);
    expect(retryAudit[0]).toMatchObject({
      actor_id: fixture.admin_a,
      result: "success",
      reason_code: null,
      target_id: iter.sync_event_id,
    });
    expect(retryAudit[0]?.metadata).toMatchObject({
      attempt: 2,
      event_id: iter.sync_event_id,
      original_event_id: iter.sync_event_id,
      reason,
    });

    // Contract idempotency and If-Match semantics against the real backend.
    const replay = await retryEventRaw(iter.sync_event_id, fixture.admin_a, {
      reason,
      ifMatch: "1",
      idempotencyKey: retryCall.idempotencyKey,
    });
    expect(replay.status).toBe(202);
    expect(replay.headers.get("Idempotent-Replayed")).toBe("true");
    expect(dataOf(replay)).toMatchObject({ attempt: 2, event_id: iter.sync_event_id });

    const reusedKey = await retryEventRaw(iter.sync_event_id, fixture.admin_a, {
      reason: "Different reason for same key",
      ifMatch: "1",
      idempotencyKey: retryCall.idempotencyKey,
    });
    expect(reusedKey.status).toBe(409);
    expect(reusedKey.body).toMatchObject({
      code: "KEY_REUSED",
      field: "Idempotency-Key",
    });

    const staleRev = await retryEventRaw(iter.sync_event_id, fixture.admin_a, {
      reason: "Stale revision",
      ifMatch: "1",
    });
    expect(staleRev.status).toBe(409);
    expect(staleRev.body).toMatchObject({ code: "REV_CONFLICT" });

    const missingIfMatch = await apiCall(
      "POST",
      `/api/collab/v1/sync/${iter.sync_event_id}/retry`,
      fixture.admin_a,
      { idempotencyKey: createIdempotencyKey(), body: { reason: "Missing precondition" } },
    );
    expect(missingIfMatch.status).toBe(400);
    expect(missingIfMatch.body).toMatchObject({ code: "INVALID_FIELD", field: "If-Match" });

    const weakIfMatch = await retryEventRaw(iter.sync_event_id, fixture.admin_a, {
      reason: "Weak precondition",
      ifMatch: 'W/"2"',
    });
    expect(weakIfMatch.status).toBe(400);
    expect(weakIfMatch.body).toMatchObject({ code: "INVALID_FIELD", field: "If-Match" });

    const nonIntIfMatch = await retryEventRaw(iter.sync_event_id, fixture.admin_a, {
      reason: "Non-integer precondition",
      ifMatch: "two",
    });
    expect(nonIntIfMatch.status).toBe(400);
    expect(nonIntIfMatch.body).toMatchObject({ code: "INVALID_FIELD", field: "If-Match" });

    const afterPreconditions = await stateForEvent(iter.sync_event_id);
    expect(afterPreconditions.sync_record).toMatchObject({
      status: "pending",
      attempt: 2,
      rev: 2,
    });

    await ctrl("POST", "/__j/fault", { enabled: false });
    expect((await workerRun()).processed).toBe(1);
    const recovered = await stateForEvent(iter.sync_event_id);
    expect(recovered.sync_record).toMatchObject({
      status: "success",
      attempt: 2,
      rev: 2,
      last_error: null,
      source_version: 1,
    });
    expect(recovered.sync_record?.synced_at).toBeTruthy();
    expect(recovered.outbox).toMatchObject({ status: "sent" });
    const recoveredObj = await stateForObject(iter.id);
    expect(recoveredObj.iteration_projection).toMatchObject({
      applied_source_version: 1,
      applied_seq: 1,
      observed_source_version: 1,
      sync_status: "success",
    });

    fireEvent.click(within(dialog).getByRole("button", { name: "Done" }));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    const detailWithResult = await screen.findByTestId("sync-detail");
    expect(within(detailWithResult).getByTestId("sync-detail-retry-result")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(within(rowFor(iter.sync_event_id)).getByText("Synced")).toBeInTheDocument();
    });
    fireEvent.click(within(rowFor(iter.sync_event_id)).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    expect(detailValue("Source version")).toBe("1");
    expect(detailValue("Attempts")).toBe("2");
    expect(detailValue("Last error")).toBe("No error");

    evidence("T-06-C04", {
      event_id: iter.sync_event_id,
      failed_status: 200,
      retry_post_status: 202,
      retry_if_match: "1",
      retry_attempt: 2,
      retry_record_rev: 2,
      replay_status: replay.status,
      replay_header: replay.headers.get("Idempotent-Replayed"),
      key_reused_status: reusedKey.status,
      stale_rev_status: staleRev.status,
      missing_if_match_status: missingIfMatch.status,
      weak_if_match_status: weakIfMatch.status,
      non_int_if_match_status: nonIntIfMatch.status,
      recovered_status: "success",
      recovered_attempt: 2,
      projection_source_version: 1,
    });
  });

  it("surfaces a stale-rev conflict in the dialog and resends with the refreshed rev", async () => {
    await ctrl("POST", "/__j/fault", { enabled: true });
    const iter = await createIteration();
    expect((await workerRun()).processed).toBe(1);

    const calls = installRecordingFetch();
    renderPage(fixture.admin_a);
    const failedRow = await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    expect(within(failedRow).getByText("Failed")).toBeInTheDocument();

    // Another operator retries first, moving the record from rev 1 to rev 2.
    const external = await retryEventRaw(iter.sync_event_id, fixture.admin_a, {
      reason: "External operator retry",
      ifMatch: "1",
    });
    expect(external.status).toBe(202);
    const afterExternal = await stateForEvent(iter.sync_event_id);
    expect(afterExternal.sync_record).toMatchObject({
      status: "pending",
      attempt: 2,
      rev: 2,
    });

    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "UI retry with stale rev" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));

    await waitFor(() => {
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "The record changed. Reload and try again.",
      );
    });
    const stalePost = calls.filter(
      (call) =>
        call.method === "POST" &&
        call.path === `/api/collab/v1/sync/${iter.sync_event_id}/retry`,
    );
    expect(stalePost).toHaveLength(1);
    expect(stalePost[0]?.ifMatch).toBe("1");

    const afterConflict = await stateForEvent(iter.sync_event_id);
    expect(afterConflict.sync_record).toMatchObject({
      status: "pending",
      attempt: 2,
      rev: 2,
      retry_reason: "External operator retry",
    });

    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(within(rowFor(iter.sync_event_id)).getByText("Pending")).toBeInTheDocument();
    });
    fireEvent.click(within(rowFor(iter.sync_event_id)).getByRole("button", { name: "Resend" }));
    const resendDialog = await screen.findByTestId("sync-retry-dialog");
    expect(within(resendDialog).getByText("Resend sync event")).toBeInTheDocument();
    fireEvent.change(within(resendDialog).getByLabelText("Reason"), {
      target: { value: "Resend with refreshed rev" },
    });
    fireEvent.click(within(resendDialog).getByRole("button", { name: "Resend" }));

    await within(resendDialog).findByTestId("sync-retry-result");
    expect(within(resendDialog).getByText(/was re-queued as attempt 3\./)).toBeInTheDocument();

    const resendPosts = calls.filter(
      (call) =>
        call.method === "POST" &&
        call.path === `/api/collab/v1/sync/${iter.sync_event_id}/retry`,
    );
    expect(resendPosts).toHaveLength(2);
    expect(resendPosts[1]?.ifMatch).toBe("2");
    expect(resendPosts[1]?.idempotencyKey).not.toBe(resendPosts[0]?.idempotencyKey);

    const afterResend = await stateForEvent(iter.sync_event_id);
    expect(afterResend.sync_record).toMatchObject({
      status: "pending",
      attempt: 3,
      attempt_offset: 2,
      rev: 3,
      retry_reason: "Resend with refreshed rev",
      retried_by: fixture.admin_a,
    });

    await ctrl("POST", "/__j/fault", { enabled: false });
    expect((await workerRun()).processed).toBe(1);
    const recovered = await stateForEvent(iter.sync_event_id);
    expect(recovered.sync_record).toMatchObject({
      status: "success",
      attempt: 3,
      rev: 3,
      last_error: null,
    });

    fireEvent.click(within(resendDialog).getByRole("button", { name: "Done" }));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(within(rowFor(iter.sync_event_id)).getByText("Synced")).toBeInTheDocument();
    });
    fireEvent.click(within(rowFor(iter.sync_event_id)).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    expect(detailValue("Attempts")).toBe("3");
    expect(detailValue("Last error")).toBe("No error");

    evidence("T-06-C04", {
      event_id: iter.sync_event_id,
      conflict_status: 409,
      conflict_reason: "REV_CONFLICT",
      stale_if_match: "1",
      refreshed_if_match: "2",
      resend_attempt: 3,
      record_rev: 3,
      final_status: "success",
    });
  });

  it("replays the same retry after a lost response so the real backend increments attempt once", async () => {
    const faultMessage = "simulated execution consumer outage";
    await ctrl("POST", "/__j/fault", { enabled: true, message: faultMessage });
    const iter = await createIteration();
    expect((await workerRun()).processed).toBe(1);

    let loseFirstResponse = true;
    const calls = installRecordingFetch(async (base, input, init) => {
      const url = new URL(
        typeof input === "string"
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url,
      );
      if (
        (init?.method ?? "GET").toUpperCase() === "POST" &&
        url.pathname === `/api/collab/v1/sync/${iter.sync_event_id}/retry` &&
        loseFirstResponse
      ) {
        loseFirstResponse = false;
        // The real backend accepts and stores the 202 before the response is lost.
        const accepted = await base(input, init);
        expect(accepted.status).toBe(202);
        throw new TypeError("Failed to fetch");
      }
      return base(input, init);
    });
    renderPage(fixture.admin_a);

    const failedRow = await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Lost response retry" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));

    await waitFor(() => {
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "Network error. Check your connection and try again.",
      );
    });
    const afterLost = await stateForEvent(iter.sync_event_id);
    expect(afterLost.sync_record).toMatchObject({
      status: "pending",
      attempt: 2,
      attempt_offset: 1,
      rev: 2,
      retry_reason: "Lost response retry",
      retried_by: fixture.admin_a,
    });
    const postsAfterLost = calls.filter((call) => call.method === "POST");
    expect(postsAfterLost).toHaveLength(1);
    const firstKey = postsAfterLost[0]?.idempotencyKey;
    expect(firstKey).toBeTruthy();

    // Same event and body reuses the key, so the backend replays the 202.
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await within(dialog).findByTestId("sync-retry-result");
    expect(within(dialog).getByText(/was re-queued as attempt 2\./)).toBeInTheDocument();

    const posts = calls.filter((call) => call.method === "POST");
    expect(posts).toHaveLength(2);
    expect(posts[0]?.idempotencyKey).toBe(firstKey);
    expect(posts[1]?.idempotencyKey).toBe(firstKey);
    expect(posts[0]?.ifMatch).toBe("1");
    expect(posts[1]?.ifMatch).toBe("1");
    const afterReplay = await stateForEvent(iter.sync_event_id);
    expect(afterReplay.sync_record).toMatchObject({
      status: "pending",
      attempt: 2,
      rev: 2,
      retry_reason: "Lost response retry",
    });
    const replayAudit = await fetchAudit({
      tenant_id: fixture.tenant_a,
      action: "sync.retry",
      result: "success",
      target_id: iter.sync_event_id,
    });
    expect(replayAudit.length).toBeGreaterThanOrEqual(1);
    expect(
      replayAudit.every((item) => asRecord(item.metadata).attempt === 2),
    ).toBe(true);

    await ctrl("POST", "/__j/fault", { enabled: false });
    expect((await workerRun()).processed).toBe(1);
    const recovered = await stateForEvent(iter.sync_event_id);
    expect(recovered.sync_record).toMatchObject({
      status: "success",
      attempt: 2,
      rev: 2,
      last_error: null,
    });

    fireEvent.click(within(dialog).getByRole("button", { name: "Done" }));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(within(rowFor(iter.sync_event_id)).getByText("Synced")).toBeInTheDocument();
    });

    evidence("T-06-C04", {
      event_id: iter.sync_event_id,
      lost_response_attempt: 2,
      replayed_attempt: 2,
      same_idempotency_key: true,
      record_rev: 2,
      replay_audit_entries: replayAudit.length,
      final_status: "success",
    });
  });

  it("accepts a 500-code-point emoji reason and rejects 501 before calling the real backend", async () => {
    await ctrl("POST", "/__j/fault", { enabled: true });
    const iter = await createIteration();
    expect((await workerRun()).processed).toBe(1);

    const calls = installRecordingFetch();
    renderPage(fixture.admin_a);
    const failedRow = await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");

    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: `  ${"😀".repeat(501)}  ` },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    expect(within(dialog).getByRole("alert")).toHaveTextContent(
      "The reason must be 500 characters or fewer.",
    );
    expect(calls.filter((call) => call.method === "POST")).toHaveLength(0);

    const allowed = "😀".repeat(500);
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: `  ${allowed}  ` },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await within(dialog).findByTestId("sync-retry-result");
    expect(within(dialog).getByText(/was re-queued as attempt 2\./)).toBeInTheDocument();

    const posts = calls.filter((call) => call.method === "POST");
    expect(posts).toHaveLength(1);
    expect(posts[0]?.ifMatch).toBe("1");
    expect(JSON.parse(posts[0]?.body ?? "{}")).toEqual({ reason: allowed });
    const pending = await stateForEvent(iter.sync_event_id);
    expect(pending.sync_record).toMatchObject({
      status: "pending",
      attempt: 2,
      rev: 2,
      retry_reason: allowed,
    });

    evidence("T-06-C04", {
      event_id: iter.sync_event_id,
      rejected_501_code_points: true,
      accepted_500_code_points: true,
      attempt: 2,
      record_rev: 2,
    });
  });
});

describe.skipIf(!J_BASE_URL)("T-06-C05@06b-J: authoritative permissions, denial handling and scope isolation", () => {
  it("consumes GET /sync permissions, refreshes after grant, 403 revocation and restore", async () => {
    await ctrl("POST", "/__j/fault", { enabled: true });
    const iter = await createIteration();
    expect((await workerRun()).processed).toBe(1);

    const calls = installRecordingFetch();
    renderPage(fixture.member_a);

    const initialRow = await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    expect(within(initialRow).getByText("Failed")).toBeInTheDocument();
    expect(within(initialRow).getByRole("button", { name: "Retry" })).toBeDisabled();
    expect(calls.every((call) => call.method === "GET")).toBe(true);

    const memberList = await apiCall("GET", syncQuery(), fixture.member_a);
    expect(memberList.status).toBe(200);
    expect(asRecord(asRecord(memberList.body).permissions)).toEqual({
      "sync.read": true,
      "sync.retry": false,
    });

    // Explicit project-scope grant makes retry effective for the member; a
    // refresh of the view consumes the fresh GET /sync metadata.
    const allow = await createPolicy(retryAllowPolicyForMember(), createIdempotencyKey());
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(
        within(rowFor(iter.sync_event_id)).getByRole("button", { name: "Retry" }),
      ).not.toBeDisabled();
    });
    const allowedList = await apiCall("GET", syncQuery(), fixture.member_a);
    expect(asRecord(asRecord(allowedList.body).permissions)).toEqual({
      "sync.read": true,
      "sync.retry": true,
    });

    // A deny-wins role policy revoked after the UI loaded makes the real POST
    // return 403; the page re-fetches GET /sync and disables the write entry.
    const deny = await createPolicy(retryDenyRolePolicy(), createIdempotencyKey());
    const retryButton = within(rowFor(iter.sync_event_id)).getByRole("button", { name: "Retry" });
    fireEvent.click(retryButton);
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Member retry while denied" },
    });
    const getsBeforeDeniedPost = calls.filter(
      (call) => call.method === "GET" && call.path.startsWith("/api/collab/v1/sync"),
    ).length;
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));

    await waitFor(() => {
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "You do not have permission for this operation.",
      );
    });
    expect(within(dialog).getByText(/denied and audited/)).toBeInTheDocument();
    await waitFor(() => {
      expect(
        calls.filter(
          (call) => call.method === "GET" && call.path.startsWith("/api/collab/v1/sync"),
        ).length,
      ).toBeGreaterThan(getsBeforeDeniedPost);
    });
    await waitFor(() => {
      expect(within(dialog).getByRole("button", { name: "Retry" })).toBeDisabled();
    });

    const deniedAudit = await fetchAudit({
      tenant_id: fixture.tenant_a,
      action: "sync.retry",
      result: "denied",
      target_id: iter.sync_event_id,
    });
    expect(deniedAudit).toHaveLength(1);
    expect(deniedAudit[0]).toMatchObject({
      actor_id: fixture.member_a,
      result: "denied",
      reason_code: "DENIED",
      target_id: iter.sync_event_id,
    });
    const unchanged = await stateForEvent(iter.sync_event_id);
    expect(unchanged.sync_record).toMatchObject({
      status: "failed",
      attempt: 1,
      rev: 1,
      retried_by: null,
      retry_reason: null,
    });

    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    expect(
      within(rowFor(iter.sync_event_id)).getByRole("button", { name: "Retry" }),
    ).toBeDisabled();

    // Deleting the deny restores the explicit allow; refresh re-enables retry
    // and the real POST succeeds with 202 and updates the sync record.
    await deletePolicy(deny.id, deny.rev, createIdempotencyKey());
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(
        within(rowFor(iter.sync_event_id)).getByRole("button", { name: "Retry" }),
      ).not.toBeDisabled();
    });
    const restoredList = await apiCall("GET", syncQuery(), fixture.member_a);
    expect(asRecord(asRecord(restoredList.body).permissions)).toEqual({
      "sync.read": true,
      "sync.retry": true,
    });

    fireEvent.click(
      within(rowFor(iter.sync_event_id)).getByRole("button", { name: "Retry" }),
    );
    const restoredDialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(restoredDialog).getByLabelText("Reason"), {
      target: { value: "Member retry after restore" },
    });
    fireEvent.click(within(restoredDialog).getByRole("button", { name: "Retry" }));
    await within(restoredDialog).findByTestId("sync-retry-result");
    expect(within(restoredDialog).getByText(/was re-queued as attempt 2\./)).toBeInTheDocument();
    const applied = await stateForEvent(iter.sync_event_id);
    expect(applied.sync_record).toMatchObject({
      status: "pending",
      attempt: 2,
      rev: 2,
      retry_reason: "Member retry after restore",
      retried_by: fixture.member_a,
    });
    expect(allow.id).toBeTruthy();

    evidence("T-06-C05", {
      event_id: iter.sync_event_id,
      member_initial_permissions: { "sync.read": true, "sync.retry": false },
      granted_permissions: { "sync.read": true, "sync.retry": true },
      denied_post_status: 403,
      denied_audit_count: deniedAudit.length,
      get_refetched_after_403: true,
      revocation_disabled_write: true,
      restored_permissions: { "sync.read": true, "sync.retry": true },
      restored_retry_attempt: 2,
      restored_record_rev: 2,
    });
  });

  it("hides records after a real sync.read denial, never reuses cached filter rows and restores from fresh responses", async () => {
    const user = userEvent.setup();
    await ctrl("POST", "/__j/fault", { enabled: true });
    const iter = await createIteration();
    expect((await workerRun()).processed).toBe(1);
    await createPolicy(retryAllowPolicyForMember(), createIdempotencyKey());

    const calls = installRecordingFetch();
    renderPage(fixture.member_a);

    const failedRow = await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    expect(within(failedRow).getByRole("button", { name: "Retry" })).not.toBeDisabled();

    // Cache the Failed filter while read access is granted so a later denial
    // proves cached rows cannot resurface after the permission version moves.
    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "Failed" }));
    await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "All" }));
    const activeRow = await screen.findByTestId(`sync-row-${iter.sync_event_id}`);

    fireEvent.click(within(activeRow).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    fireEvent.click(within(activeRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Member retry while read revoked" },
    });

    const denyRetry = await createPolicy(retryDenyRolePolicy(), createIdempotencyKey());
    const denyRead = await createPolicy(readDenyRolePolicy(), createIdempotencyKey());
    const getsBeforeDenial = calls.filter(
      (call) => call.method === "GET" && call.path.startsWith("/api/collab/v1/sync"),
    ).length;
    fireEvent.click(screen.getByRole("button", { name: "Refresh", hidden: true }));

    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    expect(
      await screen.findByText("You do not have permission for this operation."),
    ).toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${iter.sync_event_id}`)).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(
      calls.filter(
        (call) => call.method === "GET" && call.path.startsWith("/api/collab/v1/sync"),
      ).length,
    ).toBeGreaterThan(getsBeforeDenial);
    const readDeniedAudit = await fetchAudit({
      tenant_id: fixture.tenant_a,
      action: "sync.read",
      result: "denied",
    });
    expect(readDeniedAudit.length).toBeGreaterThanOrEqual(1);

    // Switching to the previously cached Failed filter while read-denied must
    // fetch under the new permission version instead of displaying old rows.
    const getsBeforeSwitch = calls.filter(
      (call) => call.method === "GET" && call.path.startsWith("/api/collab/v1/sync"),
    ).length;
    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "Failed" }));
    expect(screen.queryByTestId(`sync-row-${iter.sync_event_id}`)).not.toBeInTheDocument();
    await waitFor(() => {
      expect(
        calls.filter(
          (call) => call.method === "GET" && call.path.startsWith("/api/collab/v1/sync"),
        ).length,
      ).toBeGreaterThan(getsBeforeSwitch);
    });
    await waitFor(() => {
      expect(
        screen.getByText("You do not have permission for this operation."),
      ).toBeInTheDocument();
    });
    expect(screen.queryByTestId(`sync-row-${iter.sync_event_id}`)).not.toBeInTheDocument();

    // Deleting only the read deny restores browsing from the real response
    // while sync.retry stays denied (read=true, retry=false).
    await deletePolicy(denyRead.id, denyRead.rev, createIdempotencyKey());
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    const restoredRow = await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    expect(within(restoredRow).getByRole("button", { name: "Retry" })).toBeDisabled();
    expect(
      screen.getAllByText(/requires the sync\.retry permission/).length,
    ).toBeGreaterThan(0);
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();

    await deletePolicy(denyRetry.id, denyRetry.rev, createIdempotencyKey());
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(
        within(rowFor(iter.sync_event_id)).getByRole("button", { name: "Retry" }),
      ).not.toBeDisabled();
    });

    evidence("T-06-C05", {
      event_id: iter.sync_event_id,
      read_revoked_get_status: 403,
      read_revoked_hid_records: true,
      detail_and_retry_cleared: true,
      cached_filter_not_reused: true,
      read_restored_rows_visible: true,
      retry_false_read_true_browsable: true,
      retry_restored_enabled: true,
      read_denied_audit_count: readDeniedAudit.length,
    });
  });

  it("isolates tenant and scope reads, shows mapped errors, and switches scope cache safely", async () => {
    const iter = await createIteration();

    const guestRead = await apiCall("GET", syncQuery(), fixture.guest_a);
    expect(guestRead.status).toBe(403);
    expect(guestRead.body).toMatchObject({ code: "DENIED" });

    const outsiderRead = await apiCall("GET", syncQuery(), fixture.outsider_b);
    expect(outsiderRead.status).toBe(404);
    expect(outsiderRead.body).toMatchObject({ code: "NOT_FOUND" });

    const readAudits = await fetchAudit({ action: "sync.read", result: "denied" });
    expect(readAudits.some((item) => item.actor_id === fixture.guest_a && item.reason_code === "DENIED")).toBe(true);
    expect(
      readAudits.some(
        (item) => item.actor_id === fixture.outsider_b && item.reason_code === "NOT_FOUND",
      ),
    ).toBe(true);

    const calls = installRecordingFetch();

    renderPage(fixture.guest_a);
    expect(
      await screen.findByText("You do not have permission for this operation."),
    ).toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${iter.sync_event_id}`)).not.toBeInTheDocument();
    expect(screen.queryByText(iter.sync_event_id)).not.toBeInTheDocument();
    cleanup();

    renderPage(fixture.outsider_b, {
      tenantId: fixture.tenant_a,
      workspaceId: fixture.workspace_a1,
      projectId: fixture.project_a,
    });
    expect(
      await screen.findByText("The record was not found or is outside your scope."),
    ).toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${iter.sync_event_id}`)).not.toBeInTheDocument();
    expect(screen.queryByText(iter.sync_event_id)).not.toBeInTheDocument();
    cleanup();

    const { queryClient, rerender } = renderPage(fixture.admin_a);
    await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    expect(calls.some((call) => call.path.includes(`tenant_id=${fixture.tenant_a}`))).toBe(true);

    // Switching scope re-keys the cache: the old scope's rows disappear and a
    // new GET for project_a2 is issued.
    rerender(
      <QueryClientProvider client={queryClient}>
        <CollabSyncPage
          workspaceId={fixture.workspace_a1}
          tenantId={fixture.tenant_a}
          projectId={fixture.project_a2}
          userId={fixture.admin_a}
        />
      </QueryClientProvider>,
    );
    expect(await screen.findByText("No sync records")).toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${iter.sync_event_id}`)).not.toBeInTheDocument();
    expect(calls.some((call) => call.path.includes(`project_id=${fixture.project_a2}`))).toBe(true);

    evidence("T-06-C05", {
      event_id: iter.sync_event_id,
      guest_read_status: guestRead.status,
      guest_code: "DENIED",
      outsider_read_status: outsiderRead.status,
      outsider_code: "NOT_FOUND",
      read_denied_audits: readAudits.length,
      scope_switch_empty: true,
      scoped_get_seen: true,
    });
  });

  it("clears state on a scope switch and ignores a late real 403", async () => {
    await ctrl("POST", "/__j/fault", { enabled: true });
    const iter = await createIteration();
    expect((await workerRun()).processed).toBe(1);
    const allow = await createPolicy(retryAllowPolicyForMember(), createIdempotencyKey());

    let gate: { promise: Promise<void>; release: () => void } | null = null;
    const calls = installRecordingFetch(async (base, input, init) => {
      if ((init?.method ?? "GET").toUpperCase() === "POST" && gate) {
        await gate.promise;
      }
      return base(input, init);
    });
    const { queryClient, rerender } = renderPage(fixture.member_a);
    const failedRow = await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    expect(within(failedRow).getByRole("button", { name: "Retry" })).not.toBeDisabled();
    fireEvent.click(within(failedRow).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Old context member retry" },
    });
    let release: () => void = () => {};
    gate = {
      promise: new Promise<void>((resolve) => {
        release = resolve;
      }),
      release: () => release(),
    };
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(within(dialog).getByRole("button", { name: /Retrying/ })).toBeDisabled();
    });

    // Revoke the grant while the old request is in flight, then switch scope.
    await deletePolicy(allow.id, allow.rev, createIdempotencyKey());
    rerender(
      <QueryClientProvider client={queryClient}>
        <CollabSyncPage
          workspaceId={fixture.workspace_a1}
          tenantId={fixture.tenant_a}
          projectId={fixture.project_a2}
          userId={fixture.member_a}
        />
      </QueryClientProvider>,
    );
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(await screen.findByText("No sync records")).toBeInTheDocument();
    const projectA2GetsBefore = calls.filter(
      (call) => call.method === "GET" && call.path.includes(`project_id=${fixture.project_a2}`),
    ).length;

    gate.release();
    gate = null;
    await waitFor(
      async () => {
        const deniedAudit = await fetchAudit({
          tenant_id: fixture.tenant_a,
          action: "sync.retry",
          result: "denied",
          target_id: iter.sync_event_id,
        });
        expect(deniedAudit).toHaveLength(1);
      },
      { timeout: 5000 },
    );
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(await screen.findByText("No sync records")).toBeInTheDocument();
    expect(
      calls.filter(
        (call) => call.method === "GET" && call.path.includes(`project_id=${fixture.project_a2}`),
      ).length,
    ).toBe(projectA2GetsBefore);
    const unchanged = await stateForEvent(iter.sync_event_id);
    expect(unchanged.sync_record).toMatchObject({
      status: "failed",
      attempt: 1,
      rev: 1,
      retried_by: null,
    });

    evidence("T-06-C05", {
      event_id: iter.sync_event_id,
      scope_switch: "project_a->project_a2",
      late_403_ignored: true,
      denied_audit_count: 1,
      record_attempt: 1,
      record_rev: 1,
      new_scope_gets_unchanged: true,
    });
  });

  it("clears retry results on a scope switch and ignores a late real 202", async () => {
    await ctrl("POST", "/__j/fault", { enabled: true });
    const iter = await createIteration();
    expect((await workerRun()).processed).toBe(1);

    let gate: { promise: Promise<void>; release: () => void } | null = null;
    installRecordingFetch(async (base, input, init) => {
      if ((init?.method ?? "GET").toUpperCase() === "POST" && gate) {
        await gate.promise;
      }
      return base(input, init);
    });
    const { queryClient, rerender } = renderPage(fixture.admin_a);
    const failedRow = await screen.findByTestId(`sync-row-${iter.sync_event_id}`);
    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Late 202 J reason" },
    });
    let release: () => void = () => {};
    gate = {
      promise: new Promise<void>((resolve) => {
        release = resolve;
      }),
      release: () => release(),
    };
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(within(dialog).getByRole("button", { name: /Retrying/ })).toBeDisabled();
    });

    rerender(
      <QueryClientProvider client={queryClient}>
        <CollabSyncPage
          workspaceId={fixture.workspace_a1}
          tenantId={fixture.tenant_a}
          projectId={fixture.project_a2}
          userId={fixture.admin_a}
        />
      </QueryClientProvider>,
    );
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(await screen.findByText("No sync records")).toBeInTheDocument();

    gate.release();
    gate = null;
    await waitFor(
      async () => {
        const applied = await stateForEvent(iter.sync_event_id);
        expect(applied.sync_record).toMatchObject({
          status: "pending",
          attempt: 2,
          rev: 2,
          retry_reason: "Late 202 J reason",
        });
      },
      { timeout: 5000 },
    );
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail-retry-result")).not.toBeInTheDocument();
    expect(await screen.findByText("No sync records")).toBeInTheDocument();

    evidence("T-06-C05", {
      event_id: iter.sync_event_id,
      scope_switch: "project_a->project_a2",
      late_202_ignored: true,
      backend_attempt: 2,
      backend_rev: 2,
      new_scope_empty: true,
    });
  });
});
