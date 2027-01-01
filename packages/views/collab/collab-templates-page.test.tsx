import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  validateTemplateConfig,
  type CollabTemplateConfig,
  type CollabUpdateOptions,
  type CollabWriteOptions,
} from "@multica/core/collab";
import {
  createMockCollabTemplateApi,
  type MockCollabTemplateApi,
} from "@multica/core/collab/mock";
import {
  createMockSplitClient,
  defaultSplitPolicyConfig,
  type SplitPolicyConfig,
} from "@multica/core/collab/split";
import { renderWithI18n } from "../test/i18n";
import { SplitClientProvider } from "./split";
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
  const node = screen.getByText(typeName);
  const row = node.closest("tr");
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

describe("CollabTemplatesPage inheritance, overrides, and scope isolation", () => {
  it("shows an inherited tenant template read-only with effective metadata and both list views", async () => {
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-tenant", TENANT_SCOPE, { rev: 3, version: 2 }),
      ],
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    const row = rowFor("Feature");
    expect(within(row).getByText("Inherited · Tenant default")).toBeInTheDocument();
    expect(within(row).getByText("Active")).toBeInTheDocument();
    expect(within(row).getAllByText("v2 · rev 3").length).toBeGreaterThan(0);
    expect(within(row).getByText("No versions in this scope")).toBeInTheDocument();
    expect(
      within(row).getByText(
        "This scope inherits the active template from Tenant default. Overrides saved here apply only to this scope.",
      ),
    ).toBeInTheDocument();

    expect(screen.getAllByText("Inherited · Tenant default").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByText("Tenant default (rev 3)")).toBeInTheDocument();
    expect(screen.getByLabelText("Type code")).toBeDisabled();
    expect(screen.getByRole("button", { name: "Override in this scope" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Save template" })).toBeNull();
    expect(mock.calls.some((call) => call.method === "getTemplate")).toBe(false);

    const listCalls = mock.calls.filter((call) => call.method === "listTemplates");
    expect(listCalls.map((call) => call.params?.view).sort()).toEqual(["effective", "versions"]);
    for (const call of listCalls) {
      expect(call.params?.scope).toMatchObject({
        kind: "workspace",
        tenant_id: "t1",
        workspace_id: "ws1",
        project_id: null,
      });
    }
  });

  it("saves an override without modifying the inherited configuration", async () => {
    const user = userEvent.setup();
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-tenant", TENANT_SCOPE, { rev: 3, version: 1 }),
      ],
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Override in this scope" }));
    expect(await screen.findByText("Create override from Tenant default")).toBeInTheDocument();
    expect(screen.getByText("No unsaved changes")).toBeInTheDocument();
    const save = screen.getByRole("button", { name: "Save template" });
    expect(save).toBeEnabled();

    await user.click(save);
    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "createTemplate")).toBe(true),
    );
    const createCall = mock.calls.find((call) => call.method === "createTemplate");
    expect(createCall?.config).toMatchObject({
      scope: {
        kind: "workspace",
        tenant_id: "t1",
        workspace_id: "ws1",
        project_id: null,
      },
      type: "feature",
      name: "Feature",
    });
    expect(createCall?.options?.idempotencyKey).toBeTruthy();
  });

  it("creates an override in the workspace, activates it, and isolates descendants and siblings", async () => {
    const user = userEvent.setup();
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-tenant", TENANT_SCOPE, { rev: 3, version: 1 }),
      ],
    });
    const first = renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    await screen.findByText("Inherited template preview");
    await user.click(screen.getByRole("button", { name: "Override in this scope" }));
    expect(await screen.findByText("Create override from Tenant default")).toBeInTheDocument();
    expect(screen.getByText("Overridden in this scope")).toBeInTheDocument();
    expect(screen.getByLabelText("Type code")).toBeEnabled();

    const nameInput = screen.getByLabelText("Display name");
    fireEvent.change(nameInput, { target: { value: "Feature WS1" } });
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Save template" }));

    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "createTemplate")).toBe(true),
    );
    const createCall = mock.calls.find((call) => call.method === "createTemplate");
    expect(createCall?.options?.idempotencyKey).toBeTruthy();
    expect(createCall?.config?.scope).toEqual({
      kind: "workspace",
      tenant_id: "t1",
      workspace_id: "ws1",
      project_id: null,
    });
    expect(createCall?.config?.type).toBe("feature");
    expect(createCall?.config?.name).toBe("Feature WS1");
    expect(validateTemplateConfig(createCall!.config!)).toEqual([]);

    expect(await screen.findByText("Configure Feature WS1")).toBeInTheDocument();
    expect(screen.getByText("Draft only — no active version yet")).toBeInTheDocument();
    expect(mock.templates.filter((record) => record.scope.kind === "workspace")).toHaveLength(1);
    expect(mock.templates.find((record) => record.id === "tpl-tenant")?.name).toBe("Feature");

    // The new override is a draft, so the workspace still resolves the tenant default.
    await waitFor(() =>
      expect(
        within(rowFor("Feature")).getByText("Inherited · Tenant default"),
      ).toBeInTheDocument(),
    );
    await waitFor(() =>
      expect(
        within(rowFor("Feature")).getByRole("button", { name: "Edit draft" }),
      ).toBeEnabled(),
    );
    expect(within(rowFor("Feature")).getByRole("button", { name: "v1 · Draft" })).toBeEnabled();

    // Activating the draft moves effective resolution to this workspace only.
    await user.click(screen.getByRole("button", { name: "Activate" }));
    expect(await screen.findByText("Active template Feature WS1")).toBeInTheDocument();
    const activateCall = mock.calls.find((call) => call.method === "activateTemplate");
    expect(activateCall?.id).toBeTruthy();
    expect(activateCall?.options?.idempotencyKey).toBeTruthy();
    await waitFor(() =>
      expect(
        within(rowFor("Feature WS1")).getByText("Active versions: v1"),
      ).toBeInTheDocument(),
    );
    expect(within(rowFor("Feature WS1")).getByText("This scope")).toBeInTheDocument();
    expect(
      mock.templates.find((record) => record.id === "tpl-tenant")?.name,
    ).toBe("Feature");
    expect(mock.templates.find((record) => record.scope.kind === "workspace")?.state).toBe(
      "active",
    );
    first.unmount();

    // A project under ws1 inherits the workspace override.
    renderPage({
      workspaceId: "ws1",
      projectId: "p1",
      scopePermissions: { tenant: false, workspace: true, project: true },
    });
    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature WS1");
    expect(
      screen.getAllByText(
        "This scope inherits the active template from Workspace. Overrides saved here apply only to this scope.",
      ).length,
    ).toBeGreaterThanOrEqual(2);
    expect(
      within(rowFor("Feature WS1")).getByText("Inherited · Workspace"),
    ).toBeInTheDocument();
    cleanup();

    // A sibling workspace still inherits the tenant default.
    renderPage({
      workspaceId: "ws2",
      scopePermissions: { tenant: false, workspace: true },
    });
    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature");
    expect(
      screen.getAllByText(
        "This scope inherits the active template from Tenant default. Overrides saved here apply only to this scope.",
      ).length,
    ).toBeGreaterThanOrEqual(2);
    expect(
      mock.templates.find((record) => record.scope.kind === "workspace")?.scope.workspace_id,
    ).toBe("ws1");
  });

  it("blocks editing with a forbidden notice when the scope has no permission", async () => {
    const user = userEvent.setup();
    const onPermissionRefresh = vi.fn();
    setMock({
      templates: [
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
    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "New template" })).toBeDisabled();
    const overlapButtons = screen.getAllByRole("button", { name: "Override in Project" });
    expect(overlapButtons.length).toBeGreaterThan(0);
    for (const button of overlapButtons) expect(button).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Override in this scope" })).toBeNull();
    expect(screen.getByLabelText("Type code")).toBeDisabled();
    expect(screen.getByRole("button", { name: "View inherited" })).toBeEnabled();

    await user.click(screen.getByRole("button", { name: "Refresh permissions" }));
    expect(onPermissionRefresh).toHaveBeenCalledTimes(1);
  });
});

