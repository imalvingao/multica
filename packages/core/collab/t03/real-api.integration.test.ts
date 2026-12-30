// @vitest-environment node
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { CollabApiError, CollabClient, isCollabError, type CollabRequest, type CollabTransport } from "./client";
import { buildChangeDelta, compareBaselines, deriveBaselineGate } from "./index";
import type { BaselineSnapshot, ChangeImpactAssessment } from "./types";

const BASE_URL = process.env.COLLAB_REAL_API_URL?.replace(/\/$/, "") ?? "";
const TENANT_ID = process.env.COLLAB_REAL_TENANT_ID ?? "";
const WORKSPACE_ID = process.env.COLLAB_REAL_WORKSPACE_ID ?? "";
const PROJECT_ID = process.env.COLLAB_REAL_PROJECT_ID ?? "";
const TOKENS = {
  owner: process.env.COLLAB_REAL_OWNER_TOKEN ?? "",
  reviewer1: process.env.COLLAB_REAL_REVIEWER1_TOKEN ?? "",
  reviewer2: process.env.COLLAB_REAL_REVIEWER2_TOKEN ?? "",
  agent: process.env.COLLAB_REAL_AGENT_TOKEN ?? "",
  agentReadable: process.env.COLLAB_REAL_AGENT_READABLE_TOKEN ?? "",
} as const;
type Actor = keyof typeof TOKENS;
const READABLE_AGENT_ID =
  process.env.COLLAB_REAL_AGENT_READABLE_ID ?? "77777777-7777-4777-8777-777777777777";

const PG = {
  container: process.env.COLLAB_REAL_PG_CONTAINER ?? "",
  database: process.env.COLLAB_REAL_PG_DATABASE ?? "",
  user: process.env.COLLAB_REAL_PG_USER ?? "collab",
};

const scope = {
  kind: "project" as const,
  tenant_id: TENANT_ID,
  workspace_id: WORKSPACE_ID,
  project_id: PROJECT_ID,
};

interface ExchangeRecord {
  actor: Actor;
  method: string;
  path: string;
  request_body?: unknown;
  request_headers?: Record<string, string>;
  status: number;
  trace_id?: string;
  allowed_actions?: string[];
  response_body: unknown;
}

function makeTransport(actor: Actor, exchanges: ExchangeRecord[]): CollabTransport {
  return async (request: CollabRequest) => {
    const response = await fetch(`${BASE_URL}/api/collab/v1${request.path}`, {
      method: request.method,
      headers: {
        Authorization: `Bearer ${TOKENS[actor]}`,
        "Content-Type": "application/json",
        "X-Tenant-ID": TENANT_ID,
        "X-Workspace-ID": WORKSPACE_ID,
        ...(request.headers ?? {}),
      },
      ...(request.body !== undefined ? { body: JSON.stringify(request.body) } : {}),
    });
    const text = await response.text();
    let body: unknown = text;
    try {
      body = text ? JSON.parse(text) : null;
    } catch {
      // keep text body
    }
    const rec = body && typeof body === "object" ? (body as Record<string, unknown>) : {};
    const envelope = rec.data !== undefined || rec.allowed_actions !== undefined;
    exchanges.push({
      actor,
      method: request.method,
      path: request.path,
      ...(request.body !== undefined ? { request_body: request.body } : {}),
      ...(request.headers ? { request_headers: request.headers } : {}),
      status: response.status,
      ...(typeof rec.trace_id === "string" ? { trace_id: rec.trace_id } : {}),
      ...(envelope && Array.isArray(rec.allowed_actions)
        ? { allowed_actions: rec.allowed_actions as string[] }
        : {}),
      response_body: body,
    });
    return { status: response.status, body };
  };
}

async function rawRequest(
  actor: Actor,
  method: string,
  path: string,
  body: unknown | undefined,
  extraHeaders: Record<string, string> = {},
): Promise<{ status: number; body: Record<string, unknown> }> {
  const response = await fetch(`${BASE_URL}/api/collab/v1${path}`, {
    method,
    headers: {
      Authorization: `Bearer ${TOKENS[actor]}`,
      "Content-Type": "application/json",
      "X-Tenant-ID": TENANT_ID,
      "X-Workspace-ID": WORKSPACE_ID,
      ...extraHeaders,
    },
    ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
  });
  const parsed = (await response.json()) as Record<string, unknown>;
  return { status: response.status, body: parsed };
}

function pgQuery(sql: string): unknown[] {
  if (!PG.container || !PG.database) return [];
  if (!/^collab_[a-z0-9_]+_test$/.test(PG.database)) {
    throw new Error(`refusing database snapshot against non-isolated database ${PG.database}`);
  }
  const out = execFileSync(
    "docker",
    ["exec", PG.container, "psql", "-U", PG.user, "-d", PG.database, "-tA", "-c", sql],
    { encoding: "utf8" },
  );
  return out
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean)
    .map((line) => JSON.parse(line) as unknown);
}

function dbSnapshot(requirementId: string) {
  const rid = requirementId.replace(/[^0-9a-f-]/gi, "");
  return {
    requirement: pgQuery(
      `SELECT row_to_json(t) FROM (SELECT id, state, current_baseline, rev, updated_at FROM collab.requirement WHERE id='${rid}'::uuid) t`,
    ),
    baselines: pgQuery(
      `SELECT row_to_json(t) FROM (SELECT id, no, state, title, target, source_change_id, source_baseline_id, confirmed_by, confirmed_at, rev, created_at FROM collab.baseline WHERE requirement_id='${rid}'::uuid ORDER BY created_at, id) t`,
    ),
    changes: pgQuery(
      `SELECT row_to_json(t) FROM (SELECT id, from_id, to_id, kind, state, decided_by, decided_at, decision_proof, archived_at, rev, created_at FROM collab.change_req WHERE requirement_id='${rid}'::uuid ORDER BY created_at, id) t`,
    ),
    events: pgQuery(
      `SELECT row_to_json(t) FROM (SELECT id, stream, seq, type, actor, refs, payload, at FROM collab.event WHERE stream='requirement:${rid}' ORDER BY seq) t`,
    ),
    outbox: pgQuery(
      `SELECT row_to_json(t) FROM (SELECT o.id, o.event_id, o.destination, o.status, o.attempt, o.created_at FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id WHERE e.stream='requirement:${rid}' ORDER BY o.created_at, o.id) t`,
    ),
  };
}

function auditRows(targetId: string) {
  const tid = targetId.replace(/[^0-9a-f-]/gi, "");
  return pgQuery(
    `SELECT row_to_json(t) FROM (SELECT id, occurred_at, category, action, actor_type, actor_id, target_type, target_id, result, reason_code, metadata, request_id FROM public.audit_event WHERE target_id='${tid}'::uuid ORDER BY occurred_at, id) t`,
  );
}

function noteRows(requirementId: string) {
  const rid = requirementId.replace(/[^0-9a-f-]/gi, "");
  return pgQuery(
    `SELECT row_to_json(t) FROM (SELECT id, requirement_id, kind, body, created_by, created_at FROM collab.note WHERE requirement_id='${rid}'::uuid ORDER BY created_at, id) t`,
  );
}

