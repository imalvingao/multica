import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { I18nProvider } from "@multica/core/i18n/react";
import enCollab from "@multica/views/locales/en/collab_t06.json";
import enCommon from "@multica/views/locales/en/common.json";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import { createIdempotencyKey } from "@multica/core/collab/t06/mutations";

/**
 * T-06-C05@06b-J through the real /[workspaceSlug]/collab/sync route.
 *
 * Requires the isolated T-06a harness/database:
 *   COLLAB_J_BASE_URL=http://127.0.0.1:18080 \
 *     pnpm --filter @multica/web exec vitest run \
 *     'app/[workspaceSlug]/(dashboard)/collab/sync/page.integration.test.tsx'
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
  workspace_a1: string;
  project_a: string;
  project_a2: string;
  admin_a: string;
  member_a: string;
  req_a: string;
  req_a2: string;
  scopes: Record<string, FixtureScope>;
}

interface RouteMockState {
  searchParams: URLSearchParams;
  workspace: { id: string; tenant_id: string } | null;
  tenantId: string | null;
  user: { id: string } | null;
}

const routeMock = vi.hoisted<RouteMockState>(() => ({
  searchParams: new URLSearchParams(),
  workspace: null,
  tenantId: null,
  user: null,
}));

vi.mock("next/navigation", () => ({
  useSearchParams: () => routeMock.searchParams,
}));

vi.mock("@multica/core/paths", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/paths")>(
    "@multica/core/paths",
  );
  return { ...actual, useCurrentWorkspace: () => routeMock.workspace };
});

vi.mock("@multica/core/tenant/store", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/tenant/store")>(
    "@multica/core/tenant/store",
  );
  return { ...actual, useCurrentTenantId: () => routeMock.tenantId };
});

vi.mock("@multica/core/auth", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/auth")>(
    "@multica/core/auth",
  );
  const useAuthStore = Object.assign(
    (selector: (state: RouteMockState) => unknown) => selector(routeMock),
    { getState: () => routeMock },
  );
  return { ...actual, useAuthStore };
});

import CollabSyncRoutePage from "./page";

interface CapturedCall {
  method: string;
  path: string;
  ifMatch?: string;
  body?: string;
}

let realFetch: typeof fetch;
let fixture: Fixture;

const RESOURCES = { en: { collab_t06: enCollab, common: enCommon } };

function asRecord(value: unknown): Json {
  return value !== null && typeof value === "object" ? (value as Json) : {};
}

async function ctrl<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await realFetch(`${J_BASE_URL}${path}`, {
    method,
    headers: body !== undefined ? { "Content-Type": "application/json" } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  if (!res.ok) throw new Error(`harness control ${method} ${path} -> ${res.status}: ${text}`);
  return (text ? JSON.parse(text) : {}) as T;
}

async function apiCall(
  method: string,
  path: string,
  user: string,
  opts: { body?: unknown; idempotencyKey?: string; ifMatch?: string } = {},
) {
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
  return { status: res.status, body: (text ? JSON.parse(text) : null) as Json };
}

function installRecordingFetch(): CapturedCall[] {
  const calls: CapturedCall[] = [];
  vi.stubGlobal(
    "fetch",
    (async (input: RequestInfo | URL, init?: RequestInit) => {
      const rawUrl =
        typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      const url = new URL(rawUrl, J_BASE_URL);
      const headers = new Headers(init?.headers);
      calls.push({
        method: (init?.method ?? "GET").toUpperCase(),
        path: `${url.pathname}${url.search}`,
        ifMatch: headers.get("If-Match") ?? undefined,
        body: typeof init?.body === "string" ? init.body : undefined,
      });
      return realFetch(input, init);
    }) as typeof fetch,
  );
  return calls;
}

function rowFor(eventId: string): HTMLElement {
  return screen.getByTestId(`sync-row-${eventId}`);
}

function useApiUser(user: string) {
  const client = new ApiClient(J_BASE_URL);
  client.setToken(user);
  setApiInstance(client);
}

function routeTree(queryClient: QueryClient): ReactNode {
  return (
    <I18nProvider locale="en" resources={RESOURCES}>
      <QueryClientProvider client={queryClient}>
        <CollabSyncRoutePage />
      </QueryClientProvider>
    </I18nProvider>
  );
}

async function createPolicy(body: Json, idempotencyKey: string): Promise<{ id: string; rev: number }> {
  const res = await apiCall("POST", "/api/collab/v1/policies", fixture.admin_a, {
    idempotencyKey,
    body,
  });
  expect(res.status).toBe(201);
  const data = asRecord(res.body.data);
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

async function createPendingIterationInProjectA2(): Promise<string> {
  const created = await apiCall("POST", "/api/collab/v1/iterations", fixture.admin_a, {
    idempotencyKey: createIdempotencyKey(),
    body: {
      scope: { ...fixture.scopes.project_a2 },
      name: "Route C05 Project A2 Iter",
      start_at: "2026-12-28T00:00:00Z",
      requirement_ids: [fixture.req_a2],
    },
  });
  expect(created.status).toBe(201);
  return String(asRecord(created.body.data).sync_event_id);
}

async function createFailedIteration(): Promise<string> {
  await ctrl("POST", "/__j/fault", { enabled: true });
  const created = await apiCall("POST", "/api/collab/v1/iterations", fixture.admin_a, {
    idempotencyKey: createIdempotencyKey(),
    body: {
      scope: { ...fixture.scopes.project_a },
      name: "Route C05 Iter",
      start_at: "2026-12-28T00:00:00Z",
      requirement_ids: [fixture.req_a],
    },
  });
  expect(created.status).toBe(201);
  const data = asRecord(created.body.data);
  const eventId = String(data.sync_event_id);
  const run = await ctrl<{ processed: number }>("POST", "/__j/worker/run", {});
  expect(run.processed).toBe(1);
  return eventId;
}

async function auditRetryDenied(eventId: string) {
  const search = new URLSearchParams({
    tenant_id: fixture.tenant_a,
    action: "sync.retry",
    result: "denied",
    target_id: eventId,
  });
  const res = await ctrl<{ items: Json[] }>("GET", `/__j/audit?${search.toString()}`);
  return res.items ?? [];
}

beforeEach(async () => {
  realFetch = globalThis.fetch.bind(globalThis);
  await ctrl("POST", "/__j/reset");
  fixture = await ctrl<Fixture>("GET", "/__j/fixture");
  routeMock.workspace = { id: fixture.workspace_a1, tenant_id: fixture.tenant_a };
  routeMock.tenantId = fixture.tenant_a;
  routeMock.user = { id: fixture.member_a };
  routeMock.searchParams = new URLSearchParams({ project_id: fixture.project_a });
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe.skipIf(!J_BASE_URL)("T-06-C05@06b-J real route: authoritative permissions, refresh, restore and isolation", () => {
  it("enforces grant, 403 revocation, restore and scope switching from the real route without injected snapshots", async () => {
    const eventId = await createFailedIteration();
    const projectA2EventId = await createPendingIterationInProjectA2();
    const calls = installRecordingFetch();
    useApiUser(fixture.member_a);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });

    // The route consumes the member's real GET /sync permissions metadata:
    // read allowed, retry denied, so writes stay disabled without role guesses.
    const { rerender } = render(routeTree(queryClient));
    const initialRow = await screen.findByTestId(`sync-row-${eventId}`);
    expect(within(initialRow).getByText("Failed")).toBeInTheDocument();
    expect(within(initialRow).getByRole("button", { name: "Retry" })).toBeDisabled();
    expect(calls.every((call) => call.method === "GET")).toBe(true);
    const memberList = await apiCall(
      "GET",
      `/api/collab/v1/sync?${new URLSearchParams({
        scope_kind: "project",
        tenant_id: fixture.tenant_a,
        workspace_id: fixture.workspace_a1,
        project_id: fixture.project_a,
      }).toString()}`,
      fixture.member_a,
    );
    expect(memberList.status).toBe(200);
    expect(asRecord(memberList.body.permissions)).toEqual({
      "sync.read": true,
      "sync.retry": false,
    });

    // Granting sync.retry on project A makes the browser refresh re-enable the
    // retry entry from the fresh GET /sync metadata.
    const allow = await createPolicy(retryAllowPolicyForMember(), createIdempotencyKey());
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(within(rowFor(eventId)).getByRole("button", { name: "Retry" })).not.toBeDisabled();
    });

    // A deny-wins role policy revokes retry after the UI loaded; the real
    // retry POST returns 403 and the route automatically re-requests GET /sync
    // and disables writes from the new metadata.
    const deny = await createPolicy(retryDenyRolePolicy(), createIdempotencyKey());
    fireEvent.click(within(rowFor(eventId)).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Route member retry while denied" },
    });
    const syncGetsBeforeDenied = calls.filter(
      (call) => call.method === "GET" && call.path.startsWith("/api/collab/v1/sync"),
    ).length;
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));

    await waitFor(() => {
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "You do not have permission for this operation.",
      );
    });
    await waitFor(() => {
      expect(
        calls.filter(
          (call) => call.method === "GET" && call.path.startsWith("/api/collab/v1/sync"),
        ).length,
      ).toBeGreaterThan(syncGetsBeforeDenied);
    });
    await waitFor(() => {
      expect(within(dialog).getByRole("button", { name: "Retry" })).toBeDisabled();
    });
    const deniedAudit = await auditRetryDenied(eventId);
    expect(deniedAudit).toHaveLength(1);
    const unchanged = await ctrl<{ sync_record: Json }>(
      "GET",
      `/__j/state?event_id=${eventId}`,
    );
    expect(unchanged.sync_record).toMatchObject({
      status: "failed",
      attempt: 1,
      rev: 1,
      retried_by: null,
    });

    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    expect(within(rowFor(eventId)).getByRole("button", { name: "Retry" })).toBeDisabled();

    // Deleting the deny restores retry; refreshing re-enables the entry and
    // the real retry succeeds with 202 and shows the result panel.
    await deletePolicy(deny.id, deny.rev, createIdempotencyKey());
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(within(rowFor(eventId)).getByRole("button", { name: "Retry" })).not.toBeDisabled();
    });
    fireEvent.click(within(rowFor(eventId)).getByRole("button", { name: "Retry" }));
    const restoredDialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(restoredDialog).getByLabelText("Reason"), {
      target: { value: "Real route member retry" },
    });
    fireEvent.click(within(restoredDialog).getByRole("button", { name: "Retry" }));
    await within(restoredDialog).findByTestId("sync-retry-result");
    expect(within(restoredDialog).getByText(/was re-queued as attempt 2\./)).toBeInTheDocument();
    const applied = await ctrl<{ sync_record: Json }>(
      "GET",
      `/__j/state?event_id=${eventId}`,
    );
    expect(applied.sync_record).toMatchObject({
      status: "pending",
      attempt: 2,
      rev: 2,
      retry_reason: "Real route member retry",
      retried_by: fixture.member_a,
    });

    // Switching the project context clears the dialog/result/selection and
    // re-keys the query. Project A2 has only a pending record and its GET
    // /sync metadata denies retry for the same member.
    routeMock.searchParams = new URLSearchParams({ project_id: fixture.project_a2 });
    rerender(routeTree(queryClient));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
      expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
      expect(screen.queryByTestId(`sync-row-${eventId}`)).not.toBeInTheDocument();
    });
    const projectA2Row = await screen.findByTestId(`sync-row-${projectA2EventId}`);
    expect(within(projectA2Row).getByRole("button", { name: "Resend" })).toBeDisabled();
    const projectA2List = await apiCall(
      "GET",
      `/api/collab/v1/sync?${new URLSearchParams({
        scope_kind: "project",
        tenant_id: fixture.tenant_a,
        workspace_id: fixture.workspace_a1,
        project_id: fixture.project_a2,
      }).toString()}`,
      fixture.member_a,
    );
    expect(projectA2List.status).toBe(200);
    expect(asRecord(projectA2List.body.permissions)).toEqual({
      "sync.read": true,
      "sync.retry": false,
    });
    expect(
      calls.some(
        (call) =>
          call.method === "GET" && call.path.includes(`project_id=${fixture.project_a2}`),
      ),
    ).toBe(true);
    expect(allow.id).toBeTruthy();

    console.info(
      "[T-06-C05@06b-J route]",
      JSON.stringify({
        event_id: eventId,
        member_initial_permissions: { "sync.read": true, "sync.retry": false },
        granted_retry_enabled: true,
        denied_post_status: 403,
        denied_audit_count: deniedAudit.length,
        get_refetched_after_403: true,
        restored_retry_attempt: 2,
        restored_record_rev: 2,
        project_switch_isolated: true,
        project_a2_retry_denied: true,
      }),
    );
  });

  it("hides records, clears detail and retry on real sync.read revocation, blocks cached filters and restores", async () => {
    const user = userEvent.setup();
    const eventId = await createFailedIteration();
    await createPolicy(retryAllowPolicyForMember(), createIdempotencyKey());
    const calls = installRecordingFetch();
    useApiUser(fixture.member_a);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    render(routeTree(queryClient));

    const initialRow = await screen.findByTestId(`sync-row-${eventId}`);
    expect(within(initialRow).getByRole("button", { name: "Retry" })).not.toBeDisabled();

    // Cache the Failed filter while read access is still granted.
    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "Failed" }));
    await screen.findByTestId(`sync-row-${eventId}`);
    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "All" }));
    const activeRow = await screen.findByTestId(`sync-row-${eventId}`);

    fireEvent.click(within(activeRow).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    fireEvent.click(within(activeRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Route retry while read revoked" },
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
    expect(screen.queryByTestId(`sync-row-${eventId}`)).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(
      calls.filter(
        (call) => call.method === "GET" && call.path.startsWith("/api/collab/v1/sync"),
      ).length,
    ).toBeGreaterThan(getsBeforeDenial);
    const readDeniedAudit = await ctrl<{ items: Json[] }>(
      "GET",
      `/__j/audit?${new URLSearchParams({
        tenant_id: fixture.tenant_a,
        action: "sync.read",
        result: "denied",
      }).toString()}`,
    );
    expect((readDeniedAudit.items ?? []).length).toBeGreaterThanOrEqual(1);

    const getsBeforeSwitch = calls.filter(
      (call) => call.method === "GET" && call.path.startsWith("/api/collab/v1/sync"),
    ).length;
    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "Failed" }));
    expect(screen.queryByTestId(`sync-row-${eventId}`)).not.toBeInTheDocument();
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
    expect(screen.queryByTestId(`sync-row-${eventId}`)).not.toBeInTheDocument();

    await deletePolicy(denyRead.id, denyRead.rev, createIdempotencyKey());
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    const restoredRow = await screen.findByTestId(`sync-row-${eventId}`);
    expect(within(restoredRow).getByRole("button", { name: "Retry" })).toBeDisabled();
    expect(
      screen.getAllByText(/requires the sync\.retry permission/).length,
    ).toBeGreaterThan(0);
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();

    await deletePolicy(denyRetry.id, denyRetry.rev, createIdempotencyKey());
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(within(rowFor(eventId)).getByRole("button", { name: "Retry" })).not.toBeDisabled();
    });

    console.info(
      "[T-06-C05@06b-J route read-revocation]",
      JSON.stringify({
        event_id: eventId,
        read_revoked_get_status: 403,
        read_revoked_hid_records: true,
        detail_and_retry_cleared: true,
        cached_filter_not_reused: true,
        read_restored_rows_visible: true,
        retry_false_read_true_browsable: true,
        retry_restored_enabled: true,
        read_denied_audit_count: (readDeniedAudit.items ?? []).length,
      }),
    );
  });
});
