import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  validateTemplateConfig,
  type CollabTemplateConfig,
} from "@multica/core/collab";
import {
  createMockCollabTemplateApi,
  type MockCollabTemplateApi,
} from "@multica/core/collab/mock";
import { renderWithI18n } from "../test/i18n";
import {
  PROJECT_SCOPE,
  TENANT_SCOPE,
  WORKSPACE_SCOPE,
  makeFeatureConfig,
  makeFeatureRecord,
} from "./test-fixtures";

const mockHolder = vi.hoisted(() => ({
  current: null as MockCollabTemplateApi | null,
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector?: (state: { user: { id: string }; isLoading: boolean }) => unknown) => {
    const state = { user: { id: "u1" }, isLoading: false };
    return selector ? selector(state) : state;
  },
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
      listTemplates: (params: Parameters<typeof actual.collabTemplateApi.listTemplates>[0], signal?: AbortSignal) =>
        current().listTemplates(params, signal),
      getTemplate: (id: string) => current().getTemplate(id),
      createTemplate: (config: CollabTemplateConfig, options?: { idempotencyKey?: string }) =>
        current().createTemplate(config, options),
      updateTemplate: (
        id: string,
        config: CollabTemplateConfig,
        options: { rev: number; idempotencyKey?: string },
      ) => current().updateTemplate(id, config, options),
      archiveTemplate: (id: string, options: { rev: number; idempotencyKey?: string }) =>
        current().archiveTemplate(id, options),
    },
  };
});

import { CollabTemplatesPage, type CollabTemplatesPageProps } from "./templates-page";

function renderPage(
  props: Partial<CollabTemplatesPageProps> = {},
  locale: "en" | "zh-Hans" = "en",
) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <CollabTemplatesPage tenantId="t1" userId="u1" {...props} />
    </QueryClientProvider>,
    { locale },
  );
}

function setMock(options?: Parameters<typeof createMockCollabTemplateApi>[0]) {
  mockHolder.current = createMockCollabTemplateApi(options);
  return mockHolder.current;
}

function rowFor(typeName: string): HTMLElement {
  const row = screen.getByText(typeName).closest("tr");
  if (!row) throw new Error(`No row for ${typeName}`);
  return row;
}

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  cleanup();
  mockHolder.current = null;
});