describe("CollabTemplatesPage validation, editing, and conflict handling", () => {
  it("creates a draft from scratch only after local validation passes", async () => {
    const user = userEvent.setup();
    const mock = setMock();
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { workspace: true, tenant: false },
    });

    expect(await screen.findByText("No templates yet")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "New template" }));
    expect(screen.getAllByText("New template")).toHaveLength(2);
    expect(screen.getByText("Type code is required.")).toBeInTheDocument();
    expect(screen.getByText("Display name is required.")).toBeInTheDocument();
    expect(screen.getByText("Add at least one transition.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Type code"), { target: { value: "Bad Code" } });
    expect(
      screen.getByText(
        "Type code must start with a lowercase letter and use lowercase letters, digits, hyphens, or underscores.",
      ),
    ).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Type code"), { target: { value: "feature" } });
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Feature" } });
    expect(screen.getByText("Add at least one transition.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
    expect(mock.calls.some((call) => call.method === "createTemplate")).toBe(false);
  });

  it("updates a saved draft with the current revision and rejects invalid local edits", async () => {
    const user = userEvent.setup();
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE, { rev: 4, state: "draft" }),
      ],
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    expect(await screen.findByText("Configure Feature")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "" } });
    expect(screen.getByText("Display name is required.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Feature v2" } });
    await user.click(screen.getByRole("button", { name: "Save template" }));

    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "updateTemplate")).toBe(true),
    );
    const updateCall = mock.calls.find((call) => call.method === "updateTemplate");
    expect(updateCall?.id).toBe("tpl-ws1");
    expect(updateCall?.options).toMatchObject({ rev: 4 });
    expect(updateCall?.options?.idempotencyKey).toBeTruthy();
    expect(updateCall?.config?.name).toBe("Feature v2");
    await waitFor(() => expect(screen.getByText("No unsaved changes")).toBeInTheDocument());
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature v2");
    expect(mock.templates[0]?.rev).toBe(5);
  });

  it("shows a permission error on 403 and recovers after refreshing permissions", async () => {
    const user = userEvent.setup();
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE, { rev: 1, state: "draft" }),
      ],
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    await screen.findByText("Configure Feature");
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Feature v2" } });
    mock.setPermissions({ canUpdate: false });
    await user.click(screen.getByRole("button", { name: "Save template" }));

    expect(await screen.findByText("Permission denied")).toBeInTheDocument();
    expect(
      screen.getByText(
        "You do not have permission to change this template. Refresh permissions after an admin updates your role.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save template" })).toBeNull();
    expect(screen.getByLabelText("Display name")).toBeDisabled();
    expect(mock.templates[0]?.rev).toBe(1);

    mock.setPermissions({ canUpdate: true });
    await user.click(screen.getByRole("button", { name: "Refresh permissions" }));
    await waitFor(() => expect(screen.queryByText("Permission denied")).toBeNull());
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Save template" })).toBeEnabled(),
    );
    await user.click(screen.getByRole("button", { name: "Save template" }));
    await waitFor(() => expect(mock.templates[0]?.rev).toBe(2));
    expect(mock.templates[0]?.name).toBe("Feature v2");
  });

  it("reports a 409 revision conflict with config diffs and reloads the latest version", async () => {
    const user = userEvent.setup();
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE, { rev: 1, state: "draft" }),
      ],
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    await screen.findByText("Configure Feature");
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Local rename" } });
    const remoteConfig = makeFeatureConfig(WORKSPACE_SCOPE, { typeName: "Remote rename" });
    remoteConfig.fields[0]!.options = ["high", "medium"];
    mock.applyRemoteChange("tpl-ws1", remoteConfig);
    await user.click(screen.getByRole("button", { name: "Save template" }));

    expect(await screen.findByText("Template changed on the server")).toBeInTheDocument();
    expect(screen.getByText("name")).toBeInTheDocument();
    expect(screen.getByText("fields.0.options.1")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Reload latest version" }));

    await waitFor(() =>
      expect(screen.queryByText("Template changed on the server")).toBeNull(),
    );
    expect(screen.getByLabelText("Display name")).toHaveValue("Remote rename");
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Merged" } });
    await user.click(screen.getByRole("button", { name: "Save template" }));
    await waitFor(() => expect(mock.templates[0]?.rev).toBe(3));
    const updates = mock.calls.filter((call) => call.method === "updateTemplate");
    expect(updates[updates.length - 1]?.options).toMatchObject({ rev: 2 });
    expect(mock.templates[0]?.name).toBe("Merged");
  });
});

