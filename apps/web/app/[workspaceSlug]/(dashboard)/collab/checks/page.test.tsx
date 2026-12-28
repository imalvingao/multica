import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import {
  makeCollabScope,
  type CollabGateSubmitInput,
  type CollabGateVoteInput,
  type GateRoleState,
} from "@multica/core/collab";
import {
  createMockCollabGateApi,
  mockGateRecord,
  type MockCollabGateApi,
} from "@multica/core/collab/gates-mock";
import { RESOURCES } from "@multica/views/locales";

type ProjectRow = {
  id: string;
  title: string;
  lead_type: "member" | "agent" | null;
  lead_id: string | null;
  archived_at: string | null;
};

const mockHolder = vi.hoisted(() => ({
  current: null as MockCollabGateApi | null,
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

vi.mock("@multica/core/collab/gates-api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/gates-api")>();
  const current = () => {
    if (!mockHolder.current) throw new Error("mock gate API not initialized");
    return mockHolder.current;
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
        input: CollabGateSubmitInput,
        options?: Parameters<typeof actual.collabGateApi.submitGate>[1],
      ) => current().submitGate(input, options),
      voteGate: (
        id: string,
        input: CollabGateVoteInput,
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

import Page from "./page";

function role(name: string, users: string[]): GateRoleState {
  return {
    role: name,
    users,
    candidates: [],
    source: "project",
    mode: "all",
    policy_rev: 0,
    exempt: false,
    blocked_reason: null,
    votes: [],
  };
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
  mockHolder.current = createMockCollabGateApi({
    actor: { kind: "user", id: "u1", name: "Workspace User" },
    records: [
      mockGateRecord("id-ws", {
        scope: makeCollabScope("workspace", "t1", "ws1"),
        stage: "arch_review",
        stageName: "Workspace review",
        roles: [role("tech_manager", ["u1"])],
      }),
      mockGateRecord("id-project", {
        scope: makeCollabScope("project", "t1", "ws1", "p-alpha"),
        stage: "design_review",
        stageName: "Project review",
        roles: [role("tech_manager", ["u1"])],
      }),
    ],
  });
});

afterEach(() => {
  cleanup();
  mockHolder.current = null;
});

describe("web collab checks page entry", () => {
  it("mounts the project selector and requests project scope with three-level ids", async () => {
    const user = userEvent.setup();
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    render(
      <I18nProvider locale="en" resources={{ en: RESOURCES.en }}>
        <QueryClientProvider client={qc}>
          <Page />
        </QueryClientProvider>
      </I18nProvider>,
    );

    const picker = screen.getByRole("combobox", { name: "Project context" });
    await waitFor(() => expect(picker).toBeEnabled());
    expect(await screen.findByText("Workspace review")).toBeInTheDocument();
    const initialCalls = mockHolder.current!.calls.filter(
      (call) => call.method === "listGates",
    );
    expect(initialCalls.length).toBeGreaterThan(0);
    for (const call of initialCalls) {
      expect(call.params?.scope).toEqual({
        kind: "workspace",
        tenant_id: "t1",
        workspace_id: "ws1",
        project_id: null,
      });
    }

    await user.click(picker);
    await user.click(await screen.findByRole("option", { name: "Project Alpha" }));
    expect(await screen.findByText("Project review")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText("Workspace review")).toBeNull());
    expect(screen.getByRole("combobox", { name: "Scope" })).toHaveTextContent("Project");

    const projectCalls = mockHolder.current!.calls.filter(
      (call) => call.method === "listGates" && call.params?.scope.project_id === "p-alpha",
    );
    expect(projectCalls.length).toBeGreaterThan(0);
    for (const call of projectCalls) {
      expect(call.params?.scope).toEqual({
        kind: "project",
        tenant_id: "t1",
        workspace_id: "ws1",
        project_id: "p-alpha",
      });
    }
  });
});
