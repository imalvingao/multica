// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import { setCurrentTenantId } from "@multica/core/tenant/store";
import {
  createCollabFetch,
  createCollabMockServer,
  type CollabMockSeed,
  type CollabMockServer,
} from "@multica/core/collab/t04/contract-mock";
import { renderWithI18n } from "../../test/i18n";
import {
  CollabBindingsPage,
  CollabOrgDetailPage,
  CollabOrgsPage,
  CollabRequirementRolesPage,
} from "./index";

const nav = vi.hoisted(() => ({ push: vi.fn(), replace: vi.fn() }));

vi.mock("../../navigation/context", () => ({
  useNavigation: () => ({
    push: nav.push,
    replace: nav.replace,
    openInNewTab: undefined,
    getShareableUrl: (href: string) => href,
    prefetch: undefined,
  }),
}));

const TENANT = "11111111-1111-4111-8111-111111111111";
const WS = "22222222-2222-4222-8222-222222222222";
const PROJECT = "44444444-4444-4444-8444-444444444444";
const ORG = "55555555-5555-4555-8555-555555555555";
const ORG_OTHER = "66666666-6666-4666-8666-666666666666";
const USER_A = "77777777-7777-4777-8777-777777777771";
const USER_B = "77777777-7777-4777-8777-777777777772";
const USER_C = "77777777-7777-4777-8777-777777777773";
const REQ = "88888888-8888-4888-8888-888888888888";
const REQ_WS = "88888888-8888-4888-8888-888888888889";
const REQ_TENANT = "88888888-8888-4888-8888-888888888890";
const BINDING_PROJECT = "99999999-9999-4999-8999-999999999991";
const BINDING_WORKSPACE = "99999999-9999-4999-8999-999999999992";
const BINDING_TENANT = "99999999-9999-4999-8999-999999999993";

const tenantScope = { kind: "tenant" as const, tenant_id: TENANT, workspace_id: null, project_id: null };
const workspaceScope = {
  kind: "workspace" as const,
  tenant_id: TENANT,
  workspace_id: WS,
  project_id: null,
};
const projectScope = {
  kind: "project" as const,
  tenant_id: TENANT,
  workspace_id: WS,
  project_id: PROJECT,
};

function baseSeed(overrides: Partial<CollabMockSeed> = {}): CollabMockSeed {
  return {
    tenantId: TENANT,
    workspaces: [{ id: WS, tenant_id: TENANT, name: "Main" }],
    projects: [{ id: PROJECT, tenant_id: TENANT, workspace_id: WS, title: "Apollo" }],
    users: [
      { id: USER_A, name: "Ada", email: "ada@example.test" },
      { id: USER_B, name: "Bo", email: "bo@example.test" },
      { id: USER_C, name: "Cy", email: "cy@example.test" },
    ],
    orgs: [
      { id: ORG, name: "Quality Group", scope: workspaceScope },
      { id: ORG_OTHER, name: "Design Group", scope: workspaceScope },
    ],
    members: [
      { org: ORG, user: USER_A, role: "reviewer", rank: 1, primary: true },
      { org: ORG, user: USER_B, role: "reviewer", rank: 2, primary: false },
    ],
    bindings: [
      { id: BINDING_PROJECT, scope: projectScope, org: ORG, role: "reviewer", mode: "all" },
      { id: BINDING_WORKSPACE, scope: workspaceScope, org: ORG, role: "reviewer", mode: "primary" },
      { id: BINDING_TENANT, scope: tenantScope, org: ORG, role: "reviewer", mode: "all" },
    ],
    requirements: [
      {
        id: REQ,
        scope: projectScope,
        title: "Checkout flow",
        roles: [{ role: "owner", users: [USER_C], mode: null }],
      },
      { id: REQ_WS, scope: workspaceScope, title: "Workspace requirement", roles: [] },
      { id: REQ_TENANT, scope: tenantScope, title: "Tenant requirement", roles: [] },
    ],
    exempt: [
      { stage: "kickoff", basis: "Standard process", role: "owner" },
      { stage: "noop", basis: "" },
    ],
    ...overrides,
  };
}

interface Harness {
  server: CollabMockServer;
  fetchMock: ReturnType<typeof vi.fn>;
}