describe("CollabTemplatesPage lifecycle, version stack, and deactivation previews", () => {
  it("creates a new version, activates it, and previews same-scope fallback before deactivation", async () => {
    const user = userEvent.setup();
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-v1", WORKSPACE_SCOPE, {
          rev: 2,
          version: 1,
          state: "active",
        }),
      ],
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    expect(await screen.findByText("Active template Feature")).toBeInTheDocument();
    expect(screen.getByText("This scope · v1 (rev 2)")).toBeInTheDocument();
    expect(within(rowFor("Feature")).getByText("Active versions: v1")).toBeInTheDocument();

    await user.click(
      within(rowFor("Feature")).getByRole("button", { name: "New version" }),
    );
    expect(await screen.findByText("New version of Feature")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Feature v2" } });
    await user.click(screen.getByRole("button", { name: "Save template" }));

    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "createTemplate")).toBe(true),
    );
    expect(await screen.findByText("Configure Feature v2")).toBeInTheDocument();
    const created = mock.templates.find((record) => record.version === 2);
    expect(created?.state).toBe("draft");
    expect(created?.name).toBe("Feature v2");

    await user.click(screen.getByRole("button", { name: "Activate" }));
    expect(await screen.findByText("Active template Feature v2")).toBeInTheDocument();
    await waitFor(() =>
      expect(within(rowFor("Feature v2")).getByText("Active versions: v2, v1")).toBeInTheDocument(),
    );
    expect(within(rowFor("Feature v2")).getByText("Active versions: v2, v1")).toBeInTheDocument();
    expect(within(rowFor("Feature v2")).getByRole("button", { name: "v2 · Active" })).toBeEnabled();
    expect(within(rowFor("Feature v2")).getByRole("button", { name: "v1 · Active" })).toBeEnabled();

    await user.click(screen.getByRole("button", { name: "Deactivate" }));
    expect(
      await screen.findByText("Deactivate this active version?"),
    ).toBeInTheDocument();
    expect(screen.getByText("After deactivation:")).toBeInTheDocument();
    expect(
      screen.getByText(/effective version falls back to v1 in this scope\./),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        "Archived versions cannot be re-enabled. Create a new version and activate it to use this configuration again.",
      ),
    ).toBeInTheDocument();
    const dialog = screen.getByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Deactivate" }));

    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "archiveActiveTemplate")).toBe(true),
    );
    const archiveCall = mock.calls.find((call) => call.method === "archiveActiveTemplate");
    expect(archiveCall?.id).toBe(created?.id);
    expect(archiveCall?.options?.idempotencyKey).toBeTruthy();
    expect(mock.calls.some((call) => call.method === "archiveTemplate")).toBe(false);
    expect(mock.templates.find((record) => record.id === created?.id)?.state).toBe("archived");

    await waitFor(() =>
      expect(screen.queryByText("Active template Feature v2")).toBeNull(),
    );
    await waitFor(() =>
      expect(within(rowFor("Feature")).getByText("Active versions: v1")).toBeInTheDocument(),
    );
    expect(within(rowFor("Feature")).getByText("Active versions: v1")).toBeInTheDocument();
    const v1 = mock.templates.find((record) => record.id === "tpl-v1");
    expect(v1?.state).toBe("active");

    // Archived versions are terminal and read-only; a new version is offered instead.
    await user.click(within(rowFor("Feature")).getByRole("button", { name: "v2 · Archived" }));
    expect(await screen.findByText("Archived template Feature v2")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Deactivate" })).toBeNull();
    expect(
      screen.getAllByRole("button", { name: "New version" }).length,
    ).toBeGreaterThan(0);
  });

  it("saves and activates an unchanged new version copied from an archived template", async () => {
    const user = userEvent.setup();
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-arch", WORKSPACE_SCOPE, {
          rev: 2,
          version: 1,
          state: "archived",
        }),
      ],
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    await screen.findByText("No active version");
    await user.click(within(rowFor("Feature")).getByRole("button", { name: "v1 · Archived" }));
    expect(await screen.findByText("Archived template Feature")).toBeInTheDocument();
    await user.click(within(rowFor("Feature")).getByRole("button", { name: "New version" }));
    expect(await screen.findByText("New version of Feature")).toBeInTheDocument();
    expect(screen.getByText("No unsaved changes")).toBeInTheDocument();
    const save = screen.getByRole("button", { name: "Save template" });
    expect(save).toBeEnabled();

    await user.click(save);
    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "createTemplate")).toBe(true),
    );
    const createCall = mock.calls.find((call) => call.method === "createTemplate");
    expect(createCall?.config).toMatchObject({
      scope: {
        kind: "workspace",
        tenant_id: "t1",
        workspace_id: "ws1",
        project_id: null,
      },
      type: "feature",
      name: "Feature",
    });
    const created = mock.templates.find((record) => record.version === 2);
    expect(created).toMatchObject({ state: "draft", version: 2, name: "Feature" });

    await user.click(screen.getByRole("button", { name: "Activate" }));
    expect(await screen.findByText("Active template Feature")).toBeInTheDocument();
    await waitFor(() =>
      expect(mock.templates.find((record) => record.id === created?.id)?.state).toBe("active"),
    );
  });

  it("previews inherited, unchanged, and no-effective fallbacks when deactivating", async () => {
    const user = userEvent.setup();
    let mock = setMock({
      templates: [
        makeFeatureRecord("tpl-tenant", TENANT_SCOPE, { version: 3, state: "active" }),
        makeFeatureRecord("tpl-ws", WORKSPACE_SCOPE, { version: 1, state: "active" }),
      ],
    });
    const view = renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });
    await screen.findByText("Active template Feature");
    expect(
      within(rowFor("Feature")).getByText(
        "Overridden here — active in wider scopes: Tenant default v3",
      ),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Deactivate" }));
    expect(await screen.findByText("Deactivate this active version?")).toBeInTheDocument();
    expect(
      screen.getByText(/effective version falls back to Tenant default \(v3\)\./),
    ).toBeInTheDocument();
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }));
    view.unmount();

    // Non-top active version: effective version stays unchanged.
    cleanup();
    mock = setMock({
      templates: [
        makeFeatureRecord("tpl-v2", WORKSPACE_SCOPE, {
          rev: 2,
          version: 2,
          state: "active",
        }),
        makeFeatureRecord("tpl-v1", WORKSPACE_SCOPE, {
          rev: 1,
          version: 1,
          state: "active",
        }),
      ],
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });
    await screen.findByText("Active template Feature");
    await user.click(within(rowFor("Feature")).getByRole("button", { name: "v1 · Active" }));
    expect(await screen.findByText("This scope · v1 (rev 1)")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Deactivate" }));
    expect(await screen.findByText("Deactivate this active version?")).toBeInTheDocument();
    expect(screen.getByText(/the effective version remains v2\./)).toBeInTheDocument();
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }));
    cleanup();

    // Sole active version: no active version remains effective.
    mock = setMock({
      templates: [makeFeatureRecord("tpl-only", WORKSPACE_SCOPE, { state: "active" })],
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });
    await screen.findByText("Active template Feature");
    await user.click(screen.getByRole("button", { name: "Deactivate" }));
    expect(await screen.findByText("Deactivate this active version?")).toBeInTheDocument();
    expect(
      screen.getByText(/no active version remains effective for this type\./),
    ).toBeInTheDocument();
    expect(mock.calls.some((call) => call.method === "archiveActiveTemplate")).toBe(false);
  });

  it("archives a draft with DELETE semantics after confirmation", async () => {
    const user = userEvent.setup();
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-draft", WORKSPACE_SCOPE, { rev: 5, state: "draft" }),
      ],
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    await screen.findByText("Configure Feature");
    await user.click(screen.getByRole("button", { name: "Archive draft" }));
    expect(await screen.findByText("Archive this draft?")).toBeInTheDocument();
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByText("Archive this draft?")).toBeNull());

    await user.click(screen.getByRole("button", { name: "Archive draft" }));
    await screen.findByText("Archive this draft?");
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Archive" }));

    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "archiveTemplate")).toBe(true),
    );
    const archiveCall = mock.calls.find((call) => call.method === "archiveTemplate");
    expect(archiveCall?.id).toBe("tpl-draft");
    expect(archiveCall?.options).toMatchObject({ rev: 5 });
    expect(archiveCall?.options?.idempotencyKey).toBeTruthy();
    expect(mock.calls.some((call) => call.method === "archiveActiveTemplate")).toBe(false);
    expect(mock.templates[0]?.state).toBe("archived");

    await waitFor(() =>
      expect(within(rowFor("Feature")).getByText("No active version")).toBeInTheDocument(),
    );
    expect(within(rowFor("Feature")).getByRole("button", { name: "v1 · Archived" })).toBeEnabled();
    expect(screen.queryByText("Configure Feature")).toBeNull();
  });
});

