import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  makeCollabScope,
  type CollabTemplateConfig,
  type CollabUpdateOptions,
  type CollabWriteOptions,
} from "@multica/core/collab";
import {
  createMockCollabTemplateApi,
  type MockCollabTemplateApi,
} from "@multica/core/collab/mock";
import { renderWithI18n } from "../test/i18n";
import { WORKSPACE_SCOPE, makeFeatureRecord } from "./test-fixtures";

type ProjectRow = {
  id: string;
  title: string;
  lead_type: "member" | "agent" | null;
  lead_id: string | null;
  archived_at: string | null;
};

type TenantRow = {
  id: string;
  role: "admin" | "member" | "guest" | null;
  pending: boolean;
  workspace_ids: string[];
};

const mockHolder = vi.hoisted(() => ({
  current: null as MockCollabTemplateApi | null,
}));

const state = vi.hoisted(() => ({
  memberRole: "member" as "owner" | "admin" | "member" | "guest",
  projects: [] as ProjectRow[],
  tenants: [] as TenantRow[],
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector?: (value: { user: { id: string }; isLoading: boolean }) => unknown) => {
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
    role: state.memberRole,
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
    queryFn: async () => state.tenants,
  }),
}));

vi.mock("@multica/core/tenant/store", () => ({
  useCurrentTenantId: () => "t1",
  tenantQueryKey: (tenantId: string | null | undefined) => ["tenant", tenantId ?? "__none__"],
}));

vi.mock("@multica/core/collab/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/api")>();
  const current = () => {
    if (!mockHolder.current) throw new Error("mock collab API not initialized");
    return mockHolder.current;
  };
  return {
    ...actual,
    collabTemplateApi: {
      listTemplates:
        (
          params: Parameters<typeof actual.collabTemplateApi.listTemplates>[0],
          signal?: AbortSignal,
        ) => current().listTemplates(params, signal),
      getTemplate: (id: string) => current().getTemplate(id),
      createTemplate: (config: CollabTemplateConfig, options?: CollabWriteOptions) =>
        current().createTemplate(config, options),
      createDefaultTemplate: (
        scope: Parameters<typeof actual.collabTemplateApi.createDefaultTemplate>[0],
        options?: CollabWriteOptions,
      ) => current().createDefaultTemplate(scope, options),
      updateTemplate: (id: string, config: CollabTemplateConfig, options: CollabUpdateOptions) =>
        current().updateTemplate(id, config, options),
      activateTemplate: (id: string, options: CollabUpdateOptions) =>
        current().activateTemplate(id, options),
      archiveTemplate: (id: string, options: CollabUpdateOptions) =>
        current().archiveTemplate(id, options),
      archiveActiveTemplate: (id: string, options: CollabUpdateOptions) =>
        current().archiveActiveTemplate(id, options),
    },
  };
});

import { WorkspaceCollabTemplatesPage } from "./templates-page";

function renderWorkspacePage(locale: "en" | "zh-Hans" = "en") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <WorkspaceCollabTemplatesPage />
    </QueryClientProvider>,
    { locale },
  );
}

function setMock(options?: Parameters<typeof createMockCollabTemplateApi>[0]) {
  mockHolder.current = createMockCollabTemplateApi(options);
  return mockHolder.current;
}

async function selectProject(user: ReturnType<typeof userEvent.setup>, title: string) {
  const trigger = screen.getByRole("combobox", { name: "Project context" });
  if (title === "Workspace only") {
    await user.click(within(trigger).getByRole("button", { name: "Clear" }));
    return;
  }
  await user.click(trigger);
  await user.click(await screen.findByRole("option", { name: title }));
}

beforeEach(() => {
  vi.clearAllMocks();
  state.memberRole = "member";
  state.projects = [];
  state.tenants = [];
});

afterEach(() => {
  cleanup();
  mockHolder.current = null;
});