describe("CollabTemplatesPage inheritance and override", () => {
  it("shows the inherited tenant template as read-only with an inheritance hint", async () => {
    const mock = setMock({ templates: [makeFeatureRecord("tpl-tenant", TENANT_SCOPE, { rev: 3 })] });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getAllByText("Inherited · Tenant default").length).toBeGreaterThanOrEqual(2);
    expect(
      screen.getByText(
        "This scope uses the nearest complete template from Tenant default. Saving an override here only affects this scope.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Type code")).toBeDisabled();
    expect(screen.getByLabelText("Display name")).toBeDisabled();
    expect(screen.getByRole("button", { name: "Override in this scope" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Save template" })).toBeNull();
    expect(mock.calls.some((call) => call.method === "listTemplates")).toBe(true);
    const listCall = mock.calls.find((call) => call.method === "listTemplates");
    expect(listCall?.params?.scope).toMatchObject({
      kind: "workspace",
      tenant_id: "t1",
      workspace_id: "ws1",
      project_id: null,
    });
  });

  it("creates an override from the inherited template and saves it in the current scope", async () => {
    const user = userEvent.setup();
    const mock = setMock({ templates: [makeFeatureRecord("tpl-tenant", TENANT_SCOPE, { rev: 3 })] });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    await screen.findByText("Inherited template preview");
    await user.click(screen.getByRole("button", { name: "Override in this scope" }));
    expect(await screen.findByText("Create override from Tenant default")).toBeInTheDocument();
    expect(screen.getByLabelText("Type code")).toBeEnabled();

    const nameInput = screen.getByLabelText("Display name");
    fireEvent.change(nameInput, { target: { value: "Feature WS1" } });
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Save template" }));

    await waitFor(() => {
      expect(mock.calls.some((call) => call.method === "createTemplate")).toBe(true);
    });
    const createCall = mock.calls.find((call) => call.method === "createTemplate");
    expect(createCall?.options?.idempotencyKey).toBeTruthy();
    expect(createCall?.config?.scope).toMatchObject({
      kind: "workspace",
      tenant_id: "t1",
      workspace_id: "ws1",
      project_id: null,
    });
    expect(createCall?.config?.type.name).toBe("Feature WS1");
    expect(validateTemplateConfig(createCall!.config!)).toEqual([]);

    await waitFor(() => expect(screen.getByText("Configure Feature WS1")).toBeInTheDocument());
    expect(screen.getAllByText("This scope").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature WS1");
    expect(mock.templates.filter((record) => record.scope.kind === "workspace")).toHaveLength(1);
    expect(mock.templates.find((record) => record.id === "tpl-tenant")?.type.name).toBe("Feature");
  });

  it("keeps an override inside its workspace while descendants inherit it and siblings keep the tenant default", async () => {
    const user = userEvent.setup();
    const mock = setMock({ templates: [makeFeatureRecord("tpl-tenant", TENANT_SCOPE)] });
    const first = renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });
    await screen.findByText("Inherited template preview");
    await user.click(screen.getByRole("button", { name: "Override in this scope" }));
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Feature WS1" } });
    await user.click(screen.getByRole("button", { name: "Save template" }));
    await waitFor(() => expect(mock.templates).toHaveLength(2));
    first.unmount();

    // A project under ws1 inherits the workspace override.
    renderPage({
      tenantId: "t1",
      userId: "u1",
      workspaceId: "ws1",
      projectId: "p1",
      scopePermissions: { tenant: false, workspace: true, project: true },
    });
    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getAllByText("Inherited · Workspace").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature WS1");
    cleanup();

    // A sibling workspace still inherits the tenant default.
    renderPage({
      tenantId: "t1",
      userId: "u1",
      workspaceId: "ws2",
      scopePermissions: { tenant: false, workspace: true },
    });
    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getAllByText("Inherited · Tenant default").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature");
    expect(
      mock.templates.find((record) => record.scope.kind === "workspace")?.scope.workspace_id,
    ).toBe("ws1");
  });

  it("shows the inherited template and blocks editing when the scope has no permission", async () => {
    const user = userEvent.setup();
    const onPermissionRefresh = vi.fn();
    setMock({
      templates: [
        makeFeatureRecord("tpl-tenant", TENANT_SCOPE),
        makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE, { typeCode: "bug", typeName: "Bug" }),
      ],
    });
    renderPage({
      workspaceId: "ws1",
      projectId: "p1",
      scopePermissions: { tenant: false, workspace: true, project: false },
      onPermissionRefresh,
    });

    expect(
      await screen.findByText("You cannot edit templates in this scope"),
    ).toBeInTheDocument();
    expect(await screen.findByText("Bug")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "New template" })).toBeDisabled();
    const overrideButtons = screen.getAllByRole("button", { name: "Override in Project" });
    expect(overrideButtons.length).toBeGreaterThan(0);
    for (const button of overrideButtons) expect(button).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Override in this scope" })).toBeNull();
    expect(screen.getByLabelText("Type code")).toBeDisabled();

    await user.click(screen.getByRole("button", { name: "Refresh permissions" }));
    expect(onPermissionRefresh).toHaveBeenCalledTimes(1);
  });
});

