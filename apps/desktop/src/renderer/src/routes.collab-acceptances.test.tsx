import { Suspense } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { RouteObject } from "react-router-dom";
import { I18nProvider } from "@multica/core/i18n/react";
import {
  makeCollabScope,
  type CollabAcceptanceCreateInput,
  type CollabAcceptanceDecideInput,
} from "@multica/core/collab";
import {
  createMockCollabAcceptanceApi,
  mockAcceptanceRecord,
  type MockCollabAcceptanceApi,
} from "@multica/core/collab/acceptances-mock";
import {
  createMockCollabGateApi,
  type MockCollabGateApi,
} from "@multica/core/collab/gates-mock";
import {
  createMockCollabTemplateApi,
  type MockCollabTemplateApi,
} from "@multica/core/collab/mock";
import { RESOURCES } from "@multica/views/locales";

type ProjectRow = {
  id: string;
  title: string;
  lead_type: "member" | "agent" | null;
  lead_id: string | null;
  archived_at: string | null;
};

const REQ_ID = "33333333-3333-4333-8333-333333333333";

const mockHolder = vi.hoisted(() => ({
  current: null as MockCollabAcceptanceApi | null,
  gates: null as MockCollabGateApi | null,
  templates: null as MockCollabTemplateApi | null,
  projects: [] as ProjectRow[],
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (
    selector?: (value: { user: { id: string }; isLoading: boolean }) => unknown,
  ) => {
    const auth = { user: { id: "u1" }, isLoading: false };
    return selector ? selector(auth) : auth;
  },
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws1", slug: "acme", name: "Acme" }),
}));

vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({
    userId: "u1",
    role: "member",
    member: null,
    isLoading: false,
    isError: false,
    isFetching: false,
    refetch: vi.fn(),
  }),
}));

vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: () => ({
    queryKey: ["projects", "ws1", "list"],
    queryFn: async () => mockHolder.projects,
  }),
}));

vi.mock("@multica/core/tenant/queries", () => ({
  myTenantsOptions: () => ({
    queryKey: ["tenant", "mine"],
    queryFn: async () => [],
  }),
}));

vi.mock("@multica/core/tenant/store", () => ({
  useCurrentTenantId: () => "t1",
  tenantQueryKey: (tenantId: string | null | undefined) => ["tenant", tenantId ?? "__none__"],
}));

vi.mock("@multica/core/workspace/queries", () => ({
  workspaceKeys: {
    members: (workspaceId: string) => ["workspace", workspaceId, "members"],
  },
}));

vi.mock("@multica/core/collab/acceptances-api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/acceptances-api")>();
  const current = () => {
    if (!mockHolder.current) throw new Error("mock acceptance API not initialized");
    return mockHolder.current;
  };
  return {
    ...actual,
    collabAcceptanceApi: {
      listAcceptances:
        (
          params: Parameters<typeof actual.collabAcceptanceApi.listAcceptances>[0],
          signal?: AbortSignal,
        ) => current().listAcceptances(params, signal),
      getAcceptance: (id: string) => current().getAcceptance(id),
      createAcceptance: (
        input: CollabAcceptanceCreateInput,
        options?: Parameters<typeof actual.collabAcceptanceApi.createAcceptance>[1],
      ) => current().createAcceptance(input, options),
      decideAcceptance: (
        id: string,
        input: CollabAcceptanceDecideInput,
        options: Parameters<typeof actual.collabAcceptanceApi.decideAcceptance>[2],
      ) => current().decideAcceptance(id, input, options),
    },
  };
});

vi.mock("@multica/core/collab/gates-api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/gates-api")>();
  const current = () => {
    if (!mockHolder.gates) throw new Error("mock gate API not initialized");
    return mockHolder.gates;
  };
  return {
    ...actual,
    collabGateApi: {
      listGates:
        (
          params: Parameters<typeof actual.collabGateApi.listGates>[0],
          signal?: AbortSignal,
        ) => current().listGates(params, signal),
      getGate: (id: string) => current().getGate(id),
      submitGate: (
        input: Parameters<typeof actual.collabGateApi.submitGate>[0],
        options?: Parameters<typeof actual.collabGateApi.submitGate>[1],
      ) => current().submitGate(input, options),
      voteGate: (
        id: string,
        input: Parameters<typeof actual.collabGateApi.voteGate>[1],
        options: Parameters<typeof actual.collabGateApi.voteGate>[2],
      ) => current().voteGate(id, input, options),
      reopenGate: (
        id: string,
        input: Parameters<typeof actual.collabGateApi.reopenGate>[1],
        options: Parameters<typeof actual.collabGateApi.reopenGate>[2],
      ) => current().reopenGate(id, input, options),
    },
  };
});