function setup(overrides: Partial<CollabMockSeed> = {}): Harness {
  const seed = baseSeed(overrides);
  const server = createCollabMockServer(seed);
  const client = new ApiClient("http://collab.test");
  client.setToken("test-token");
  client.setTenantId(TENANT);
  setApiInstance(client);
  setCurrentTenantId(TENANT);

  const collabFetch = createCollabFetch(server);
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const raw =
      typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const url = new URL(raw, "http://collab.test");
    const method = (init?.method ?? "GET").toUpperCase();
    const json = (body: unknown) =>
      new Response(JSON.stringify(body), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    if (method === "GET" && url.pathname === "/api/workspaces") {
      return json([
        {
          id: WS,
          name: "Main",
          slug: "acme",
          description: null,
          context: null,
          settings: {},
          repos: [],
          issue_prefix: "MAI",
          avatar_url: null,
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
      ]);
    }
    if (method === "GET" && url.pathname === "/api/tenants") {
      return json({
        items: [
          {
            id: TENANT,
            name: "Acme tenant",
            status: "active",
            role: "admin",
            workspace_ids: seed.workspaces?.map((item) => item.id) ?? [WS],
            pending: false,
          },
        ],
      });
    }
    if (method === "GET" && url.pathname === `/api/workspaces/${WS}/members`) {
      return json(
        (seed.users ?? []).map((user) => ({
          id: `member-${user.id}`,
          workspace_id: WS,
          user_id: user.id,
          role: "member",
          created_at: "2026-01-01T00:00:00Z",
          name: user.name,
          email: user.email,
          avatar_url: null,
        })),
      );
    }
    if (method === "GET" && url.pathname === "/api/projects") {
      return json({
        projects: (seed.projects ?? []).map((project) => ({
          id: project.id,
          title: project.title,
          workspace_id: project.workspace_id ?? WS,
          status: "active",
          priority: "none",
          description: null,
          icon: null,
          lead_type: null,
          lead_id: null,
          archived_at: null,
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        })),
        total: seed.projects?.length ?? 0,
      });
    }
    if (method === "GET" && url.pathname === "/api/agents") {
      return json([]);
    }
    return collabFetch(input, init);
  });
  vi.stubGlobal("fetch", fetchMock);
  return { server, fetchMock };
}

function renderPage(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <WorkspaceSlugProvider slug="acme">{ui}</WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
}

async function pickOption(
  user: ReturnType<typeof userEvent.setup>,
  trigger: HTMLElement,
  optionName: string,
) {
  if (trigger instanceof HTMLSelectElement) {
    const option = Array.from(trigger.options).find(
      (item) => item.textContent?.trim() === optionName,
    );
    if (!option) {
      throw new Error(`Expected option ${optionName} in select`);
    }
    await user.selectOptions(trigger, option.value);
    return;
  }
  await user.click(trigger);
  let option: HTMLElement | undefined;
  await waitFor(
    () => {
      const options = screen.queryAllByRole("option");
      option = options.find((item) => item.textContent?.includes(optionName));
      if (!option) {
        throw new Error(
          `Expected option ${optionName}; got ${options.map((item) => item.textContent).join(" | ")}`,
        );
      }
    },
    { timeout: 5000 },
  );
  await user.click(option!);
}

async function pickEntity(
  user: ReturnType<typeof userEvent.setup>,
  trigger: HTMLElement,
  optionName: RegExp | string,
) {
  await user.click(trigger);
  const option = await screen.findByRole("option", { name: optionName });
  await user.click(option);
}

async function pickPeople(
  user: ReturnType<typeof userEvent.setup>,
  picker: HTMLElement,
  names: Array<RegExp | string>,
) {
  await user.click(picker);
  for (const name of names) {
    const option = await screen.findByRole("option", { name });
    await user.click(option);
  }
  await user.keyboard("{Escape}");
}

function selectedNames(picker: HTMLElement): string[] {
  return within(picker)
    .queryAllByRole("button")
    .map((button) => button.getAttribute("aria-label") ?? "")
    .filter((label) => label.startsWith("Remove "))
    .map((label) => label.slice("Remove ".length));
}

function dialog() {
  const node = screen.getByRole("dialog");
  return within(node);
}

function collabCalls(harness: Harness, method: string, pathFragment: string) {
  return harness.server
    .calls()
    .filter((call) => call.method === method && call.path.includes(pathFragment));
}