describe("CollabTemplatesPage unsaved changes, load errors, and localization", () => {
  it("asks before switching rows with unsaved changes and keeps or discards the draft", async () => {
    const user = userEvent.setup();
    setMock({
      templates: [
        makeFeatureRecord("tpl-bug", WORKSPACE_SCOPE, {
          typeCode: "bug",
          typeName: "Bug",
          state: "draft",
        }),
        makeFeatureRecord("tpl-feature", WORKSPACE_SCOPE, {
          typeName: "Feature",
          state: "draft",
        }),
      ],
    });
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    expect(await screen.findByText("Configure Bug")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Bug local" } });

    const editFeature = () =>
      user.click(within(rowFor("Feature")).getByRole("button", { name: "Edit draft" }));
    await editFeature();
    expect(await screen.findByText("Discard unsaved changes?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Keep editing" }));
    await waitFor(() => expect(screen.queryByText("Discard unsaved changes?")).toBeNull());
    expect(screen.getByText("Configure Bug local")).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toHaveValue("Bug local");

    await editFeature();
    await screen.findByText("Discard unsaved changes?");
    await user.click(screen.getByRole("button", { name: "Discard and switch" }));
    expect(await screen.findByText("Configure Feature")).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature");
  });

  it("confirms scope switches when the draft has unsaved changes", async () => {
    const user = userEvent.setup();
    setMock({
      templates: [
        makeFeatureRecord("tpl-project", PROJECT_SCOPE, { rev: 2, state: "draft" }),
      ],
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
    expect(
      screen.getByText("Switching scope discards your unsaved template changes."),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Keep editing" }));
    await waitFor(() => expect(screen.queryByText("Discard unsaved changes?")).toBeNull());
    expect(screen.getByLabelText("Display name")).toHaveValue("Project local");

    await user.click(screen.getByRole("combobox", { name: "Scope" }));
    await user.click(await screen.findByRole("option", { name: "Workspace" }));
    await screen.findByText("Discard unsaved changes?");
    await user.click(screen.getByRole("button", { name: "Discard and switch scope" }));
    await waitFor(() => expect(screen.queryByText("Discard unsaved changes?")).toBeNull());
    expect(await screen.findByText("No templates yet")).toBeInTheDocument();
    expect(screen.queryByText("Configure Feature")).toBeNull();
  });

  it("shows a load error from the API and recovers after retry and permission refresh", async () => {
    const user = userEvent.setup();
    const mock = setMock({
      templates: [makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE, { state: "active" })],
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
    expect(await screen.findByText("Permission denied")).toBeInTheDocument();

    mock.setPermissions({ canRead: true });
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Active template Feature")).toBeInTheDocument();
    // Refresh permissions clears the permission banner and re-enables actions.
    await user.click(screen.getByRole("button", { name: "Refresh permissions" }));
    await waitFor(() => expect(screen.queryByText("Permission denied")).toBeNull());
    expect(screen.getByRole("button", { name: "New template" })).toBeEnabled();
  });

  it("creates and opens the default S1–S5 workflow template from the templates page", async () => {
    const user = userEvent.setup();
    const mock = setMock();
    renderPage({
      workspaceId: "ws1",
      scopePermissions: { tenant: false, workspace: true },
    });

    expect(await screen.findByText("No templates yet")).toBeInTheDocument();
    const button = screen.getByRole("button", { name: "Create default S1–S5 template" });
    expect(button).toBeEnabled();
    await user.click(button);

    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "createDefaultTemplate")).toBe(true),
    );
    const call = mock.calls.find((item) => item.method === "createDefaultTemplate");
    expect(call?.scope).toEqual({
      kind: "workspace",
      tenant_id: "t1",
      workspace_id: "ws1",
      project_id: null,
    });
    expect(call?.options?.idempotencyKey).toBeTruthy();
    expect(await screen.findByText("Active template 默认需求流程")).toBeInTheDocument();
    expect(screen.getAllByText("默认需求流程").length).toBeGreaterThan(0);
    expect(mock.templates).toHaveLength(1);
    expect(mock.templates[0]).toMatchObject({
      type: "requirement",
      state: "active",
    });

    await user.click(screen.getByRole("tab", { name: "Acceptances" }));
    expect(await screen.findByDisplayValue("final_overall_acceptance")).toBeInTheDocument();
    expect(screen.getByDisplayValue("user_final_confirmation")).toBeInTheDocument();
  });

  it("renders localized copy in Simplified Chinese", async () => {
    setMock({
      templates: [makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE, { state: "active" })],
    });
    renderPage(
      {
        workspaceId: "ws1",
        scopePermissions: { tenant: false, workspace: true },
      },
      "zh-Hans",
    );
    expect(await screen.findByText("需求模板配置")).toBeInTheDocument();
    expect(screen.getByText("模板列表")).toBeInTheDocument();
    expect(await screen.findByText("生效模板 Feature")).toBeInTheDocument();
    expect(screen.getAllByText("当前作用域").length).toBeGreaterThan(0);
    expect(screen.getAllByRole("button", { name: "新建版本" }).length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "停用" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "流转矩阵" })).toBeInTheDocument();
  });
});

