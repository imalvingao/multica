// @vitest-environment node
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { CollabApiError, CollabClient, isCollabError, type CollabRequest, type CollabTransport } from "./client";
import { buildChangeDelta, deriveBaselineGate } from "./index";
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
} as const;
type Actor = keyof typeof TOKENS;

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

function humanRequiredViolation(label: string, result: CapturedApiError): string | null {
  if (result.threw && result.status === 403 && result.code === "HUMAN_REQUIRED") return null;
  const actual = result.threw ? `${result.status} ${result.code}` : "success";
  return `${label}: expected 403 HUMAN_REQUIRED, got ${actual}`;
}

const describeReal = BASE_URL && TENANT_ID && WORKSPACE_ID && PROJECT_ID && Object.values(TOKENS).every(Boolean) ? describe : describe.skip;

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
              baseline_confirmed: true,
              editable_fields: ["title"],
              visible_fields: [],
            },
          ],
          edges: [{ from: "draft", to: "baseline_confirmed", label: "Confirm baseline", required_fields: [], defaults: {}, editable_fields: [] }],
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
    evidence.db_before_confirm = dbSnapshot(reqId);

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

    // C07: agent direct confirm -> HUMAN_REQUIRED, no side effects.
    const agentConfirm = await captureApiError(
      clients.agent.confirmBaseline(secondDraft.id, { type: "file", ref: "agent-proof" }, { ifMatch: secondDraft.rev }),
    );
    evidence.agent_confirm = {
      expected: "403 HUMAN_REQUIRED",
      actual: agentConfirm,
    };
    const agentConfirmViolation = humanRequiredViolation("agent baseline confirm", agentConfirm);
    if (agentConfirmViolation) contractViolations.push(agentConfirmViolation);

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

    // Stale If-Match must conflict without side effects.
    const stalePatch = await expectApiError(
      clients.owner.updateChange(change.id, { reason: "stale edit" }, { ifMatch: change.rev }),
      409,
      "REV_CONFLICT",
    );
    evidence.stale_change_patch = { status: stalePatch.status, code: stalePatch.code, trace_id: stalePatch.traceId };

    // C07: agent direct decide -> HUMAN_REQUIRED.
    const agentDecide = await captureApiError(
      clients.agent.decideChange(change.id, "approve", { type: "file", ref: "agent-approval" }, { ifMatch: pending.data.rev }),
    );
    evidence.agent_decide = {
      expected: "403 HUMAN_REQUIRED",
      actual: agentDecide,
    };
    const agentDecideViolation = humanRequiredViolation("agent change approve", agentDecide);
    if (agentDecideViolation) contractViolations.push(agentDecideViolation);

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
    evidence.db_after_approve = dbSnapshot(reqId);
    evidence.baseline_v1_after_approve = { id: baselineV1After.id, state: baselineV1After.state, no: baselineV1After.no };
    evidence.baseline_v2_after_approve = { id: baselineV2.id, state: baselineV2.state, no: baselineV2.no, source_baseline_id: baselineV2.source_baseline_id, source_change_id: baselineV2.source_change_id };
    evidence.requirement_after_approve = requirementAfterApprove;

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
    const agentReject = await captureApiError(
      clients.agent.decideChange(change2.id, "reject", { type: "file", ref: "agent-reject" }, { ifMatch: c2Pending.data.rev }),
    );
    evidence.agent_reject_attempt = {
      expected: "403 HUMAN_REQUIRED",
      actual: agentReject,
    };
    const agentRejectViolation = humanRequiredViolation("agent change reject", agentReject);
    if (agentRejectViolation) contractViolations.push(agentRejectViolation);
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

    const eventsResponse = await fetch(
      `${BASE_URL}/api/collab/v1/events?scope_kind=project&tenant_id=${TENANT_ID}&workspace_id=${WORKSPACE_ID}&project_id=${PROJECT_ID}`,
      { headers: { Authorization: `Bearer ${TOKENS.owner}`, "X-Tenant-ID": TENANT_ID, "X-Workspace-ID": WORKSPACE_ID } },
    );
    const eventsText = await eventsResponse.text();
    evidence.events_endpoint = {
      expected_status: 200,
      actual_status: eventsResponse.status,
      response_body: eventsText.slice(0, 300),
    };
    if (eventsResponse.status !== 200) {
      contractViolations.push(`GET /events: expected 200, got ${eventsResponse.status}`);
    }

    evidence.exchanges = exchanges;
    evidence.contract_violations = contractViolations;
    evidence.finished_at = new Date().toISOString();
    const outPath = process.env.COLLAB_REAL_EVIDENCE_OUT;
    if (outPath) writeFileSync(outPath, `${JSON.stringify(evidence, null, 2)}\n`);

    expect(contractViolations, "server contract gaps discovered by real integration").toEqual([]);
  }, 120_000);
});
