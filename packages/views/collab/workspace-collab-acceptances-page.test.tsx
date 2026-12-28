import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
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
import { renderWithI18n } from "../test/i18n";

type ProjectRow = {
  id: string;
  title: string;
  lead_type: "member" | "agent" | null;
  lead_id: string | null;
  archived_at: string | null;
};

const REQ_ID = "33333333-3333-4333-8333-333333333333";

const holders = vi.hoisted(() => ({
  acceptance: null as MockCollabAcceptanceApi | null,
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
    queryFn: async () => holders.projects,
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
    if (!holders.acceptance) throw new Error("mock acceptance API not initialized");
    return holders.acceptance;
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
    if (!holders.gates) throw new Error("mock gate API not initialized");
    return holders.gates;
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
    if (!holders.templates) throw new Error("mock template API not initialized");
    return holders.templates;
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

import { WorkspaceCollabAcceptancesPage } from "./acceptances-page";
import { NavigationProvider, type NavigationAdapter } from "../navigation";

function renderWorkspacePage(search = "") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const navigation: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/collab/acceptances",
    searchParams: new URLSearchParams(search),
    hash: "",
    getShareableUrl: (href) => href,
  };
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <NavigationProvider value={navigation}>
        <WorkspaceCollabAcceptancesPage />
      </NavigationProvider>
    </QueryClientProvider>,
    { locale: "en" },
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  holders.projects = [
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
  holders.acceptance = createMockCollabAcceptanceApi({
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
  holders.gates = createMockCollabGateApi({
    actor: { kind: "user", id: "u1", name: "Workspace User" },
  });
  holders.templates = createMockCollabTemplateApi({ templates: [] });
});

afterEach(() => {
  cleanup();
  holders.acceptance = null;
  holders.gates = null;
  holders.templates = null;
});

describe("WorkspaceCollabAcceptancesPage project entry", () => {
  it("requests workspace scope by default and switches requests to project scope", async () => {
    const user = userEvent.setup();
    renderWorkspacePage();

    const picker = screen.getByRole("combobox", { name: "Project context" });
    await waitFor(() => expect(picker).toBeEnabled());
    expect(await screen.findByText("Workspace acceptance")).toBeInTheDocument();

    const initialCalls = holders.acceptance!.calls.filter(
      (call) => call.method === "listAcceptances",
    );
    expect(initialCalls.length).toBeGreaterThan(0);
    for (const call of initialCalls) {
      expect(call.params?.scope).toEqual({
        kind: "workspace",
        tenant_id: "t1",
        workspace_id: "ws1",
        project_id: null,
      });
      expect(call.params?.view).toBe("to_me");
    }

    await user.click(picker);
    await user.click(await screen.findByRole("option", { name: "Project Alpha" }));
    expect(await screen.findByText("Project acceptance")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText("Workspace acceptance")).toBeNull());
    expect(screen.getByRole("combobox", { name: "Scope" })).toHaveTextContent("Project");

    const projectCalls = holders.acceptance!.calls.filter(
      (call) =>
        call.method === "listAcceptances" && call.params?.scope.project_id === "p-alpha",
    );
    expect(projectCalls.length).toBeGreaterThan(0);
    for (const call of projectCalls) {
      expect(call.params?.scope).toEqual({
        kind: "project",
        tenant_id: "t1",
        workspace_id: "ws1",
        project_id: "p-alpha",
      });
      expect(call.params?.view).toBe("to_me");
    }
  });

  it("opens the acceptance detail named by the acceptance_id query parameter", async () => {
    renderWorkspacePage("acceptance_id=acc-project");

    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("Project acceptance")).toBeVisible();
    expect(holders.acceptance!.calls.some((call) => call.method === "getAcceptance" && call.id === "acc-project")).toBe(true);
  });

  it("passes an acceptance from the workspace page as the resolved human acceptor", async () => {
    const user = userEvent.setup();
    renderWorkspacePage();

    expect(await screen.findByText("Workspace acceptance")).toBeInTheDocument();
    const row = screen.getByText("Workspace acceptance").closest("tr")!;
    await user.click(within(row).getByRole("button", { name: "Pass" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Submit decision" }));
    await waitFor(() =>
      expect(
        holders.acceptance!.calls.some((call) => call.method === "decideAcceptance"),
      ).toBe(true),
    );
    const decideCall = holders.acceptance!.calls.find(
      (call) => call.method === "decideAcceptance",
    )!;
    expect(decideCall.id).toBe("acc-ws");
    expect(decideCall.input).toMatchObject({ result: "passed" });
    const saved = holders.acceptance!.records.find((record) => record.id === "acc-ws")!;
    expect(saved.status).toBe("passed");
    expect(saved.decided_by).toBe("u1");
    expect(saved.actual_acceptor).toBe("u1");
  });
});
