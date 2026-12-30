// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  configure,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiClient, setApiInstance } from "@multica/core/api";
import { createIdempotencyKey } from "@multica/core/collab/t10";

configure({ asyncUtilTimeout: 5000 });

interface LiveConfig {
  baseUrl: string;
  apiBase: string;
  tenantId: string;
  workspaceId: string;
  projectId: string;
  leadId: string;
  memberId: string;
  guestId: string;
  agentId: string;
  leadToken: string;
  memberToken: string;
  adminToken: string;
}

function readEnv(name: string): string {
  return (process.env[name] ?? "").trim();
}

function loadConfig(): LiveConfig | null {
  const baseUrl = readEnv("COLLAB_E2E_BASE_URL").replace(/\/+$/, "");
  const values = {
    tenantId: readEnv("COLLAB_E2E_TENANT_ID"),
    workspaceId: readEnv("COLLAB_E2E_WORKSPACE_ID"),
    projectId: readEnv("COLLAB_E2E_PROJECT_ID"),
    leadId: readEnv("COLLAB_E2E_LEAD_ID"),
    memberId: readEnv("COLLAB_E2E_MEMBER_ID"),
    guestId: readEnv("COLLAB_E2E_GUEST_ID"),
    agentId: readEnv("COLLAB_E2E_AGENT_ID"),
    leadToken: readEnv("COLLAB_E2E_LEAD_TOKEN"),
    memberToken: readEnv("COLLAB_E2E_MEMBER_TOKEN"),
    adminToken: readEnv("COLLAB_E2E_ADMIN_TOKEN"),
  };
  if (!baseUrl || Object.values(values).some((value) => !value)) return null;
  return { baseUrl, apiBase: `${baseUrl}/api/collab/v1`, ...values };
}

const live = loadConfig();

const state = vi.hoisted(() => ({
  actorId: "" as string,
  tenantId: "" as string,
  workspaceId: "" as string,
}));

const NAMES: Record<string, string> = {};

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } }) => unknown) =>
    selector({ user: { id: state.actorId } }),
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useCurrentWorkspace: () => ({
      id: state.workspaceId,
      slug: "acme",
      name: "Acme",
      tenant_id: state.tenantId,
    }),
    useWorkspaceSlug: () => "acme",
    useWorkspacePaths: () => ({
      handovers: () => "/acme/handovers",
      handoverDetail: (id: string) => `/acme/handovers/${id}`,
      inbox: () => "/acme/inbox",
      issues: () => "/acme/issues",
      issueDetail: (id: string) => `/acme/issues/${id}`,
      collab: () => "/acme/collab",
      collabNew: () => "/acme/collab/new",
      collabRequirement: (id: string) => `/acme/collab/requirements/${id}`,
    }),
  };
});

vi.mock("@multica/core/tenant/store", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@multica/core/tenant/store")>();
  return {
    ...actual,
    useCurrentTenantId: () => state.tenantId,
  };
});

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (_type: string, id: string) => NAMES[id] ?? `Unknown ${id}`,
  }),
}));

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

import { HandoverManagementPage } from "./handover-management-page";
import { HandoverDetailPage } from "./handover-detail-page";
import { SubjectHandoverPanel } from "./subject-handover-panel";
import { renderWithProviders } from "./testing/harness";
import { CollabRequirementDetailPage } from "../collab/t10/requirement-detail-page";
import type { NavigationAdapter } from "../navigation";

function asRecord(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {};
}

function templateFixture(receiverScope: Record<string, unknown>): Record<string, unknown> {
  return {
    fields: [],
    states: [
      {
        code: "draft",
        name: "Draft",
        initial: true,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: ["title", "owner", "priority", "goal", "scope"],
        visible_fields: ["title", "owner", "priority", "goal", "scope"],
      },
      {
        code: "reviewing",
        name: "Reviewing",
        initial: false,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: ["title", "scope"],
        visible_fields: ["title", "goal", "scope", "priority"],
      },
      {
        code: "approved",
        name: "Approved",
        initial: false,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: ["title"],
        visible_fields: ["title", "scope", "priority"],
      },
      {
        code: "baselined",
        name: "Baselined",
        initial: false,
        terminal: false,
        baseline_confirmed: true,
        editable_fields: ["title"],
        visible_fields: ["title"],
      },
      {
        code: "closed",
        name: "Closed",
        initial: false,
        terminal: true,
        baseline_confirmed: false,
        editable_fields: [],
        visible_fields: ["title"],
      },
    ],
    edges: [
      {
        from: "draft",
        to: "reviewing",
        label: "Start review",
        required_fields: ["owner", "goal"],
        defaults: { scope: "default scope" },
        editable_fields: ["title", "owner", "goal", "priority", "scope"],
        comment_required: false,
        handover_required: false,
      },
      {
        from: "draft",
        to: "baselined",
        label: "Attempt baseline",
        required_fields: [],
        defaults: {},
        editable_fields: ["title"],
        comment_required: false,
        handover_required: false,
      },
      {
        from: "reviewing",
        to: "approved",
        label: "Approve",
        required_fields: ["scope"],
        defaults: {},
        editable_fields: ["title", "scope"],
        comment_required: true,
        handover_required: false,
      },
      {
        from: "approved",
        to: "closed",
        label: "Close",
        required_fields: ["title"],
        defaults: {},
        editable_fields: ["title"],
        comment_required: true,
        handover_required: true,
        receiver_scope: receiverScope,
      },
      {
        from: "baselined",
        to: "closed",
        label: "Finish baseline",
        required_fields: [],
        defaults: {},
        editable_fields: ["title"],
        comment_required: false,
        handover_required: false,
      },
    ],
    gates: [],
    acceptances: [],
  };
}

