// @vitest-environment node
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { writeFileSync } from "node:fs";
import { ApiClient, ApiError, errorCode, setApiInstance } from "../../api";
import {
  buildHandoverScopeObject,
  createHandover,
  createIdempotencyKey,
  decideHandover,
  getHandover,
  getHandoverConfig,
  getRequirementRoles,
  listHandovers,
  type HandoverScope,
} from "./api";
import {
  deriveReceiverRows,
  findInFlightHandoverForSubject,
  isInFlightStatus,
  mergeRoleUsersIntoConfig,
  receiverOptionsForTarget,
  validateHandoverDraft,
} from "./logic";
import type { Handover, ReceiverKind } from "./schema";

/**
 * Opt-in joint integration suite against a running collaboration API.
 *
 * Runs only when the COLLAB_E2E_* environment variables are configured. The
 * default unit/contract-simulation test runs never reach the network.
 */

interface LiveConfig {
  baseUrl: string;
  apiBase: string;
  tenantId: string;
  workspaceId: string;
  projectId: string;
  adminId: string;
  leadId: string;
  memberId: string;
  guestId: string;
  agentId: string;
  adminToken: string;
  leadToken: string;
  memberToken: string;
  guestToken: string;
  agentToken: string;
  reportPath: string | null;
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
    adminId: readEnv("COLLAB_E2E_ADMIN_ID"),
    leadId: readEnv("COLLAB_E2E_LEAD_ID"),
    memberId: readEnv("COLLAB_E2E_MEMBER_ID"),
    guestId: readEnv("COLLAB_E2E_GUEST_ID"),
    agentId: readEnv("COLLAB_E2E_AGENT_ID"),
    adminToken: readEnv("COLLAB_E2E_ADMIN_TOKEN"),
    leadToken: readEnv("COLLAB_E2E_LEAD_TOKEN"),
    memberToken: readEnv("COLLAB_E2E_MEMBER_TOKEN"),
    guestToken: readEnv("COLLAB_E2E_GUEST_TOKEN"),
    agentToken: readEnv("COLLAB_E2E_AGENT_TOKEN"),
  };
  if (!baseUrl || Object.values(values).some((value) => !value)) return null;
  return {
    baseUrl,
    apiBase: `${baseUrl}/api/collab/v1`,
    ...values,
    reportPath: readEnv("COLLAB_E2E_REPORT_PATH") || null,
  };
}

const live = loadConfig();
const describeLive = live ? describe : describe.skip;

type ActorKey = "admin" | "lead" | "member" | "guest" | "agent";

interface RawResponse {
  status: number;
  body: unknown;
  headers: Headers;
}

interface ReportStep {
  step: string;
  actor?: ActorKey;
  method?: string;
  path?: string;
  status?: number;
  code?: string;
  field?: string;
  traceId?: string;
  handoverId?: string;
  requirementId?: string;
  eventId?: string;
  note?: string;
  details?: Record<string, unknown>;
}

interface LiveReport {
  suite: "T-10-C01-C03@10b-J";
  startedAt: string;
  finishedAt?: string;
  health: unknown;
  templates: Record<string, { id: string; rev: number }>;
  steps: ReportStep[];
}

const report: LiveReport = {
  suite: "T-10-C01-C03@10b-J",
  startedAt: new Date().toISOString(),
  health: null,
  templates: {},
  steps: [],
};

function record(step: ReportStep): void {
  report.steps.push(step);
}

function asRecord(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {};
}

function readErrorMeta(err: ApiError): {
  status: number;
  code?: string;
  field?: string;
  traceId?: string;
} {
  const body = asRecord(err.body);
  return {
    status: err.status,
    code: typeof body.code === "string" ? body.code : undefined,
    field: typeof body.field === "string" ? body.field : undefined,
    traceId: typeof body.trace_id === "string" ? body.trace_id : undefined,
  };
}

function responseTrace(body: unknown, headers: Headers): string | undefined {
  const trace = asRecord(body).trace_id;
  if (typeof trace === "string") return trace;
  return headers.get("x-trace-id") ?? undefined;
}

function responseErrorCode(body: unknown): string | undefined {
  const code = asRecord(body).code;
  return typeof code === "string" ? code : undefined;
}

function responseField(body: unknown): string | undefined {
  const field = asRecord(body).field;
  return typeof field === "string" ? field : undefined;
}

