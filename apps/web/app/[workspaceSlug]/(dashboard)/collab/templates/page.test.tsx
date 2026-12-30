import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import {
  emptyTemplateConfig,
  makeCollabScope,
  type CollabTemplateConfig,
  type CollabUpdateOptions,
  type CollabWriteOptions,
} from "@multica/core/collab";
import {
  createMockCollabTemplateApi,
  mockTemplateRecord,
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

const mockHolder = vi.hoisted(() => ({
  current: null as MockCollabTemplateApi | null,
  projects: [] as ProjectRow[],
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

import Page from "./page";

function workspaceTemplate() {
  const scope = makeCollabScope("workspace", "t1", "ws1");
  const config = {
    ...emptyTemplateConfig(scope),
    type: "feature",
    name: "Feature",
  };
  return mockTemplateRecord("tpl-ws", config, {
    version: 1,
    state: "active",
    rev: 2,
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  mockHolder.projects = [
    { id: "p-alpha", title: "Project Alpha", lead_type: "member", lead_id: "u1", archived_at: null },
    { id: "p-beta", title: "Project Beta", lead_type: "member", lead_id: "u2", archived_at: null },
  ];
  mockHolder.current = createMockCollabTemplateApi({
    templates: [workspaceTemplate()],
  });
});

afterEach(() => {
  cleanup();
  mockHolder.current = null;
});

describe("web collab templates page entry", () => {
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
    await user.click(picker);
    await user.click(await screen.findByRole("option", { name: "Project Alpha" }));

    await waitFor(() =>
      expect(
        mockHolder.current!.calls.filter(
          (call) => call.method === "listTemplates" && call.params?.scope.project_id === "p-alpha",
        ),
      ).toHaveLength(2),
    );
    for (const call of mockHolder.current!.calls.filter(
      (call) => call.method === "listTemplates" && call.params?.scope.project_id === "p-alpha",
    )) {
      expect(call.params?.scope).toEqual({
        kind: "project",
        tenant_id: "t1",
        workspace_id: "ws1",
        project_id: "p-alpha",
      });
    }
    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Scope" })).toHaveTextContent("Project");
    expect(screen.getByRole("button", { name: "New template" })).toBeEnabled();

    await user.click(screen.getByRole("button", { name: "Override in this scope" }));
    expect(await screen.findByText("Create override from Workspace")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Display name"), {
      target: { value: "Unsaved Alpha" },
    });
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument();
    await user.click(screen.getByRole("combobox", { name: "Project context" }));
    await user.click(await screen.findByRole("option", { name: "Project Beta" }));
    expect(await screen.findByText("Discard unsaved changes?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Keep editing" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByRole("combobox", { name: "Project context" })).toHaveTextContent(
      "Project Alpha",
    );
    expect(screen.getByLabelText("Display name")).toHaveValue("Unsaved Alpha");

    await user.click(screen.getByRole("combobox", { name: "Project context" }));
    await user.click(await screen.findByRole("option", { name: "Project Beta" }));
    await screen.findByText("Discard unsaved changes?");
    await user.click(screen.getByRole("button", { name: "Discard and switch scope" }));
    expect(
      await screen.findByText("You cannot edit templates in this scope"),
    ).toBeInTheDocument();
    expect(await screen.findByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Project context" })).toHaveTextContent(
      "Project Beta",
    );
    const overrideButtons = screen.getAllByRole("button", { name: "Override in Project" });
    expect(overrideButtons.length).toBeGreaterThan(0);
    for (const button of overrideButtons) expect(button).toBeDisabled();
    expect(screen.getByRole("button", { name: "New template" })).toBeDisabled();
    expect(mockHolder.current!.calls.some((call) => call.method === "createTemplate")).toBe(
      false,
    );
    // Multi-step select + unsaved-changes dialog flow. It runs in ~400ms alone,
    // but jsdom/user-event CPU contention during the parallel turbo test run
    // stretches it near/over Vitest's 5s default (observed 3.9s in one forced
    // run, >5s in another). Keep the same assertions with explicit headroom.
  }, 15_000);
});