beforeEach(() => {
  nav.push.mockReset();
  nav.replace.mockReset();
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

describe("CollabOrgsPage", () => {
  it("lists scoped organizations, validates scope filters, creates, renames, and archives", async () => {
    const harness = setup();
    const user = userEvent.setup();
    renderPage(<CollabOrgsPage />);

    expect(await screen.findByText("Quality Group")).toBeInTheDocument();
    expect(screen.getByText("Design Group")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Role bindings" })).toHaveAttribute(
      "href",
      "/acme/collab/bindings",
    );
    expect(collabCalls(harness, "GET", "/__placeholder__")).toHaveLength(0);

    const listCall = harness.server
      .calls()
      .find((call) => call.method === "GET" && call.path.startsWith("/api/collab/v1/orgs?"));
    expect(listCall).toBeTruthy();
    const listUrl = new URL(listCall!.path, "http://collab.test");
    expect(listUrl.searchParams.get("scope_kind")).toBe("workspace");
    expect(listUrl.searchParams.get("workspace_id")).toBe(WS);
    expect(listUrl.searchParams.get("tenant_id")).toBe(TENANT);

    // Switch the filter to tenant scope: no organizations live at tenant scope.
    const filterKind = screen.getByRole("combobox", { name: "Scope type" });
    await pickOption(user, filterKind, "Tenant");
    expect(await screen.findByText("No organizations yet")).toBeInTheDocument();

    // Project scope requires choosing a project first.
    await pickOption(user, screen.getByRole("combobox", { name: "Scope type" }), "Project");
    expect(await screen.findByRole("combobox", { name: "Project" })).toBeInTheDocument();
    expect(screen.getAllByText("Select a project").length).toBeGreaterThan(0);
    await pickOption(user, screen.getByRole("combobox", { name: "Project" }), "Apollo");
    expect(await screen.findByText("No organizations yet")).toBeInTheDocument();
    await pickOption(user, screen.getByRole("combobox", { name: "Scope type" }), "Workspace");
    expect(await screen.findByText("Quality Group")).toBeInTheDocument();

    // Create: client-side validation first, then a workspace-scoped org.
    await user.click(screen.getByRole("button", { name: "New organization" }));
    let dlg = dialog();
    await user.click(dlg.getByRole("button", { name: "Create" }));
    expect(await dlg.findByText("Enter an organization name.")).toBeInTheDocument();
    expect(collabCalls(harness, "POST", "/api/collab/v1/orgs")).toHaveLength(0);

    await user.type(dlg.getByRole("textbox", { name: "Organization name" }), "Platform Group");
    await user.click(dlg.getByRole("button", { name: "Create" }));
    expect(await screen.findByText("Platform Group")).toBeInTheDocument();
    const createCall = collabCalls(harness, "POST", "/api/collab/v1/orgs")[0]!;
    expect(createCall.headers?.["idempotency-key"]).toBeTruthy();
    expect(JSON.parse(createCall.body ?? "{}")).toMatchObject({
      name: "Platform Group",
      scope: { kind: "workspace", workspace_id: WS, tenant_id: TENANT },
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    // Rename via the row action.
    const platformRow = screen.getByText("Platform Group").closest("tr")!;
    await user.click(within(platformRow as HTMLElement).getByRole("button", { name: "Rename" }));
    dlg = dialog();
    const renameInput = dlg.getByRole("textbox", { name: "Organization name" });
    await user.clear(renameInput);
    await user.type(renameInput, "Platform Guild");
    await user.click(dlg.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Platform Guild")).toBeInTheDocument();
    const updateCall = collabCalls(harness, "PATCH", `/api/collab/v1/orgs/`);
    expect(updateCall[0]!.headers?.["if-match"]).toBe("1");
    expect(JSON.parse(updateCall[0]!.body ?? "{}")).toMatchObject({ name: "Platform Guild" });

    // Archive via the row action and confirm dialog.
    const guildRow = screen.getByText("Platform Guild").closest("tr")!;
    await user.click(within(guildRow as HTMLElement).getByRole("button", { name: "Archive" }));
    dlg = dialog();
    expect(dlg.getByText(/Archive Platform Guild\?/)).toBeInTheDocument();
    await user.click(dlg.getByRole("button", { name: "Archive" }));
    await waitFor(() => expect(screen.queryByText("Platform Guild")).toBeNull());
    expect(screen.getByText("Quality Group")).toBeInTheDocument();
  }, 20000);

  it("surfaces a permission error when a member tries to create an organization", async () => {
    setup({ caller: "member" });
    const user = userEvent.setup();
    renderPage(<CollabOrgsPage />);
    expect(await screen.findByText("Quality Group")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "New organization" }));
    const dlg = dialog();
    await user.type(dlg.getByRole("textbox", { name: "Organization name" }), "Blocked Group");
    await user.click(dlg.getByRole("button", { name: "Create" }));

    expect(await screen.findByText("Permission required")).toBeInTheDocument();
    expect(
      screen.getAllByText("You do not have permission to perform this action.").length,
    ).toBeGreaterThan(0);
    expect(screen.queryByText("Blocked Group")).toBeNull();
  });
});

describe("CollabOrgDetailPage", () => {
  it("shows multi-role members and supports add with duplicate validation, edit, and remove", async () => {
    const harness = setup();
    const user = userEvent.setup();
    renderPage(<CollabOrgDetailPage orgId={ORG} />);

    expect(await screen.findByRole("heading", { name: "Quality Group" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back" })).toHaveAttribute("href", "/acme/collab/overview");
    expect(await screen.findByText("Ada")).toBeInTheDocument();
    expect(screen.getByText("Bo")).toBeInTheDocument();
    expect(screen.getAllByText("Primary").length).toBeGreaterThan(0);
    expect(collabCalls(harness, "GET", `/api/collab/v1/orgs/${ORG}/members`)).toHaveLength(1);

    // Add member: validation, duplicate role, then success.
    await user.click(screen.getByRole("button", { name: "Add member" }));
    let dlg = dialog();
    await user.click(dlg.getByRole("button", { name: "Add member" }));
    expect(await dlg.findByText("Select a person.")).toBeInTheDocument();
    expect(dlg.getByText("Enter a role.")).toBeInTheDocument();

    await pickEntity(user, dlg.getByRole("combobox", { name: "Person" }), /Ada/);
    await user.type(dlg.getByRole("combobox", { name: "Role" }), "reviewer");
    await user.click(dlg.getByRole("button", { name: "Add member" }));
    expect(await dlg.findByText("This person already holds that role in this organization.")).toBeInTheDocument();
    expect(collabCalls(harness, "POST", `/api/collab/v1/orgs/${ORG}/members`)).toHaveLength(0);

    const roleInput = dlg.getByRole("combobox", { name: "Role" });
    await user.clear(roleInput);
    await user.type(roleInput, "approver");
    const rankInput = dlg.getByRole("spinbutton", { name: "Rank" });
    await user.clear(rankInput);
    await user.type(rankInput, "2");
    await user.click(dlg.getByRole("checkbox", { name: "Primary" }));
    await user.click(dlg.getByRole("button", { name: "Add member" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByText("approver")).toBeInTheDocument();
    const memberRows = screen.getAllByText("Ada");
    expect(memberRows.length).toBeGreaterThan(0);
    const addCall = collabCalls(harness, "POST", `/api/collab/v1/orgs/${ORG}/members`)[0]!;
    expect(addCall.headers?.["if-match"]).toBe("1");
    expect(addCall.headers?.["idempotency-key"]).toBeTruthy();
    expect(JSON.parse(addCall.body ?? "{}")).toMatchObject({
      user: USER_A,
      role: "approver",
      rank: 2,
      primary: true,
    });

    // Edit the newly added row: role is fixed, rank and primary are editable.
    const approverRow = screen.getByText("approver").closest("tr")!;
    await user.click(within(approverRow as HTMLElement).getByRole("button", { name: "Edit" }));
    dlg = dialog();
    expect(dlg.getByText("approver")).toBeInTheDocument();
    expect(dlg.queryByRole("combobox", { name: "Role" })).toBeNull();
    expect(dlg.getByText(/To change a role, add the new role/)).toBeInTheDocument();
    const editRank = dlg.getByRole("spinbutton", { name: "Rank" });
    await user.clear(editRank);
    await user.type(editRank, "0");
    await user.click(dlg.getByRole("checkbox", { name: "Primary" }));
    await user.click(dlg.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByText("approver")).toBeInTheDocument();
    const patchCall = collabCalls(harness, "PATCH", `/api/collab/v1/orgs/${ORG}/members/`)[0]!;
    expect(patchCall.path).toContain(`/members/${USER_A}?role=approver`);
    expect(JSON.parse(patchCall.body ?? "{}")).toEqual({ rank: 0, primary: false });
    expect(harness.server.snapshot().members.filter((row) => row.user === USER_A).map((row) => row.role)).toEqual(
      expect.arrayContaining(["reviewer", "approver"]),
    );
    expect(
      harness.server.snapshot().members.find((row) => row.user === USER_A && row.role === "approver"),
    ).toMatchObject({ rank: 0, primary: false });

    // Remove Bo's selected role after confirming.
    const boRow = screen.getByText("Bo").closest("tr")!;
    await user.click(within(boRow as HTMLElement).getByRole("button", { name: "Remove" }));
    dlg = dialog();
    expect(
      dlg.getByText("Remove Bo from the reviewer role in this organization?"),
    ).toBeInTheDocument();
    await user.click(dlg.getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(screen.queryByText("Bo")).toBeNull());
    const deleteCall = collabCalls(harness, "DELETE", `/api/collab/v1/orgs/${ORG}/members/${USER_B}`)[0]!;
    expect(deleteCall.path).toContain("?role=reviewer");
    expect(harness.server.snapshot().members.filter((row) => row.user === USER_B)).toEqual([]);
  }, 20000);

  it("navigates to the collab overview after archiving the organization", async () => {
    const harness = setup();
    const user = userEvent.setup();
    renderPage(<CollabOrgDetailPage orgId={ORG} />);

    expect(await screen.findByRole("heading", { name: "Quality Group" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Archive" }));
    const dlg = dialog();
    await user.click(dlg.getByRole("button", { name: "Archive" }));
    await waitFor(() =>
      expect(harness.server.snapshot().orgs.find((org) => org.id === ORG)?.state).toBe("archived"),
    );
    expect(nav.push).toHaveBeenCalledWith("/acme/collab/overview");
  });

  it("keeps management controls visible and surfaces server permission errors", async () => {
    const harness = setup({ caller: "member" });
    const user = userEvent.setup();
    renderPage(<CollabOrgDetailPage orgId={ORG} />);

    expect(await screen.findByRole("heading", { name: "Quality Group" })).toBeInTheDocument();
    expect(await screen.findByText("Ada")).toBeInTheDocument();
    // T-04a returns empty allowed_actions for everyone, so controls stay visible
    // and the server enforces write permission on submit.
    expect(screen.getByRole("button", { name: "Rename" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Archive" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add member" })).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Edit" }).length).toBeGreaterThan(0);
    expect(screen.getAllByRole("button", { name: "Remove" }).length).toBeGreaterThan(0);

    const boRow = screen.getByText("Bo").closest("tr")!;
    await user.click(within(boRow as HTMLElement).getByRole("button", { name: "Remove" }));
    const dlg = dialog();
    await user.click(dlg.getByRole("button", { name: "Remove" }));
    expect(await dlg.findByText("Permission required")).toBeInTheDocument();
    expect(
      dlg.getByText("You do not have permission to perform this action."),
    ).toBeInTheDocument();
    expect(harness.server.snapshot().members.some((row) => row.user === USER_B)).toBe(true);
  });
});

describe("CollabBindingsPage", () => {
  it("lists workspace-scope bindings and supports create, edit, and archive", async () => {
    const harness = setup();
    const user = userEvent.setup();
    renderPage(<CollabBindingsPage />);

    expect(await screen.findByRole("link", { name: "Quality Group" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back" })).toHaveAttribute("href", "/acme/collab/overview");
    expect(screen.getByText("Primary")).toBeInTheDocument();
    expect(screen.queryByText("All must approve")).toBeNull();

    // Create: validation, org scoped to selection, then success.
    await user.click(screen.getByRole("button", { name: "New binding" }));
    let dlg = dialog();
    await user.click(dlg.getByRole("button", { name: "Create" }));
    expect(await dlg.findByText("Select an organization.")).toBeInTheDocument();
    expect(dlg.getByText("Enter a role.")).toBeInTheDocument();
    expect(collabCalls(harness, "POST", "/api/collab/v1/bindings")).toHaveLength(0);

    // Project-scoped bindings may use covering workspace/tenant organizations,
    // so the picker aggregates organizations across the covering scopes.
    await pickOption(user, dlg.getByRole("combobox", { name: "Scope type" }), "Project");
    await pickOption(user, dlg.getByRole("combobox", { name: "Project" }), "Apollo");
    const projectOrgTrigger = dlg.getByRole("combobox", { name: "Organization" });
    await waitFor(() => expect(projectOrgTrigger).not.toHaveAttribute("aria-disabled", "true"));
    await pickOption(user, projectOrgTrigger, "Quality Group");
    expect(dlg.queryByText("No organizations available. Create one first.")).toBeNull();
    await pickOption(user, dlg.getByRole("combobox", { name: "Scope type" }), "Workspace");
    const orgTrigger = dlg.getByRole("combobox", { name: "Organization" });
    await waitFor(() => expect(orgTrigger).not.toHaveAttribute("aria-disabled", "true"));
    await pickOption(user, orgTrigger, "Quality Group");
    await user.type(dlg.getByRole("combobox", { name: "Role" }), "approver");
    await pickOption(user, dlg.getByRole("combobox", { name: "Mode" }), "Any one");
    await user.click(dlg.getByRole("button", { name: "Create" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByText("approver")).toBeInTheDocument();
    const createCall = collabCalls(harness, "POST", "/api/collab/v1/bindings")[0]!;
    expect(JSON.parse(createCall.body ?? "{}")).toMatchObject({
      scope: { kind: "workspace", workspace_id: WS, tenant_id: TENANT },
      org: ORG,
      role: "approver",
      mode: "any",
    });

    // Edit the new row's mode and role.
    const approverRow = screen.getByText("approver").closest("tr")!;
    await user.click(within(approverRow as HTMLElement).getByRole("button", { name: "Edit" }));
    dlg = dialog();
    expect(dlg.getByText("Quality Group")).toBeInTheDocument();
    await pickOption(user, dlg.getByRole("combobox", { name: "Mode" }), "In order");
    const editRole = dlg.getByRole("combobox", { name: "Role" });
    await user.clear(editRole);
    await user.type(editRole, "owner");
    await user.click(dlg.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByText("owner")).toBeInTheDocument();
    expect(screen.getByText("In order")).toBeInTheDocument();
    const patchCall = collabCalls(harness, "PATCH", "/api/collab/v1/bindings/")[0]!;
    expect(patchCall.headers?.["if-match"]).toBe("1");
    expect(JSON.parse(patchCall.body ?? "{}")).toMatchObject({ role: "owner", mode: "sequential" });

    // Archive the owner binding.
    const ownerRow = screen.getByText("owner").closest("tr")!;
    await user.click(within(ownerRow as HTMLElement).getByRole("button", { name: "Archive" }));
    dlg = dialog();
    expect(dlg.getByText(/Archive the binding for owner\?/)).toBeInTheDocument();
    await user.click(dlg.getByRole("button", { name: "Archive" }));
    await waitFor(() => expect(screen.queryByText("owner")).toBeNull());
    expect(screen.getByRole("link", { name: "Quality Group" })).toBeInTheDocument();
  }, 20000);
});

describe("CollabRequirementRolesPage", () => {
  it("selects people for requirement roles, validates drafts, saves, and tracks dirty state", async () => {
    const harness = setup();
    const user = userEvent.setup();
    renderPage(<CollabRequirementRolesPage requirementId={REQ} />);

    expect(await screen.findByText("Checkout flow")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back" })).toHaveAttribute(
      "href",
      "/acme/collab/requirements",
    );
    const roleInputs = screen.getAllByRole("combobox", { name: "Role" });
    expect((roleInputs[0] as HTMLInputElement).value).toBe("owner");
    const ownerPicker = screen.getByRole("combobox", { name: "owner" });
    await waitFor(() =>
      expect(selectedNames(ownerPicker)).toEqual(["Cy"]),
    );

    // Resolve field validation.
    await user.click(screen.getByRole("button", { name: "Resolve" }));
    expect(await screen.findByText("Enter a stage.")).toBeInTheDocument();
    await user.type(screen.getByRole("combobox", { name: "Stage" }), "build");
    await user.click(screen.getByRole("button", { name: "Resolve" }));
    expect(await screen.findByText("Enter a role to resolve.")).toBeInTheDocument();

    // Add a role: validation for missing role, missing people, duplicate role.
    await user.click(screen.getByRole("button", { name: "Add role" }));
    expect((await screen.findAllByText("Unsaved changes")).length).toBeGreaterThan(0);
    expect(
      screen.getByText("You have unsaved changes. Save them before resolving."),
    ).toBeInTheDocument();
    expect((screen.getByRole("button", { name: "Resolve" }) as HTMLButtonElement).disabled).toBe(true);

    await user.click(screen.getByRole("button", { name: "Save roles" }));
    expect(await screen.findByText("Enter a role.")).toBeInTheDocument();

    const inputs = screen.getAllByRole("combobox", { name: "Role" });
    await user.type(inputs[1]!, "approver");
    await user.click(screen.getByRole("button", { name: "Save roles" }));
    expect(await screen.findByText("Select at least one person.")).toBeInTheDocument();

    const approverPicker = screen.getByRole("combobox", { name: "approver" });
    await pickPeople(user, approverPicker, [/Ada/, /Bo/]);
    expect(selectedNames(approverPicker).sort()).toEqual(["Ada", "Bo"]);
    await user.clear(inputs[1]!);
    await user.type(inputs[1]!, "owner");
    await user.click(screen.getByRole("button", { name: "Save roles" }));
    expect(await screen.findByText("Each role can appear only once.")).toBeInTheDocument();
    expect(collabCalls(harness, "PUT", "/api/collab/v1/requirements/")).toHaveLength(0);

    await user.clear(inputs[1]!);
    await user.type(inputs[1]!, "approver");
    await user.click(screen.getByRole("button", { name: "Save roles" }));
    await waitFor(() => expect(screen.queryAllByText("Unsaved changes")).toHaveLength(0));
    expect((screen.getByRole("button", { name: "Save roles" }) as HTMLButtonElement).disabled).toBe(true);
    const putCalls = collabCalls(harness, "PUT", `/api/collab/v1/requirements/${REQ}/nominations/`);
    expect(putCalls).toHaveLength(1);
    const putCall = putCalls[0]!;
    expect(putCall.path).toContain(`/requirements/${REQ}/nominations/approver`);
    expect(putCall.headers?.["if-match"]).toBe("0");
    expect(putCall.headers?.["idempotency-key"]).toBeTruthy();
    expect(JSON.parse(putCall.body ?? "{}")).toEqual({ users: [USER_A, USER_B] });
    expect(harness.server.snapshot().requirements.find((row) => row.id === REQ)?.roles).toEqual([
      { role: "owner", users: [USER_C], mode: null },
      { role: "approver", users: [USER_A, USER_B], mode: null },
    ]);
  }, 20000);

  it("keeps requirement-defined unassigned roles visible and editable", async () => {
    const harness = setup({
      requirements: [
        {
          id: REQ,
          scope: projectScope,
          title: "Checkout flow",
          roles: [
            { role: "owner", users: [], mode: null },
            { role: "approver", users: [], mode: null },
          ],
        },
      ],
    });
    const user = userEvent.setup();
    renderPage(<CollabRequirementRolesPage requirementId={REQ} />);

    expect(await screen.findByText("Checkout flow")).toBeInTheDocument();
    expect(screen.queryByText("No roles assigned")).toBeNull();
    expect(screen.getAllByText("Unassigned")).toHaveLength(2);

    // Editing one role must not force assigning every other empty role.
    const ownerPicker = screen.getByRole("combobox", { name: "owner" });
    await pickPeople(user, ownerPicker, [/Ada/]);
    await user.click(screen.getByRole("button", { name: "Save roles" }));
    await waitFor(() =>
      expect((screen.getByRole("button", { name: "Save roles" }) as HTMLButtonElement).disabled).toBe(true),
    );
    const putCalls = collabCalls(harness, "PUT", `/api/collab/v1/requirements/${REQ}/nominations/`);
    expect(putCalls).toHaveLength(1);
    expect(putCalls[0]!.path).toContain("/nominations/owner");
    expect(JSON.parse(putCalls[0]!.body ?? "{}")).toEqual({ users: [USER_A] });
    expect(harness.server.snapshot().requirements.find((row) => row.id === REQ)?.roles).toEqual([
      { role: "owner", users: [USER_A], mode: null },
      { role: "approver", users: [], mode: null },
    ]);

    // A revoked nomination still keeps its requirement-defined row visible.
    const revoke = harness.server.handle({
      method: "PUT",
      path: `/api/collab/v1/requirements/${REQ}/nominations/approver`,
      headers: {
        "content-type": "application/json",
        "x-tenant-id": TENANT,
        "if-match": "0",
        "idempotency-key": "revoke-empty-approver",
      },
      body: JSON.stringify({ users: [] }),
    });
    expect(revoke.status).toBe(200);
    cleanup();
    renderPage(<CollabRequirementRolesPage requirementId={REQ} />);
    expect(await screen.findByText("Checkout flow")).toBeInTheDocument();
    expect(screen.getByDisplayValue("approver")).toBeInTheDocument();
    const approverPicker = await screen.findByRole("combobox", { name: "approver" });
    await user.click(approverPicker);
    expect(await screen.findByRole("option", { name: /Bo/ })).toBeInTheDocument();
    await user.keyboard("{Escape}");
  }, 20000);

  it("previews resolution from the requirement role first, then workspace and tenant bindings", async () => {
    setup();
    const user = userEvent.setup();

    const first = renderPage(<CollabRequirementRolesPage requirementId={REQ} />);
    expect(await screen.findByText("Checkout flow")).toBeInTheDocument();
    await user.type(screen.getByRole("combobox", { name: "Stage" }), "build");
    await user.type(screen.getByRole("combobox", { name: "Role to resolve" }), "owner");
    const executors = screen.getByRole("combobox", { name: "Executors" });
    await pickPeople(user, executors, [/Bo/]);
    expect(selectedNames(executors)).toEqual(["Bo"]);
    await user.click(screen.getByRole("button", { name: "Resolve" }));

    expect(await screen.findByText("Resolution result")).toBeInTheDocument();
    let result = within(screen.getByText("Resolution result").closest("div")!);
    // Explicit executors outrank stored nominations.
    expect(result.getByText("Bo")).toBeInTheDocument();
    expect(result.queryByText("Cy")).toBeNull();
    expect(result.getByText("Requirement role")).toBeInTheDocument();
    expect(result.getByText("All must approve")).toBeInTheDocument();
    expect(result.getByText("Policy revision 1")).toBeInTheDocument();

    // Without executors the stored nomination resolves the owner role.
    await user.click(within(executors).getByRole("button", { name: "Remove Bo" }));
    expect(selectedNames(executors)).toEqual([]);
    await user.click(screen.getByRole("button", { name: "Resolve" }));
    await waitFor(() =>
      expect(
        within(screen.getByText("Resolution result").closest("div")!).getByText("Cy"),
      ).toBeInTheDocument(),
    );
    result = within(screen.getByText("Resolution result").closest("div")!);
    expect(result.queryByText("Bo")).toBeNull();
    first.unmount();

    const second = renderPage(<CollabRequirementRolesPage requirementId={REQ_WS} />);
    expect(await screen.findByText("Workspace requirement")).toBeInTheDocument();
    await user.type(screen.getByRole("combobox", { name: "Stage" }), "build");
    await user.type(screen.getByRole("combobox", { name: "Role to resolve" }), "reviewer");
    await user.click(screen.getByRole("button", { name: "Resolve" }));
    expect(await screen.findByText("Workspace binding")).toBeInTheDocument();
    result = within(screen.getByText("Workspace binding").closest("dl")!.parentElement!);
    expect(result.getByText("Ada")).toBeInTheDocument();
    expect(result.queryByText("Bo")).toBeNull();
    expect(result.getByText("Primary")).toBeInTheDocument();
    second.unmount();

    renderPage(<CollabRequirementRolesPage requirementId={REQ_TENANT} />);
    expect(await screen.findByText("Tenant requirement")).toBeInTheDocument();
    await user.type(screen.getByRole("combobox", { name: "Stage" }), "build");
    await user.type(screen.getByRole("combobox", { name: "Role to resolve" }), "reviewer");
    await user.click(screen.getByRole("button", { name: "Resolve" }));
    expect(await screen.findByText("Tenant binding")).toBeInTheDocument();
    result = within(screen.getByText("Tenant binding").closest("dl")!.parentElement!);
    expect(result.getByText("Ada")).toBeInTheDocument();
    expect(result.getByText("Bo")).toBeInTheDocument();
    expect(result.getByText("All must approve")).toBeInTheDocument();
  }, 20000);

  it("shows exempt resolution without treating allow_basis as a readable reason", async () => {
    setup();
    const user = userEvent.setup();
    renderPage(<CollabRequirementRolesPage requirementId={REQ} />);
    expect(await screen.findByText("Checkout flow")).toBeInTheDocument();

    const stage = screen.getByRole("combobox", { name: "Stage" });
    const role = screen.getByRole("combobox", { name: "Role to resolve" });
    await user.type(stage, "kickoff");
    await user.type(role, "owner");
    await user.click(screen.getByRole("button", { name: "Resolve" }));
    expect(await screen.findByText("Exempt")).toBeInTheDocument();
    expect(
      screen.getByText(
        "This role is marked exempt by the server and does not participate in resolution. No exemption basis was recorded.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText(/Basis: exempt/)).toBeNull();

    await user.clear(stage);
    await user.type(stage, "noop");
    await user.clear(role);
    await user.type(role, "owner");
    await user.click(screen.getByRole("button", { name: "Resolve" }));
    expect(
      await screen.findByText(
        "This role is marked exempt by the server and does not participate in resolution. No exemption basis was recorded.",
      ),
    ).toBeInTheDocument();
  });

  it("surfaces ROLE_UNMAPPED and ROLE_FORBIDDEN blocked responses from errors", async () => {
    setup({
      users: [
        { id: USER_A, name: "Ada", email: "ada@example.test", allowed_roles: ["owner"] },
        { id: USER_B, name: "Bo", email: "bo@example.test" },
        { id: USER_C, name: "Cy", email: "cy@example.test" },
      ],
    });
    const user = userEvent.setup();
    renderPage(<CollabRequirementRolesPage requirementId={REQ} />);
    expect(await screen.findByText("Checkout flow")).toBeInTheDocument();

    const role = screen.getByRole("combobox", { name: "Role to resolve" });
    await user.type(screen.getByRole("combobox", { name: "Stage" }), "build");
    await user.type(role, "nobody");
    await user.click(screen.getByRole("button", { name: "Resolve" }));
    expect(await screen.findByText("Resolution blocked")).toBeInTheDocument();
    expect(screen.getByText("No organization is assigned to this role.")).toBeInTheDocument();

    await user.clear(role);
    await user.type(role, "reviewer");
    await user.click(screen.getByRole("button", { name: "Resolve" }));
    expect(await screen.findByText("Permission required")).toBeInTheDocument();
    expect(screen.getByText("You do not have permission to resolve this role.")).toBeInTheDocument();
  });

  it("handles blocked_reason payloads returned as data", async () => {
    setup({
      resolve_blocked_style: "data",
      users: [
        { id: USER_A, name: "Ada", email: "ada@example.test", allowed_roles: ["owner"] },
        { id: USER_B, name: "Bo", email: "bo@example.test" },
        { id: USER_C, name: "Cy", email: "cy@example.test" },
      ],
    });
    const user = userEvent.setup();
    renderPage(<CollabRequirementRolesPage requirementId={REQ} />);
    expect(await screen.findByText("Checkout flow")).toBeInTheDocument();

    const role = screen.getByRole("combobox", { name: "Role to resolve" });
    await user.type(screen.getByRole("combobox", { name: "Stage" }), "build");
    await user.type(role, "nobody");
    await user.click(screen.getByRole("button", { name: "Resolve" }));
    expect(await screen.findByText("Resolution blocked")).toBeInTheDocument();
    expect(screen.getByText("No organization is assigned to this role.")).toBeInTheDocument();

    await user.clear(role);
    await user.type(role, "reviewer");
    await user.click(screen.getByRole("button", { name: "Resolve" }));
    expect(await screen.findByText("Permission required")).toBeInTheDocument();
    expect(screen.getByText("You do not have permission to resolve this role.")).toBeInTheDocument();
  });

  it("shows REV_CONFLICT guidance and reloads the latest role nominations", async () => {
    const harness = setup();
    const user = userEvent.setup();
    renderPage(<CollabRequirementRolesPage requirementId={REQ} />);
    expect(await screen.findByText("Checkout flow")).toBeInTheDocument();
    const ownerPicker = screen.getByRole("combobox", { name: "owner" });
    await waitFor(() => expect(selectedNames(ownerPicker)).toEqual(["Cy"]));

    const bump = harness.server.handle({
      method: "PUT",
      path: `/api/collab/v1/requirements/${REQ}/nominations/owner`,
      headers: {
        "content-type": "application/json",
        "x-tenant-id": TENANT,
        "if-match": "1",
        "idempotency-key": "server-bump-1",
      },
      body: JSON.stringify({ users: [USER_C, USER_A] }),
    });
    expect(bump.status).toBe(200);

    // Edit the stale owner set so saving sends If-Match with the old revision.
    await pickPeople(user, ownerPicker, [/Ada/]);
    await user.click(screen.getByRole("button", { name: "Save roles" }));

    expect(
      await screen.findByText("This item was changed by someone else. Reload and try again."),
    ).toBeInTheDocument();
    expect(screen.getByText("Reload the requirement and try again.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Reload" }));

    await waitFor(() =>
      expect(
        screen.queryByText("This item was changed by someone else. Reload and try again."),
      ).toBeNull(),
    );
    await waitFor(() =>
      expect(selectedNames(ownerPicker).sort()).toEqual(["Ada", "Cy"]),
    );
    expect(screen.queryAllByText("Unsaved changes")).toHaveLength(0);
  }, 20000);
});