describeLive("live joint integration T-10-C01..C03", () => {
  const cfg: LiveConfig = live ?? {
    baseUrl: "",
    apiBase: "",
    tenantId: "",
    workspaceId: "",
    projectId: "",
    adminId: "",
    leadId: "",
    memberId: "",
    guestId: "",
    agentId: "",
    adminToken: "",
    leadToken: "",
    memberToken: "",
    guestToken: "",
    agentToken: "",
    reportPath: null,
  };
  let client: ApiClient;
  let sequence = 0;
  const runId = Date.now().toString(36);

  function tokens(): Record<ActorKey, string> {
    return {
      admin: cfg.adminToken,
      lead: cfg.leadToken,
      member: cfg.memberToken,
      guest: cfg.guestToken,
      agent: cfg.agentToken,
    };
  }

  function actAs(actor: ActorKey): void {
    client.setToken(tokens()[actor]);
    client.setTenantId(cfg.tenantId);
  }

  const workspaceScope: HandoverScope = {
    tenantId: cfg.tenantId,
    workspaceId: cfg.workspaceId,
    kind: "workspace",
  };
  const projectScope: HandoverScope = {
    tenantId: cfg.tenantId,
    workspaceId: cfg.workspaceId,
    projectId: cfg.projectId,
    kind: "project",
  };

  function scopeBody(scope: HandoverScope = workspaceScope): Record<string, unknown> {
    return { ...buildHandoverScopeObject(scope) };
  }

  async function raw(
    method: string,
    path: string,
    actor: ActorKey,
    body?: unknown,
    headers: Record<string, string> = {},
  ): Promise<RawResponse> {
    const res = await fetch(`${cfg.apiBase}${path}`, {
      method,
      headers: {
        Authorization: `Bearer ${tokens()[actor]}`,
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
    return { status: res.status, body: parsed, headers: res.headers };
  }

  function uniq(label: string): string {
    sequence += 1;
    return `${label} ${runId}-${sequence}`;
  }

  function templateFixture(
    receiverScope: Record<string, unknown>,
  ): Record<string, unknown> {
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

  async function createActiveTemplate(
    type: string,
    receiverScope: Record<string, unknown>,
  ): Promise<{ id: string; rev: number }> {
    return createActiveTemplateWithFixture(type, templateFixture(receiverScope));
  }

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

  async function createActiveTemplateWithFixture(
    type: string,
    fixture: Record<string, unknown>,
  ): Promise<{ id: string; rev: number }> {
    const created = await raw("POST", "/templates", "admin", {
      scope: scopeBody(),
      type,
      name: `T10b ${type}`,
      ...fixture,
    }, { "Idempotency-Key": createIdempotencyKey() });
    expect(created.status).toBe(201);
    const createdData = asRecord(asRecord(created.body).data);
    const id = String(createdData.id);
    const rev = Number(createdData.rev);
    record({
      step: "template.create",
      actor: "admin",
      method: "POST",
      path: "/templates",
      status: created.status,
      traceId: responseTrace(created.body, created.headers),
      details: { templateId: id, type },
    });
    const activated = await raw(
      "POST",
      `/templates/${id}/activate`,
      "admin",
      undefined,
      {
        "Idempotency-Key": createIdempotencyKey(),
        "If-Match": String(rev),
      },
    );
    expect(activated.status).toBe(200);
    const activatedData = asRecord(asRecord(activated.body).data);
    const activatedRev = Number(activatedData.rev);
    record({
      step: "template.activate",
      actor: "admin",
      method: "POST",
      path: `/templates/${id}/activate`,
      status: activated.status,
      traceId: responseTrace(activated.body, activated.headers),
      details: { templateId: id, type, rev: activatedRev },
    });
    report.templates[type] = { id, rev: activatedRev };
    return { id, rev: activatedRev };
  }

  async function createApprovedRequirement(
    type: string,
    label: string,
    scope: HandoverScope = workspaceScope,
    roles: { role: string; users: string[] }[] = [
      { role: "owner", users: [cfg.leadId, cfg.memberId] },
    ],
  ): Promise<{ id: string; rev: number }> {
    const title = uniq(label);
    const created = await raw("POST", "/requirements", "lead", {
      scope: scopeBody(scope),
      type,
      title,
      owner: cfg.leadId,
      priority: "p1",
      roles,
    }, { "Idempotency-Key": createIdempotencyKey() });
    expect(created.status).toBe(201);
    const createdData = asRecord(asRecord(created.body).data);
    const id = String(createdData.id);
    let rev = Number(createdData.rev);
    record({
      step: "requirement.create",
      actor: "lead",
      method: "POST",
      path: "/requirements",
      status: created.status,
      requirementId: id,
      traceId: responseTrace(created.body, created.headers),
      details: { type, title },
    });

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
    const approvedData = asRecord(asRecord(approved.body).data);
    rev = Number(approvedData.rev);
    expect(approvedData.state).toBe("approved");
    record({
      step: "requirement.approve",
      actor: "lead",
      method: "POST",
      path: `/requirements/${id}/transition`,
      status: approved.status,
      requirementId: id,
      traceId: responseTrace(approved.body, approved.headers),
      details: { state: approvedData.state, rev },
    });
    return { id, rev };
  }

  async function getRequirement(id: string, actor: ActorKey = "lead"): Promise<Record<string, unknown>> {
    const res = await raw("GET", `/requirements/${id}`, actor);
    expect(res.status).toBe(200);
    return asRecord(asRecord(res.body).data);
  }

  async function expectApiFailure(
    run: () => Promise<unknown>,
    expectedStatus: number,
    expectedCode: string,
    step: string,
    expectedField?: string,
  ): Promise<ApiError> {
    let caught: unknown;
    try {
      await run();
    } catch (err) {
      caught = err;
    }
    expect(caught).toBeInstanceOf(ApiError);
    const apiErr = caught as ApiError;
    const meta = readErrorMeta(apiErr);
    record({
      step,
      status: meta.status,
      code: meta.code,
      field: meta.field,
      traceId: meta.traceId,
    });
    expect(meta.status).toBe(expectedStatus);
    expect(meta.code).toBe(expectedCode);
    expect(errorCode(apiErr)).toBe(expectedCode);
    if (expectedField !== undefined) expect(meta.field).toBe(expectedField);
    return apiErr;
  }

  function receiverKeys(receivers: unknown): string[] {
    if (!Array.isArray(receivers)) return [];
    return receivers.map((item) => {
      const row = asRecord(item);
      return `${String(row.kind)}:${String(row.id)}`;
    });
  }

  beforeAll(async () => {
    client = new ApiClient(cfg.baseUrl);
    setApiInstance(client);
    const health = await fetch(`${cfg.baseUrl}/__health`).catch(() => null);
    if (health?.ok) {
      report.health = await health.json();
    } else {
      report.health = { base_url: cfg.baseUrl, health_endpoint: "unavailable" };
    }
    await createActiveTemplate(`wf_${runId}`, {
      kinds: ["user", "agent"],
      roles: ["owner"],
    });
    await createActiveTemplate(`scoped_${runId}`, {
      kinds: ["user"],
      user_ids: [cfg.memberId],
    });
    await createActiveTemplate(`agentok_${runId}`, {
      kinds: ["user", "agent"],
    });
    await createActiveTemplateWithFixture(
      `edges_${runId}`,
      multiTargetTemplateFixture(cfg),
    );
    await createActiveTemplate(`agentonly_${runId}`, {
      kinds: ["agent"],
    });
  });

  afterAll(() => {
    report.finishedAt = new Date().toISOString();
    if (cfg.reportPath) {
      writeFileSync(cfg.reportPath, `${JSON.stringify(report, null, 2)}\n`);
    }
  });

  it("T-10-C01@10b-J: create -> reject -> re-create -> all accept -> state transition", async () => {
    const type = `wf_${runId}`;
    const req = await createApprovedRequirement(type, "C01 lifecycle");
    const scope = workspaceScope;

    actAs("member");
    const config = await getHandoverConfig(scope, "requirement", {
      templateType: type,
      currentState: "approved",
    });
    record({
      step: "config.read",
      actor: "member",
      method: "GET",
      path: "/templates?view=effective",
      details: { ...config },
    });
    expect(config.configured).toBe(true);
    expect(config.requires_handover).toBe(true);
    expect(config.to_states).toEqual(["closed"]);
    expect(config.allowed_kinds).toEqual(["user", "agent"]);
    expect(config.roles).toEqual(["owner"]);

    actAs("lead");
    const requirementRoles = await getRequirementRoles(req.id);
    const resolvedConfig = mergeRoleUsersIntoConfig(config, requirementRoles);
    const draftErrors = validateHandoverDraft(
      {
        to_state: "closed",
        receivers: [
          { kind: "user", id: cfg.leadId },
          { kind: "user", id: cfg.memberId },
        ],
        comment: "handover 1",
      },
      resolvedConfig,
    );
    expect(draftErrors).toEqual({});

    const firstKey = createIdempotencyKey();
    const first = await createHandover({
      scope,
      subject: { kind: "requirement", id: req.id },
      to_state: "closed",
      receivers: [
        { kind: "user", id: cfg.leadId },
        { kind: "user", id: cfg.memberId },
      ],
      comment: "handover 1",
      idempotencyKey: firstKey,
    });
    expect(first.handover.status).toBe("pending");
    expect(first.handover.source_state).toBe("approved");
    expect(first.handover.to_state).toBe("closed");
    expect(first.handover.rev).toBe(1);
    expect(receiverKeys(first.handover.remaining_receivers)).toEqual([
      `user:${cfg.leadId}`,
      `user:${cfg.memberId}`,
    ]);
    expect(first.allowed_actions).toEqual(
      expect.arrayContaining(["remind", "revoke", "accept", "reject"]),
    );
    const rows = deriveReceiverRows(first.handover);
    expect(rows).toHaveLength(2);
    expect(rows.every((row) => row.status === "pending")).toBe(true);
    record({
      step: "handover.create",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      handoverId: first.handover.id,
      requirementId: req.id,
      traceId: first.trace_id,
      details: {
        status: first.handover.status,
        rev: first.handover.rev,
        idempotencyKey: firstKey,
        allowedActions: first.allowed_actions,
      },
    });

    const replay = await raw("POST", "/handovers", "lead", {
      scope: scopeBody(),
      subject: { kind: "requirement", id: req.id },
      to_state: "closed",
      receivers: [
        { kind: "user", id: cfg.leadId },
        { kind: "user", id: cfg.memberId },
      ],
      comment: "handover 1",
    }, { "Idempotency-Key": firstKey });
    expect(replay.status).toBe(201);
    expect(replay.headers.get("idempotent-replayed")).toBe("true");
    expect(String(asRecord(asRecord(replay.body).data).id)).toBe(first.handover.id);
    record({
      step: "handover.create.replay",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      status: replay.status,
      handoverId: first.handover.id,
      traceId: responseTrace(replay.body, replay.headers),
      note: `Idempotent-Replayed: ${replay.headers.get("idempotent-replayed")}`,
    });

    const lockedReq = await getRequirement(req.id);
    expect(lockedReq.handover_locked).toBe(true);
    expect(lockedReq.handover_id).toBe(first.handover.id);
    expect(lockedReq.state).toBe("approved");

    actAs("member");
    const pending = await listHandovers(scope, {
      view: "pending",
      subjectKind: "requirement",
      subjectId: req.id,
    });
    expect(pending.items.map((item) => item.id)).toContain(first.handover.id);
    expect(
      pending.items.filter((item) => isInFlightStatus(item.status)),
    ).toHaveLength(1);
    record({
      step: "handover.list.pending",
      actor: "member",
      method: "GET",
      path: "/handovers?view=pending&subject_kind=requirement",
      status: 200,
      handoverId: first.handover.id,
      requirementId: req.id,
      traceId: pending.trace_id,
      details: { count: pending.items.length },
    });

    actAs("lead");
    const initiated = await listHandovers(scope, { view: "initiated" });
    expect(initiated.items.map((item) => item.id)).toContain(first.handover.id);
    const bySubject = await listHandovers(scope, {
      subjectKind: "requirement",
      subjectId: req.id,
      active: true,
    });
    const inFlight = findInFlightHandoverForSubject(bySubject.items, {
      kind: "requirement",
      id: req.id,
    });
    expect(inFlight?.id).toBe(first.handover.id);
    record({
      step: "handover.list.initiated+active",
      actor: "lead",
      method: "GET",
      path: "/handovers?view=initiated",
      status: 200,
      handoverId: first.handover.id,
      traceId: initiated.trace_id,
      details: {
        initiatedCount: initiated.items.length,
        activeForSubject: bySubject.items.length,
      },
    });

    actAs("member");
    const partial = await decideHandover({
      id: first.handover.id,
      rev: first.handover.rev,
      action: "accept",
      idempotencyKey: createIdempotencyKey(),
    });
    expect(partial.decision.status).toBe("partially_accepted");
    expect(receiverKeys(partial.decision.remaining_receivers)).toEqual([
      `user:${cfg.leadId}`,
    ]);
    expect(partial.decision.event_id).toMatch(/^[0-9a-f-]{36}$/);
    record({
      step: "handover.decide.partial_accept",
      actor: "member",
      method: "POST",
      path: `/handovers/${first.handover.id}/decide`,
      handoverId: first.handover.id,
      eventId: partial.decision.event_id,
      traceId: partial.trace_id,
      details: {
        status: partial.decision.status,
        rev: partial.decision.rev,
        remaining: partial.decision.remaining_receivers,
      },
    });

    const stillLocked = await getRequirement(req.id);
    expect(stillLocked.state).toBe("approved");
    expect(stillLocked.handover_locked).toBe(true);

    actAs("lead");
    await expectApiFailure(
      () =>
        decideHandover({
          id: first.handover.id,
          rev: partial.decision.rev ?? first.handover.rev + 1,
          action: "reject",
          reason: "",
          idempotencyKey: createIdempotencyKey(),
        }),
      400,
      "INVALID_FIELD",
      "handover.decide.reject_without_reason",
      "reason",
    );
    const rejected = await decideHandover({
      id: first.handover.id,
      rev: partial.decision.rev ?? first.handover.rev + 1,
      action: "reject",
      reason: "needs rework",
      idempotencyKey: createIdempotencyKey(),
    });
    expect(rejected.decision.status).toBe("rejected");
    expect(rejected.decision.close_reason).toBe("needs rework");
    expect(rejected.decision.remaining_receivers).toEqual([]);
    const decisionRows = deriveReceiverRows(
      {
        ...first.handover,
        status: "rejected",
        remaining_receivers: rejected.decision.remaining_receivers,
        receivers: rejected.decision.receivers,
      } as Handover,
    );
    expect(decisionRows.find((row) => row.receiver.id === cfg.memberId)?.status).toBe(
      "accepted",
    );
    expect(decisionRows.find((row) => row.receiver.id === cfg.leadId)?.status).toBe(
      "rejected",
    );
    record({
      step: "handover.decide.reject",
      actor: "lead",
      method: "POST",
      path: `/handovers/${first.handover.id}/decide`,
      handoverId: first.handover.id,
      eventId: rejected.decision.event_id,
      traceId: rejected.trace_id,
      details: {
        status: rejected.decision.status,
        closeReason: rejected.decision.close_reason,
        receivers: rejected.decision.receivers,
        rev: rejected.decision.rev,
      },
    });

    const afterReject = await getRequirement(req.id);
    expect(afterReject.state).toBe("approved");
    expect(afterReject.handover_locked).toBe(false);

    // Re-initiate after rejection, then all receivers accept.
    actAs("lead");
    const second = await createHandover({
      scope,
      subject: { kind: "requirement", id: req.id },
      to_state: "closed",
      receivers: [
        { kind: "user", id: cfg.leadId },
        { kind: "user", id: cfg.memberId },
      ],
      comment: "handover 2",
      idempotencyKey: createIdempotencyKey(),
    });
    expect(second.handover.status).toBe("pending");
    record({
      step: "handover.recreate_after_reject",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      handoverId: second.handover.id,
      requirementId: req.id,
      traceId: second.trace_id,
      details: { status: second.handover.status, rev: second.handover.rev },
    });

    actAs("member");
    const acceptMember = await decideHandover({
      id: second.handover.id,
      rev: second.handover.rev,
      action: "accept",
      idempotencyKey: createIdempotencyKey(),
    });
    expect(acceptMember.decision.status).toBe("partially_accepted");
    record({
      step: "handover.decide.accept_member",
      actor: "member",
      method: "POST",
      path: `/handovers/${second.handover.id}/decide`,
      handoverId: second.handover.id,
      eventId: acceptMember.decision.event_id,
      traceId: acceptMember.trace_id,
      details: {
        status: acceptMember.decision.status,
        rev: acceptMember.decision.rev,
        remaining: acceptMember.decision.remaining_receivers,
      },
    });

    actAs("lead");
    const acceptLead = await decideHandover({
      id: second.handover.id,
      rev: acceptMember.decision.rev ?? second.handover.rev + 1,
      action: "accept",
      idempotencyKey: createIdempotencyKey(),
    });
    expect(acceptLead.decision.status).toBe("accepted");
    expect(acceptLead.decision.remaining_receivers).toEqual([]);
    expect(acceptLead.allowed_actions).toEqual([]);
    record({
      step: "handover.decide.accept_lead",
      actor: "lead",
      method: "POST",
      path: `/handovers/${second.handover.id}/decide`,
      handoverId: second.handover.id,
      eventId: acceptLead.decision.event_id,
      traceId: acceptLead.trace_id,
      details: {
        status: acceptLead.decision.status,
        rev: acceptLead.decision.rev,
        allowedActions: acceptLead.allowed_actions,
      },
    });

    const finalReq = await getRequirement(req.id);
    expect(finalReq.state).toBe("closed");
    expect(finalReq.handover_locked).toBe(false);
    expect(finalReq.archived).toBe(false);

    actAs("lead");
    const detail = await getHandover(second.handover.id);
    expect(detail.handover.status).toBe("accepted");
    expect(detail.handover.close_reason ?? "").toBe("");
    expect(detail.handover.remind_count).toBe(0);
    expect(detail.allowed_actions).toEqual([]);
    record({
      step: "handover.detail.final",
      actor: "lead",
      method: "GET",
      path: `/handovers/${second.handover.id}`,
      handoverId: second.handover.id,
      traceId: detail.trace_id,
      details: {
        status: detail.handover.status,
        acceptedAt: detail.handover.accepted_at,
        closedAt: detail.handover.closed_at,
        receivers: detail.handover.receivers,
      },
    });
  });

  it("T-10-C02@10b-J: in-flight lock rejects state change, baseline/value edit, archive and receiver change", async () => {
    const type = `wf_${runId}`;
    const req = await createApprovedRequirement(type, "C02 lock");
    const scope = workspaceScope;

    actAs("lead");
    const handover = await createHandover({
      scope,
      subject: { kind: "requirement", id: req.id },
      to_state: "closed",
      receivers: [{ kind: "user", id: cfg.memberId }],
      comment: "lock me",
      idempotencyKey: createIdempotencyKey(),
    });
    expect(handover.handover.status).toBe("pending");
    record({
      step: "lock.handover.create",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      handoverId: handover.handover.id,
      requirementId: req.id,
      traceId: handover.trace_id,
    });

    const before = await getRequirement(req.id);
    expect(before.handover_locked).toBe(true);
    expect(before.state).toBe("approved");
    expect(before.rev).toBeGreaterThan(req.rev);

    const patchTitle = await raw(
      "PATCH",
      `/requirements/${req.id}`,
      "lead",
      { title: `${String(before.title)} edited` },
      {
        "Idempotency-Key": createIdempotencyKey(),
        "If-Match": String(before.rev),
      },
    );
    expect(patchTitle.status).toBe(409);
    expect(responseErrorCode(patchTitle.body)).toBe("HANDOVER_LOCKED");
    record({
      step: "lock.patch_title_rejected",
      actor: "lead",
      method: "PATCH",
      path: `/requirements/${req.id}`,
      status: patchTitle.status,
      code: responseErrorCode(patchTitle.body),
      traceId: responseTrace(patchTitle.body, patchTitle.headers),
      requirementId: req.id,
    });

    const patchValues = await raw(
      "PATCH",
      `/requirements/${req.id}`,
      "lead",
      { values: { scope: "edited baseline scope" } },
      {
        "Idempotency-Key": createIdempotencyKey(),
        "If-Match": String(before.rev),
      },
    );
    expect(patchValues.status).toBe(409);
    expect(responseErrorCode(patchValues.body)).toBe("HANDOVER_LOCKED");
    record({
      step: "lock.patch_baseline_value_rejected",
      actor: "lead",
      method: "PATCH",
      path: `/requirements/${req.id}`,
      status: patchValues.status,
      code: responseErrorCode(patchValues.body),
      traceId: responseTrace(patchValues.body, patchValues.headers),
      requirementId: req.id,
    });

    const transition = await raw(
      "POST",
      `/requirements/${req.id}/transition`,
      "lead",
      { to: "closed", comment: "should not pass", receivers: [{ kind: "user", id: cfg.memberId }] },
      {
        "Idempotency-Key": createIdempotencyKey(),
        "If-Match": String(before.rev),
      },
    );
    expect(transition.status).toBe(409);
    expect(responseErrorCode(transition.body)).toBe("HANDOVER_LOCKED");
    record({
      step: "lock.transition_rejected",
      actor: "lead",
      method: "POST",
      path: `/requirements/${req.id}/transition`,
      status: transition.status,
      code: responseErrorCode(transition.body),
      traceId: responseTrace(transition.body, transition.headers),
      requirementId: req.id,
    });

    const archive = await raw(
      "DELETE",
      `/requirements/${req.id}`,
      "admin",
      undefined,
      { "Idempotency-Key": createIdempotencyKey(), "If-Match": String(before.rev) },
    );
    expect(archive.status).toBe(409);
    expect(responseErrorCode(archive.body)).toBe("HANDOVER_LOCKED");
    record({
      step: "lock.archive_rejected",
      actor: "admin",
      method: "DELETE",
      path: `/requirements/${req.id}`,
      status: archive.status,
      code: responseErrorCode(archive.body),
      traceId: responseTrace(archive.body, archive.headers),
      requirementId: req.id,
    });

    const newWithChangedReceivers = await raw(
      "POST",
      "/handovers",
      "lead",
      {
        scope: scopeBody(),
        subject: { kind: "requirement", id: req.id },
        to_state: "closed",
        receivers: [{ kind: "user", id: cfg.guestId }],
        comment: "receiver change attempt",
      },
      { "Idempotency-Key": createIdempotencyKey() },
    );
    expect(newWithChangedReceivers.status).toBe(409);
    expect(responseErrorCode(newWithChangedReceivers.body)).toBe("HANDOVER_LOCKED");
    record({
      step: "lock.receiver_change_rejected",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      status: newWithChangedReceivers.status,
      code: responseErrorCode(newWithChangedReceivers.body),
      traceId: responseTrace(newWithChangedReceivers.body, newWithChangedReceivers.headers),
      requirementId: req.id,
      note: "no in-place receiver-edit endpoint exists in T-10a; new handover for same subject is rejected",
    });

    const patchHandover = await raw(
      "PATCH",
      `/handovers/${handover.handover.id}`,
      "lead",
      { receivers: [{ kind: "user", id: cfg.guestId }] },
      {
        "Idempotency-Key": createIdempotencyKey(),
        "If-Match": String(handover.handover.rev),
      },
    );
    expect([404, 405]).toContain(patchHandover.status);
    record({
      step: "lock.in_place_receiver_edit_unsupported",
      actor: "lead",
      method: "PATCH",
      path: `/handovers/${handover.handover.id}`,
      status: patchHandover.status,
      traceId: responseTrace(patchHandover.body, patchHandover.headers),
      handoverId: handover.handover.id,
      note: "T-10a exposes no handover PATCH / receiver edit route; receivers are frozen at creation",
    });

    const after = await getRequirement(req.id);
    expect(after.rev).toBe(before.rev);
    expect(after.state).toBe("approved");
    expect(after.title).toBe(before.title);
    expect(after.values).toEqual(before.values);
    expect(after.handover_locked).toBe(true);
    expect(after.handover_id).toBe(handover.handover.id);
    record({
      step: "lock.requirement_unchanged",
      actor: "lead",
      details: {
        revBefore: before.rev,
        revAfter: after.rev,
        state: after.state,
        handoverLocked: after.handover_locked,
      },
    });

    // Stale If-Match is rejected and leaves the lock intact; fresh rev succeeds.
    const first = await raw(
      "POST",
      `/handovers/${handover.handover.id}/decide`,
      "member",
      { action: "accept" },
      {
        "Idempotency-Key": createIdempotencyKey(),
        "If-Match": String(handover.handover.rev),
      },
    );
    expect(first.status).toBe(200);
    const stale = await raw(
      "POST",
      `/handovers/${handover.handover.id}/decide`,
      "member",
      { action: "accept" },
      {
        "Idempotency-Key": createIdempotencyKey(),
        "If-Match": String(handover.handover.rev),
      },
    );
    expect(stale.status).toBe(409);
    expect(responseErrorCode(stale.body)).toBe("REV_CONFLICT");
    record({
      step: "lock.stale_if_match_rev_conflict",
      actor: "member",
      method: "POST",
      path: `/handovers/${handover.handover.id}/decide`,
      status: stale.status,
      code: responseErrorCode(stale.body),
      traceId: responseTrace(stale.body, stale.headers),
      handoverId: handover.handover.id,
    });

    const detailAfter = await getHandover(handover.handover.id);
    expect(detailAfter.handover.status).toBe("accepted");
    const finalReq = await getRequirement(req.id);
    expect(finalReq.state).toBe("closed");
    expect(finalReq.handover_locked).toBe(false);
  });

  it("T-10-C03@10b-J: template config, receiver scope validation and out-of-scope rejection", async () => {
    const rolesType = `wf_${runId}`;
    const userScopeType = `scoped_${runId}`;
    const agentType = `agentok_${runId}`;

    actAs("member");
    const rolesConfig = await getHandoverConfig(workspaceScope, "requirement", {
      templateType: rolesType,
      currentState: "approved",
    });
    const scopedConfig = await getHandoverConfig(workspaceScope, "requirement", {
      templateType: userScopeType,
      currentState: "approved",
    });
    const agentConfig = await getHandoverConfig(workspaceScope, "requirement", {
      templateType: agentType,
      currentState: "approved",
    });
    expect(rolesConfig.roles).toEqual(["owner"]);
    expect(rolesConfig.allowed_kinds).toEqual(["user", "agent"]);
    expect(scopedConfig.allowed_kinds).toEqual(["user"]);
    expect(scopedConfig.users.map((user) => user.id)).toEqual([cfg.memberId]);
    expect(scopedConfig.roles).toEqual([]);
    expect(agentConfig.allowed_kinds).toEqual(["user", "agent"]);
    expect(agentConfig.roles).toEqual([]);
    expect(agentConfig.users).toEqual([]);
    record({
      step: "scope.template_configs",
      actor: "member",
      method: "GET",
      path: "/templates?view=effective",
      details: {
        rolesTemplate: rolesConfig,
        userScopedTemplate: scopedConfig,
        agentTemplate: agentConfig,
      },
    });

    // (a) Role-scoped template: owner users pass, guest and agent fail.
    const reqA = await createApprovedRequirement(rolesType, "C03 roles");
    const guestForbidden = await raw(
      "POST",
      "/handovers",
      "guest",
      {
        scope: scopeBody(),
        subject: { kind: "requirement", id: reqA.id },
        to_state: "closed",
        receivers: [{ kind: "user", id: cfg.guestId }],
      },
      { "Idempotency-Key": createIdempotencyKey() },
    );
    expect(guestForbidden.status).toBe(403);
    expect(responseErrorCode(guestForbidden.body)).toBe("DENIED");
    record({
      step: "scope.guest_actor_cannot_create_handover",
      actor: "guest",
      method: "POST",
      path: "/handovers",
      status: guestForbidden.status,
      code: responseErrorCode(guestForbidden.body),
      traceId: responseTrace(guestForbidden.body, guestForbidden.headers),
      requirementId: reqA.id,
    });

    const guestViaHandover = await raw(
      "POST",
      "/handovers",
      "lead",
      {
        scope: scopeBody(),
        subject: { kind: "requirement", id: reqA.id },
        to_state: "closed",
        receivers: [{ kind: "user", id: cfg.guestId }],
        comment: "out-of-scope receiver attempt",
      },
      { "Idempotency-Key": createIdempotencyKey() },
    );
    expect(guestViaHandover.status).toBe(400);
    expect(responseErrorCode(guestViaHandover.body)).toBe("INVALID_FIELD");
    expect(responseField(guestViaHandover.body)).toBe("receivers");
    record({
      step: "scope.guest_receiver_rejected_via_create",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      status: guestViaHandover.status,
      code: responseErrorCode(guestViaHandover.body),
      field: responseField(guestViaHandover.body),
      traceId: responseTrace(guestViaHandover.body, guestViaHandover.headers),
      requirementId: reqA.id,
    });

    const reqAState = await getRequirement(reqA.id);
    const guestViaTransition = await raw(
      "POST",
      `/requirements/${reqA.id}/transition`,
      "lead",
      {
        to: "closed",
        comment: "guest receiver attempt",
        receivers: [{ kind: "user", id: cfg.guestId }],
      },
      { "Idempotency-Key": createIdempotencyKey(), "If-Match": String(reqAState.rev) },
    );
    expect(guestViaTransition.status).toBe(400);
    expect(responseErrorCode(guestViaTransition.body)).toBe("INVALID_FIELD");
    expect(responseField(guestViaTransition.body)).toBe("receivers");
    record({
      step: "scope.guest_rejected_via_transition",
      actor: "lead",
      method: "POST",
      path: `/requirements/${reqA.id}/transition`,
      status: guestViaTransition.status,
      code: responseErrorCode(guestViaTransition.body),
      field: responseField(guestViaTransition.body),
      traceId: responseTrace(guestViaTransition.body, guestViaTransition.headers),
      requirementId: reqA.id,
    });

    const agentOnRoleScope = await raw(
      "POST",
      "/handovers",
      "lead",
      {
        scope: scopeBody(),
        subject: { kind: "requirement", id: reqA.id },
        to_state: "closed",
        receivers: [{ kind: "agent", id: cfg.agentId }],
        comment: "agent receiver attempt",
      },
      { "Idempotency-Key": createIdempotencyKey() },
    );
    expect(agentOnRoleScope.status).toBe(400);
    expect(responseErrorCode(agentOnRoleScope.body)).toBe("INVALID_FIELD");
    expect(responseField(agentOnRoleScope.body)).toBe("receivers");
    record({
      step: "scope.agent_rejected_when_roles_restrict_users",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      status: agentOnRoleScope.status,
      code: responseErrorCode(agentOnRoleScope.body),
      field: responseField(agentOnRoleScope.body),
      traceId: responseTrace(agentOnRoleScope.body, agentOnRoleScope.headers),
      requirementId: reqA.id,
    });

    const reqAAfter = await getRequirement(reqA.id);
    expect(reqAAfter.rev).toBe(reqAState.rev);
    expect(reqAAfter.handover_locked).toBe(false);
    const reqAHandovers = await raw(
      "GET",
      `/handovers?scope_kind=workspace&tenant_id=${cfg.tenantId}&workspace_id=${cfg.workspaceId}&subject_kind=requirement&subject_id=${reqA.id}`,
      "lead",
    );
    expect(reqAHandovers.status).toBe(200);
    expect(asRecord(reqAHandovers.body).items).toEqual([]);
    record({
      step: "scope.rejected_attempts_no_handover_written",
      actor: "lead",
      method: "GET",
      path: "/handovers?subject_kind=requirement&subject_id=...",
      status: reqAHandovers.status,
      requirementId: reqA.id,
      traceId: responseTrace(reqAHandovers.body, reqAHandovers.headers),
      details: { rev: reqAAfter.rev, handoverLocked: reqAAfter.handover_locked, handoverCount: 0 },
    });

    // (b) user_ids-scoped template: only member passes; lead fails; member passes via transition entry.
    const reqB = await createApprovedRequirement(userScopeType, "C03 user_ids");
    const leadRejected = await raw(
      "POST",
      "/handovers",
      "lead",
      {
        scope: scopeBody(),
        subject: { kind: "requirement", id: reqB.id },
        to_state: "closed",
        receivers: [{ kind: "user", id: cfg.leadId }],
        comment: "user_ids scope attempt",
      },
      { "Idempotency-Key": createIdempotencyKey() },
    );
    expect(leadRejected.status).toBe(400);
    expect(responseErrorCode(leadRejected.body)).toBe("INVALID_FIELD");
    expect(responseField(leadRejected.body)).toBe("receivers");
    record({
      step: "scope.lead_rejected_by_user_ids",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      status: leadRejected.status,
      code: responseErrorCode(leadRejected.body),
      field: responseField(leadRejected.body),
      traceId: responseTrace(leadRejected.body, leadRejected.headers),
      requirementId: reqB.id,
    });

    const reqBState = await getRequirement(reqB.id);
    const allowedViaTransition = await raw(
      "POST",
      `/requirements/${reqB.id}/transition`,
      "lead",
      {
        to: "closed",
        comment: "handover via transition",
        receivers: [{ kind: "user", id: cfg.memberId }],
      },
      { "Idempotency-Key": createIdempotencyKey(), "If-Match": String(reqBState.rev) },
    );
    expect(allowedViaTransition.status).toBe(200);
    const transitioned = asRecord(asRecord(allowedViaTransition.body).data);
    expect(transitioned.handover_locked).toBe(true);
    const viaTransitionHandoverId = String(transitioned.handover_id);
    expect(viaTransitionHandoverId).toMatch(/^[0-9a-f-]{36}$/);
    record({
      step: "scope.member_allowed_via_transition",
      actor: "lead",
      method: "POST",
      path: `/requirements/${reqB.id}/transition`,
      status: allowedViaTransition.status,
      handoverId: viaTransitionHandoverId,
      requirementId: reqB.id,
      traceId: responseTrace(allowedViaTransition.body, allowedViaTransition.headers),
      details: { state: transitioned.state, handoverLocked: transitioned.handover_locked },
    });

    actAs("member");
    const pendingB = await listHandovers(workspaceScope, {
      view: "pending",
      subjectKind: "requirement",
      subjectId: reqB.id,
    });
    expect(pendingB.items.map((item) => item.id)).toContain(viaTransitionHandoverId);

    actAs("lead");
    const revokeB = await decideHandover({
      id: viaTransitionHandoverId,
      rev: 1,
      action: "revoke",
      reason: "scope check complete",
      idempotencyKey: createIdempotencyKey(),
    });
    expect(revokeB.decision.status).toBe("revoked");
    expect(revokeB.decision.close_reason).toBe("scope check complete");
    record({
      step: "scope.revoke_cleanup",
      actor: "lead",
      method: "POST",
      path: `/handovers/${viaTransitionHandoverId}/decide`,
      handoverId: viaTransitionHandoverId,
      eventId: revokeB.decision.event_id,
      traceId: revokeB.trace_id,
      details: { status: revokeB.decision.status, receivers: revokeB.decision.receivers },
    });

    // (c) kinds-only scope permits agent receivers; task-bound agent accepts.
    const reqC = await createApprovedRequirement(agentType, "C03 agent", projectScope);
    const agentHandover = await createHandover({
      scope: projectScope,
      subject: { kind: "requirement", id: reqC.id },
      to_state: "closed",
      receivers: [{ kind: "agent", id: cfg.agentId }],
      comment: "agent handover",
      idempotencyKey: createIdempotencyKey(),
    });
    expect(agentHandover.handover.status).toBe("pending");
    expect(receiverKeys(agentHandover.handover.remaining_receivers)).toEqual([
      `agent:${cfg.agentId}`,
    ]);
    record({
      step: "scope.agent_receiver_allowed",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      handoverId: agentHandover.handover.id,
      requirementId: reqC.id,
      traceId: agentHandover.trace_id,
      details: { remaining: agentHandover.handover.remaining_receivers },
    });

    actAs("agent");
    const agentDetail = await getHandover(agentHandover.handover.id);
    expect(agentDetail.allowed_actions).toEqual(
      expect.arrayContaining(["accept", "reject"]),
    );
    const agentAccept = await decideHandover({
      id: agentHandover.handover.id,
      rev: agentHandover.handover.rev,
      action: "accept",
      idempotencyKey: createIdempotencyKey(),
    });
    expect(agentAccept.decision.status).toBe("accepted");
    expect(agentAccept.decision.decided_by).toBe(cfg.agentId);
    record({
      step: "scope.agent_accepts",
      actor: "agent",
      method: "POST",
      path: `/handovers/${agentHandover.handover.id}/decide`,
      handoverId: agentHandover.handover.id,
      eventId: agentAccept.decision.event_id,
      traceId: agentAccept.trace_id,
      details: { status: agentAccept.decision.status, decidedBy: agentAccept.decision.decided_by },
    });
    const reqCFinal = await getRequirement(reqC.id);
    expect(reqCFinal.state).toBe("closed");
    expect(reqCFinal.handover_locked).toBe(false);
  });

  it("T-10-C01/C03 supplement: per-edge receiver_scope intersects roles and user_ids and rejects agents", async () => {
    const edgesType = `edges_${runId}`;
    const req = await createApprovedRequirement(
      edgesType,
      "C01 per-edge",
      workspaceScope,
      [
        { role: "owner", users: [cfg.leadId, cfg.memberId] },
        { role: "reviewer", users: [cfg.guestId] },
      ],
    );

    actAs("lead");
    const config = await getHandoverConfig(workspaceScope, "requirement", {
      templateType: edgesType,
      currentState: "approved",
    });
    expect(config.configured).toBe(true);
    expect(config.to_states).toEqual(["closed", "returned"]);
    expect(config.targets?.map((target) => target.to_state)).toEqual([
      "closed",
      "returned",
    ]);
    expect(config.targets?.[0]?.scope).toMatchObject({
      kinds: ["user"],
      roles: ["owner"],
      user_ids: [cfg.memberId, cfg.guestId],
    });
    expect(config.targets?.[1]?.scope).toMatchObject({
      kinds: ["user"],
      roles: ["reviewer"],
      user_ids: [],
    });
    record({
      step: "edges.config.read",
      actor: "lead",
      method: "GET",
      path: "/templates?view=effective",
      requirementId: req.id,
      details: { toStates: config.to_states, targets: config.targets },
    });

    const roles = await getRequirementRoles(req.id);
    expect(roles).toEqual([
      { role: "owner", users: [cfg.leadId, cfg.memberId] },
      { role: "reviewer", users: [cfg.guestId] },
    ]);
    record({
      step: "edges.roles.read",
      actor: "lead",
      method: "GET",
      path: `/requirements/${req.id}`,
      requirementId: req.id,
      details: { roles },
    });
    const merged = mergeRoleUsersIntoConfig(config, roles);
    const closedOptions = receiverOptionsForTarget(merged, "closed");
    expect(closedOptions.users.map((user) => user.id)).toEqual([cfg.memberId]);
    expect(closedOptions.allowedKinds).toEqual(["user"]);
    expect(closedOptions.manualKinds).toEqual([]);
    const returnedOptions = receiverOptionsForTarget(merged, "returned");
    expect(returnedOptions.users.map((user) => user.id)).toEqual([cfg.guestId]);
    expect(returnedOptions.allowedKinds).toEqual(["user"]);
    expect(returnedOptions.manualKinds).toEqual([]);
    record({
      step: "edges.receiver_options",
      details: {
        closed: closedOptions.users.map((user) => user.id),
        returned: returnedOptions.users.map((user) => user.id),
      },
    });

    const attempts = [
      {
        label: "lead_role_only",
        receiver: { kind: "user", id: cfg.leadId },
      },
      {
        label: "guest_user_ids_only",
        receiver: { kind: "user", id: cfg.guestId },
      },
      {
        label: "agent_with_restrictions",
        receiver: { kind: "agent", id: cfg.agentId },
      },
    ];
    for (const attempt of attempts) {
      const rejected = await raw(
        "POST",
        "/handovers",
        "lead",
        {
          scope: scopeBody(),
          subject: { kind: "requirement", id: req.id },
          to_state: "closed",
          receivers: [attempt.receiver],
          comment: attempt.label,
        },
        { "Idempotency-Key": createIdempotencyKey() },
      );
      expect(rejected.status).toBe(400);
      expect(responseErrorCode(rejected.body)).toBe("INVALID_FIELD");
      expect(responseField(rejected.body)).toBe("receivers");
      record({
        step: `edges.closed_${attempt.label}_rejected`,
        actor: "lead",
        method: "POST",
        path: "/handovers",
        status: rejected.status,
        code: responseErrorCode(rejected.body),
        field: responseField(rejected.body),
        requirementId: req.id,
        traceId: responseTrace(rejected.body, rejected.headers),
        details: { receiver: attempt.receiver },
      });
    }

    const closedCreated = await raw(
      "POST",
      "/handovers",
      "lead",
      {
        scope: scopeBody(),
        subject: { kind: "requirement", id: req.id },
        to_state: "closed",
        receivers: [{ kind: "user", id: cfg.memberId }],
        comment: "closed edge intersection",
      },
      { "Idempotency-Key": createIdempotencyKey() },
    );
    expect(closedCreated.status).toBe(201);
    const closedData = asRecord(asRecord(closedCreated.body).data);
    expect(closedData.to_state).toBe("closed");
    expect(closedData.source_state).toBe("approved");
    expect(receiverKeys(closedData.receivers)).toEqual([
      `user:${cfg.memberId}`,
    ]);
    record({
      step: "edges.closed_member_created",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      status: closedCreated.status,
      handoverId: String(closedData.id),
      requirementId: req.id,
      traceId: responseTrace(closedCreated.body, closedCreated.headers),
      details: { receivers: closedData.receivers },
    });
    const closedRevoked = await raw(
      "POST",
      `/handovers/${String(closedData.id)}/decide`,
      "lead",
      { action: "revoke", reason: "edge cleanup" },
      {
        "Idempotency-Key": createIdempotencyKey(),
        "If-Match": String(closedData.rev),
      },
    );
    expect(closedRevoked.status).toBe(200);

    const returnedCreated = await raw(
      "POST",
      "/handovers",
      "lead",
      {
        scope: scopeBody(),
        subject: { kind: "requirement", id: req.id },
        to_state: "returned",
        receivers: [{ kind: "user", id: cfg.guestId }],
        comment: "returned edge reviewer",
      },
      { "Idempotency-Key": createIdempotencyKey() },
    );
    expect(returnedCreated.status).toBe(201);
    const returnedData = asRecord(asRecord(returnedCreated.body).data);
    expect(returnedData.to_state).toBe("returned");
    expect(returnedData.source_state).toBe("approved");
    expect(receiverKeys(returnedData.receivers)).toEqual([
      `user:${cfg.guestId}`,
    ]);
    record({
      step: "edges.returned_guest_created",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      status: returnedCreated.status,
      handoverId: String(returnedData.id),
      requirementId: req.id,
      traceId: responseTrace(returnedCreated.body, returnedCreated.headers),
      details: { receivers: returnedData.receivers },
    });
    const returnedRevoked = await raw(
      "POST",
      `/handovers/${String(returnedData.id)}/decide`,
      "lead",
      { action: "revoke", reason: "edge cleanup" },
      {
        "Idempotency-Key": createIdempotencyKey(),
        "If-Match": String(returnedData.rev),
      },
    );
    expect(returnedRevoked.status).toBe(200);
    const finalState = await getRequirement(req.id);
    expect(finalState.state).toBe("approved");
    expect(finalState.handover_locked).toBe(false);

    const agentOnlyType = `agentonly_${runId}`;
    const reqAgent = await createApprovedRequirement(
      agentOnlyType,
      "C03 agent only",
    );
    const agentOnlyConfig = await getHandoverConfig(
      workspaceScope,
      "requirement",
      { templateType: agentOnlyType, currentState: "approved" },
    );
    expect(agentOnlyConfig.allowed_kinds).toEqual(["agent"]);
    expect(agentOnlyConfig.roles).toEqual([]);
    expect(agentOnlyConfig.user_ids).toEqual([]);
    expect(agentOnlyConfig.targets?.[0]?.scope).toMatchObject({
      kinds: ["agent"],
      roles: [],
      user_ids: [],
    });
    const agentOnlyOptions = receiverOptionsForTarget(
      agentOnlyConfig,
      "closed",
    );
    expect(agentOnlyOptions.allowedKinds).toEqual(["agent"]);
    expect(agentOnlyOptions.users).toEqual([]);
    expect(agentOnlyOptions.agents).toEqual([]);
    expect(agentOnlyOptions.manualKinds).toEqual(["agent"]);
    record({
      step: "edges.agent_only_config",
      actor: "lead",
      method: "GET",
      path: "/templates?view=effective",
      requirementId: reqAgent.id,
      details: { config: agentOnlyConfig, options: agentOnlyOptions },
    });

    const userRejected = await raw(
      "POST",
      "/handovers",
      "lead",
      {
        scope: scopeBody(),
        subject: { kind: "requirement", id: reqAgent.id },
        to_state: "closed",
        receivers: [{ kind: "user", id: cfg.memberId }],
        comment: "user on agent-only edge",
      },
      { "Idempotency-Key": createIdempotencyKey() },
    );
    expect(userRejected.status).toBe(400);
    expect(responseErrorCode(userRejected.body)).toBe("INVALID_FIELD");
    expect(responseField(userRejected.body)).toBe("receivers");
    record({
      step: "edges.agent_only_user_rejected",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      status: userRejected.status,
      code: responseErrorCode(userRejected.body),
      field: responseField(userRejected.body),
      requirementId: reqAgent.id,
      traceId: responseTrace(userRejected.body, userRejected.headers),
    });

    const agentCreated = await raw(
      "POST",
      "/handovers",
      "lead",
      {
        scope: scopeBody(),
        subject: { kind: "requirement", id: reqAgent.id },
        to_state: "closed",
        receivers: [{ kind: "agent", id: cfg.agentId }],
        comment: "agent only",
      },
      { "Idempotency-Key": createIdempotencyKey() },
    );
    expect(agentCreated.status).toBe(201);
    const agentData = asRecord(asRecord(agentCreated.body).data);
    expect(agentData.to_state).toBe("closed");
    expect(agentData.created_by).toBe(cfg.leadId);
    expect(receiverKeys(agentData.receivers)).toEqual([
      `agent:${cfg.agentId}`,
    ]);
    record({
      step: "edges.agent_only_agent_created",
      actor: "lead",
      method: "POST",
      path: "/handovers",
      status: agentCreated.status,
      handoverId: String(agentData.id),
      requirementId: reqAgent.id,
      traceId: responseTrace(agentCreated.body, agentCreated.headers),
      details: { receivers: agentData.receivers, createdBy: agentData.created_by },
    });
    const agentRevoked = await raw(
      "POST",
      `/handovers/${String(agentData.id)}/decide`,
      "lead",
      { action: "revoke", reason: "agent-only cleanup" },
      {
        "Idempotency-Key": createIdempotencyKey(),
        "If-Match": String(agentData.rev),
      },
    );
    expect(agentRevoked.status).toBe(200);
  });

  it("C01 supplement: remind cooldown rate limit and revoke terminate pending receivers", async () => {
    const type = `wf_${runId}`;
    const req = await createApprovedRequirement(type, "C01 remind revoke");
    actAs("lead");
    const handover = await createHandover({
      scope: workspaceScope,
      subject: { kind: "requirement", id: req.id },
      to_state: "closed",
      receivers: [{ kind: "user", id: cfg.memberId }],
      comment: "remind and revoke",
      idempotencyKey: createIdempotencyKey(),
    });

    const remind = await decideHandover({
      id: handover.handover.id,
      rev: handover.handover.rev,
      action: "remind",
      idempotencyKey: createIdempotencyKey(),
    });
    expect(remind.decision.status).toBe("pending");
    expect(remind.decision.remind_count).toBe(1);
    record({
      step: "remind.first",
      actor: "lead",
      method: "POST",
      path: `/handovers/${handover.handover.id}/decide`,
      handoverId: handover.handover.id,
      eventId: remind.decision.event_id,
      traceId: remind.trace_id,
      details: { remindCount: remind.decision.remind_count },
    });

    await expectApiFailure(
      () =>
        decideHandover({
          id: handover.handover.id,
          rev: remind.decision.rev ?? handover.handover.rev + 1,
          action: "remind",
          idempotencyKey: createIdempotencyKey(),
        }),
      429,
      "RATE_LIMIT",
      "remind.cooldown_rate_limit",
    );

    const revoke = await decideHandover({
      id: handover.handover.id,
      rev: remind.decision.rev ?? handover.handover.rev + 1,
      action: "revoke",
      reason: "no longer needed",
      idempotencyKey: createIdempotencyKey(),
    });
    expect(revoke.decision.status).toBe("revoked");
    expect(revoke.decision.close_reason).toBe("no longer needed");
    expect(revoke.decision.remaining_receivers).toEqual([]);
    const rows = deriveReceiverRows({
      ...handover.handover,
      status: "revoked",
      remaining_receivers: revoke.decision.remaining_receivers,
      receivers: revoke.decision.receivers,
    } as Handover);
    expect(rows[0]?.status).toBe("invalidated");
    record({
      step: "revoke",
      actor: "lead",
      method: "POST",
      path: `/handovers/${handover.handover.id}/decide`,
      handoverId: handover.handover.id,
      eventId: revoke.decision.event_id,
      traceId: revoke.trace_id,
      details: {
        status: revoke.decision.status,
        closeReason: revoke.decision.close_reason,
        receivers: revoke.decision.receivers,
      },
    });

    const reqAfter = await getRequirement(req.id);
    expect(reqAfter.state).toBe("approved");
    expect(reqAfter.handover_locked).toBe(false);
    const actions = allowedForReceiver(revoke.decision, "user", cfg.memberId);
    expect(actions).toEqual(["invalidated"]);
  });

  it("C01 supplement: agent task token can only decide handovers it is assigned to", async () => {
    const type = `wf_${runId}`;
    const req = await createApprovedRequirement(type, "C01 agent guard", projectScope);
    actAs("lead");
    const handover = await createHandover({
      scope: projectScope,
      subject: { kind: "requirement", id: req.id },
      to_state: "closed",
      receivers: [{ kind: "user", id: cfg.memberId }],
      comment: "not for agent",
      idempotencyKey: createIdempotencyKey(),
    });
    actAs("agent");
    await expectApiFailure(
      () =>
        decideHandover({
          id: handover.handover.id,
          rev: handover.handover.rev,
          action: "accept",
          idempotencyKey: createIdempotencyKey(),
        }),
      403,
      "DENIED",
      "agent.unassigned_decide_denied",
    );
    actAs("member");
    const accepted = await decideHandover({
      id: handover.handover.id,
      rev: handover.handover.rev,
      action: "accept",
      idempotencyKey: createIdempotencyKey(),
    });
    expect(accepted.decision.status).toBe("accepted");
  });
});

function allowedForReceiver(
  decision: { receivers?: Array<{ kind: string; id: string; decision?: string }> },
  kind: ReceiverKind,
  id: string,
): string[] {
  const receiver = decision.receivers?.find(
    (item) => item.kind === kind && item.id === id,
  );
  return receiver?.decision ? [receiver.decision] : [];
}