describe("WorkspaceCollabTemplatesPage project entry", () => {
  it("reaches project scope from the page selector, isolates project overrides, and falls back after deactivation", async () => {
    const user = userEvent.setup();
    const projectA = "p-alpha";
    const projectB = "p-beta";
    state.projects = [
      { id: projectA, title: "Project Alpha", lead_type: "member", lead_id: "u1", archived_at: null },
      { id: projectB, title: "Project Beta", lead_type: "member", lead_id: "u1", archived_at: null },
    ];
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-ws", WORKSPACE_SCOPE, {
          version: 1,
          state: "active",
          rev: 2,
        }),
      ],
    });
    renderWorkspacePage();

    await waitFor(() =>
      expect(screen.getByRole("combobox", { name: "Project context" })).toBeEnabled(),
    );
    expect(screen.getByRole("combobox", { name: "Scope" })).toHaveTextContent("Workspace");
    const initialScopeCalls = mock.calls.filter((call) => call.method === "listTemplates");
    expect(initialScopeCalls).toHaveLength(2);
    for (const call of initialScopeCalls) {
      expect(call.params?.scope).toEqual({
        kind: "workspace",
        tenant_id: "t1",
        workspace_id: "ws1",
        project_id: null,
      });
    }

    await selectProject(user, "Project Alpha");
    const alphaScope = makeCollabScope("project", "t1", "ws1", projectA);
    await waitFor(() =>
      expect(
        mock.calls.filter(
          (call) =>
            call.method === "listTemplates" && call.params?.scope.project_id === projectA,
        ),
      ).toHaveLength(2),
    );
    for (const call of mock.calls.filter(
      (call) => call.method === "listTemplates" && call.params?.scope.project_id === projectA,
    )) {
      expect(call.params?.scope).toEqual(alphaScope);
    }
    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature");
    expect(screen.getByRole("combobox", { name: "Scope" })).toHaveTextContent("Project");

    await user.click(screen.getByRole("button", { name: "Override in this scope" }));
    expect(await screen.findByText("Create override from Workspace")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Display name"), {
      target: { value: "Feature Alpha" },
    });
    await user.click(screen.getByRole("button", { name: "Save template" }));
    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "createTemplate")).toBe(true),
    );
    const createCall = mock.calls.find((call) => call.method === "createTemplate");
    expect(createCall?.config?.scope).toEqual(alphaScope);
    expect(createCall?.config?.name).toBe("Feature Alpha");
    expect(createCall?.options?.idempotencyKey).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Activate" }));
    expect(await screen.findByText("Active template Feature Alpha")).toBeInTheDocument();
    const projectTemplate = mock.templates.find(
      (record) => record.scope.kind === "project" && record.scope.project_id === projectA,
    );
    expect(projectTemplate?.state).toBe("active");

    // Project B still inherits the workspace template; project A's override is isolated.
    await selectProject(user, "Project Beta");
    const betaScope = makeCollabScope("project", "t1", "ws1", projectB);
    await waitFor(() =>
      expect(
        mock.calls.some(
          (call) => call.method === "listTemplates" && call.params?.scope.project_id === projectB,
        ),
      ).toBe(true),
    );
    for (const call of mock.calls.filter(
      (call) => call.method === "listTemplates" && call.params?.scope.project_id === projectB,
    )) {
      expect(call.params?.scope).toEqual(betaScope);
    }
    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature");
    expect(screen.getAllByText("Inherited · Workspace").length).toBeGreaterThan(0);
    expect(screen.queryByText("Feature Alpha")).toBeNull();

    // Reopen project A, deactivate its override, and confirm fallback to the workspace parent.
    await selectProject(user, "Project Alpha");
    expect(await screen.findByText("Active template Feature Alpha")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Deactivate" }));
    expect(await screen.findByText("Deactivate this active version?")).toBeInTheDocument();
    expect(
      screen.getByText(/effective version falls back to Workspace \(v1\)\./),
    ).toBeInTheDocument();
    await user.click(
      within(screen.getByRole("dialog")).getByRole("button", { name: "Deactivate" }),
    );
    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "archiveActiveTemplate")).toBe(true),
    );
    const archiveCall = mock.calls.find((call) => call.method === "archiveActiveTemplate");
    expect(archiveCall?.id).toBe(projectTemplate?.id);
    expect(archiveCall?.options?.idempotencyKey).toBeTruthy();
    expect(
      mock.templates.find((record) => record.id === projectTemplate?.id)?.state,
    ).toBe("archived");
    await waitFor(() =>
      expect(screen.getByRole("combobox", { name: "Scope" })).toHaveTextContent("Project"),
    );
    await waitFor(() =>
      expect(screen.getAllByText("Inherited · Workspace").length).toBeGreaterThan(0),
    );
    expect(screen.queryByText("Feature Alpha")).toBeNull();
    await user.click(screen.getByRole("button", { name: "View inherited" }));
    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature");
  });

  it("confirms before switching project context when the draft has unsaved changes", async () => {
    const user = userEvent.setup();
    const projectA = "p-alpha";
    const projectB = "p-beta";
    state.projects = [
      { id: projectA, title: "Project Alpha", lead_type: "member", lead_id: "u1", archived_at: null },
      { id: projectB, title: "Project Beta", lead_type: "member", lead_id: "u1", archived_at: null },
    ];
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-ws", WORKSPACE_SCOPE, { version: 1, state: "active" }),
      ],
    });
    renderWorkspacePage();

    await waitFor(() =>
      expect(screen.getByRole("combobox", { name: "Project context" })).toBeEnabled(),
    );
    await selectProject(user, "Project Alpha");
    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Override in this scope" }));
    expect(await screen.findByText("Create override from Workspace")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Display name"), {
      target: { value: "Unsaved Alpha" },
    });
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument();

    // Switching from project A to project B prompts first; cancel keeps the draft.
    await selectProject(user, "Project Beta");
    expect(await screen.findByText("Discard unsaved changes?")).toBeInTheDocument();
    expect(
      screen.getByText("Switching scope discards your unsaved template changes."),
    ).toBeInTheDocument();
    await user.click(
      within(screen.getByRole("dialog")).getByRole("button", { name: "Keep editing" }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByRole("combobox", { name: "Project context" })).toHaveTextContent(
      "Project Alpha",
    );
    expect(screen.getByLabelText("Display name")).toHaveValue("Unsaved Alpha");
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument();
    expect(
      mock.calls.some(
        (call) =>
          call.method === "listTemplates" && call.params?.scope.project_id === projectB,
      ),
    ).toBe(false);

    // Confirming discards the draft and loads project B's inherited template.
    await selectProject(user, "Project Beta");
    await screen.findByText("Discard unsaved changes?");
    await user.click(
      within(screen.getByRole("dialog")).getByRole("button", {
        name: "Discard and switch scope",
      }),
    );
    await waitFor(() =>
      expect(
        mock.calls.some(
          (call) =>
            call.method === "listTemplates" && call.params?.scope.project_id === projectB,
        ),
      ).toBe(true),
    );
    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Project context" })).toHaveTextContent(
      "Project Beta",
    );
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature");
    expect(screen.queryByText("Unsaved Alpha")).toBeNull();

    // Switching from a project back to workspace-only also prompts; cancel keeps the new draft.
    await user.click(screen.getByRole("button", { name: "Override in this scope" }));
    expect(await screen.findByText("Create override from Workspace")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Display name"), {
      target: { value: "Unsaved Beta" },
    });
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument();
    const workspaceCallsBefore = mock.calls.filter(
      (call) => call.method === "listTemplates" && call.params?.scope.kind === "workspace",
    ).length;
    await selectProject(user, "Workspace only");
    expect(await screen.findByText("Discard unsaved changes?")).toBeInTheDocument();
    await user.click(
      within(screen.getByRole("dialog")).getByRole("button", { name: "Keep editing" }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByRole("combobox", { name: "Project context" })).toHaveTextContent(
      "Project Beta",
    );
    expect(screen.getByLabelText("Display name")).toHaveValue("Unsaved Beta");
    expect(
      mock.calls.filter(
        (call) => call.method === "listTemplates" && call.params?.scope.kind === "workspace",
      ).length,
    ).toBe(workspaceCallsBefore);

    // Confirm switching to workspace-only; the draft is discarded and workspace scope loads.
    await selectProject(user, "Workspace only");
    await screen.findByText("Discard unsaved changes?");
    await user.click(
      within(screen.getByRole("dialog")).getByRole("button", {
        name: "Discard and switch scope",
      }),
    );
    await waitFor(() =>
      expect(
        mock.calls.filter(
          (call) => call.method === "listTemplates" && call.params?.scope.kind === "workspace",
        ).length,
      ).toBeGreaterThan(workspaceCallsBefore),
    );
    expect(await screen.findByText("Active template Feature")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Project context" })).toHaveTextContent(
      "Workspace only",
    );
    expect(screen.getByRole("combobox", { name: "Scope" })).toHaveTextContent("Workspace");
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature");
    expect(screen.queryByText("Unsaved Beta")).toBeNull();
    expect(mock.calls.some((call) => call.method === "createTemplate")).toBe(false);
  });

  it("denies project override to a member who is neither workspace admin nor project lead", async () => {
    const user = userEvent.setup();
    state.memberRole = "member";
    state.projects = [
      { id: "p-other", title: "Other project", lead_type: "member", lead_id: "u2", archived_at: null },
    ];
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-ws", WORKSPACE_SCOPE, { version: 1, state: "active" }),
      ],
    });
    renderWorkspacePage();

    await waitFor(() =>
      expect(screen.getByRole("combobox", { name: "Project context" })).toBeEnabled(),
    );
    await selectProject(user, "Other project");

    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(
      await screen.findByText("You cannot edit templates in this scope"),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "New template" })).toBeDisabled();
    const overrideButtons = screen.getAllByRole("button", { name: "Override in Project" });
    expect(overrideButtons.length).toBeGreaterThan(0);
    for (const button of overrideButtons) expect(button).toBeDisabled();
    expect(screen.getByLabelText("Type code")).toBeDisabled();
    expect(mock.calls.some((call) => call.method === "createTemplate")).toBe(false);
  });

  it.each([
    ["workspace admin", "admin", null, [] as TenantRow[]],
    [
      "tenant admin",
      "member",
      "u2",
      [{ id: "t1", role: "admin", pending: false, workspace_ids: ["ws1"] }] as TenantRow[],
    ],
  ])(
    "allows project override for a %s",
    async (_label, role, leadId, tenants) => {
      const user = userEvent.setup();
      state.memberRole = role as "owner" | "admin" | "member" | "guest";
      state.tenants = tenants;
      state.projects = [
        {
          id: "p-allowed",
          title: "Allowed project",
          lead_type: "member",
          lead_id: leadId,
          archived_at: null,
        },
      ];
      setMock({
        templates: [
          makeFeatureRecord("tpl-ws", WORKSPACE_SCOPE, { version: 1, state: "active" }),
        ],
      });
      renderWorkspacePage();

      await waitFor(() =>
        expect(screen.getByRole("combobox", { name: "Project context" })).toBeEnabled(),
      );
      await selectProject(user, "Allowed project");
      expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "New template" })).toBeEnabled();
      const overrideButtons = screen.getAllByRole("button", { name: "Override in Project" });
      expect(overrideButtons.length).toBeGreaterThan(0);
      for (const button of overrideButtons) expect(button).toBeEnabled();
      expect(screen.queryByText("You cannot edit templates in this scope")).toBeNull();
    },
  );
});