describe("CollabTemplatesPage split policy integration", () => {
  it("loads the selected template split policy and saves the toggled policy", async () => {
    const user = userEvent.setup();
    const mock = setMock({
      templates: [
        makeFeatureRecord("tpl-ws1", WORKSPACE_SCOPE, {
          state: "draft",
          rev: 5,
          allowedActions: ["update", "activate", "archive"],
        }),
      ],
    });
    const splitClient = createMockSplitClient();
    splitClient.mock.setPolicy("tpl-ws1", defaultSplitPolicyConfig(), 5);
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <SplitClientProvider client={splitClient}>
          <CollabTemplatesPage
            tenantId="t1"
            userId="u1"
            workspaceId="ws1"
            scopePermissions={{ tenant: false, workspace: true }}
          />
        </SplitClientProvider>
      </QueryClientProvider>,
    );

    const editor = await screen.findByTestId("split-policy-editor");
    expect(editor).toBeInTheDocument();
    await waitFor(() => {
      expect(
        splitClient.mock.calls.some(
          (call) => call.method === "getPolicy" && call.args[0] === "tpl-ws1",
        ),
      ).toBe(true);
    });
    const toggle = screen.getByTestId("split-policy-enabled");
    expect(toggle).toHaveAttribute("aria-checked", "true");
    await user.click(toggle);
    const save = screen.getByTestId("split-policy-save");
    expect(save).toBeEnabled();
    await user.click(save);

    await waitFor(() => {
      expect(splitClient.mock.calls.some((call) => call.method === "putPolicy")).toBe(true);
    });
    const putCall = splitClient.mock.calls.find((call) => call.method === "putPolicy")!;
    expect(putCall.args[0]).toBe("tpl-ws1");
    expect((putCall.args[1] as SplitPolicyConfig).enabled).toBe(false);
    expect(putCall.args[2]).toMatchObject({ rev: 5 });
    expect((putCall.args[2] as { idempotencyKey?: string }).idempotencyKey).toBeTruthy();
    expect(await screen.findByTestId("split-policy-saved")).toHaveTextContent(
      "Split policy saved.",
    );
    // Saving the split policy must not write the template document itself.
    expect(mock.calls.some((call) => call.method === "updateTemplate")).toBe(false);
  });

  it("renders shared split policy controls read-only for an inherited template", async () => {
    setMock({
      templates: [makeFeatureRecord("tpl-tenant", TENANT_SCOPE, { rev: 3, version: 1 })],
    });
    const splitClient = createMockSplitClient();
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <SplitClientProvider client={splitClient}>
          <CollabTemplatesPage
            tenantId="t1"
            userId="u1"
            workspaceId="ws1"
            scopePermissions={{ tenant: false, workspace: true }}
          />
        </SplitClientProvider>
      </QueryClientProvider>,
    );

    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(await screen.findByTestId("split-policy-editor")).toBeInTheDocument();
    expect(screen.getByTestId("split-policy-read-only")).toBeInTheDocument();
    expect(screen.queryByTestId("split-policy-save")).toBeNull();
    expect(screen.getByTestId("split-policy-enabled")).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(splitClient.mock.calls.some((call) => call.method === "putPolicy")).toBe(false);
  });
});