const describeLive = live ? describe : describe.skip;

function multiTargetTemplateFixture(cfg: LiveConfig): Record<string, unknown> {
  const fixture = templateFixture({
    kinds: ["user"],
    roles: ["owner"],
    user_ids: [cfg.memberId, cfg.guestId],
  });
  const states = [...(fixture.states as Record<string, unknown>[])];
  states.push({
    code: "returned",
    name: "Returned",
    initial: false,
    terminal: false,
    baseline_confirmed: false,
    editable_fields: ["title"],
    visible_fields: ["title"],
  });
  const edges = [...(fixture.edges as Record<string, unknown>[])];
  edges.push({
    from: "approved",
    to: "returned",
    label: "Return for changes",
    required_fields: [],
    defaults: {},
    editable_fields: ["title"],
    comment_required: false,
    handover_required: true,
    receiver_scope: { kinds: ["user"], roles: ["reviewer"] },
  });
  edges.push({
    from: "returned",
    to: "closed",
    label: "Close returned",
    required_fields: [],
    defaults: {},
    editable_fields: ["title"],
    comment_required: false,
    handover_required: false,
  });
  return { ...fixture, states, edges };
}

describeLive("live UI + API integration against running collaboration API", () => {
  const cfg: LiveConfig = live ?? {
    baseUrl: "",
    apiBase: "",
    tenantId: "",
    workspaceId: "",
    projectId: "",
    leadId: "",
    memberId: "",
    guestId: "",
    agentId: "",
    leadToken: "",
    memberToken: "",
    adminToken: "",
  };
  let client: ApiClient;
  let sequence = 0;
  const runId = Date.now().toString(36);
  const type = `ui_${runId}`;

  function tokenFor(actor: "admin" | "lead" | "member"): string {
    if (actor === "admin") return cfg.adminToken;
    if (actor === "lead") return cfg.leadToken;
    return cfg.memberToken;
  }

  function setActor(actor: "admin" | "lead" | "member"): void {
    state.actorId = actor === "admin" ? "admin" : actor === "lead" ? cfg.leadId : cfg.memberId;
    client.setToken(tokenFor(actor));
    client.setTenantId(cfg.tenantId);
  }

  async function raw(
    method: string,
    path: string,
    actor: "admin" | "lead" | "member",
    body?: unknown,
    headers: Record<string, string> = {},
  ): Promise<{ status: number; body: unknown }> {
    const res = await fetch(`${cfg.apiBase}${path}`, {
      method,
      headers: {
        Authorization: `Bearer ${tokenFor(actor)}`,
        "X-Tenant-ID": cfg.tenantId,
        ...(body !== undefined ? { "Content-Type": "application/json" } : {}),
        ...headers,
      },
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    const text = await res.text();
    let parsed: unknown = text;
    try {
      parsed = text.length > 0 ? JSON.parse(text) : null;
    } catch {
      parsed = text;
    }
    return { status: res.status, body: parsed };
  }

  function scopeBody(): Record<string, unknown> {
    return {
      kind: "workspace",
      tenant_id: cfg.tenantId,
      workspace_id: cfg.workspaceId,
    };
  }

  function uniqueTitle(label: string): string {
    sequence += 1;
    return `UI ${label} ${runId}-${sequence}`;
  }

  async function createActiveTemplate(
    templateType: string,
    fixture: Record<string, unknown>,
  ): Promise<{ id: string; rev: number }> {
    const created = await raw(
      "POST",
      "/templates",
      "admin",
      {
        scope: scopeBody(),
        type: templateType,
        name: `T10b ${templateType}`,
        ...fixture,
      },
      { "Idempotency-Key": createIdempotencyKey() },
    );
    expect(created.status).toBe(201);
    const createdData = asRecord(asRecord(created.body).data);
    const activated = await raw(
      "POST",
      `/templates/${String(createdData.id)}/activate`,
      "admin",
      undefined,
      {
        "Idempotency-Key": createIdempotencyKey(),
        "If-Match": String(createdData.rev),
      },
    );
    expect(activated.status).toBe(200);
    const activatedData = asRecord(asRecord(activated.body).data);
    return {
      id: String(createdData.id),
      rev: Number(activatedData.rev),
    };
  }

  async function createApprovedRequirement(
    label: string,
    options: {
      type?: string;
      roles?: { role: string; users: string[] }[];
    } = {},
  ): Promise<{ id: string; title: string }> {
    const title = uniqueTitle(label);
    const created = await raw("POST", "/requirements", "lead", {
      scope: scopeBody(),
      type: options.type ?? type,
      title,
      owner: cfg.leadId,
      priority: "p1",
      roles: options.roles ?? [{ role: "owner", users: [cfg.leadId, cfg.memberId] }],
    }, { "Idempotency-Key": createIdempotencyKey() });
    expect(created.status).toBe(201);
    const createdData = asRecord(asRecord(created.body).data);
    const id = String(createdData.id);
    let rev = Number(createdData.rev);
    const reviewing = await raw(
      "POST",
      `/requirements/${id}/transition`,
      "lead",
      { to: "reviewing", values: { owner: cfg.leadId, goal: `${label} goal` } },
      { "Idempotency-Key": createIdempotencyKey(), "If-Match": String(rev) },
    );
    expect(reviewing.status).toBe(200);
    rev = Number(asRecord(asRecord(reviewing.body).data).rev);
    const approved = await raw(
      "POST",
      `/requirements/${id}/transition`,
      "lead",
      { to: "approved", comment: `${label} approved` },
      { "Idempotency-Key": createIdempotencyKey(), "If-Match": String(rev) },
    );
    expect(approved.status).toBe(200);
    return { id, title };
  }

  async function seedHandover(
    requirementId: string,
    receivers: { kind: string; id: string }[],
    comment: string,
  ): Promise<{ id: string; rev: number }> {
    const created = await raw("POST", "/handovers", "lead", {
      scope: scopeBody(),
      subject: { kind: "requirement", id: requirementId },
      to_state: "closed",
      receivers,
      comment,
    }, { "Idempotency-Key": createIdempotencyKey() });
    expect(created.status).toBe(201);
    const data = asRecord(asRecord(created.body).data);
    return { id: String(data.id), rev: Number(data.rev) };
  }

  async function requirementState(id: string): Promise<Record<string, unknown>> {
    const res = await raw("GET", `/requirements/${id}`, "lead");
    expect(res.status).toBe(200);
    return asRecord(asRecord(res.body).data);
  }

  async function handoverData(
    id: string,
    actor: "lead" | "member" | "admin" = "lead",
  ): Promise<Record<string, unknown>> {
    const res = await raw("GET", `/handovers/${id}`, actor);
    expect(res.status).toBe(200);
    return asRecord(asRecord(res.body).data);
  }

  function receiverKeys(receivers: unknown): string[] {
    if (!Array.isArray(receivers)) return [];
    return receivers.map((item) => {
      const row = asRecord(item);
      return `${String(row.kind)}:${String(row.id)}`;
    });
  }

  async function waitForDialogClosed(): Promise<void> {
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).toBeNull();
    });
  }

  beforeEach(async () => {
    state.actorId = cfg.leadId;
    state.tenantId = cfg.tenantId;
    state.workspaceId = cfg.workspaceId;
    NAMES[cfg.leadId] = "Lee Lead";
    NAMES[cfg.memberId] = "Mina Member";
    NAMES[cfg.guestId] = "Gina Guest";
    NAMES[cfg.agentId] = "Ivy Agent";
    client = new ApiClient(cfg.baseUrl);
    setApiInstance(client);
    setActor("lead");
    const health = await fetch(`${cfg.baseUrl}/__health`).catch(() => null);
    if (health?.ok) {
      const templates = await raw(
        "GET",
        `/templates?scope_kind=workspace&tenant_id=${cfg.tenantId}&workspace_id=${cfg.workspaceId}&view=effective&type=${type}`,
        "admin",
      );
      const items = asRecord(templates.body).items;
      if (!Array.isArray(items) || items.length === 0) {
        const created = await raw("POST", "/templates", "admin", {
          scope: scopeBody(),
          type,
          name: `T10b ${type}`,
          ...templateFixture({ kinds: ["user", "agent"], roles: ["owner"] }),
        }, { "Idempotency-Key": createIdempotencyKey() });
        expect(created.status).toBe(201);
        const createdData = asRecord(asRecord(created.body).data);
        const activated = await raw(
          "POST",
          `/templates/${String(createdData.id)}/activate`,
          "admin",
          undefined,
          {
            "Idempotency-Key": createIdempotencyKey(),
            "If-Match": String(createdData.rev),
          },
        );
        expect(activated.status).toBe(200);
      }
    }
  });

  afterEach(() => {
    state.actorId = cfg.leadId;
  });

  it("T-10-C01 UI: management list loads server views and accepts via real API", async () => {
    const user = userEvent.setup();
    const req = await createApprovedRequirement("management");
    const handover = await seedHandover(
      req.id,
      [{ kind: "user", id: cfg.memberId }],
      "management live handover",
    );

    setActor("lead");
    const leadView = renderWithProviders(<HandoverManagementPage />);
    await screen.findByRole("tab", { name: /Initiated by me/ });
    await user.click(screen.getByRole("tab", { name: /Initiated by me/ }));
    await waitFor(() => {
      const row = document.querySelector(
        `[data-slot="handover-row"][data-handover-id="${handover.id}"]`,
      );
      expect(row).not.toBeNull();
      expect(
        within(row as HTMLElement).getByRole("button", { name: "Revoke" }),
      ).toBeInTheDocument();
    });
    leadView.unmount();

    setActor("member");
    renderWithProviders(<HandoverManagementPage />);
    const pendingTab = await screen.findByRole("tab", { name: /Pending for me/ });
    expect(pendingTab).toBeInTheDocument();
    const row = await waitFor(() => {
      const el = document.querySelector(
        `[data-slot="handover-row"][data-handover-id="${handover.id}"]`,
      );
      expect(el).not.toBeNull();
      return el as HTMLElement;
    });
    expect(within(row).getByText("approved → closed")).toBeInTheDocument();

    await user.click(within(row).getByRole("button", { name: "Accept" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Accept handover")).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Confirm accept" }));

    await waitFor(async () => {
      const current = await requirementState(req.id);
      expect(current.state).toBe("closed");
      expect(current.handover_locked).toBe(false);
    });
    await waitFor(() => {
      expect(
        document.querySelector(
          `[data-slot="handover-row"][data-handover-id="${handover.id}"]`,
        ),
      ).toBeNull();
    });
  });

  it("T-10-C02/C03 UI: subject panel reads real config, creates handover and locks entries", async () => {
    const user = userEvent.setup();
    const req = await createApprovedRequirement("panel");

    setActor("lead");
    renderWithProviders(
      <SubjectHandoverPanel
        subject={{ kind: "requirement", id: req.id }}
        subjectType={type}
        currentState="approved"
        onChangeState={() => {}}
        onEditBaseline={() => {}}
        onDeleteReceivers={() => {}}
      />,
    );
    expect(await screen.findByText("Handover required")).toBeInTheDocument();
    expect(
      screen.getByText(
        "The template requires a handover before this business object can move to: closed.",
      ),
    ).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Change state" })).toBeEnabled();
    });
    expect(screen.getByRole("button", { name: "Edit baseline" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Delete receivers" })).toBeEnabled();

    await user.click(screen.getByRole("button", { name: "Start handover" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByLabelText("Target state")).toHaveValue("closed");
    const checkboxes = await waitFor(() => {
      const boxes = within(dialog).getAllByRole("checkbox");
      expect(boxes).toHaveLength(2);
      return boxes;
    });
    expect(checkboxes).toHaveLength(2);
    expect(within(dialog).getByRole("checkbox", { name: /Mina Member/ })).toBeInTheDocument();
    expect(within(dialog).getByRole("checkbox", { name: /Lee Lead/ })).toBeInTheDocument();
    expect(within(dialog).queryByRole("checkbox", { name: /Agent/ })).toBeNull();
    expect(within(dialog).queryByText("Agents")).toBeNull();

    await user.click(within(dialog).getByRole("checkbox", { name: /Mina Member/ }));
    expect(within(dialog).getByLabelText("Comment (required)")).toHaveAttribute(
      "aria-required",
      "true",
    );
    await user.type(within(dialog).getByLabelText("Comment (required)"), "panel live");
    await user.click(within(dialog).getByRole("button", { name: "Create handover" }));

    const notice = await waitFor(() => {
      const el = document.querySelector('[data-slot="handover-in-flight-notice"]');
      expect(el).not.toBeNull();
      return el as HTMLElement;
    });
    const handoverId = notice.getAttribute("data-handover-id");
    expect(handoverId).toMatch(/^[0-9a-f-]{36}$/);
    await waitForDialogClosed();

    for (const name of ["Change state", "Edit baseline", "Delete receivers"]) {
      const button = screen.getByRole("button", { name });
      expect(button).toBeDisabled();
      expect(button).toHaveAttribute("data-locked", "true");
    }
    expect(screen.getByText("Change state is locked while a handover is in flight.")).toBeInTheDocument();
    expect(screen.getByText("Baseline editing is locked while a handover is in flight.")).toBeInTheDocument();
    expect(screen.getByText("Deleting receivers is locked while a handover is in flight.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Start handover" })).toBeDisabled();
    expect(
      document.querySelector(
        `[data-slot="subject-handover-row"][data-handover-id="${handoverId}"]`,
      ),
    ).not.toBeNull();

    const locked = await requirementState(req.id);
    expect(locked.handover_locked).toBe(true);
    expect(locked.handover_id).toBe(handoverId);
  });

  it("T-10-C02 UI: HANDOVER_LOCKED race surfaces server error and refresh shows in-flight lock", async () => {
    const user = userEvent.setup();
    const req = await createApprovedRequirement("lock race");

    setActor("member");
    renderWithProviders(
      <SubjectHandoverPanel
        subject={{ kind: "requirement", id: req.id }}
        subjectType={type}
        currentState="approved"
        onChangeState={() => {}}
        onEditBaseline={() => {}}
        onDeleteReceivers={() => {}}
      />,
    );
    await screen.findByText("Handover required");
    const start = screen.getByRole("button", { name: "Start handover" });
    await waitFor(() => expect(start).toBeEnabled());
    await user.click(start);
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("checkbox", { name: /Mina Member/ }));
    await user.type(within(dialog).getByLabelText("Comment (required)"), "race live");

    // Another actor starts a handover before the panel submits.
    const external = await seedHandover(
      req.id,
      [{ kind: "user", id: cfg.memberId }],
      "external lock race",
    );

    await user.click(within(dialog).getByRole("button", { name: "Create handover" }));
    expect(
      await within(dialog).findByText(
        "A handover is already in progress, or this handover is already closed.",
      ),
    ).toBeInTheDocument();
    const refresh = within(dialog).getByRole("button", { name: "Refresh" });
    await user.click(refresh);
    const notice = await waitFor(() => {
      const el = document.querySelector('[data-slot="handover-in-flight-notice"]');
      expect(el).not.toBeNull();
      return el as HTMLElement;
    });
    expect(notice).toHaveAttribute("data-handover-id", external.id);
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Change state" })).toBeDisabled();
    });
  });

  it("T-10-C02 UI: detail page surfaces REV_CONFLICT from real server and refreshes", async () => {
    const user = userEvent.setup();
    const req = await createApprovedRequirement("detail conflict");
    const handover = await seedHandover(
      req.id,
      [{ kind: "user", id: cfg.memberId }],
      "detail live conflict",
    );

    setActor("member");
    renderWithProviders(<HandoverDetailPage handoverId={handover.id} />);
    expect(await screen.findByText("Handover in progress")).toBeInTheDocument();
    expect(screen.getAllByText("Mina Member").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Lee Lead").length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "Accept" })).toBeEnabled();

    // The initiator revokes while this page still holds rev 1.
    const revoked = await raw(
      "POST",
      `/handovers/${handover.id}/decide`,
      "lead",
      { action: "revoke", reason: "revoked out of band" },
      {
        "Idempotency-Key": createIdempotencyKey(),
        "If-Match": String(handover.rev),
      },
    );
    expect(revoked.status).toBe(200);

    await user.click(screen.getByRole("button", { name: "Accept" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Confirm accept" }));
    expect(
      await within(dialog).findByText("This handover was updated elsewhere"),
    ).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Refresh" }));
    expect(await screen.findByText("Handover revoked")).toBeInTheDocument();
    fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
  });

  it("T-10-C01 @10b-J: formal multi-target template derives role ∩ user_ids per edge, clears selection on switch and creates via UI", async () => {
    const user = userEvent.setup();
    const multiType = `ui_multi_${runId}`;
    await createActiveTemplate(multiType, multiTargetTemplateFixture(cfg));
    const req = await createApprovedRequirement("multi target ui", {
      type: multiType,
      roles: [
        { role: "owner", users: [cfg.leadId, cfg.memberId] },
        { role: "reviewer", users: [cfg.guestId] },
      ],
    });

    setActor("lead");
    renderWithProviders(
      <SubjectHandoverPanel
        subject={{ kind: "requirement", id: req.id }}
        subjectType={multiType}
        currentState="approved"
      />,
    );
    expect(await screen.findByText("Handover required")).toBeInTheDocument();
    expect(
      screen.getByText(
        "The template requires a handover before this business object can move to: closed, returned.",
      ),
    ).toBeInTheDocument();
    const start = screen.getByRole("button", { name: "Start handover" });
    await waitFor(() => expect(start).toBeEnabled());
    await user.click(start);
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByLabelText("Target state")).toHaveValue("closed");
    await waitFor(() => {
      expect(
        within(dialog).getByRole("checkbox", { name: /Mina Member/ }),
      ).toBeInTheDocument();
    });
    expect(within(dialog).getAllByRole("checkbox")).toHaveLength(1);
    expect(
      within(dialog).queryByRole("checkbox", { name: /Lee Lead/ }),
    ).toBeNull();
    expect(
      within(dialog).queryByRole("checkbox", { name: /Gina Guest/ }),
    ).toBeNull();
    expect(within(dialog).queryByText("Agents")).toBeNull();
    expect(within(dialog).queryByLabelText("Agent receiver ID")).toBeNull();

    await user.click(
      within(dialog).getByRole("checkbox", { name: /Mina Member/ }),
    );
    expect(
      within(dialog).getByRole("checkbox", { name: /Mina Member/ }),
    ).toBeChecked();
    fireEvent.change(within(dialog).getByLabelText("Target state"), {
      target: { value: "returned" },
    });
    await waitFor(() => {
      expect(
        within(dialog).getByRole("checkbox", { name: /Gina Guest/ }),
      ).toBeInTheDocument();
    });
    expect(within(dialog).getAllByRole("checkbox")).toHaveLength(1);
    expect(
      within(dialog).queryByRole("checkbox", { name: /Mina Member/ }),
    ).toBeNull();
    expect(
      within(dialog).getByRole("checkbox", { name: /Gina Guest/ }),
    ).not.toBeChecked();

    await user.click(
      within(dialog).getByRole("button", { name: "Create handover" }),
    );
    expect(
      await within(dialog).findByText("Choose at least one receiver."),
    ).toBeInTheDocument();
    expect((await requirementState(req.id)).handover_locked).toBe(false);

    await user.click(
      within(dialog).getByRole("checkbox", { name: /Gina Guest/ }),
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Create handover" }),
    );
    const notice = await waitFor(() => {
      const el = document.querySelector(
        '[data-slot="handover-in-flight-notice"]',
      );
      expect(el).not.toBeNull();
      return el as HTMLElement;
    });
    const handoverId = notice.getAttribute("data-handover-id");
    expect(handoverId).toMatch(/^[0-9a-f-]{36}$/);
    await waitForDialogClosed();

    const detail = await handoverData(String(handoverId));
    expect(detail.to_state).toBe("returned");
    expect(detail.created_by).toBe(cfg.leadId);
    expect(receiverKeys(detail.receivers)).toEqual([`user:${cfg.guestId}`]);
    const locked = await requirementState(req.id);
    expect(locked.state).toBe("approved");
    expect(locked.handover_locked).toBe(true);
    expect(locked.handover_id).toBe(handoverId);
  });

  it("T-10-C03 @10b-J: agent-only formal template accepts canonical agent UUID entry and creates via UI", async () => {
    const user = userEvent.setup();
    const agentOnlyType = `ui_agentonly_${runId}`;
    await createActiveTemplate(agentOnlyType, templateFixture({ kinds: ["agent"] }));
    const req = await createApprovedRequirement("agent only ui", {
      type: agentOnlyType,
    });

    setActor("lead");
    renderWithProviders(
      <SubjectHandoverPanel
        subject={{ kind: "requirement", id: req.id }}
        subjectType={agentOnlyType}
        currentState="approved"
      />,
    );
    expect(await screen.findByText("Handover required")).toBeInTheDocument();
    const start = screen.getByRole("button", { name: "Start handover" });
    await waitFor(() => expect(start).toBeEnabled());
    await user.click(start);
    const dialog = await screen.findByRole("dialog");
    const agentInput = within(dialog).getByLabelText("Agent receiver ID");
    expect(within(dialog).queryByLabelText("User receiver ID")).toBeNull();
    expect(within(dialog).queryByRole("checkbox")).toBeNull();
    expect(
      within(dialog).queryByText(
        "No receivers are available in the configured scope.",
      ),
    ).toBeNull();

    await user.type(agentInput, cfg.agentId.replace("4000", "400A"));
    await user.click(
      within(dialog).getByRole("button", { name: "Add receiver" }),
    );
    expect(
      await within(dialog).findByText("Enter a valid lowercase UUID."),
    ).toBeInTheDocument();
    await user.clear(agentInput);
    await user.type(agentInput, cfg.agentId);
    await user.click(
      within(dialog).getByRole("button", { name: "Add receiver" }),
    );
    expect(
      dialog.querySelector(
        `[data-receiver-kind="agent"][data-receiver-id="${cfg.agentId}"]`,
      ),
    ).not.toBeNull();
    await user.type(
      within(dialog).getByLabelText("Comment (required)"),
      "agent-only live",
    );

    await user.click(
      within(dialog).getByRole("button", { name: "Create handover" }),
    );
    const notice = await waitFor(() => {
      const el = document.querySelector(
        '[data-slot="handover-in-flight-notice"]',
      );
      expect(el).not.toBeNull();
      return el as HTMLElement;
    });
    const handoverId = notice.getAttribute("data-handover-id");
    expect(handoverId).toMatch(/^[0-9a-f-]{36}$/);
    await waitForDialogClosed();

    const detail = await handoverData(String(handoverId));
    expect(detail.to_state).toBe("closed");
    expect(detail.created_by).toBe(cfg.leadId);
    expect(receiverKeys(detail.receivers)).toEqual([`agent:${cfg.agentId}`]);
    const locked = await requirementState(req.id);
    expect(locked.handover_locked).toBe(true);
    expect(locked.handover_id).toBe(handoverId);
  });

  it("T-10-C03 @10b-J: user-only formal template with no fixed users creates via canonical user UUID entry", async () => {
    const user = userEvent.setup();
    const userOnlyType = `ui_useronly_${runId}`;
    await createActiveTemplate(userOnlyType, templateFixture({ kinds: ["user"] }));
    const req = await createApprovedRequirement("user only ui", {
      type: userOnlyType,
    });

    setActor("lead");
    renderWithProviders(
      <SubjectHandoverPanel
        subject={{ kind: "requirement", id: req.id }}
        subjectType={userOnlyType}
        currentState="approved"
      />,
    );
    expect(await screen.findByText("Handover required")).toBeInTheDocument();
    const start = screen.getByRole("button", { name: "Start handover" });
    await waitFor(() => expect(start).toBeEnabled());
    await user.click(start);
    const dialog = await screen.findByRole("dialog");
    const userInput = within(dialog).getByLabelText("User receiver ID");
    expect(within(dialog).queryByLabelText("Agent receiver ID")).toBeNull();
    await user.type(userInput, cfg.memberId);
    await user.click(
      within(dialog).getByRole("button", { name: "Add receiver" }),
    );
    expect(
      dialog.querySelector(
        `[data-receiver-kind="user"][data-receiver-id="${cfg.memberId}"]`,
      ),
    ).not.toBeNull();
    await user.type(
      within(dialog).getByLabelText("Comment (required)"),
      "user-only live",
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Create handover" }),
    );
    const notice = await waitFor(() => {
      const el = document.querySelector(
        '[data-slot="handover-in-flight-notice"]',
      );
      expect(el).not.toBeNull();
      return el as HTMLElement;
    });
    const handoverId = notice.getAttribute("data-handover-id");
    expect(handoverId).toMatch(/^[0-9a-f-]{36}$/);
    await waitForDialogClosed();
    const detail = await handoverData(String(handoverId));
    expect(detail.to_state).toBe("closed");
    expect(detail.created_by).toBe(cfg.leadId);
    expect(receiverKeys(detail.receivers)).toEqual([`user:${cfg.memberId}`]);
  });

  it("T-10-C03/F-01 @10b-J: requirement detail page mounts handover panel, requires comment, locks entries and opens handover", async () => {
    const user = userEvent.setup();
    const pageType = `ui_page_${runId}`;
    await createActiveTemplate(pageType, templateFixture({
      kinds: ["user"],
      roles: ["owner"],
      user_ids: [cfg.memberId],
    }));
    const req = await createApprovedRequirement("detail page ui", {
      type: pageType,
      roles: [{ role: "owner", users: [cfg.leadId, cfg.memberId] }],
    });

    setActor("lead");
    const pushed: string[] = [];
    const navigation: NavigationAdapter = {
      pathname: `/acme/collab/requirements/${req.id}`,
      searchParams: new URLSearchParams(),
      hash: "",
      push: (path) => {
        pushed.push(path);
      },
      replace: () => {},
      back: () => {},
      getShareableUrl: (path) => `https://app.test${path}`,
    };
    renderWithProviders(<CollabRequirementDetailPage requirementId={req.id} />, {
      navigation,
    });

    expect(await screen.findByText(req.title)).toBeVisible();
    expect(await screen.findByText("Handover required")).toBeInTheDocument();
    const initialPanel = document.querySelector(
      '[data-slot="subject-handover-panel"]',
    ) as HTMLElement;
    expect(within(initialPanel).queryByRole("button", { name: "Edit baseline" })).toBeNull();
    expect(within(initialPanel).queryByRole("button", { name: "Delete receivers" })).toBeNull();
    const start = screen.getByRole("button", { name: "Start handover" });
    await waitFor(() => expect(start).toBeEnabled());
    await user.click(start);

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByLabelText("Target state")).toHaveValue("closed");
    const commentLabel = within(dialog).getByLabelText("Comment (required)");
    expect(commentLabel).toHaveAttribute("aria-required", "true");
    await waitFor(() => {
      expect(
        within(dialog).getByRole("checkbox", { name: /Mina Member/ }),
      ).toBeInTheDocument();
    });
    expect(within(dialog).getAllByRole("checkbox")).toHaveLength(1);
    expect(
      within(dialog).queryByRole("checkbox", { name: /Lee Lead/ }),
    ).toBeNull();

    await user.click(
      within(dialog).getByRole("checkbox", { name: /Mina Member/ }),
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Create handover" }),
    );
    expect(
      await within(dialog).findByText("A comment is required for this handover."),
    ).toBeVisible();
    expect((await requirementState(req.id)).handover_locked).toBe(false);

    // The real server independently rejects a missing comment with field=comment.
    const rejected = await raw(
      "POST",
      "/handovers",
      "lead",
      {
        scope: scopeBody(),
        subject: { kind: "requirement", id: req.id },
        to_state: "closed",
        receivers: [{ kind: "user", id: cfg.memberId }],
      },
      { "Idempotency-Key": createIdempotencyKey() },
    );
    expect(rejected.status).toBe(400);
    const rejectedBody = asRecord(rejected.body);
    expect(rejectedBody.code).toBe("INVALID_FIELD");
    expect(rejectedBody.field).toBe("comment");
    expect((await requirementState(req.id)).handover_locked).toBe(false);

    await user.type(
      within(dialog).getByLabelText("Comment (required)"),
      "detail page live handover",
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Create handover" }),
    );
    const notice = await waitFor(() => {
      const el = document.querySelector('[data-slot="handover-in-flight-notice"]');
      expect(el).not.toBeNull();
      return el as HTMLElement;
    });
    const handoverId = notice.getAttribute("data-handover-id");
    expect(handoverId).toMatch(/^[0-9a-f-]{36}$/);
    await waitForDialogClosed();

    const panel = document.querySelector(
      '[data-slot="subject-handover-panel"]',
    ) as HTMLElement;
    expect(within(panel).getByRole("button", { name: "Start handover" })).toBeDisabled();
    const changeState = within(panel).getByRole("button", { name: "Change state" });
    expect(changeState).toBeDisabled();
    expect(changeState).toHaveAttribute("data-locked", "true");
    expect(within(panel).queryByRole("button", { name: "Edit baseline" })).toBeNull();
    expect(within(panel).queryByRole("button", { name: "Delete receivers" })).toBeNull();
    expect(
      within(panel).getByText("Change state is locked while a handover is in flight."),
    ).toBeInTheDocument();
    expect(
      within(panel).queryByText("Baseline editing is locked while a handover is in flight."),
    ).toBeNull();
    expect(
      within(panel).queryByText("Deleting receivers is locked while a handover is in flight."),
    ).toBeNull();
    expect(
      panel.querySelector('[data-slot="handover-no-permission-hint"]'),
    ).toBeNull();
    expect(
      panel.querySelector('[data-slot="handover-workflow-no-permission-hint"]'),
    ).toBeNull();
    // The server empties allowed_actions while locked; the page must show the
    // in-flight lock, not a read-only or missing-permission state.
    expect(screen.queryByText("Read only")).toBeNull();
    expect(screen.queryByText("View only")).toBeNull();
    expect(
      screen.queryByText(
        "You do not have write access to this requirement. You can still view its comments, reviews, attachments and change history.",
      ),
    ).toBeNull();

    const openLink = within(notice).getByRole("link", { name: "Open handover" });
    expect(openLink).toHaveAttribute("href", `/acme/handovers/${handoverId}`);
    await user.click(openLink);
    expect(pushed).toContain(`/acme/handovers/${handoverId}`);

    const locked = await requirementState(req.id);
    expect(locked.handover_locked).toBe(true);
    expect(locked.handover_id).toBe(handoverId);
    const detail = await handoverData(String(handoverId));
    expect(detail.to_state).toBe("closed");
    expect(detail.created_by).toBe(cfg.leadId);
    expect(receiverKeys(detail.receivers)).toEqual([`user:${cfg.memberId}`]);
    expect(detail.comment).toBe("detail page live handover");
  });

  it("T-10-C03/D-09: archived requirement with empty allowed actions shows view-only state without missing-permission hints", async () => {
    const pageType = `ui_arch_${runId}`;
    await createActiveTemplate(pageType, templateFixture({
      kinds: ["user"],
      roles: ["owner"],
      user_ids: [cfg.memberId],
    }));
    const req = await createApprovedRequirement("archived page ui", {
      type: pageType,
      roles: [{ role: "owner", users: [cfg.leadId, cfg.memberId] }],
    });
    const current = await requirementState(req.id);
    const archived = await raw("DELETE", `/requirements/${req.id}`, "admin", undefined, {
      "Idempotency-Key": createIdempotencyKey(),
      "If-Match": String(current.rev),
    });
    expect(archived.status).toBe(200);
    const archivedBody = asRecord(archived.body);
    expect(archivedBody.allowed_actions).toEqual([]);
    expect(asRecord(archivedBody.data).archived).toBe(true);

    setActor("lead");
    renderWithProviders(<CollabRequirementDetailPage requirementId={req.id} />);
    expect(await screen.findByText(req.title)).toBeVisible();
    expect(await screen.findByText("View only")).toBeVisible();
    expect(screen.getByText("Read only")).toBeVisible();
    expect(
      await screen.findByText("No handovers have been started for this business object."),
    ).toBeInTheDocument();
    const panel = document.querySelector(
      '[data-slot="subject-handover-panel"]',
    ) as HTMLElement;
    expect(within(panel).getByRole("button", { name: "Start handover" })).toBeDisabled();
    expect(within(panel).getByRole("button", { name: "Change state" })).toBeDisabled();
    expect(within(panel).queryByRole("button", { name: "Edit baseline" })).toBeNull();
    expect(within(panel).queryByRole("button", { name: "Delete receivers" })).toBeNull();
    expect(
      panel.querySelector('[data-slot="handover-no-permission-hint"]'),
    ).toBeNull();
    expect(
      panel.querySelector('[data-slot="handover-workflow-no-permission-hint"]'),
    ).toBeNull();
    expect(panel.querySelectorAll('[data-slot="handover-lock-hint"]')).toHaveLength(0);
  });
});