// Notice outbox rows are delivered asynchronously by the server worker after
// commit, so their mutable delivery columns (status/attempt) can change between
// two business snapshots. Wait until every notice row for this requirement has
// left the active states before comparing full snapshots; webhook rows are not
// drained in this environment and stay pending.
async function waitForNoticeOutboxSettled(requirementId: string) {
  if (!PG.container || !PG.database) return;
  const rid = requirementId.replace(/[^0-9a-f-]/gi, "");
  const deadline = Date.now() + 5_000;
  for (;;) {
    const active = pgQuery(
      `SELECT row_to_json(t) FROM (SELECT o.id, o.status FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id WHERE e.stream='requirement:${rid}' AND o.destination LIKE 'notice:%' AND o.status IN ('pending','leased')) t`,
    );
    if (active.length === 0) return;
    if (Date.now() >= deadline) {
      throw new Error(`notice outbox rows did not settle for requirement ${rid}: ${JSON.stringify(active)}`);
    }
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
}

type AuditRow = {
  id: string;
  action: string;
  actor_type: string | null;
  actor_id: string | null;
  target_id: string | null;
  result: string;
  reason_code: string | null;
  metadata: Record<string, unknown>;
  request_id: string | null;
};

async function expectApiError(promise: Promise<unknown>, status: number, code: string) {
  try {
    await promise;
  } catch (error) {
    expect(isCollabError(error), `expected CollabApiError, got ${String(error)}`).toBe(true);
    const apiError = error as CollabApiError;
    expect(apiError.status).toBe(status);
    expect(apiError.code).toBe(code);
    return apiError;
  }
  throw new Error(`Expected CollabApiError ${status} ${code}`);
}

async function captureApiError(promise: Promise<unknown>) {
  try {
    await promise;
    return { threw: false as const };
  } catch (error) {
    if (!isCollabError(error)) return { threw: false as const, raw: String(error) };
    const apiError = error as CollabApiError;
    return { threw: true as const, status: apiError.status, code: apiError.code, traceId: apiError.traceId };
  }
}

type CapturedApiError = Awaited<ReturnType<typeof captureApiError>>;

function expectedErrorViolation(
  label: string,
  result: CapturedApiError,
  status: number,
  code: string,
): string | null {
  if (result.threw && result.status === status && result.code === code) return null;
  const actual = result.threw ? `${result.status} ${result.code}` : "success";
  return `${label}: expected ${status} ${code}, got ${actual}`;
}

function humanRequiredViolation(label: string, result: CapturedApiError): string | null {
  return expectedErrorViolation(label, result, 403, "HUMAN_REQUIRED");
}

function notFoundViolation(label: string, result: CapturedApiError): string | null {
  return expectedErrorViolation(label, result, 404, "NOT_FOUND");
}

function assertNoBusinessSideEffects(
  before: ReturnType<typeof dbSnapshot>,
  after: ReturnType<typeof dbSnapshot>,
  label: string,
) {
  expect(after.requirement, `${label}: requirement unchanged`).toEqual(before.requirement);
  expect(after.baselines, `${label}: baselines unchanged`).toEqual(before.baselines);
  expect(after.changes, `${label}: changes unchanged`).toEqual(before.changes);
  expect(after.events, `${label}: events unchanged`).toEqual(before.events);
  expect(after.outbox, `${label}: outbox unchanged`).toEqual(before.outbox);
}

const describeReal =
  BASE_URL && TENANT_ID && WORKSPACE_ID && PROJECT_ID && TOKENS.owner && TOKENS.reviewer1 && TOKENS.reviewer2 && TOKENS.agent
    ? describe
    : describe.skip;

describeReal("real /api/collab/v1 integration (T-03b)", () => {
  it("runs review -> baseline confirm -> change approval/rejection with real auth, PostgreSQL, events and outbox", async () => {
    const exchanges: ExchangeRecord[] = [];
    const contractViolations: string[] = [];
    const clients = Object.fromEntries(
      (Object.keys(TOKENS) as Actor[]).map((actor) => [actor, new CollabClient(makeTransport(actor, exchanges))]),
    ) as Record<Actor, CollabClient>;
    const evidence: Record<string, unknown> = {
      started_at: new Date().toISOString(),
      base_url: BASE_URL,
      scope,
    };

    // Ensure an active template exists for requirement creation.
    const templatesList = await clients.owner.listTemplates({ scope, type: "requirement" });
    let template = templatesList.items.find((item) => item.state === "active");
    if (!template) {
      const created = await rawRequest(
        "owner",
        "POST",
        "/templates",
        {
          scope,
          type: "requirement",
          name: "T03B Requirement Workflow",
          fields: [],
          states: [
            {
              code: "draft",
              name: "Draft",
              initial: true,
              terminal: false,
              baseline_confirmed: false,
              editable_fields: ["title", "goal", "scope", "acceptance_criteria", "priority", "constraints", "expected_at"],
              visible_fields: [],
            },
            {
              code: "baseline_confirmed",
              name: "Baseline confirmed",
              terminal: false,
              baseline_confirmed: true,
              editable_fields: ["title"],
              visible_fields: [],
            },
            {
              code: "in_development",
              name: "In development",
              terminal: false,
              baseline_confirmed: false,
              editable_fields: ["title"],
              visible_fields: [],
            },
            {
              code: "done",
              name: "Done",
              terminal: true,
              baseline_confirmed: false,
              editable_fields: [],
              visible_fields: [],
            },
            {
              code: "closed",
              name: "Closed",
              terminal: false,
              baseline_confirmed: false,
              editable_fields: [],
              visible_fields: [],
            },
          ],
          edges: [
            { from: "draft", to: "baseline_confirmed", label: "Confirm baseline", required_fields: [], defaults: {}, editable_fields: [] },
            { from: "baseline_confirmed", to: "in_development", label: "Start development", required_fields: [], defaults: {}, editable_fields: [] },
            { from: "in_development", to: "done", label: "Finish", required_fields: [], defaults: {}, editable_fields: [] },
            { from: "baseline_confirmed", to: "closed", label: "Close", required_fields: [], defaults: {}, editable_fields: [] },
            { from: "in_development", to: "closed", label: "Close", required_fields: [], defaults: {}, editable_fields: [] },
            { from: "closed", to: "in_development", label: "Reopen", required_fields: [], defaults: {}, editable_fields: [] },
          ],
          gates: [{ stage: "baseline_review", name: "Baseline review", roles: ["reviewer"], countersign_mode: "all", return_to: "current" }],
          acceptances: [],
        },
        { "Idempotency-Key": `t03b-tpl-${Date.now()}` },
      );
      expect(created.status).toBe(201);
      const tplId = (created.body.data as { id: string }).id;
      const activated = await rawRequest(
        "owner",
        "POST",
        `/templates/${tplId}/activate`,
        {},
        { "Idempotency-Key": `t03b-tpl-act-${Date.now()}`, "If-Match": "1" },
      );
      expect(activated.status).toBe(200);
      template = (await clients.owner.getTemplate(tplId)).data;
    }
    evidence.template = {
      id: template.id,
      state: template.state,
      version: template.version,
      states: template.states,
      edges: template.edges,
      gates: (await rawRequest("owner", "GET", `/templates/${template.id}`, undefined)).body.data,
    };

    // Unverified-A preparation: when a readable-agent token is configured, the
    // owner grants only baseline.read/change.read for the target project scope.
    // The default agent token remains an unreadable 404 control.
    let readableAgentReady = false;
    if (TOKENS.agentReadable) {
      const policies: unknown[] = [];
      for (const action of ["baseline.read", "change.read", "event.read"]) {
        const query = new URLSearchParams({
          scope_kind: "project",
          tenant_id: TENANT_ID,
          workspace_id: WORKSPACE_ID,
          project_id: PROJECT_ID,
          action,
          subject_kind: "agent",
          subject_id: READABLE_AGENT_ID,
        });
        const listed = await rawRequest("owner", "GET", `/policies?${query.toString()}`, undefined);
        expect(listed.status, `list policies for ${action}`).toBe(200);
        const items = (listed.body.items ?? []) as Array<Record<string, unknown>>;
        let policy = items.find(
          (item) => item.action === action && item.subject_id === READABLE_AGENT_ID && item.effect === "allow",
        );
        if (!policy) {
          const created = await rawRequest(
            "owner",
            "POST",
            "/policies",
            {
              scope,
              action,
              subject_kind: "agent",
              subject_id: READABLE_AGENT_ID,
              effect: "allow",
            },
            { "Idempotency-Key": `t03b-policy-${action}-${Date.now()}` },
          );
          expect(created.status, `create policy for ${action}: ${JSON.stringify(created.body)}`).toBe(201);
          policy = created.body.data as Record<string, unknown>;
        }
        policies.push(policy);
      }
      evidence.readable_agent_policies = policies;
      readableAgentReady = true;
    }

    async function createRequirement(title: string, roles: { role: string; users: string[] }[]) {
      const created = await rawRequest(
        "owner",
        "POST",
        "/requirements",
        {
          scope,
          type: "requirement",
          title,
          owner: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1",
          priority: "high",
          values: { goal: "Provide audited export for compliance", scope: "Workspace audit log export only" },
          roles,
        },
        { "Idempotency-Key": `t03b-req-${Date.now()}-${Math.random().toString(36).slice(2, 8)}` },
      );
      expect(created.status).toBe(201);
      return created.body.data as { id: string; rev: number };
    }

    const suffix = Date.now();
    // T-03-C01 / P2-DOM-01: the demand domain rejects architecture/technical-design fields.
    const architectureField = await rawRequest(
      "owner",
      "POST",
      "/requirements",
      {
        scope,
        type: "requirement",
        title: `T03B Architecture Boundary ${suffix}`,
        owner: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1",
        priority: "high",
        values: {
          goal: "Provide audited export for compliance",
          scope: "Workspace audit log export only",
          architecture_design: "must not be accepted in the demand domain",
        },
        roles: [],
      },
      { "Idempotency-Key": `t03b-c01-domain-${Date.now()}` },
    );
    expect(architectureField.status).toBe(400);
    expect(architectureField.body.code).toBe("INVALID_FIELD");
    evidence.c01_domain_boundary = {
      expected: "400 INVALID_FIELD for architecture_design in demand values",
      status: architectureField.status,
      code: architectureField.body.code,
      field: architectureField.body.field,
      trace_id: architectureField.body.trace_id,
    };

    const requirement = await createRequirement(`T03B Real Audit Export ${suffix}`, [
      {
        role: "reviewer",
        users: ["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3"],
      },
    ]);
    const reqId = requirement.id;
    evidence.requirement_id = reqId;
    evidence.template_gates = (await rawRequest("owner", "GET", `/templates/${template.id}`, undefined)).body.data;

    const proposedSnapshot: BaselineSnapshot = {
      title: `T03B Real Audit Export ${suffix}`,
      goal: "Provide audited export for compliance",
      target: "baseline_confirmed",
      scope_boundary: "Workspace audit log export only",
      acceptance_criteria: ["Export completes within 5 minutes", "All rows are authorized"],
      priority: "high",
      constraints: ["No external credentials"],
      roles: [{ role: "reviewer", users: ["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3"] }],
      dependency_risks: ["Depends on audit storage retention"],
      expected_at: "2027-01-15",
    };

    // Draft baseline and unbaselined negative gate.
    const draft = (
      await clients.owner.createBaseline({
        scope,
        requirement_id: reqId,
        snapshot: proposedSnapshot,
        target: "baseline_confirmed",
        acceptance_refs: [{ kind: "user_final", criteria: "Owner accepts export", assignee: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1" }],
      })
    ).data;
    expect(draft.state).toBe("draft");
    expect(draft.no).toBe(0);
    const draftDetail = (await clients.owner.getBaseline(draft.id)).data;
    evidence.draft_baseline = { id: draft.id, state: draft.state, no: draft.no, rev: draft.rev, allowed_actions: draftDetail.allowed_actions };
    // Owner is not an eligible baseline confirmer under the template gate, so
    // no confirm action is advertised even before review evidence is checked.
    expect(draftDetail.allowed_actions).not.toContain("confirm");
    const listBaselines = await clients.owner.listBaselines({ requirementId: reqId, scope });
    expect(listBaselines.items).toHaveLength(1);
    expect(listBaselines.items[0]?.allowed_actions).toBeUndefined();
    evidence.baseline_list_item_has_allowed_actions = "allowed_actions" in (listBaselines.items[0] ?? {});

    const reqBeforeConfirm = (await clients.owner.getRequirement(reqId)).data;
    const unbaselineTransition = await expectApiError(
      clients.owner.transitionRequirement(reqId, { to: "baseline_confirmed" }, { ifMatch: reqBeforeConfirm.rev }),
      409,
      "BASELINE_REQUIRED",
    );
    evidence.unbaselined_transition = { status: unbaselineTransition.status, code: unbaselineTransition.code, trace_id: unbaselineTransition.traceId };
    expect(reqBeforeConfirm.current_baseline).toBeNull();
    const dbBeforeConfirm = dbSnapshot(reqId);
    evidence.db_before_confirm = dbBeforeConfirm;

    // C06: no passed review -> EVIDENCE_REQUIRED, no side effects.
    const noReview = await expectApiError(
      clients.reviewer1.confirmBaseline(draft.id, { type: "file", ref: "proof-before-review" }, { ifMatch: draft.rev }),
      422,
      "EVIDENCE_REQUIRED",
    );
    evidence.no_review_confirm = { status: noReview.status, code: noReview.code, trace_id: noReview.traceId };

    // C01: human passed reviews and countersign_mode=all gate.
    const reqForReview1 = (await clients.reviewer1.getRequirement(reqId)).data;
    const review1 = await clients.reviewer1.createReview(
      reqId,
      { result: "passed", opinion: "Reviewer one approves scope and acceptance" },
      { ifMatch: reqForReview1.rev },
    );
    expect(review1.data.result).toBe("passed");
    evidence.review_1 = review1.data;

    const partialCountersign = await expectApiError(
      clients.reviewer1.confirmBaseline(draft.id, { type: "file", ref: "proof-partial" }, { ifMatch: draft.rev }),
      422,
      "EVIDENCE_REQUIRED",
    );
    evidence.partial_countersign_confirm = {
      status: partialCountersign.status,
      code: partialCountersign.code,
      trace_id: partialCountersign.traceId,
    };

    const nonConfirmer = await expectApiError(
      clients.owner.confirmBaseline(draft.id, { type: "link", ref: "https://example.test/proof" }, { ifMatch: draft.rev }),
      422,
      "ROLE_FORBIDDEN",
    );
    evidence.non_confirmer_confirm = { status: nonConfirmer.status, code: nonConfirmer.code, trace_id: nonConfirmer.traceId };

    const reqForReview2 = (await clients.reviewer2.getRequirement(reqId)).data;
    const review2 = await clients.reviewer2.createReview(
      reqId,
      { result: "passed", opinion: "Reviewer two approves scope and acceptance" },
      { ifMatch: reqForReview2.rev },
    );
    evidence.review_2 = review2.data;
    const reviewer1DraftDetail = (await clients.reviewer1.getBaseline(draft.id)).data;
    expect(reviewer1DraftDetail.allowed_actions).toContain("confirm");
    evidence.reviewer1_draft_allowed_actions = reviewer1DraftDetail.allowed_actions;

    const confirmed = await clients.reviewer1.confirmBaseline(
      draft.id,
      { type: "file", ref: "baseline-proof-v1" },
      { ifMatch: draft.rev },
    );
    expect(confirmed.data.no).toBe(1);
    expect(confirmed.data.event_id).toBeTruthy();
    expect(confirmed.data.allowed_actions).toEqual(["view", "history"]);
    evidence.baseline_confirmed = confirmed.data;

    const confirmedBaseline = (await clients.owner.getBaseline(draft.id)).data;
    expect(confirmedBaseline.state).toBe("confirmed");
    expect(confirmedBaseline.no).toBe(1);
    expect(confirmedBaseline.acceptance_refs).toHaveLength(1);
    const requirementAfterConfirm = (await clients.owner.getRequirement(reqId)).data;
    expect(requirementAfterConfirm.current_baseline).toBe(draft.id);
    expect(requirementAfterConfirm.rev).toBeGreaterThan(reqBeforeConfirm.rev);
    evidence.requirement_after_confirm = {
      id: requirementAfterConfirm.id,
      state: requirementAfterConfirm.state,
      current_baseline: requirementAfterConfirm.current_baseline,
      rev: requirementAfterConfirm.rev,
      allowed_actions: requirementAfterConfirm.allowed_actions,
    };
    const dbAfterConfirm = dbSnapshot(reqId);
    evidence.db_after_confirm = dbAfterConfirm;
    const eventsAfterConfirm = (dbAfterConfirm as { events: Array<Record<string, unknown>> }).events;
    expect(eventsAfterConfirm).toHaveLength(2);
    expect(eventsAfterConfirm.map((event) => event.type)).toEqual([
      "demand.requirement.updated",
      "demand.baseline.confirmed",
    ]);
    expect(eventsAfterConfirm[0]?.payload).toMatchObject({
      action: "created",
      requirement_id: reqId,
      state: "draft",
      rev: requirement.rev,
    });
    expect(eventsAfterConfirm[1]?.id).toBe(confirmed.data.event_id);
    expect((dbAfterConfirm as typeof dbBeforeConfirm).outbox).toHaveLength(1);
    expect((dbAfterConfirm as typeof dbBeforeConfirm).outbox[0]).toMatchObject({
      event_id: confirmed.data.event_id,
      destination: "webhook",
      status: "pending",
      attempt: 0,
    });
    const baselineByState = deriveBaselineGate(
      (await clients.owner.listBaselines({ requirementId: reqId, scope })).items,
    );
    expect(baselineByState.blocked).toBe(false);
    expect(baselineByState.current?.id).toBe(draft.id);

    // M4: drafts may still be created after confirmation, but confirm is never advertised and returns 422 INVALID_EDGE.
    const secondDraft = (
      await clients.owner.createBaseline({
        scope,
        requirement_id: reqId,
        snapshot: proposedSnapshot,
        target: "baseline_confirmed",
      })
    ).data;
    const secondDraftDetail = (await clients.owner.getBaseline(secondDraft.id)).data;
    expect(secondDraftDetail.allowed_actions).not.toContain("confirm");
    const secondDraftConfirm = await expectApiError(
      clients.owner.confirmBaseline(secondDraft.id, { type: "file", ref: "duplicate" }, { ifMatch: secondDraft.rev }),
      422,
      "INVALID_EDGE",
    );
    evidence.draft_after_confirmed = {
      id: secondDraft.id,
      allowed_actions: secondDraftDetail.allowed_actions,
      confirm_error: { status: secondDraftConfirm.status, code: secondDraftConfirm.code, trace_id: secondDraftConfirm.traceId },
    };

    // C07 / Unverified-A control: an agent without read policy is indistinguishable from a
    // missing object and must get 404 NOT_FOUND (no allowed_actions required on 404).
    const agentConfirm = await captureApiError(
      clients.agent.confirmBaseline(secondDraft.id, { type: "file", ref: "agent-proof" }, { ifMatch: secondDraft.rev }),
    );
    evidence.agent_confirm = {
      actor: "unreadable_agent_control",
      expected: "404 NOT_FOUND",
      actual: agentConfirm,
    };
    const agentConfirmViolation = notFoundViolation("unreadable agent baseline confirm", agentConfirm);
    if (agentConfirmViolation) contractViolations.push(agentConfirmViolation);

    // Unverified-A positive: same explicit readable agent token gets 200 detail
    // without confirm action, then confirm returns 403 HUMAN_REQUIRED with no side effects.
    if (readableAgentReady) {
      const readableDraftDetail = (await clients.agentReadable.getBaseline(secondDraft.id)).data;
      expect(readableDraftDetail.id).toBe(secondDraft.id);
      expect(readableDraftDetail.allowed_actions ?? []).not.toContain("confirm");
      const dbBeforeReadableConfirm = dbSnapshot(reqId);
      const auditBeforeReadableConfirm = auditRows(secondDraft.id);
      const readableConfirm = await captureApiError(
        clients.agentReadable.confirmBaseline(
          secondDraft.id,
          { type: "file", ref: "readable-agent-proof" },
          { ifMatch: secondDraft.rev },
        ),
      );
      const readableConfirmViolation = humanRequiredViolation("readable agent baseline confirm", readableConfirm);
      if (readableConfirmViolation) contractViolations.push(readableConfirmViolation);
      const dbAfterReadableConfirm = dbSnapshot(reqId);
      assertNoBusinessSideEffects(dbBeforeReadableConfirm, dbAfterReadableConfirm, "readable agent baseline confirm");
      const auditAfterReadableConfirm = auditRows(secondDraft.id) as AuditRow[];
      const deniedAudit = auditAfterReadableConfirm.find(
        (row) =>
          row.result === "denied" &&
          row.reason_code === "HUMAN_REQUIRED" &&
          row.actor_id === READABLE_AGENT_ID &&
          row.action === "baseline.confirm",
      );
      expect(deniedAudit, "readable agent baseline confirm writes denied HUMAN_REQUIRED audit").toBeTruthy();
      evidence.readable_agent_baseline = {
        detail_status: 200,
        baseline_id: readableDraftDetail.id,
        allowed_actions: readableDraftDetail.allowed_actions,
        expected: "403 HUMAN_REQUIRED",
        actual: readableConfirm,
        denied_audit: deniedAudit,
        audit_count_before: auditBeforeReadableConfirm.length,
        audit_count_after: auditAfterReadableConfirm.length,
        db_unchanged: true,
      };
    } else {
      evidence.readable_agent_baseline = { skipped: "COLLAB_REAL_AGENT_READABLE_TOKEN not configured" };
    }

    // C02: create change from current baseline, advance to pending_confirm, approve -> new version.
    const changeImpact: ChangeImpactAssessment = {
      affected_acceptance_criteria: ["Export completes within 5 minutes"],
      affected_epics: ["Epic A"],
      affected_stories: [],
      affected_iterations: [],
      affected_versions: ["v-next"],
      affected_duration: "2 days",
    };
    const proposedNext = { ...proposedSnapshot, acceptance_criteria: ["Export completes within 3 minutes", "All rows are authorized", "Exports are logged"] };
    const delta = buildChangeDelta(proposedSnapshot, proposedNext);
    const dbBeforeChange = dbSnapshot(reqId);
    evidence.db_before_change = dbBeforeChange;
    const change = (
      await clients.owner.createChange({
        scope,
        requirement_id: reqId,
        from_id: confirmedBaseline.id,
        reason: "Tighten export SLA after review",
        delta,
        impact: changeImpact,
      })
    ).data;
    expect(change.state).toBe("draft");
    expect(change.delta).toEqual(delta);
    const assessing = await clients.owner.updateChange(change.id, { state: "assessing" }, { ifMatch: change.rev });
    expect(assessing.data.state).toBe("assessing");
    const pending = await clients.owner.updateChange(
      change.id,
      { state: "pending_confirm" },
      { ifMatch: assessing.data.rev },
    );
    expect(pending.data.state).toBe("pending_confirm");
    evidence.change_pending_confirm = {
      id: pending.data.id,
      state: pending.data.state,
      rev: pending.data.rev,
      delta: pending.data.delta,
      impact: pending.data.impact,
      allowed_actions: pending.data.allowed_actions,
    };
    const dbAfterChangePending = dbSnapshot(reqId);
    evidence.db_after_change_pending = dbAfterChangePending;
    expect((dbAfterChangePending as typeof dbBeforeChange).events).toEqual((dbBeforeChange as typeof dbBeforeChange).events);
    expect((dbAfterChangePending as typeof dbBeforeChange).outbox).toEqual((dbBeforeChange as typeof dbBeforeChange).outbox);
    expect((dbAfterChangePending as typeof dbBeforeChange).baselines).toEqual((dbBeforeChange as typeof dbBeforeChange).baselines);
    expect((dbAfterChangePending as typeof dbBeforeChange).requirement).toEqual((dbBeforeChange as typeof dbBeforeChange).requirement);

    // Stale If-Match must conflict without side effects.
    const stalePatch = await expectApiError(
      clients.owner.updateChange(change.id, { reason: "stale edit" }, { ifMatch: change.rev }),
      409,
      "REV_CONFLICT",
    );
    evidence.stale_change_patch = { status: stalePatch.status, code: stalePatch.code, trace_id: stalePatch.traceId };

    // C07 / Unverified-A control: unreadable agent change approve -> 404 NOT_FOUND.
    const agentDecide = await captureApiError(
      clients.agent.decideChange(change.id, "approve", { type: "file", ref: "agent-approval" }, { ifMatch: pending.data.rev }),
    );
    evidence.agent_decide = {
      actor: "unreadable_agent_control",
      expected: "404 NOT_FOUND",
      actual: agentDecide,
    };
    const agentDecideViolation = notFoundViolation("unreadable agent change approve", agentDecide);
    if (agentDecideViolation) contractViolations.push(agentDecideViolation);

    if (readableAgentReady) {
      const readableChangeDetail = (await clients.agentReadable.getChange(change.id)).data;
      expect(readableChangeDetail.id).toBe(change.id);
      expect(readableChangeDetail.allowed_actions ?? []).not.toContain("decide");
      const dbBeforeReadableApprove = dbSnapshot(reqId);
      const auditBeforeReadableApprove = auditRows(change.id);
      const readableApprove = await captureApiError(
        clients.agentReadable.decideChange(
          change.id,
          "approve",
          { type: "file", ref: "readable-agent-approve" },
          { ifMatch: pending.data.rev },
        ),
      );
      const readableApproveViolation = humanRequiredViolation("readable agent change approve", readableApprove);
      if (readableApproveViolation) contractViolations.push(readableApproveViolation);
      const dbAfterReadableApprove = dbSnapshot(reqId);
      assertNoBusinessSideEffects(dbBeforeReadableApprove, dbAfterReadableApprove, "readable agent change approve");
      const auditAfterReadableApprove = auditRows(change.id) as AuditRow[];
      const deniedAudit = auditAfterReadableApprove.find(
        (row) =>
          row.result === "denied" &&
          row.reason_code === "HUMAN_REQUIRED" &&
          row.actor_id === READABLE_AGENT_ID &&
          row.action === "change.decide",
      );
      expect(deniedAudit, "readable agent change approve writes denied HUMAN_REQUIRED audit").toBeTruthy();
      evidence.readable_agent_change_approve = {
        detail_status: 200,
        change_id: readableChangeDetail.id,
        allowed_actions: readableChangeDetail.allowed_actions,
        expected: "403 HUMAN_REQUIRED",
        actual: readableApprove,
        denied_audit: deniedAudit,
        audit_count_before: auditBeforeReadableApprove.length,
        audit_count_after: auditAfterReadableApprove.length,
        db_unchanged: true,
      };
    } else {
      evidence.readable_agent_change_approve = { skipped: "COLLAB_REAL_AGENT_READABLE_TOKEN not configured" };
    }

    const dbBeforeApprove = dbSnapshot(reqId);
    evidence.db_before_approve = dbBeforeApprove;
    const approved = await clients.reviewer1.decideChange(
      change.id,
      "approve",
      { type: "file", ref: "change-approval-proof-v2" },
      { ifMatch: pending.data.rev },
    );
    expect(approved.data.state).toBe("confirmed");
    expect(approved.data.no).toBe(2);
    expect(approved.data.baseline_id).toBeTruthy();
    expect(approved.data.event_id).toBeTruthy();
    evidence.change_approved = {
      state: approved.data.state,
      to_id: approved.data.to_id,
      baseline_id: approved.data.baseline_id,
      event_id: approved.data.event_id,
      no: approved.data.no,
      allowed_actions: approved.data.allowed_actions,
    };
    const baselineV2 = (await clients.owner.getBaseline(approved.data.baseline_id!)).data;
    const baselineV1After = (await clients.owner.getBaseline(confirmedBaseline.id)).data;
    expect(baselineV2.state).toBe("confirmed");
    expect(baselineV2.no).toBe(2);
    expect(baselineV2.source_change_id).toBe(change.id);
    expect(baselineV2.source_baseline_id).toBe(confirmedBaseline.id);
    expect(baselineV1After.state).toBe("superseded");
    const requirementAfterApprove = (await clients.owner.getRequirement(reqId)).data;
    expect(requirementAfterApprove.current_baseline).toBe(approved.data.baseline_id);
    const dbAfterApprove = dbSnapshot(reqId);
    evidence.db_after_approve = dbAfterApprove;
    const eventsAfterApprove = (dbAfterApprove as { events: Array<Record<string, unknown>> }).events;
    expect(eventsAfterApprove).toHaveLength(3);
    expect(eventsAfterApprove.map((event) => event.type)).toEqual([
      "demand.requirement.updated",
      "demand.baseline.confirmed",
      "demand.baseline.confirmed",
    ]);
    expect(eventsAfterApprove[2]?.id).toBe(approved.data.event_id);
    expect(eventsAfterApprove[2]?.type).toBe("demand.baseline.confirmed");
    expect((dbAfterApprove as typeof dbBeforeApprove).outbox).toHaveLength(2);
    expect((dbAfterApprove as typeof dbBeforeApprove).outbox[1]).toMatchObject({
      event_id: approved.data.event_id,
      destination: "webhook",
      status: "pending",
      attempt: 0,
    });
    evidence.baseline_v1_after_approve = { id: baselineV1After.id, state: baselineV1After.state, no: baselineV1After.no };
    evidence.baseline_v2_after_approve = { id: baselineV2.id, state: baselineV2.state, no: baselineV2.no, source_baseline_id: baselineV2.source_baseline_id, source_change_id: baselineV2.source_change_id };
    evidence.requirement_after_approve = requirementAfterApprove;

    // Real version list + detail fields + field-by-field comparison (v1 superseded -> v2 confirmed).
    const baselinesAfterApprove = await clients.owner.listBaselines({ requirementId: reqId, scope });
    expect(baselinesAfterApprove.items).toHaveLength(3);
    const statesAfterApprove = Object.fromEntries(
      baselinesAfterApprove.items.map((item) => [item.id, `${item.state}:${item.no}`]),
    );
    expect(statesAfterApprove[baselineV1After.id]).toBe("superseded:1");
    expect(statesAfterApprove[baselineV2.id]).toBe("confirmed:2");
    const v1Detail = (await clients.owner.getBaseline(baselineV1After.id)).data;
    const v2Detail = (await clients.owner.getBaseline(baselineV2.id)).data;
    expect(v1Detail.snapshot.acceptance_criteria).toEqual(["Export completes within 5 minutes", "All rows are authorized"]);
    expect(v2Detail.snapshot.acceptance_criteria).toEqual([
      "Export completes within 3 minutes",
      "All rows are authorized",
      "Exports are logged",
    ]);
    expect(v2Detail.source_baseline_id).toBe(v1Detail.id);
    expect(v2Detail.source_change_id).toBe(change.id);
    const comparison = compareBaselines(v1Detail, v2Detail);
    const acceptanceDiff = comparison.rows.find((row) => row.field === "acceptance_criteria");
    expect(acceptanceDiff?.changed).toBe(true);
    expect(acceptanceDiff?.before).toContain("5 minutes");
    expect(acceptanceDiff?.after).toContain("3 minutes");
    expect(comparison.changedCount).toBeGreaterThanOrEqual(1);
    evidence.version_view_compare = {
      list: baselinesAfterApprove.items.map((item) => ({
        id: item.id,
        no: item.no,
        state: item.state,
        title: item.title,
        source_baseline_id: item.source_baseline_id ?? null,
        source_change_id: item.source_change_id ?? null,
      })),
      from: {
        id: v1Detail.id,
        no: v1Detail.no,
        state: v1Detail.state,
        snapshot: v1Detail.snapshot,
        acceptance_refs: v1Detail.acceptance_refs,
        allowed_actions: v1Detail.allowed_actions,
      },
      to: {
        id: v2Detail.id,
        no: v2Detail.no,
        state: v2Detail.state,
        snapshot: v2Detail.snapshot,
        acceptance_refs: v2Detail.acceptance_refs,
        allowed_actions: v2Detail.allowed_actions,
      },
      comparison: { changedCount: comparison.changedCount, acceptance_diff: acceptanceDiff ?? null },
    };

    // T-03-C07: event + outbox snapshots at each confirmed transition. Outbox
    // pending proves enqueue only; dispatch/consumption belongs to T-06a.
    evidence.c07_event_outbox = {
      before_confirm: {
        events: (dbBeforeConfirm as ReturnType<typeof dbSnapshot>).events.length,
        outbox: (dbBeforeConfirm as ReturnType<typeof dbSnapshot>).outbox.length,
      },
      after_confirm: {
        events: (dbAfterConfirm as ReturnType<typeof dbSnapshot>).events.map((event) => ({
          id: (event as Record<string, unknown>).id,
          seq: (event as Record<string, unknown>).seq,
          type: (event as Record<string, unknown>).type,
        })),
        outbox: (dbAfterConfirm as ReturnType<typeof dbSnapshot>).outbox,
      },
      before_approve: {
        events: (dbBeforeApprove as ReturnType<typeof dbSnapshot>).events.length,
        outbox: (dbBeforeApprove as ReturnType<typeof dbSnapshot>).outbox.length,
        pending_change_events_unchanged: true,
      },
      after_approve: {
        events: (dbAfterApprove as ReturnType<typeof dbSnapshot>).events.map((event) => ({
          id: (event as Record<string, unknown>).id,
          seq: (event as Record<string, unknown>).seq,
          type: (event as Record<string, unknown>).type,
        })),
        outbox: (dbAfterApprove as ReturnType<typeof dbSnapshot>).outbox,
      },
      outbox_semantics: "pending only proves enqueue; dispatch/consumption is outside T-03b scope",
    };

    // Repeating the decision with the old If-Match must conflict without extra rows.
    const repeatDecide = await expectApiError(
      clients.reviewer1.decideChange(
        change.id,
        "approve",
        { type: "file", ref: "duplicate-approval" },
        { ifMatch: pending.data.rev },
      ),
      409,
      "REV_CONFLICT",
    );
    evidence.repeat_decide = { status: repeatDecide.status, code: repeatDecide.code, trace_id: repeatDecide.traceId };

    // C03: rejection leaves the pointer unchanged and emits no event/outbox.
    const change2 = (
      await clients.owner.createChange({
        scope,
        requirement_id: reqId,
        from_id: baselineV2.id,
        reason: "Rejected scope expansion",
        delta: { scope_boundary: "All workspaces with admin export" },
        impact: { ...changeImpact, affected_duration: "4 days" },
      })
    ).data;
    const c2Assess = await clients.owner.updateChange(change2.id, { state: "assessing" }, { ifMatch: change2.rev });
    const c2Pending = await clients.owner.updateChange(change2.id, { state: "pending_confirm" }, { ifMatch: c2Assess.data.rev });
    const dbAfterChange2Pending = dbSnapshot(reqId);
    evidence.db_after_change2_pending = dbAfterChange2Pending;
    expect((dbAfterChange2Pending as typeof dbAfterApprove).events).toEqual((dbAfterApprove as typeof dbAfterApprove).events);
    expect((dbAfterChange2Pending as typeof dbAfterApprove).outbox).toEqual((dbAfterApprove as typeof dbAfterApprove).outbox);

    const agentReject = await captureApiError(
      clients.agent.decideChange(change2.id, "reject", { type: "file", ref: "agent-reject" }, { ifMatch: c2Pending.data.rev }),
    );
    evidence.agent_reject_attempt = {
      actor: "unreadable_agent_control",
      expected: "404 NOT_FOUND",
      actual: agentReject,
    };
    const agentRejectViolation = notFoundViolation("unreadable agent change reject", agentReject);
    if (agentRejectViolation) contractViolations.push(agentRejectViolation);

    if (readableAgentReady) {
      const readableChange2Detail = (await clients.agentReadable.getChange(change2.id)).data;
      expect(readableChange2Detail.id).toBe(change2.id);
      expect(readableChange2Detail.allowed_actions ?? []).not.toContain("decide");
      const dbBeforeReadableReject = dbSnapshot(reqId);
      const auditBeforeReadableReject = auditRows(change2.id);
      const readableReject = await captureApiError(
        clients.agentReadable.decideChange(
          change2.id,
          "reject",
          { type: "file", ref: "readable-agent-reject" },
          { ifMatch: c2Pending.data.rev },
        ),
      );
      const readableRejectViolation = humanRequiredViolation("readable agent change reject", readableReject);
      if (readableRejectViolation) contractViolations.push(readableRejectViolation);
      const dbAfterReadableReject = dbSnapshot(reqId);
      assertNoBusinessSideEffects(dbBeforeReadableReject, dbAfterReadableReject, "readable agent change reject");
      const auditAfterReadableReject = auditRows(change2.id) as AuditRow[];
      const deniedAudit = auditAfterReadableReject.find(
        (row) =>
          row.result === "denied" &&
          row.reason_code === "HUMAN_REQUIRED" &&
          row.actor_id === READABLE_AGENT_ID &&
          row.action === "change.decide",
      );
      expect(deniedAudit, "readable agent change reject writes denied HUMAN_REQUIRED audit").toBeTruthy();
      evidence.readable_agent_change_reject = {
        detail_status: 200,
        change_id: readableChange2Detail.id,
        allowed_actions: readableChange2Detail.allowed_actions,
        expected: "403 HUMAN_REQUIRED",
        actual: readableReject,
        denied_audit: deniedAudit,
        audit_count_before: auditBeforeReadableReject.length,
        audit_count_after: auditAfterReadableReject.length,
        db_unchanged: true,
      };
    } else {
      evidence.readable_agent_change_reject = { skipped: "COLLAB_REAL_AGENT_READABLE_TOKEN not configured" };
    }

    const dbBeforeReject = dbSnapshot(reqId);
    const rejected = await clients.reviewer1.decideChange(
      change2.id,
      "reject",
      { type: "file", ref: "change-rejection-proof" },
      { ifMatch: c2Pending.data.rev },
    );
    expect(rejected.data.state).toBe("rejected");
    expect(rejected.data.to_id).toBeNull();
    expect(rejected.data.baseline_id).toBeUndefined();
    const dbAfterReject = dbSnapshot(reqId);
    expect((dbAfterReject as typeof dbBeforeReject).requirement).toEqual((dbBeforeReject as typeof dbBeforeReject).requirement);
    expect((dbAfterReject as typeof dbBeforeReject).baselines).toHaveLength((dbBeforeReject as typeof dbBeforeReject).baselines.length);
    expect((dbAfterReject as typeof dbBeforeReject).events).toHaveLength((dbBeforeReject as typeof dbBeforeReject).events.length);
    expect((dbAfterReject as typeof dbBeforeReject).outbox).toHaveLength((dbBeforeReject as typeof dbBeforeReject).outbox.length);
    evidence.change_rejected = { state: rejected.data.state, to_id: rejected.data.to_id };
    evidence.db_before_reject = dbBeforeReject;
    evidence.db_after_reject = dbAfterReject;

    // C06 negative: ROLE_UNMAPPED when the gate role has no eligible confirmer.
    const unmappedReq = await createRequirement(`T03B Unmapped Confirmer ${suffix}`, []);
    const unmappedDraft = (
      await clients.owner.createBaseline({
        scope,
        requirement_id: unmappedReq.id,
        snapshot: { ...proposedSnapshot, title: unmappedReq.id },
        target: "baseline_confirmed",
      })
    ).data;
    const unmappedReqNow = (await clients.owner.getRequirement(unmappedReq.id)).data;
    await clients.owner.createReview(
      unmappedReq.id,
      { result: "passed", opinion: "Owner review for unmapped gate role" },
      { ifMatch: unmappedReqNow.rev },
    );
    const unmappedConfirm = await expectApiError(
      clients.owner.confirmBaseline(unmappedDraft.id, { type: "file", ref: "unmapped-proof" }, { ifMatch: unmappedDraft.rev }),
      422,
      "ROLE_UNMAPPED",
    );
    evidence.unmapped_confirmer = {
      requirement_id: unmappedReq.id,
      baseline_id: unmappedDraft.id,
      status: unmappedConfirm.status,
      code: unmappedConfirm.code,
      trace_id: unmappedConfirm.traceId,
      db_snapshot: dbSnapshot(unmappedReq.id),
    };

    // T-03-C06: legal reopen, illegal edge rejection, and retention of audit/business history.
    const reqBeforeC06 = (await clients.owner.getRequirement(reqId)).data;
    expect(reqBeforeC06.state).toBe("draft");
    const transition = (to: string, rev: number, comment?: string) =>
      rawRequest(
        "owner",
        "POST",
        `/requirements/${reqId}/transition`,
        { to, ...(comment ? { comment } : {}) },
        {
          "If-Match": String(rev),
          "Idempotency-Key": `t03b-transition-${to}-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        },
      );
    const toBaselineConfirmed = await transition("baseline_confirmed", reqBeforeC06.rev);
    expect(toBaselineConfirmed.status, `transition to baseline_confirmed: ${JSON.stringify(toBaselineConfirmed.body)}`).toBe(200);
    const reqAtBaselineConfirmed = toBaselineConfirmed.body.data as { state: string; rev: number };
    expect(reqAtBaselineConfirmed.state).toBe("baseline_confirmed");
    const toDevelopment = await transition("in_development", reqAtBaselineConfirmed.rev);
    expect(toDevelopment.status, `transition to in_development: ${JSON.stringify(toDevelopment.body)}`).toBe(200);
    const reqAtDevelopment = toDevelopment.body.data as { state: string; rev: number };
    expect(reqAtDevelopment.state).toBe("in_development");

    // T-03-C06 / contract §6.11 Stage gates: the pinned template requires a
    // baseline_review gate (countersign_mode=all) before closing. The owner is
    // the actual executor and is not in the reviewer roster, so separation of
    // duties holds while reviewer1 and reviewer2 cast the two human pass votes.
    const gateSubmitted = await rawRequest(
      "owner",
      "POST",
      "/gates",
      {
        scope,
        subject: { kind: "requirement", id: reqId },
        stage: "baseline_review",
        proof: { type: "file", ref: "baseline-review-proof-v1" },
      },
      { "Idempotency-Key": `t03b-gate-submit-${Date.now()}-${Math.random().toString(36).slice(2, 8)}` },
    );
    expect(gateSubmitted.status, `submit baseline_review gate: ${JSON.stringify(gateSubmitted.body)}`).toBe(201);
    const gateRecord = gateSubmitted.body.data as {
      id: string;
      rev: number;
      status: string;
      stage: string;
      round: number;
      submitted_by: string;
      actual_executor_user_id: string;
      roster: Array<{ role: string; users: string[]; mode: string }>;
    };
    expect(gateRecord).toMatchObject({
      stage: "baseline_review",
      round: 1,
      rev: 1,
      status: "pending",
      submitted_by: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1",
      actual_executor_user_id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1",
    });
    expect(
      gateRecord.roster.map((group) => ({ role: group.role, users: group.users, mode: group.mode })),
    ).toEqual([
      {
        role: "reviewer",
        users: ["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3"],
        mode: "all",
      },
    ]);

    type GateVoteResponseData = {
      rev: number;
      status: string;
      result: string;
      actual_checker: string;
      separation_of_duties: boolean;
      event_id: string;
      gate: { rev: number; status: string; votes: unknown[] };
    };
    const voteGate = (actor: "reviewer1" | "reviewer2", rev: number, reason: string) =>
      rawRequest(
        actor,
        "POST",
        `/gates/${gateRecord.id}/vote`,
        { result: "pass", reason },
        {
          "If-Match": String(rev),
          "Idempotency-Key": `t03b-gate-vote-${actor}-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        },
      );
    const firstGateVote = await voteGate("reviewer1", gateRecord.rev, "Reviewer one approves baseline review");
    expect(firstGateVote.status, `reviewer1 baseline_review vote: ${JSON.stringify(firstGateVote.body)}`).toBe(200);
    const firstGateVoteData = firstGateVote.body.data as GateVoteResponseData;
    expect(firstGateVoteData).toMatchObject({
      rev: 2,
      status: "partially_passed",
      result: "pass",
      actual_checker: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2",
      separation_of_duties: true,
    });
    expect(firstGateVoteData.gate.status).toBe("partially_passed");
    expect(firstGateVoteData.gate.votes).toHaveLength(1);
    expect(firstGateVoteData.event_id).toBeTruthy();

    const secondGateVote = await voteGate("reviewer2", firstGateVoteData.rev, "Reviewer two approves baseline review");
    expect(secondGateVote.status, `reviewer2 baseline_review vote: ${JSON.stringify(secondGateVote.body)}`).toBe(200);
    const secondGateVoteData = secondGateVote.body.data as GateVoteResponseData;
    expect(secondGateVoteData).toMatchObject({
      rev: 3,
      status: "passed",
      result: "pass",
      actual_checker: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3",
      separation_of_duties: true,
    });
    expect(secondGateVoteData.gate.status).toBe("passed");
    expect(secondGateVoteData.gate.votes).toHaveLength(2);
    expect(secondGateVoteData.event_id).toBeTruthy();

    const gateDetail = await rawRequest("owner", "GET", `/gates/${gateRecord.id}`, undefined);
    expect(gateDetail.status, `read baseline_review gate: ${JSON.stringify(gateDetail.body)}`).toBe(200);
    const gateDetailData = gateDetail.body.data as {
      id: string;
      stage: string;
      round: number;
      status: string;
      rev: number;
      actual_executor_user_id: string;
    };
    expect(gateDetailData).toMatchObject({
      id: gateRecord.id,
      stage: "baseline_review",
      round: 1,
      status: "passed",
      rev: 3,
      actual_executor_user_id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1",
    });
    evidence.c06_stage_gate = {
      gate_id: gateRecord.id,
      requirement_id: reqId,
      stage: "baseline_review",
      round: 1,
      countersign_mode: "all",
      submitted: {
        id: gateRecord.id,
        rev: 1,
        status: "pending",
        stage: gateRecord.stage,
        round: gateRecord.round,
        submitted_by: gateRecord.submitted_by,
        actual_executor_user_id: gateRecord.actual_executor_user_id,
        roster: gateRecord.roster,
      },
      votes: [
        {
          actor: "reviewer1",
          rev: firstGateVoteData.rev,
          status: firstGateVoteData.status,
          result: firstGateVoteData.result,
          actual_checker: firstGateVoteData.actual_checker,
          separation_of_duties: firstGateVoteData.separation_of_duties,
          event_id: firstGateVoteData.event_id,
        },
        {
          actor: "reviewer2",
          rev: secondGateVoteData.rev,
          status: secondGateVoteData.status,
          result: secondGateVoteData.result,
          actual_checker: secondGateVoteData.actual_checker,
          separation_of_duties: secondGateVoteData.separation_of_duties,
          event_id: secondGateVoteData.event_id,
        },
      ],
      final: gateDetailData,
      precondition: "gate.passed before requirement transition in_development -> closed",
    };

    const toClosed = await transition("closed", reqAtDevelopment.rev, "Closed after review");
    expect(toClosed.status, `transition to closed: ${JSON.stringify(toClosed.body)}`).toBe(200);
    const reqAtClosed = toClosed.body.data as { state: string; rev: number; current_baseline?: string | null };
    expect(reqAtClosed.state).toBe("closed");
    expect(reqAtClosed.current_baseline).toBe(baselineV2.id);

    await waitForNoticeOutboxSettled(reqId);
    const dbBeforeIllegal = dbSnapshot(reqId);
    const notesBeforeIllegal = noteRows(reqId);
    const auditBeforeIllegal = auditRows(reqId);
    const illegalEdge = await transition("done", reqAtClosed.rev);
    expect(illegalEdge.status, `illegal edge closed->done: ${JSON.stringify(illegalEdge.body)}`).toBe(422);
    expect(illegalEdge.body.code).toBe("INVALID_EDGE");
    const illegalTraceId = illegalEdge.body.trace_id as string;
    const reqAfterIllegal = (await clients.owner.getRequirement(reqId)).data;
    expect(reqAfterIllegal.state).toBe("closed");
    expect(reqAfterIllegal.rev).toBe(reqAtClosed.rev);
    expect(noteRows(reqId)).toEqual(notesBeforeIllegal);
    expect(auditRows(reqId)).toEqual(auditBeforeIllegal);
    expect(dbSnapshot(reqId)).toEqual(dbBeforeIllegal);

    const reopen = await transition("in_development", reqAtClosed.rev, "Reopen after verification");
    expect(reopen.status, `legal reopen closed->in_development: ${JSON.stringify(reopen.body)}`).toBe(200);
    const reopenData = reopen.body.data as {
      state: string;
      rev: number;
      current_baseline?: string | null;
      allowed_actions?: string[];
    };
    expect(reopenData.state).toBe("in_development");
    expect(reopenData.rev).toBeGreaterThan(reqAtClosed.rev);
    const reopenTraceId = reopen.body.trace_id as string;
    const reqAfterReopen = (await clients.owner.getRequirement(reqId)).data;
    expect(reqAfterReopen.state).toBe("in_development");
    expect(reqAfterReopen.current_baseline).toBe(baselineV2.id);
    expect(reqAfterReopen.rev).toBe(reopenData.rev);
    const notesAfterReopen = noteRows(reqId) as Array<Record<string, unknown>>;
    const reopenNote = notesAfterReopen.find(
      (note) => note.kind === "transition" && note.body === "Reopen after verification",
    );
    expect(reopenNote, "reopen transition comment retained in collab.note").toBeTruthy();
    const auditAfterReopen = auditRows(reqId) as AuditRow[];
    const reopenAudit = auditAfterReopen.find(
      (row) => row.request_id === reopenTraceId && row.action === "requirement.transition",
    );
    expect(reopenAudit, "reopen writes audited requirement.transition row").toBeTruthy();
    expect(reopenAudit?.result).toBe("success");
    expect(reopenAudit?.actor_type).toBe("user");
    expect(reopenAudit?.actor_id).toBe("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1");
    expect(reopenAudit?.metadata).toMatchObject({
      reopen: true,
      from_state: "closed",
      to_state: "in_development",
      has_comment: true,
    });
    expect(reopenAudit?.metadata.note_id).toBe(reopenNote?.id);
    const dbAfterReopen = dbSnapshot(reqId);
    expect((dbAfterReopen as typeof dbBeforeIllegal).requirement).not.toEqual(
      (dbBeforeIllegal as typeof dbBeforeIllegal).requirement,
    );
    expect((dbAfterReopen as typeof dbBeforeIllegal).baselines).toEqual((dbBeforeIllegal as typeof dbBeforeIllegal).baselines);
    expect((dbAfterReopen as typeof dbBeforeIllegal).changes).toEqual((dbBeforeIllegal as typeof dbBeforeIllegal).changes);
    const eventsBeforeIllegal = (dbBeforeIllegal as typeof dbBeforeIllegal).events as Array<Record<string, unknown>>;
    const eventsAfterReopen = (dbAfterReopen as typeof dbBeforeIllegal).events as Array<Record<string, unknown>>;
    expect(eventsBeforeIllegal.map((event) => event.type)).toEqual([
      "demand.requirement.updated",
      "demand.baseline.confirmed",
      "demand.baseline.confirmed",
      "demand.requirement.transitioned",
      "demand.requirement.transitioned",
      "gate.submitted",
      "gate.partially_passed",
      "gate.passed",
      "demand.requirement.transitioned",
    ]);
    const gateTimelineEvents = eventsBeforeIllegal.filter((event) => String(event.type).startsWith("gate."));
    expect(gateTimelineEvents).toHaveLength(3);
    expect(gateTimelineEvents.map((event) => event.seq)).toEqual([6, 7, 8]);
    expect(gateTimelineEvents[0]?.payload).toMatchObject({
      gate_id: gateRecord.id,
      stage: "baseline_review",
      round: 1,
      status: "pending",
      submitted_by_kind: "user",
      submitted_by_user: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1",
      actual_executor_user_id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1",
    });
    expect(gateTimelineEvents[1]?.id).toBe(firstGateVoteData.event_id);
    expect(gateTimelineEvents[1]?.payload).toMatchObject({
      gate_id: gateRecord.id,
      stage: "baseline_review",
      status: "partially_passed",
      result: "pass",
      actual_checker: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2",
      separation_of_duties: true,
    });
    expect(gateTimelineEvents[2]?.id).toBe(secondGateVoteData.event_id);
    expect(gateTimelineEvents[2]?.payload).toMatchObject({
      gate_id: gateRecord.id,
      stage: "baseline_review",
      status: "passed",
      result: "pass",
      actual_checker: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3",
      separation_of_duties: true,
    });
    expect(eventsAfterReopen).toHaveLength(eventsBeforeIllegal.length + 1);
    const reopenEvent = eventsAfterReopen[eventsAfterReopen.length - 1];
    expect(reopenEvent?.type).toBe("demand.requirement.transitioned");
    expect(reopenEvent?.seq).toBe(10);
    expect(reopenEvent?.payload).toMatchObject({
      action: "transitioned",
      requirement_id: reqId,
      from_state: "closed",
      to_state: "in_development",
      state: "in_development",
      reopen: true,
      state_category: "status_changed",
      note_id: reopenNote?.id,
    });
    expect(reopenEvent?.refs).toMatchObject({ requirement_id: reqId, note_id: reopenNote?.id });
    const outboxBeforeReopen = (dbBeforeIllegal as typeof dbBeforeIllegal).outbox as Array<Record<string, unknown>>;
    const outboxAfterReopen = (dbAfterReopen as typeof dbBeforeIllegal).outbox as Array<Record<string, unknown>>;
    expect(outboxAfterReopen).toHaveLength(outboxBeforeReopen.length + 1);
    const reopenOutboxRows = outboxAfterReopen.filter((row) => row.event_id === reopenEvent?.id);
    expect(reopenOutboxRows).toHaveLength(1);
    expect(reopenOutboxRows[0]).toMatchObject({
      event_id: reopenEvent?.id,
      destination: "notice:aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1",
    });
    const gateEventIds = new Set(gateTimelineEvents.map((event) => event.id));
    const gateOutboxRows = outboxBeforeReopen.filter((row) => gateEventIds.has(row.event_id));
    expect(gateOutboxRows).toHaveLength(3);
    expect(
      gateOutboxRows.every(
        (row) => row.destination === "webhook" && row.status === "pending" && row.attempt === 0,
      ),
    ).toBe(true);
    expect((dbAfterReopen as typeof dbBeforeIllegal).baselines).toHaveLength(3);
    evidence.c06_reopen = {
      path: [
        { from: reqBeforeC06.state, to: reqAtBaselineConfirmed.state, trace_id: toBaselineConfirmed.body.trace_id },
        { from: reqAtBaselineConfirmed.state, to: reqAtDevelopment.state, trace_id: toDevelopment.body.trace_id },
        {
          gate: "baseline_review",
          gate_id: gateRecord.id,
          status: gateDetailData.status,
          rev: gateDetailData.rev,
        },
        { from: reqAtDevelopment.state, to: reqAtClosed.state, trace_id: toClosed.body.trace_id },
        { from: reqAtClosed.state, to: reopenData.state, trace_id: reopenTraceId, reopen: true },
      ],
      requirement_before: reqBeforeC06,
      requirement_after: reqAfterReopen,
      stage_gate: evidence.c06_stage_gate,
      illegal_edge: {
        from: "closed",
        to: "done",
        status: illegalEdge.status,
        code: illegalEdge.body.code,
        trace_id: illegalTraceId,
        requirement_unchanged: true,
        notes_unchanged: true,
        audit_unchanged: true,
        business_rows_unchanged: true,
      },
      audit_marker: reopenAudit,
      audit_row_count_before_illegal: auditBeforeIllegal.length,
      audit_row_count_after_reopen: auditAfterReopen.length,
      note: reopenNote,
      history_retention: {
        prior_baselines: ((dbAfterReopen as typeof dbBeforeIllegal).baselines as Array<Record<string, unknown>>).map((b) => ({
          id: b.id,
          state: b.state,
          no: b.no,
        })),
        prior_changes: ((dbAfterReopen as typeof dbBeforeIllegal).changes as Array<Record<string, unknown>>).map((c) => ({
          id: c.id,
          state: c.state,
        })),
        notes: notesAfterReopen,
        business_timeline_events_appended: 1,
        reopen_event: reopenEvent ?? null,
        reopen_outbox_rows: reopenOutboxRows,
      },
      audit_vs_business_timeline:
        "audit_event records requirement.transition with metadata.reopen=true; collab.event/outbox also appends one demand.requirement.transitioned event with reopen=true and its notice outbox row",
    };

    const eventsRequired = process.env.COLLAB_REAL_EVENTS_REQUIRED === "1";
    const scopeQuery = `scope_kind=project&tenant_id=${TENANT_ID}&workspace_id=${WORKSPACE_ID}&project_id=${PROJECT_ID}`;
    const eventsResponse = await fetch(
      `${BASE_URL}/api/collab/v1/events?${scopeQuery}&entity=${encodeURIComponent(`requirement:${reqId}`)}`,
      { headers: { Authorization: `Bearer ${TOKENS.owner}`, "X-Tenant-ID": TENANT_ID, "X-Workspace-ID": WORKSPACE_ID } },
    );
    const eventsText = await eventsResponse.text();
    let eventsParsed: Record<string, unknown> | null = null;
    if (eventsResponse.status === 200) {
      try {
        eventsParsed = JSON.parse(eventsText) as Record<string, unknown>;
      } catch {
        eventsParsed = null;
      }
      expect(Array.isArray(eventsParsed?.items), "GET /events returns {items, next_cursor, trace_id}").toBe(true);
    }
    const eventsEndpoint: Record<string, unknown> = {
      expected_status: 200,
      actual_status: eventsResponse.status,
      query: `entity=requirement:${reqId}`,
      response_body: eventsResponse.status === 200 ? undefined : eventsText.slice(0, 300),
      parsed_summary:
        eventsParsed && Array.isArray(eventsParsed.items)
          ? {
              items: eventsParsed.items.length,
              event_ids: (eventsParsed.items as Array<Record<string, unknown>>).slice(0, 5).map((item) => item.event_id),
              next_cursor: eventsParsed.next_cursor,
              trace_id: eventsParsed.trace_id,
            }
          : undefined,
      required_in_this_run: eventsRequired,
    };
    evidence.events_endpoint = eventsEndpoint;
    if (eventsResponse.status === 200) {
      // M8 / Unverified-B: requirement history must be filtered with
      // entity=requirement:<uuid>. A second requirement in the same scope
      // proves that the filter is not just returning the whole project scope.
      const isolationTitle = `T03B History Isolation ${suffix}`;
      const isolatedReq = await createRequirement(isolationTitle, [
        {
          role: "reviewer",
          users: ["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3"],
        },
      ]);
      const isolatedDraft = (
        await clients.owner.createBaseline({
          scope,
          requirement_id: isolatedReq.id,
          snapshot: { ...proposedSnapshot, title: isolationTitle },
          target: "baseline_confirmed",
        })
      ).data;
      const isolatedReq1 = (await clients.reviewer1.getRequirement(isolatedReq.id)).data;
      await clients.reviewer1.createReview(
        isolatedReq.id,
        { result: "passed", opinion: "Isolation reviewer one passed" },
        { ifMatch: isolatedReq1.rev },
      );
      const isolatedReq2 = (await clients.reviewer2.getRequirement(isolatedReq.id)).data;
      await clients.reviewer2.createReview(
        isolatedReq.id,
        { result: "passed", opinion: "Isolation reviewer two passed" },
        { ifMatch: isolatedReq2.rev },
      );
      const isolatedConfirmed = await clients.reviewer1.confirmBaseline(
        isolatedDraft.id,
        { type: "file", ref: "isolation-proof" },
        { ifMatch: isolatedDraft.rev },
      );
      expect(isolatedConfirmed.data.event_id).toBeTruthy();

      const mainEventsResult = await clients.owner.listEvents({ requirementId: reqId, scope });
      const mainEvents = mainEventsResult.items;
      const mainEventIds = mainEvents.map((event) => event.event_id);
      const expectedMainEventIds = eventsAfterReopen.map((event) => event.id as string);
      expect(mainEventIds).toHaveLength(10);
      expect(new Set(mainEventIds)).toEqual(new Set(expectedMainEventIds));
      expect(mainEvents.map((event) => event.seq)).toEqual([1, 2, 3, 4, 5, 6, 7, 8, 9, 10]);
      expect(mainEvents.map((event) => event.type)).toEqual([
        "demand.requirement.updated",
        "demand.baseline.confirmed",
        "demand.baseline.confirmed",
        "demand.requirement.transitioned",
        "demand.requirement.transitioned",
        "gate.submitted",
        "gate.partially_passed",
        "gate.passed",
        "demand.requirement.transitioned",
        "demand.requirement.transitioned",
      ]);
      expect(mainEvents.every((event) => event.stream_id === `requirement:${reqId}`)).toBe(true);
      expect(mainEvents.some((event) => event.refs?.requirement_id === isolatedReq.id)).toBe(false);
      expect(mainEventIds).not.toContain(isolatedConfirmed.data.event_id);

      const isolatedEventsResult = await clients.owner.listEvents({
        entity: `requirement:${isolatedReq.id}`,
        scope,
      });
      const isolatedEventsSnapshot = (dbSnapshot(isolatedReq.id) as { events: Array<Record<string, unknown>> }).events;
      expect(isolatedEventsSnapshot).toHaveLength(2);
      expect(isolatedEventsSnapshot.map((event) => event.type)).toEqual([
        "demand.requirement.updated",
        "demand.baseline.confirmed",
      ]);
      expect(isolatedEventsResult.items.map((event) => event.event_id)).toEqual(
        isolatedEventsSnapshot.map((event) => event.id as string),
      );

      const ownerEventsRequest = [...exchanges]
        .reverse()
        .find(
          (exchange) =>
            exchange.actor === "owner" &&
            exchange.method === "GET" &&
            exchange.path.startsWith("/events") &&
            exchange.path.includes(`entity=requirement%3A${reqId}`),
        );
      expect(ownerEventsRequest, "client listEvents sends entity=requirement:<uuid>").toBeTruthy();
      expect(ownerEventsRequest?.path).not.toContain("requirement_id=");

      let readableAgentEvents:
        | { status: number; event_ids: string[]; stream_ids: Array<string | undefined> }
        | undefined;
      if (readableAgentReady) {
        const readableEvents = await clients.agentReadable.listEvents({ requirementId: reqId, scope });
        readableAgentEvents = {
          status: 200,
          event_ids: readableEvents.items.map((event) => event.event_id),
          stream_ids: readableEvents.items.map((event) => event.stream_id),
        };
        expect(new Set(readableAgentEvents.event_ids)).toEqual(new Set(expectedMainEventIds));
        expect(readableAgentEvents.event_ids).not.toContain(isolatedConfirmed.data.event_id);
      }
      const unreadableEventsError = await captureApiError(
        clients.agent.listEvents({ requirementId: reqId, scope }),
      );
      expect(unreadableEventsError).toMatchObject({ threw: true, status: 403, code: "DENIED" });

      eventsEndpoint.filtering = {
        main_event_ids: mainEventIds,
        main_event_seqs: mainEvents.map((event) => event.seq),
        main_event_types: mainEvents.map((event) => event.type),
        main_stream_ids: mainEvents.map((event) => event.stream_id),
        rejected_change_added_no_event:
          (dbAfterReject as typeof dbBeforeReject).events.length ===
          (dbBeforeReject as typeof dbBeforeReject).events.length,
        isolated_requirement_id: isolatedReq.id,
        isolated_create_event_id: isolatedEventsSnapshot[0]?.id,
        isolated_event_id: isolatedConfirmed.data.event_id,
        isolated_event_absent_from_main: true,
        isolated_query_event_ids: isolatedEventsResult.items.map((event) => event.event_id),
        client_request_path: ownerEventsRequest?.path,
        readable_agent_events: readableAgentEvents,
        unreadable_agent_control: unreadableEventsError,
      };
      evidence.unverified_b = {
        status: "executed",
        endpoint_status: eventsResponse.status,
        passed: true,
        main_event_ids: mainEventIds,
        isolated_event_id: isolatedConfirmed.data.event_id,
        readable_agent_events: readableAgentEvents,
        unreadable_agent_control: unreadableEventsError,
      };
    } else {
      evidence.unverified_b = {
        status: "pending_t13a_composition_sha",
        endpoint_status: eventsResponse.status,
        passed: false,
      };
      if (eventsRequired) {
        contractViolations.push(`GET /events: expected 200, got ${eventsResponse.status}`);
      }
    }

    evidence.unverified_a = readableAgentReady
      ? {
          status: "executed_in_this_run",
          readable_agent_id: READABLE_AGENT_ID,
          policies: evidence.readable_agent_policies,
          baseline_confirm: evidence.readable_agent_baseline,
          change_approve: evidence.readable_agent_change_approve,
          change_reject: evidence.readable_agent_change_reject,
          unreadable_control: {
            baseline_confirm: evidence.agent_confirm,
            change_approve: evidence.agent_decide,
            change_reject: evidence.agent_reject_attempt,
          },
        }
      : { status: "pending_readable_agent_token" };

    evidence.exchanges = exchanges;
    evidence.contract_violations = contractViolations;
    evidence.finished_at = new Date().toISOString();
    const outPath = process.env.COLLAB_REAL_EVIDENCE_OUT;
    if (outPath) writeFileSync(outPath, `${JSON.stringify(evidence, null, 2)}\n`);

    expect(contractViolations, "server contract gaps discovered by real integration").toEqual([]);
  }, 120_000);
});