describe("CollabTemplatesPage validation and save", () => {
  it("creates a valid template from scratch and keeps invalid drafts unsubmittable", async () => {
    const user = userEvent.setup();
    const mock = setMock();
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { workspace: true, tenant: false },
    });

    expect(await screen.findByText("No templates yet")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "New template" }));
    expect(screen.getAllByText("New template")).toHaveLength(2);
    expect(
      screen.getByText("Fix 2 validation issue(s) before saving."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Type code"), { target: { value: "Bad Code" } });
    expect(
      screen.getByText(
        "Type code must start with a lowercase letter and use lowercase letters, digits, or underscores.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Type code"), { target: { value: "feature" } });
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Feature" } });
    await waitFor(() =>
      expect(screen.queryByText(/validation issue\(s\) before saving/)).toBeNull(),
    );
    await user.click(screen.getByRole("button", { name: "Save template" }));

    await waitFor(() => expect(mock.calls.some((call) => call.method === "createTemplate")).toBe(true));
    const createCall = mock.calls.find((call) => call.method === "createTemplate");
    expect(createCall?.config?.scope).toMatchObject({ kind: "workspace", workspace_id: "ws1" });
    expect(createCall?.config?.type).toMatchObject({ code: "feature", name: "Feature" });
    expect(createCall?.config?.states.length).toBeGreaterThan(0);
    expect(mock.templates).toHaveLength(1);
    await waitFor(() => expect(screen.getByText("Configure Feature")).toBeInTheDocument());
  });

  it("updates the saved configuration and sends the current revision in If-Match options", async () => {
    const user = userEvent.setup();
    const mock = setMock({ templates: [makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE, { rev: 4 })] });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    expect(await screen.findByText("Configure Feature")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Description"), {
      target: { value: "Feature request updated" },
    });
    await user.click(screen.getByRole("button", { name: "Save template" }));

    await waitFor(() => expect(mock.calls.some((call) => call.method === "updateTemplate")).toBe(true));
    const updateCall = mock.calls.find((call) => call.method === "updateTemplate");
    expect(updateCall?.id).toBe("tpl-ws1");
    expect(updateCall?.options).toMatchObject({ rev: 4 });
    expect(updateCall?.options?.idempotencyKey).toBeTruthy();
    expect(updateCall?.config?.type.description).toBe("Feature request updated");
    await waitFor(() => expect(screen.getByText("No unsaved changes")).toBeInTheDocument());
    expect(screen.getByLabelText("Description")).toHaveValue("Feature request updated");
  });

  it("shows a permission error on 403, disables saving, and recovers after refreshing permissions", async () => {
    const user = userEvent.setup();
    const mock = setMock({ templates: [makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE, { rev: 1 })] });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    await screen.findByText("Configure Feature");
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Feature v2" } });
    mock.setPermissions({ canUpdate: false });
    await user.click(screen.getByRole("button", { name: "Save template" }));

    expect(await screen.findByText("Permission denied")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
    expect(mock.templates[0]?.rev).toBe(1);

    mock.setPermissions({ canUpdate: true });
    await user.click(screen.getByRole("button", { name: "Refresh permissions" }));
    await waitFor(() => expect(screen.queryByText("Permission denied")).toBeNull());
    expect(screen.getByRole("button", { name: "Save template" })).toBeEnabled();
    await user.click(screen.getByRole("button", { name: "Save template" }));
    await waitFor(() => expect(mock.templates[0]?.rev).toBe(2));
    expect(mock.templates[0]?.type.name).toBe("Feature v2");
  });

  it("reports a 409 revision conflict with changed paths and reloads the latest version", async () => {
    const user = userEvent.setup();
    const mock = setMock({ templates: [makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE, { rev: 1 })] });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    await screen.findByText("Configure Feature");
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Local rename" } });
    mock.applyRemoteChange(
      "tpl-ws1",
      makeFeatureConfig(WORKSPACE_SCOPE, {
        typeName: "Remote rename",
        description: "Remote description",
      }),
    );
    await user.click(screen.getByRole("button", { name: "Save template" }));

    expect(await screen.findByText("Template changed on the server")).toBeInTheDocument();
    expect(screen.getByText("type.name")).toBeInTheDocument();
    expect(screen.getByText("type.description")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Reload latest version" }));

    await waitFor(() =>
      expect(screen.queryByText("Template changed on the server")).toBeNull(),
    );
    expect(screen.getByLabelText("Display name")).toHaveValue("Remote rename");
    expect(screen.getByLabelText("Description")).toHaveValue("Remote description");
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Description"), { target: { value: "Merged" } });
    await user.click(screen.getByRole("button", { name: "Save template" }));
    await waitFor(() => expect(mock.templates[0]?.rev).toBe(3));
    const updates = mock.calls.filter((call) => call.method === "updateTemplate");
    expect(updates[updates.length - 1]?.options).toMatchObject({ rev: 2 });
    expect(mock.templates[0]?.type.description).toBe("Merged");
  });
});