vi.mock("@multica/core/collab/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/api")>();
  const current = () => {
    if (!mockHolder.templates) throw new Error("mock template API not initialized");
    return mockHolder.templates;
  };
  return {
    ...actual,
    collabTemplateApi: new Proxy(actual.collabTemplateApi, {
      get(_target, prop) {
        const impl = current() as unknown as Record<string | symbol, unknown>;
        const value = impl[prop];
        return typeof value === "function" ? value.bind(current()) : value;
      },
    }),
  };
});

import { appRoutes } from "./routes";

function collect(routes: RouteObject[]): RouteObject[] {
  return routes.flatMap((route) => [route, ...collect(route.children ?? [])]);
}

async function selectProject(title: string) {
  fireEvent.click(screen.getByRole("combobox", { name: "Project context" }));
  const option = await screen.findByRole("option", { name: title });
  fireEvent.mouseMove(option);
  fireEvent.pointerDown(option, { button: 0, pointerType: "mouse" });
  fireEvent.mouseDown(option, { button: 0 });
  fireEvent.pointerUp(option, { button: 0, pointerType: "mouse" });
  fireEvent.mouseUp(option, { button: 0 });
  fireEvent.click(option);
}

beforeEach(() => {
  vi.clearAllMocks();
  mockHolder.projects = [
    {
      id: "p-alpha",
      title: "Project Alpha",
      lead_type: "member",
      lead_id: "u1",
      archived_at: null,
    },
    {
      id: "p-beta",
      title: "Project Beta",
      lead_type: "member",
      lead_id: "u2",
      archived_at: null,
    },
  ];
  mockHolder.current = createMockCollabAcceptanceApi({
    actor: { kind: "user", id: "u1" },
    records: [
      mockAcceptanceRecord({
        id: "acc-ws",
        scope: makeCollabScope("workspace", "t1", "ws1"),
        subjectId: REQ_ID,
        key: "workspace_acceptance",
        name: "Workspace acceptance",
        assignees: ["u1"],
        status: "pending",
        updatedAt: "2026-01-03T00:00:00Z",
      }),
      mockAcceptanceRecord({
        id: "acc-project",
        scope: makeCollabScope("project", "t1", "ws1", "p-alpha"),
        subjectId: REQ_ID,
        key: "project_acceptance",
        name: "Project acceptance",
        assignees: ["u1"],
        status: "pending",
        updatedAt: "2026-01-02T00:00:00Z",
      }),
    ],
  });
  mockHolder.gates = createMockCollabGateApi({
    actor: { kind: "user", id: "u1", name: "Workspace User" },
  });
  mockHolder.templates = createMockCollabTemplateApi({ templates: [] });
});

afterEach(() => {
  cleanup();
  mockHolder.current = null;
  mockHolder.gates = null;
  mockHolder.templates = null;
});

describe("desktop collab acceptances route entry", () => {
  it("resolves /:workspaceSlug/collab/acceptances with the project selector and three-level scope requests", async () => {
    const workspaceRoute = collect(appRoutes).find((route) => route.path === ":workspaceSlug");
    const collabLayoutRoute = workspaceRoute?.children?.find((route) => route.path === "collab");
    const collabRoute = collabLayoutRoute?.children?.find(
      (route) => route.path === "acceptances",
    );
    expect(collabRoute?.element).toBeTruthy();

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    render(
      <I18nProvider locale="en" resources={{ en: RESOURCES.en }}>
        <QueryClientProvider client={qc}>
          <Suspense fallback={<div data-testid="route-loading" />}>
            {collabRoute!.element}
          </Suspense>
        </QueryClientProvider>
      </I18nProvider>,
    );

    const picker = await screen.findByRole("combobox", { name: "Project context" });
    await waitFor(() => expect(picker).toBeEnabled());
    expect(await screen.findByText("Workspace acceptance")).toBeInTheDocument();
    await selectProject("Project Alpha");

    expect(await screen.findByText("Project acceptance")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText("Workspace acceptance")).toBeNull());
    await waitFor(() =>
      expect(
        mockHolder.current!.calls.some(
          (call) =>
            call.method === "listAcceptances" && call.params?.scope.project_id === "p-alpha",
        ),
      ).toBe(true),
    );
    for (const call of mockHolder.current!.calls.filter(
      (call) =>
        call.method === "listAcceptances" && call.params?.scope.project_id === "p-alpha",
    )) {
      expect(call.params?.scope).toEqual({
        kind: "project",
        tenant_id: "t1",
        workspace_id: "ws1",
        project_id: "p-alpha",
      });
    }
    expect(screen.getByRole("combobox", { name: "Scope" })).toHaveTextContent("Project");
  });
});
