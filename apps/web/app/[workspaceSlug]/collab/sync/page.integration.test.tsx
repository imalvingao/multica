import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { I18nProvider } from "@multica/core/i18n/react";
import enCollab from "@multica/views/locales/en/collab.json";
import enCommon from "@multica/views/locales/en/common.json";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import { createIdempotencyKey } from "@multica/core/collab/mutations";
import {
  CollabPermissionProvider,
  type CollabPermissionSnapshot,
} from "@multica/views/collab";

/**
 * T-06-C05@06b-J through the real /[workspaceSlug]/collab/sync route.
 *
 * Requires the isolated T-06a harness/database:
 *   COLLAB_J_BASE_URL=http://127.0.0.1:18080 \
 *     pnpm --filter @multica/web exec vitest run \
 *     'app/[workspaceSlug]/collab/sync/page.integration.test.tsx'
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

const RESOURCES = { en: { collab: enCollab, common: enCommon } };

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

function useApiUser(user: string) {
  const client = new ApiClient(J_BASE_URL);
  client.setToken(user);
  setApiInstance(client);
}

function routeTree(queryClient: QueryClient, snapshot: CollabPermissionSnapshot): ReactNode {
  return (
    <I18nProvider locale="en" resources={RESOURCES}>
      <QueryClientProvider client={queryClient}>
        <CollabPermissionProvider value={snapshot}>
          <CollabSyncRoutePage />
        </CollabPermissionProvider>
      </QueryClientProvider>
    </I18nProvider>
  );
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

describe.skipIf(!J_BASE_URL)("T-06-C05@06b-J real route: permission refresh, restore and isolation", () => {
  it("enforces deny, revocation, restoration and scope switching from the real route", async () => {
    const eventId = await createFailedIteration();
    const calls = installRecordingFetch();
    useApiUser(fixture.member_a);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    const refresh = vi.fn();

    // Unresolved effective permissions keep writes disabled without guessing roles.
    const { rerender } = render(routeTree(queryClient, {}));
    const initialRow = await screen.findByTestId(`sync-row-${eventId}`);
    expect(within(initialRow).getByText("Failed")).toBeInTheDocument();
    expect(within(initialRow).getByRole("button", { name: "Retry" })).toBeDisabled();
    expect(calls.every((call) => call.method === "GET")).toBe(true);

    // A stale client permission snapshot allows opening the retry, but the real
    // backend rejects the member attempt with 403 and the route asks for refresh.
    rerender(
      routeTree(queryClient, {
        permissions: { readSync: true, retrySync: true },
        version: "member-v1",
        refresh,
      }),
    );
    const memberRow = await screen.findByTestId(`sync-row-${eventId}`);
    const memberRetry = within(memberRow).getByRole("button", { name: "Retry" });
    expect(memberRetry).not.toBeDisabled();
    fireEvent.click(memberRetry);
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Real route member retry" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "You do not have permission for this operation.",
      );
    });
    await waitFor(() => expect(refresh).toHaveBeenCalledTimes(1));
    const deniedAudit = await auditRetryDenied(eventId);
    expect(deniedAudit).toHaveLength(1);

    // Host refreshes permissions after 403 and revokes write access with a new version.
    rerender(
      routeTree(queryClient, {
        permissions: { readSync: true, retrySync: false },
        version: "member-v2",
        refresh,
      }),
    );
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    const revokedRow = await screen.findByTestId(`sync-row-${eventId}`);
    const revokedRetry = within(revokedRow).getByRole("button", { name: "Retry" });
    expect(revokedRetry).toBeDisabled();
    fireEvent.click(revokedRetry);
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    expect(
      calls.filter(
        (call) =>
          call.method === "POST" &&
          call.path === `/api/collab/v1/sync/${eventId}/retry`,
      ),
    ).toHaveLength(1);

    // Restoring permission under the authorized admin identity allows a real retry.
    routeMock.user = { id: fixture.admin_a };
    useApiUser(fixture.admin_a);
    rerender(
      routeTree(queryClient, {
        permissions: { readSync: true, retrySync: true },
        version: "admin-v3",
        refresh,
      }),
    );
    const adminRow = await screen.findByTestId(`sync-row-${eventId}`);
    const adminRetry = within(adminRow).getByRole("button", { name: "Retry" });
    expect(adminRetry).not.toBeDisabled();
    fireEvent.click(adminRetry);
    const adminDialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(adminDialog).getByLabelText("Reason"), {
      target: { value: "Real route admin retry" },
    });
    fireEvent.click(within(adminDialog).getByRole("button", { name: "Retry" }));
    await within(adminDialog).findByTestId("sync-retry-result");
    expect(within(adminDialog).getByText(/was re-queued as attempt 2\./)).toBeInTheDocument();
    const applied = await ctrl<{ sync_record: Json }>(
      "GET",
      `/__j/state?event_id=${eventId}`,
    );
    expect(applied.sync_record).toMatchObject({
      status: "pending",
      attempt: 2,
      rev: 2,
      retry_reason: "Real route admin retry",
      retried_by: fixture.admin_a,
    });

    // Switching the project context clears the open dialog/result and re-keys the query.
    routeMock.searchParams = new URLSearchParams({ project_id: fixture.project_a2 });
    rerender(
      routeTree(queryClient, {
        permissions: { readSync: true, retrySync: true },
        version: "admin-v3",
        refresh,
      }),
    );
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
      expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
      expect(screen.queryByTestId(`sync-row-${eventId}`)).not.toBeInTheDocument();
    });
    expect(await screen.findByText("No sync records")).toBeInTheDocument();
    expect(
      calls.some(
        (call) =>
          call.method === "GET" && call.path.includes(`project_id=${fixture.project_a2}`),
      ),
    ).toBe(true);

    console.info(
      "[T-06-C05@06b-J route]",
      JSON.stringify({
        event_id: eventId,
        unresolved_write_disabled: true,
        member_denied_audit: deniedAudit.length,
        permission_refresh_calls: refresh.mock.calls.length,
        restored_admin_attempt: 2,
        admin_record_rev: 2,
        project_switch_isolated: true,
      }),
    );
  });
});