describe("CollabTemplatesPage unsaved changes, archive, and errors", () => {
  it("asks before switching away from unsaved changes and keeps or discards the draft accordingly", async () => {
    const user = userEvent.setup();
    setMock({
      templates: [
        makeFeatureRecord("tpl-bug", WORKSPACE_SCOPE, {
          typeCode: "bug",
          typeName: "Bug",
          description: "Bug report",
        }),
        makeFeatureRecord("tpl-feature", WORKSPACE_SCOPE),
      ],
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    expect(await screen.findByText("Configure Bug")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Bug local" } });

    await user.click(within(rowFor("Feature")).getByRole("button", { name: "Edit" }));
    expect(await screen.findByText("Discard unsaved changes?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Keep editing" }));
    await waitFor(() => expect(screen.queryByText("Discard unsaved changes?")).toBeNull());
    expect(screen.getByText("Configure Bug local")).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toHaveValue("Bug local");

    await user.click(within(rowFor("Feature")).getByRole("button", { name: "Edit" }));
    await screen.findByText("Discard unsaved changes?");
    await user.click(screen.getByRole("button", { name: "Discard and switch" }));
    expect(await screen.findByText("Configure Feature")).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature");
  });

  it("confirms scope switches when the draft is dirty", async () => {
    const user = userEvent.setup();
    setMock({
      templates: [makeFeatureRecord("tpl-project", PROJECT_SCOPE, { rev: 2 })],
    });
    renderPage({
      workspaceId: "ws1",
      projectId: "p1",
      scopePermissions: { tenant: false, workspace: true, project: true },
    });

    expect(await screen.findByText("Configure Feature")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Project local" } });

    await user.click(screen.getByRole("combobox", { name: "Scope" }));
    await user.click(await screen.findByRole("option", { name: "Workspace" }));
    expect(await screen.findByText("Discard unsaved changes?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Keep editing" }));
    await waitFor(() => expect(screen.queryByText("Discard unsaved changes?")).toBeNull());
    expect(screen.getByLabelText("Display name")).toHaveValue("Project local");

    await user.click(screen.getByRole("combobox", { name: "Scope" }));
    await user.click(await screen.findByRole("option", { name: "Workspace" }));
    await screen.findByText("Discard unsaved changes?");
    await user.click(screen.getByRole("button", { name: "Discard and switch scope" }));
    await waitFor(() => expect(screen.queryByText("Discard unsaved changes?")).toBeNull());
    await waitFor(() => expect(screen.queryByText("Configure Feature")).toBeNull());
    expect(screen.queryByText("Configure Feature")).toBeNull();
  });

  it("archives a template after confirmation with revision and idempotency key", async () => {
    const user = userEvent.setup();
    const mock = setMock({ templates: [makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE, { rev: 5 })] });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    await screen.findByText("Configure Feature");
    await user.click(screen.getByRole("button", { name: "Archive template" }));
    expect(await screen.findByText("Archive this template?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Archive" }));

    await waitFor(() => expect(mock.calls.some((call) => call.method === "archiveTemplate")).toBe(true));
    const archiveCall = mock.calls.find((call) => call.method === "archiveTemplate");
    expect(archiveCall?.id).toBe("tpl-ws1");
    expect(archiveCall?.options).toMatchObject({ rev: 5 });
    expect(archiveCall?.options?.idempotencyKey).toBeTruthy();
    expect(mock.templates[0]?.state).toBe("archived");
    expect(await screen.findByText("No templates yet")).toBeInTheDocument();
  });

  it("shows a load error from the API and retries", async () => {
    const user = userEvent.setup();
    const mock = setMock({
      templates: [makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE)],
      permissions: { canRead: false },
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    expect(await screen.findByText("Could not load templates")).toBeInTheDocument();
    expect(
      screen.getByText("You do not have permission to perform this action."),
    ).toBeInTheDocument();
    mock.setPermissions({ canRead: true });
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Configure Feature")).toBeInTheDocument();
  });

  it("renders localized copy in Simplified Chinese", async () => {
    setMock({ templates: [makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE)] });
    renderPage(
      {
        workspaceId: "ws1",
        scopePermissions: { tenant: false, workspace: true },
      },
      "zh-Hans",
    );
    expect(await screen.findByText("配置 Feature")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "保存模板" })).toBeInTheDocument();
    expect(screen.getByText("需求模板配置")).toBeInTheDocument();
    expect(screen.getByText("模板列表")).toBeInTheDocument();
  });
});
