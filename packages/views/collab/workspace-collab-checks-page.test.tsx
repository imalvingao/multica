import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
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
import { renderWithI18n } from "../test/i18n";

type ProjectRow = {
  id: string;
  title: string;
  lead_type: "member" | "agent" | null;
  lead_id: string | null;
  archived_at: string | null;
};

const mockHolder = vi.hoisted(() => ({
  current: null as MockCollabGateApi | null,
}));

const state = vi.hoisted(() => ({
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
    queryFn: async () => state.projects,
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

import { WorkspaceCollabChecksPage } from "./checks-page";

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

function renderWorkspacePage() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <WorkspaceCollabChecksPage />
    </QueryClientProvider>,
    { locale: "en" },
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  state.projects = [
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
  const workspaceScope = makeCollabScope("workspace", "t1", "ws1");
  const projectScope = makeCollabScope("project", "t1", "ws1", "p-alpha");
  mockHolder.current = createMockCollabGateApi({
    actor: { kind: "user", id: "u1", name: "Workspace User" },
    records: [
      mockGateRecord("id-ws", {
        scope: workspaceScope,
        stage: "arch_review",
        stageName: "Workspace review",
        roles: [role("tech_manager", ["u1"])],
      }),
      mockGateRecord("id-project", {
        scope: projectScope,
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

describe("WorkspaceCollabChecksPage project entry", () => {
  it("requests workspace scope by default and switches requests to project scope", async () => {
    const user = userEvent.setup();
    renderWorkspacePage();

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
      expect(call.params?.view).toBe("to_me");
    }

    await user.click(picker);
    await user.click(await screen.findByRole("option", { name: "Project Alpha" }));
    expect(await screen.findByText("Project review")).toBeInTheDocument();
    expect(screen.queryByText("Workspace review")).toBeNull();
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

  it("votes a check from the workspace page as the resolved human checker", async () => {
    const user = userEvent.setup();
    renderWorkspacePage();

    expect(await screen.findByText("Workspace review")).toBeInTheDocument();
    const row = screen.getByText("Workspace review").closest("tr")!;
    await user.click(within(row).getByRole("button", { name: "Pass" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Submit decision" }));
    await waitFor(() =>
      expect(
        mockHolder.current!.calls.some((call) => call.method === "voteGate"),
      ).toBe(true),
    );
    const voteCall = mockHolder.current!.calls.find(
      (call) => call.method === "voteGate",
    )!;
    expect(voteCall.id).toBe("id-ws");
    const saved = mockHolder.current!.records.find((record) => record.id === "id-ws")!;
    expect(saved.result).toBe("passed");
    expect(saved.decided_by).toBe("u1");
  });
});
