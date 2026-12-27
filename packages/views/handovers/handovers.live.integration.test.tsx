// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiClient, setApiInstance } from "@multica/core/api";
import { createIdempotencyKey } from "@multica/core/collab";

interface LiveConfig {
  baseUrl: string;
  apiBase: string;
  tenantId: string;
  workspaceId: string;
  projectId: string;
  leadId: string;
  memberId: string;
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

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({
    id: state.workspaceId,
    slug: "acme",
    name: "Acme",
    tenant_id: state.tenantId,
  }),
  useWorkspacePaths: () => ({
    handovers: () => "/acme/handovers",
    handoverDetail: (id: string) => `/acme/handovers/${id}`,
    inbox: () => "/acme/inbox",
    issues: () => "/acme/issues",
    issueDetail: (id: string) => `/acme/issues/${id}`,
  }),
}));

vi.mock("@multica/core/tenant/store", () => ({
  useCurrentTenantId: () => state.tenantId,
}));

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

describeLive("live UI + API integration against running collaboration API", () => {
  const cfg: LiveConfig = live ?? {
    baseUrl: "",
    apiBase: "",
    tenantId: "",
    workspaceId: "",
    projectId: "",
    leadId: "",
    memberId: "",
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

  async function createApprovedRequirement(label: string): Promise<{ id: string; title: string }> {
    const title = uniqueTitle(label);
    const created = await raw("POST", "/requirements", "lead", {
      scope: scopeBody(),
      type,
      title,
      owner: cfg.leadId,
      priority: "p1",
      roles: [{ role: "owner", users: [cfg.leadId, cfg.memberId] }],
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

  beforeEach(async () => {
    state.actorId = cfg.leadId;
    state.tenantId = cfg.tenantId;
    state.workspaceId = cfg.workspaceId;
    NAMES[cfg.leadId] = "Lee Lead";
    NAMES[cfg.memberId] = "Mina Member";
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
    await user.type(within(dialog).getByLabelText("Comment (optional)"), "panel live");
    await user.click(within(dialog).getByRole("button", { name: "Create handover" }));

    const notice = await waitFor(() => {
      const el = document.querySelector('[data-slot="handover-in-flight-notice"]');
      expect(el).not.toBeNull();
      return el as HTMLElement;
    });
    const handoverId = notice.getAttribute("data-handover-id");
    expect(handoverId).toMatch(/^[0-9a-f-]{36}$/);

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
      />,
    );
    await screen.findByText("Handover required");
    await user.click(screen.getByRole("button", { name: "Start handover" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("checkbox", { name: /Mina Member/ }));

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
    expect(screen.getByRole("button", { name: "Change state" })).toBeDisabled();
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
});
