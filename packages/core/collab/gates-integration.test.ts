// @vitest-environment node
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import {
  AGENT_TOKEN,
  IDS,
  LIVE_BASE_URL,
  LIVE_DATABASE_URL,
  LiveGateContext,
  PROJECT_SCOPE,
  expectApiError,
  expectRawError,
  gateDef,
  proofOf,
  type RawResponse,
  type ScenarioEvidence,
} from "./test/gates-integration-harness";
import {
  GATE_RECORD_RESULTS,
  GATE_SOD_OVERRIDE_BASIS,
  type GateRecord,
} from "./gates";

/**
 * Live stage gate integration suite: T-11-C01..C06 @11b-J against the real
 * T-11a server commit over an isolated PostgreSQL database. Env-gated: the
 * suite is skipped unless both LIVE_BASE_URL and LIVE_DATABASE_URL are set.
 */
const describeLive = LIVE_BASE_URL && LIVE_DATABASE_URL ? describe : describe.skip;

const UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

function sortedIds(records: GateRecord[]): string[] {
  return records.map((record) => record.id).sort();
}

function eventTypes(events: Array<Record<string, unknown>>): string[] {
  return events.map((event) => String(event.type));
}

function eventSeq(event: Record<string, unknown>): number {
  return Number(event.seq);
}

function eventPayload(event: Record<string, unknown>): Record<string, unknown> {
  return (event.payload ?? {}) as Record<string, unknown>;
}

function eventRefs(event: Record<string, unknown>): Record<string, unknown> {
  return (event.refs ?? {}) as Record<string, unknown>;
}

function listQuery(extra: Record<string, string>): string {
  const params = new URLSearchParams({
    scope_kind: "project",
    tenant_id: IDS.tenantA,
    workspace_id: IDS.wsA1,
    project_id: IDS.projA1,
    ...extra,
  });
  return `/gates?${params.toString()}`;
}

function expectUniqueEventIds(events: Array<Record<string, unknown>>): void {
  const ids = events.map((event) => String(event.id));
  expect(new Set(ids).size).toBe(events.length);
  for (const id of ids) expect(id).toMatch(UUID_RE);
  for (let i = 1; i < events.length; i += 1) {
    expect(eventSeq(events[i]!)).toBeGreaterThan(eventSeq(events[i - 1]!));
  }
}

function expectRawBodyError(
  res: RawResponse,
  status: number,
  code: string,
  field?: string,
): Record<string, unknown> {
  return expectRawError(res, status, code, field);
}

describeLive("collab stage gate live integration @11b-J", () => {
  let ctx!: LiveGateContext;

  beforeAll(async () => {
    ctx = new LiveGateContext();
    await ctx.start();
  });

  afterAll(async () => {
    if (ctx) await ctx.stop();
  });

  it("T-11-C01@11b-J submits a stage gate snapshot with frozen config and roster", async () => {
    const scenario = ctx.beginScenario(
      "T-11-C01@11b-J",
      "Submit stage gate with frozen template config, roster, submitter and event",
    );
    const tpl = await ctx.createActiveTemplate(ctx.tag("c01"), [
      gateDef("arch_review", {
        name: "Architecture review",
        roles: ["tech_manager", "dev_lead"],
        countersign_mode: "all",
        evidence_required: true,
        return_to: "previous",
      }),
      gateDef("development", {
        name: "Development",
        roles: ["engineer"],
        evidence_required: false,
      }),
    ]);
    scenario.artifacts.template = {
      id: tpl.id,
      type: tpl.type,
      version: tpl.version,
      rev: tpl.rev,
    };

    const req = await ctx.createRequirement(IDS.memberA, tpl.type, "C01", [
      { role: "tech_manager", users: [IDS.leadA] },
      { role: "dev_lead", users: [IDS.adminA] },
      { role: "engineer", users: [IDS.memberA] },
    ]);
    scenario.artifacts.requirement_id = req.id;

    const gate = await ctx.submit(
      IDS.memberA,
      req.id,
      "arch_review",
      "synthetic://c01-architecture",
    );
    scenario.artifacts.gate_id = gate.id;
    ctx.step(scenario, "memberA submits arch_review with proof", {
      gate_id: gate.id,
      status: gate.status,
      round: gate.round,
    });

    expect(gate.id).toMatch(UUID_RE);
    expect(gate).toMatchObject({
      status: "pending",
      source: "votes",
      round: 1,
      stage: "arch_review",
      name: "Architecture review",
      template_id: tpl.id,
      template_version: tpl.version,
      template_rev: tpl.rev,
      submitted_by_kind: "user",
      submitted_by_user: IDS.memberA,
      actual_executor_user_id: IDS.memberA,
      return_to: "",
      returned_stage: "",
      next_executable_stage: "arch_review",
      decided_by: null,
      decided_at: null,
      previous_gate_id: null,
    });
    expect(gate.config).toMatchObject({
      stage: "arch_review",
      name: "Architecture review",
      enabled: true,
      roles: ["tech_manager", "dev_lead"],
      countersign_mode: "all",
      evidence_required: true,
      allow_exempt: false,
      separation_of_duties: true,
      return_to: "previous",
      stage_order: ["arch_review", "development"],
    });
    expect(gate.roster.map((role) => role.role)).toEqual(["tech_manager", "dev_lead"]);
    expect(gate.roster[0]).toMatchObject({
      role: "tech_manager",
      users: [IDS.leadA],
      mode: "all",
    });
    expect(gate.roster[1]).toMatchObject({
      role: "dev_lead",
      users: [IDS.adminA],
      mode: "all",
    });
    expect(gate.votes).toEqual([]);
    expect(gate.checkers).toEqual([IDS.leadA, IDS.adminA]);
    expect(gate.proof).toMatchObject({
      type: "text",
      ref: "synthetic://c01-architecture",
    });
    expect(gate.allowed_actions).not.toContain("vote");

    const leadDetail = await ctx.get(IDS.leadA, gate.id);
    expect(leadDetail.status).toBe("pending");
    expect(leadDetail.allowed_actions).toContain("vote");
    const memberDetail = await ctx.get(IDS.memberA, gate.id);
    expect(memberDetail.status).toBe("pending");
    expect(memberDetail.allowed_actions).not.toContain("vote");
    ctx.step(scenario, "detail allowed_actions reflect checker eligibility", {
      leadA: leadDetail.allowed_actions,
      memberA: memberDetail.allowed_actions,
    });

    const snap = await ctx.snapshotRequirement(req.id);
    const gates = snap["gates"] as Array<Record<string, unknown>>;
    const events = snap["gate_events"] as Array<Record<string, unknown>>;
    expect(gates).toHaveLength(1);
    expect(gates[0]).toMatchObject({
      id: gate.id,
      stage: "arch_review",
      round: 1,
      status: "pending",
      source: "votes",
      template_id: tpl.id,
      created_by_kind: "user",
      submitted_by_user: IDS.memberA,
      actual_executor_user_id: IDS.memberA,
    });
    expect(Number(gates[0]!["template_version"])).toBe(tpl.version);
    expect(Number(gates[0]!["template_rev"])).toBe(tpl.rev);
    expect(gates[0]!["snapshot"]).toMatchObject({
      stage: "arch_review",
      roles: ["tech_manager", "dev_lead"],
      countersign_mode: "all",
      evidence_required: true,
      allow_exempt: false,
      separation_of_duties: true,
      return_to: "previous",
      stage_order: ["arch_review", "development"],
    });
    expect(eventTypes(events)).toEqual(["gate.submitted"]);
    expectUniqueEventIds(events);
    expect(eventRefs(events[0]!)).toMatchObject({
      gate_id: gate.id,
      subject_kind: "requirement",
      subject_id: req.id,
      stage: "arch_review",
      round: 1,
    });
    expect(eventPayload(events[0]!)).toMatchObject({
      gate_id: gate.id,
      stage: "arch_review",
      round: 1,
      status: "pending",
      source: "votes",
      exempt: false,
      submitted_by_kind: "user",
      submitted_by_user: IDS.memberA,
      actual_executor_user_id: IDS.memberA,
      template_id: tpl.id,
    });
    scenario.artifacts.db_before_after = snap;
    ctx.step(scenario, "DB snapshot and gate.submitted event verified", {
      gates: gates.length,
      events: eventTypes(events),
      event_ids: events.map((event) => event.id),
    });
    ctx.finish(scenario);
  });

  it("T-11-C02@11b-J validates evidence, whole-gate exemption, stage order and duplicates", async () => {
    const scenario = ctx.beginScenario(
      "T-11-C02@11b-J",
      "Evidence before exemption, whole-gate exemption, disabled/unconfigured stage, stage order and duplicate active gate",
    );
    const tpl = await ctx.createActiveTemplate(ctx.tag("c02"), [
      gateDef("waivable", {
        name: "Waivable review",
        roles: ["product_manager"],
        evidence_required: true,
        allow_exempt: true,
      }),
      gateDef("disabled_stage", {
        name: "Disabled review",
        roles: ["product_manager"],
        enabled: false,
      }),
      gateDef("after_waive", {
        name: "After waive",
        roles: ["product_manager"],
        evidence_required: false,
      }),
    ]);
    const req = await ctx.createRequirement(IDS.memberA, tpl.type, "C02", [
      { role: "product_manager", users: [IDS.leadA] },
    ]);
    scenario.artifacts.requirement_id = req.id;

    const missingEvidence = await expectApiError(
      ctx.submit(IDS.memberA, req.id, "waivable"),
      422,
      "EVIDENCE_REQUIRED",
    );
    ctx.step(scenario, "waivable without evidence rejected before exemption", {
      code: "EVIDENCE_REQUIRED",
      trace_id: (missingEvidence.body as Record<string, unknown> | undefined)?.trace_id,
    });
    const afterSnapMissing = await ctx.snapshotRequirement(req.id);
    expect(afterSnapMissing["gates"]).toEqual([]);
    expect(afterSnapMissing["gate_events"]).toEqual([]);

    const priorBlocked = await expectApiError(
      ctx.submit(IDS.memberA, req.id, "after_waive", "synthetic://c02-after"),
      422,
      "INVALID_EDGE",
    );
    expect(priorBlocked.message).toContain("前序阶段尚未通过");

    const disabled = await expectApiError(
      ctx.submit(IDS.memberA, req.id, "disabled_stage", "synthetic://c02-disabled"),
      422,
      "INVALID_EDGE",
    );
    expect(disabled.message).toContain("is disabled in the pinned template");
    const unconfigured = await expectApiError(
      ctx.submit(IDS.memberA, req.id, "not_a_gate", "synthetic://c02-unknown"),
      422,
      "INVALID_EDGE",
    );
    expect(unconfigured.message).toContain("is not configured as a stage gate");
    ctx.step(scenario, "disabled, unconfigured and out-of-order submissions rejected", {
      prior: priorBlocked.message,
      disabled: disabled.message,
      unconfigured: unconfigured.message,
    });

    const exempt = await ctx.submit(
      IDS.memberA,
      req.id,
      "waivable",
      "synthetic://c02-waivable",
    );
    scenario.artifacts.exempt_gate_id = exempt.id;
    expect(exempt).toMatchObject({
      status: "exempt",
      source: "exempt",
      basis: "template_allow_exempt",
      exempt: true,
      round: 1,
      stage: "waivable",
      submitted_by_kind: "user",
      submitted_by_user: IDS.memberA,
      actual_executor_user_id: IDS.memberA,
      next_executable_stage: "after_waive",
      decided_by: null,
      decided_at: null,
    });
    expect(exempt.roster).toEqual([]);
    expect(exempt.checkers).toEqual([]);
    expect(exempt.votes).toEqual([]);
    expect(exempt.roles).toEqual([]);
    ctx.step(scenario, "waivable stage exempted by template configuration", {
      gate_id: exempt.id,
      source: exempt.source,
      basis: exempt.basis,
      next_executable_stage: exempt.next_executable_stage,
    });

    const afterGate = await ctx.submit(
      IDS.memberA,
      req.id,
      "after_waive",
      "synthetic://c02-after",
    );
    scenario.artifacts.after_gate_id = afterGate.id;
    expect(afterGate).toMatchObject({
      status: "pending",
      source: "votes",
      round: 1,
      stage: "after_waive",
      next_executable_stage: "after_waive",
    });
    expect(afterGate.roster.map((role) => role.role)).toEqual(["product_manager"]);

    const duplicate = await expectApiError(
      ctx.submit(IDS.memberA, req.id, "after_waive", "synthetic://c02-duplicate"),
      422,
      "INVALID_EDGE",
    );
    expect(duplicate.message).toContain("in-flight");

    const passed = await ctx.vote(
      IDS.leadA,
      afterGate.id,
      afterGate.rev,
      "pass",
      { proof: proofOf("synthetic://c02-vote") },
    );
    expect(passed.status).toBe("passed");
    expect(passed.next_executable_stage).toBe("");
    expect(passed.votes).toHaveLength(1);
    ctx.step(scenario, "after_waive passes and clears next executable stage", {
      gate_id: passed.id,
      status: passed.status,
      next_executable_stage: passed.next_executable_stage,
    });

    const snap = await ctx.snapshotRequirement(req.id);
    const gates = snap["gates"] as Array<Record<string, unknown>>;
    const votes = snap["votes"] as Array<Record<string, unknown>>;
    const events = snap["gate_events"] as Array<Record<string, unknown>>;
    expect(gates).toHaveLength(2);
    expect(gates[0]).toMatchObject({
      id: exempt.id,
      status: "exempt",
      source: "exempt",
      basis: "template_allow_exempt",
      decided_by: null,
      decided_at: null,
    });
    expect(gates[1]).toMatchObject({
      id: afterGate.id,
      status: "passed",
      next_executable_stage: "",
    });
    expect(votes).toHaveLength(1);
    expect(eventTypes(events)).toEqual(["gate.exempted", "gate.submitted", "gate.passed"]);
    expectUniqueEventIds(events);
    expect(eventPayload(events[0]!)).toMatchObject({
      gate_id: exempt.id,
      status: "exempt",
      source: "exempt",
      basis: "template_allow_exempt",
      exempt: true,
    });
    expect(eventPayload(events[1]!)).toMatchObject({
      gate_id: afterGate.id,
      stage: "after_waive",
      status: "pending",
      exempt: false,
    });
    expect(eventPayload(events[2]!)).toMatchObject({
      gate_id: afterGate.id,
      status: "passed",
    });
    scenario.artifacts.db_after = snap;
    ctx.step(scenario, "DB rows and event sequence verified; failed attempts wrote nothing", {
      gates: gates.length,
      events: eventTypes(events),
      event_ids: events.map((event) => event.id),
    });
    ctx.finish(scenario);
  });

  it("T-11-C03@11b-J runs countersign return/resubmit, passes stages and rejects", async () => {
    const scenario = ctx.beginScenario(
      "T-11-C03@11b-J",
      "Countersign partial/pass, duplicate/stale/reason validation, return, resubmit, next stage and rejection",
    );
    const tpl = await ctx.createActiveTemplate(ctx.tag("c03"), [
      gateDef("design_review", {
        name: "Design review",
        roles: ["tech_manager", "dev_lead"],
        countersign_mode: "all",
        evidence_required: true,
        return_to: "current",
      }),
      gateDef("development_check", {
        name: "Development check",
        roles: ["engineer"],
        evidence_required: false,
      }),
    ]);
    const req = await ctx.createRequirement(IDS.memberA, tpl.type, "C03", [
      { role: "tech_manager", users: [IDS.leadA] },
      { role: "dev_lead", users: [IDS.adminA] },
      { role: "engineer", users: [IDS.memberA] },
    ]);
    scenario.artifacts.requirement_id = req.id;

    const round1 = await ctx.submit(
      IDS.memberA,
      req.id,
      "design_review",
      "synthetic://c03-design-v1",
    );
    scenario.artifacts.round1_gate_id = round1.id;
    expect(round1).toMatchObject({ status: "pending", round: 1, rev: 1 });

    const blockedNext = await expectApiError(
      ctx.submit(IDS.adminA, req.id, "development_check"),
      422,
      "INVALID_EDGE",
    );
    expect(blockedNext.message).toContain("prior stage gate \"design_review\" has not passed");

    const partial = await ctx.vote(IDS.leadA, round1.id, 1, "pass", {
      reason: "design lead pass",
    });
    expect(partial).toMatchObject({
      status: "partially_passed",
      rev: 2,
      round: 1,
      next_executable_stage: "design_review",
    });
    expect(partial.votes).toHaveLength(1);
    expect(partial.votes[0]).toMatchObject({
      gate_id: round1.id,
      user_id: IDS.leadA,
      actual_checker: IDS.leadA,
      role: "tech_manager",
      round: 1,
      result: "pass",
      reason: "design lead pass",
      separation_of_duties: true,
      separation_of_duties_override: false,
    });
    expect(partial.votes[0]!.separation_of_duties_override_basis ?? "").toBe("");

    const duplicate = await expectApiError(
      ctx.vote(IDS.leadA, round1.id, partial.rev, "pass"),
      422,
      "INVALID_EDGE",
    );
    expect(duplicate.message).toContain("already voted");
    await expectApiError(
      ctx.vote(IDS.adminA, round1.id, 1, "pass", { reason: "stale rev" }),
      409,
      "REV_CONFLICT",
    );
    await expectApiError(
      ctx.vote(IDS.adminA, round1.id, partial.rev, "return"),
      400,
      "INVALID_FIELD",
      "reason",
    );
    const previousBlocked = await expectApiError(
      ctx.vote(IDS.adminA, round1.id, partial.rev, "return", {
        returnTo: "previous",
        reason: "previous not allowed",
      }),
      422,
      "INVALID_EDGE",
    );
    expect(previousBlocked.message).toContain("return_to=previous is not allowed");
    ctx.step(scenario, "partial pass and invalid vote attempts verified", {
      partial_rev: partial.rev,
      votes: partial.votes.length,
    });

    const returned = await ctx.vote(IDS.adminA, round1.id, partial.rev, "return", {
      reason: "revise design evidence",
      returnTo: "current",
    });
    expect(returned).toMatchObject({
      status: "returned",
      rev: 3,
      round: 1,
      return_to: "current",
      returned_stage: "design_review",
      next_executable_stage: "design_review",
      outcome_reason: "revise design evidence",
      decided_by: IDS.adminA,
    });
    expect(returned.decided_at).toBeTruthy();
    expect(returned.votes).toHaveLength(2);
    expect(returned.votes.map((vote) => vote.result)).toEqual(["pass", "return"]);

    const snapReturned = await ctx.snapshotRequirement(req.id);
    const returnedGates = snapReturned["gates"] as Array<Record<string, unknown>>;
    const returnedVotes = snapReturned["votes"] as Array<Record<string, unknown>>;
    const returnedEvents = snapReturned["gate_events"] as Array<Record<string, unknown>>;
    expect(returnedGates).toHaveLength(1);
    expect(returnedGates[0]).toMatchObject({
      id: round1.id,
      status: "returned",
      round: 1,
      return_to: "current",
      returned_stage: "design_review",
      next_executable_stage: "design_review",
      outcome_reason: "revise design evidence",
    });
    expect(returnedVotes).toHaveLength(2);
    expect(eventTypes(returnedEvents)).toEqual(["gate.submitted", "gate.partially_passed", "gate.returned"]);
    expectUniqueEventIds(returnedEvents);
    scenario.artifacts.db_after_return = snapReturned;
    ctx.step(scenario, "return recorded with immutable round 1 votes", {
      returned_gate_id: returned.id,
      events: eventTypes(returnedEvents),
    });

    const round2 = await ctx.submit(
      IDS.memberA,
      req.id,
      "design_review",
      "synthetic://c03-design-v2",
    );
    scenario.artifacts.round2_gate_id = round2.id;
    expect(round2).toMatchObject({
      status: "pending",
      round: 2,
      rev: 1,
      previous_gate_id: round1.id,
      stage: "design_review",
    });
    expect(round2.votes).toEqual([]);

    const partial2 = await ctx.vote(IDS.leadA, round2.id, 1, "pass", {
      reason: "round2 lead pass",
    });
    expect(partial2).toMatchObject({
      status: "partially_passed",
      rev: 2,
      round: 2,
      previous_gate_id: round1.id,
    });
    const passedRound2 = await ctx.vote(IDS.adminA, round2.id, partial2.rev, "pass", {
      reason: "round2 admin pass",
    });
    expect(passedRound2).toMatchObject({
      status: "passed",
      rev: 3,
      round: 2,
      next_executable_stage: "development_check",
      decided_by: IDS.adminA,
    });
    expect(passedRound2.votes).toHaveLength(2);

    const dev = await ctx.submit(IDS.leadA, req.id, "development_check");
    scenario.artifacts.development_gate_id = dev.id;
    expect(dev).toMatchObject({
      status: "pending",
      round: 1,
      stage: "development_check",
      submitted_by_kind: "user",
      submitted_by_user: IDS.leadA,
      actual_executor_user_id: IDS.leadA,
    });
    const devPassed = await ctx.vote(IDS.memberA, dev.id, dev.rev, "pass", {
      reason: "development verified",
    });
    expect(devPassed).toMatchObject({
      status: "passed",
      round: 1,
      next_executable_stage: "",
      decided_by: IDS.memberA,
    });
    expect(devPassed.votes).toHaveLength(1);
    ctx.step(scenario, "round 2 passes both countersign groups, next stage passes directly", {
      round2_gate_id: round2.id,
      development_gate_id: dev.id,
    });

    const reqReject = await ctx.createRequirement(IDS.memberA, tpl.type, "C03-reject", [
      { role: "tech_manager", users: [IDS.leadA] },
      { role: "dev_lead", users: [IDS.adminA] },
      { role: "engineer", users: [IDS.memberA] },
    ]);
    scenario.artifacts.reject_requirement_id = reqReject.id;
    const rejectGate = await ctx.submit(
      IDS.memberA,
      reqReject.id,
      "design_review",
      "synthetic://c03-reject",
    );
    const rejected = await ctx.vote(IDS.adminA, rejectGate.id, rejectGate.rev, "reject", {
      reason: "not acceptable",
    });
    expect(rejected).toMatchObject({
      status: "rejected",
      rev: 2,
      round: 1,
      returned_stage: "",
      next_executable_stage: "design_review",
      outcome_reason: "not acceptable",
      decided_by: IDS.adminA,
    });

    const snapFinal = await ctx.snapshotRequirement(req.id);
    const gatesFinal = snapFinal["gates"] as Array<Record<string, unknown>>;
    const votesFinal = snapFinal["votes"] as Array<Record<string, unknown>>;
    const eventsFinal = snapFinal["gate_events"] as Array<Record<string, unknown>>;
    expect(gatesFinal).toHaveLength(3);
    expect(gatesFinal.map((gate) => gate.status)).toEqual(["returned", "passed", "passed"]);
    expect(votesFinal).toHaveLength(5);
    expect(eventTypes(eventsFinal)).toEqual([
      "gate.submitted",
      "gate.partially_passed",
      "gate.returned",
      "gate.resubmitted",
      "gate.partially_passed",
      "gate.passed",
      "gate.submitted",
      "gate.passed",
    ]);
    expectUniqueEventIds(eventsFinal);
    expect(eventPayload(eventsFinal[3]!)).toMatchObject({
      gate_id: round2.id,
      previous_gate_id: round1.id,
      round: 2,
    });
    expect(eventPayload(eventsFinal[5]!)).toMatchObject({
      gate_id: round2.id,
      status: "passed",
      next_executable_stage: "development_check",
    });

    const rejectSnap = await ctx.snapshotRequirement(reqReject.id);
    const rejectEvents = rejectSnap["gate_events"] as Array<Record<string, unknown>>;
    expect(eventTypes(rejectEvents)).toEqual(["gate.submitted", "gate.rejected"]);
    expectUniqueEventIds(rejectEvents);
    expect(eventPayload(rejectEvents[1]!)).toMatchObject({
      gate_id: rejectGate.id,
      status: "rejected",
    });
    scenario.artifacts.db_after = snapFinal;
    scenario.artifacts.reject_db_after = rejectSnap;
    ctx.step(scenario, "DB rounds, votes and event timeline verified", {
      gates: gatesFinal.length,
      events: eventTypes(eventsFinal),
      event_ids: eventsFinal.map((event) => event.id),
    });
    ctx.finish(scenario);
  });

  it("T-11-C04@11b-J enforces SoD, override basis, sequential order for all decisions and cycle rejection", async () => {
    const scenario = ctx.beginScenario(
      "T-11-C04@11b-J",
      "Separation of duties, explicit override, sequential order across pass/return/reject, and sequential cycle",
    );

    // (a) SoD true, countersign any: executor is excluded; another checker may pass.
    const anyTpl = await ctx.createActiveTemplate(ctx.tag("c04sodany"), [
      gateDef("sod_any", {
        roles: ["tech_manager"],
        countersign_mode: "any",
        separation_of_duties: true,
      }),
    ]);
    const anyReq = await ctx.createRequirement(IDS.memberA, anyTpl.type, "C04-sod-any", [
      { role: "tech_manager", users: [IDS.memberA, IDS.adminA] },
    ]);
    const anyGate = await ctx.submit(IDS.memberA, anyReq.id, "sod_any", "synthetic://c04-any");
    expect(anyGate.status).toBe("pending");
    const memberToMe = await ctx.list(IDS.memberA, { view: "to_me", stage: "sod_any" });
    expect(memberToMe.items.map((item) => item.id)).not.toContain(anyGate.id);
    const anyMemberDetail = await ctx.get(IDS.memberA, anyGate.id);
    expect(anyMemberDetail.allowed_actions).not.toContain("vote");
    const anyAdminDetail = await ctx.get(IDS.adminA, anyGate.id);
    expect(anyAdminDetail.allowed_actions).toContain("vote");
    await expectApiError(
      ctx.vote(IDS.memberA, anyGate.id, anyGate.rev, "pass", { reason: "self check" }),
      403,
      "DENIED",
    );
    const anyPassed = await ctx.vote(IDS.adminA, anyGate.id, anyGate.rev, "pass", {
      reason: "independent checker",
    });
    expect(anyPassed).toMatchObject({
      status: "passed",
      next_executable_stage: "",
      decided_by: IDS.adminA,
    });
    expect(anyPassed.votes).toHaveLength(1);
    expect(anyPassed.votes[0]).toMatchObject({
      actual_checker: IDS.adminA,
      user_id: IDS.adminA,
      result: "pass",
      separation_of_duties: true,
      separation_of_duties_override: false,
    });
    const anyEvents = await ctx.gateEvents(anyReq.id);
    expect(eventTypes(anyEvents)).toEqual(["gate.submitted", "gate.passed"]);
    ctx.step(scenario, "SoD true blocks executor self-vote and any mode passes directly", {
      gate_id: anyGate.id,
      event_ids: anyEvents.map((event) => event.id),
    });

    // (b) SoD false requires explicit reason and records override basis.
    const offTpl = await ctx.createActiveTemplate(ctx.tag("c04sodoff"), [
      gateDef("sod_off", {
        roles: ["tech_manager"],
        countersign_mode: "all",
        separation_of_duties: false,
      }),
    ]);
    const offReq = await ctx.createRequirement(IDS.memberA, offTpl.type, "C04-sod-off", [
      { role: "tech_manager", users: [IDS.memberA, IDS.leadA] },
    ]);
    const offGate = await ctx.submit(IDS.memberA, offReq.id, "sod_off", "synthetic://c04-off");
    expect(offGate).toMatchObject({
      status: "pending",
      actual_executor_user_id: IDS.memberA,
    });
    expect(offGate.config.separation_of_duties).toBe(false);
    const offMemberDetail = await ctx.get(IDS.memberA, offGate.id);
    expect(offMemberDetail.allowed_actions).toContain("vote");
    await expectApiError(
      ctx.vote(IDS.memberA, offGate.id, offGate.rev, "pass"),
      400,
      "INVALID_FIELD",
      "reason",
    );
    const offPartial = await ctx.vote(IDS.memberA, offGate.id, offGate.rev, "pass", {
      reason: "executor self-check with explicit override",
    });
    expect(offPartial).toMatchObject({
      status: "partially_passed",
      rev: 2,
      actual_executor_user_id: IDS.memberA,
    });
    expect(offPartial.votes).toHaveLength(1);
    expect(offPartial.votes[0]).toMatchObject({
      actual_checker: IDS.memberA,
      user_id: IDS.memberA,
      role: "tech_manager",
      result: "pass",
      reason: "executor self-check with explicit override",
      separation_of_duties: false,
      separation_of_duties_override: true,
      separation_of_duties_override_basis: GATE_SOD_OVERRIDE_BASIS,
    });
    const offPassed = await ctx.vote(IDS.leadA, offGate.id, offPartial.rev, "pass", {
      reason: "second checker",
    });
    expect(offPassed).toMatchObject({
      status: "passed",
      next_executable_stage: "",
      decided_by: IDS.leadA,
    });
    expect(offPassed.votes).toHaveLength(2);
    const offSnap = await ctx.snapshotRequirement(offReq.id);
    const offVotes = offSnap["votes"] as Array<Record<string, unknown>>;
    expect(offVotes).toHaveLength(2);
    expect(offVotes[0]).toMatchObject({
      user_id: IDS.memberA,
      result: "pass",
      separation_of_duties: false,
      sod_override: true,
      sod_override_basis: GATE_SOD_OVERRIDE_BASIS,
    });
    const offEvents = await ctx.gateEvents(offReq.id);
    expect(eventTypes(offEvents)).toEqual(["gate.submitted", "gate.partially_passed", "gate.passed"]);
    scenario.artifacts.sod_override = {
      gate_id: offGate.id,
      requirement_id: offReq.id,
      vote: offVotes[0],
      event_ids: offEvents.map((event) => event.id),
    };
    ctx.step(scenario, "SoD false override requires reason and records actual checker and basis", {
      gate_id: offGate.id,
      basis: GATE_SOD_OVERRIDE_BASIS,
    });

    // (c) SoD true with all countersign containing executor is unsatisfiable.
    const allTpl = await ctx.createActiveTemplate(ctx.tag("c04sodall"), [
      gateDef("sod_all", {
        roles: ["dev_lead"],
        countersign_mode: "all",
        separation_of_duties: true,
      }),
    ]);
    const allReq = await ctx.createRequirement(IDS.memberA, allTpl.type, "C04-sod-all", [
      { role: "dev_lead", users: [IDS.memberA, IDS.adminA] },
    ]);
    const unsat = await expectApiError(
      ctx.submit(IDS.memberA, allReq.id, "sod_all", "synthetic://c04-all"),
      422,
      "INVALID_EDGE",
    );
    expect(unsat.message).toContain("检查人与执行人相同且职责分离已开启，请改派检查人或显式配置兼任");
    const unsatSnap = await ctx.snapshotRequirement(allReq.id);
    expect(unsatSnap["gates"]).toEqual([]);
    expect(unsatSnap["gate_events"]).toEqual([]);
    ctx.step(scenario, "all-mode SoD conflict rejected without persistence", {
      requirement_id: allReq.id,
      message: unsat.message,
    });

    // (d) Sequential order applies to pass, return and reject.
    const seqTpl = await ctx.createActiveTemplate(ctx.tag("c04seq"), [
      gateDef("seq_gate", {
        roles: ["tech_manager"],
        countersign_mode: "sequential",
        separation_of_duties: true,
        return_to: "current",
      }),
    ]);
    const seqReq = await ctx.createRequirement(IDS.memberA, seqTpl.type, "C04-seq", [
      { role: "tech_manager", users: [IDS.leadA, IDS.adminA] },
    ]);
    const seqGate = await ctx.submit(IDS.memberA, seqReq.id, "seq_gate", "synthetic://c04-seq");
    expect(seqGate).toMatchObject({ status: "pending", round: 1 });
    expect(seqGate.roster[0]?.mode).toBe("sequential");
    for (const result of ["pass", "return", "reject"] as const) {
      await expectApiError(
        ctx.vote(
          IDS.adminA,
          seqGate.id,
          seqGate.rev,
          result,
          result === "pass" ? {} : { reason: `out of order ${result}` },
        ),
        403,
        "DENIED",
      );
    }
    const seqReturned = await ctx.vote(IDS.leadA, seqGate.id, seqGate.rev, "return", {
      reason: "sequential return by first checker",
    });
    expect(seqReturned).toMatchObject({
      status: "returned",
      round: 1,
      returned_stage: "seq_gate",
      next_executable_stage: "seq_gate",
    });
    expect(seqReturned.votes).toHaveLength(1);
    expect(seqReturned.votes[0]).toMatchObject({
      actual_checker: IDS.leadA,
      result: "return",
      reason: "sequential return by first checker",
    });
    const seqRound2 = await ctx.submit(IDS.memberA, seqReq.id, "seq_gate", "synthetic://c04-seq-v2");
    expect(seqRound2).toMatchObject({
      status: "pending",
      round: 2,
      previous_gate_id: seqGate.id,
    });
    await expectApiError(
      ctx.vote(IDS.adminA, seqRound2.id, seqRound2.rev, "return", {
        reason: "still out of order",
      }),
      403,
      "DENIED",
    );
    const seqPartial = await ctx.vote(IDS.leadA, seqRound2.id, seqRound2.rev, "pass", {
      reason: "first sequential pass",
    });
    expect(seqPartial).toMatchObject({ status: "partially_passed", round: 2 });
    const seqPassed = await ctx.vote(IDS.adminA, seqRound2.id, seqPartial.rev, "pass", {
      reason: "second sequential pass",
    });
    expect(seqPassed).toMatchObject({ status: "passed", round: 2, next_executable_stage: "" });
    expect(seqPassed.votes).toHaveLength(2);
    const seqEvents = await ctx.gateEvents(seqReq.id);
    expect(eventTypes(seqEvents)).toEqual([
      "gate.submitted",
      "gate.returned",
      "gate.resubmitted",
      "gate.partially_passed",
      "gate.passed",
    ]);
    expectUniqueEventIds(seqEvents);
    scenario.artifacts.sequential = {
      requirement_id: seqReq.id,
      round1_gate_id: seqGate.id,
      round2_gate_id: seqRound2.id,
      event_ids: seqEvents.map((event) => event.id),
    };
    ctx.step(scenario, "sequential order blocks out-of-order pass/return/reject and allows in-order flow", {
      round1_gate_id: seqGate.id,
      round2_gate_id: seqRound2.id,
      events: eventTypes(seqEvents),
    });

    // (e) Joint sequential order cycle fails at submit.
    const cycleTpl = await ctx.createActiveTemplate(ctx.tag("c04cycle"), [
      gateDef("seq_cycle", {
        roles: ["tech_manager", "dev_lead"],
        countersign_mode: "sequential",
        separation_of_duties: true,
      }),
    ]);
    const cycleReq = await ctx.createRequirement(IDS.memberA, cycleTpl.type, "C04-cycle", [
      { role: "tech_manager", users: [IDS.leadA, IDS.adminA] },
      { role: "dev_lead", users: [IDS.adminA, IDS.leadA] },
    ]);
    const cycle = await expectApiError(
      ctx.submit(IDS.memberA, cycleReq.id, "seq_cycle", "synthetic://c04-cycle"),
      422,
      "INVALID_EDGE",
    );
    expect(cycle.message).toBe("stage gate sequential role order is not jointly satisfiable");
    const cycleSnap = await ctx.snapshotRequirement(cycleReq.id);
    expect(cycleSnap["gates"]).toEqual([]);
    expect(cycleSnap["gate_events"]).toEqual([]);
    scenario.artifacts.sequential_cycle = {
      requirement_id: cycleReq.id,
      message: cycle.message,
    };
    ctx.step(scenario, "joint sequential cycle rejected without persistence", {
      requirement_id: cycleReq.id,
      message: cycle.message,
    });
    ctx.finish(scenario);
  });

  it("T-11-C04R@11b-J pauses revoked checker gates and reopens a fresh round preserving executor", async () => {
    const scenario = ctx.beginScenario(
      "T-11-C04R@11b-J",
      "Paused gate on revoked checker permission, reopen new round, executor preservation and vote immutability",
    );
    const tpl = await ctx.createActiveTemplate(ctx.tag("c04pause"), [
      gateDef("pause_gate", {
        roles: ["engineer"],
        countersign_mode: "all",
        separation_of_duties: true,
      }),
    ]);
    const req = await ctx.createRequirement(IDS.memberA, tpl.type, "C04-pause", [
      { role: "engineer", users: [IDS.leadA, IDS.adminA] },
    ]);
    const round1 = await ctx.submit(IDS.memberA, req.id, "pause_gate", "synthetic://c04-pause");
    expect(round1).toMatchObject({
      status: "pending",
      round: 1,
      actual_executor_user_id: IDS.memberA,
    });
    const partial = await ctx.vote(IDS.leadA, round1.id, round1.rev, "pass", {
      reason: "first checker before revocation",
    });
    expect(partial).toMatchObject({ status: "partially_passed", rev: 2 });
    scenario.artifacts.round1_gate_id = round1.id;

    const policyId = "00000000-0000-4000-8000-000000009601";
    const deny = await ctx.harnessRequest("POST", "/__test/policies", {
      id: policyId,
      tenant_id: IDS.tenantA,
      workspace_id: IDS.wsA1,
      project_id: IDS.projA1,
      action: "gate.vote",
      subject_kind: "user",
      subject_id: IDS.adminA,
      effect: "deny",
    });
    expect(deny.status).toBe(201);

    const paused = await ctx.get(IDS.leadA, round1.id);
    expect(paused).toMatchObject({
      status: "paused",
      rev: 3,
      round: 1,
      actual_executor_user_id: IDS.memberA,
    });
    expect(paused.allowed_actions).toContain("reopen");
    const pausedSnap = await ctx.snapshotRequirement(req.id);
    const pausedGates = pausedSnap["gates"] as Array<Record<string, unknown>>;
    const pausedVotes = pausedSnap["votes"] as Array<Record<string, unknown>>;
    const pausedEvents = pausedSnap["gate_events"] as Array<Record<string, unknown>>;
    expect(pausedGates).toHaveLength(1);
    expect(pausedGates[0]).toMatchObject({ id: round1.id, status: "paused", rev: "3" });
    expect(pausedVotes).toHaveLength(1);
    expect(eventTypes(pausedEvents)).toEqual([
      "gate.submitted",
      "gate.partially_passed",
      "gate.paused",
    ]);
    expect(eventPayload(pausedEvents[2]!).invalid_checkers).toEqual([IDS.adminA]);
    scenario.artifacts.paused = pausedSnap;
    ctx.step(scenario, "revoked checker permission pauses the active gate", {
      gate_id: paused.id,
      rev: paused.rev,
      allowed_actions: paused.allowed_actions,
      event_ids: pausedEvents.map((event) => event.id),
    });

    const votePaused = await expectApiError(
      ctx.vote(IDS.leadA, paused.id, paused.rev, "pass"),
      422,
      "INVALID_EDGE",
    );
    expect(votePaused.message).toContain("paused");

    const restored = await ctx.harnessRequest(
      "DELETE",
      `/__test/policies?id=${encodeURIComponent(policyId)}&tenant_id=${IDS.tenantA}`,
    );
    expect(restored.status).toBe(204);

    const reopened = await ctx.reopen(
      IDS.leadA,
      paused.id,
      paused.rev,
      "synthetic://c04-reopen",
    );
    scenario.artifacts.round2_gate_id = reopened.id;
    expect(reopened.id).not.toBe(round1.id);
    expect(reopened).toMatchObject({
      status: "pending",
      round: 2,
      rev: 1,
      stage: "pause_gate",
      previous_gate_id: round1.id,
      actual_executor_user_id: IDS.memberA,
      submitted_by_kind: "user",
      submitted_by_user: IDS.leadA,
    });
    expect(reopened.votes).toEqual([]);
    expect(reopened.roster[0]?.users).toEqual([IDS.leadA, IDS.adminA]);
    ctx.step(scenario, "reopen creates round 2 preserving executor and immutable round 1", {
      old_gate_id: round1.id,
      new_gate_id: reopened.id,
      preserved_executor: reopened.actual_executor_user_id,
      round2_submitted_by: reopened.submitted_by_user,
    });

    const oldRound = await ctx.get(IDS.leadA, round1.id);
    expect(oldRound).toMatchObject({ status: "paused", rev: 3, round: 1 });
    expect(oldRound.votes).toHaveLength(1);

    const partial2 = await ctx.vote(IDS.leadA, reopened.id, reopened.rev, "pass", {
      reason: "reopened first pass",
    });
    expect(partial2).toMatchObject({ status: "partially_passed", rev: 2, round: 2 });
    const passed2 = await ctx.vote(IDS.adminA, reopened.id, partial2.rev, "pass", {
      reason: "reopened second pass",
    });
    expect(passed2).toMatchObject({
      status: "passed",
      rev: 3,
      round: 2,
      next_executable_stage: "",
    });
    expect(passed2.votes).toHaveLength(2);

    const snap = await ctx.snapshotRequirement(req.id);
    const gates = snap["gates"] as Array<Record<string, unknown>>;
    const votes = snap["votes"] as Array<Record<string, unknown>>;
    const events = snap["gate_events"] as Array<Record<string, unknown>>;
    expect(gates).toHaveLength(2);
    expect(gates[0]).toMatchObject({
      id: round1.id,
      status: "paused",
      round: 1,
      actual_executor_user_id: IDS.memberA,
    });
    expect(gates[1]).toMatchObject({
      id: reopened.id,
      status: "passed",
      round: 2,
      previous_gate_id: round1.id,
      actual_executor_user_id: IDS.memberA,
    });
    expect(votes).toHaveLength(3);
    expect(eventTypes(events)).toEqual([
      "gate.submitted",
      "gate.partially_passed",
      "gate.paused",
      "gate.resubmitted",
      "gate.partially_passed",
      "gate.passed",
    ]);
    expectUniqueEventIds(events);
    scenario.artifacts.db_after = snap;
    ctx.step(scenario, "reopened round passes and old round/votes remain untouched", {
      gates: gates.length,
      votes: votes.length,
      events: eventTypes(events),
      event_ids: events.map((event) => event.id),
    });
    ctx.finish(scenario);
  });

  it("T-11-C05@11b-J records agent submission attribution and validates actual executor", async () => {
    const scenario = ctx.beginScenario(
      "T-11-C05@11b-J",
      "Agent omitted/explicit/empty executor, agent vote HUMAN_REQUIRED, canonical UUID validation and human executor rules",
    );
    const tpl = await ctx.createActiveTemplate(ctx.tag("c05"), [
      gateDef("agent_gate", {
        roles: ["tech_manager"],
        countersign_mode: "all",
        evidence_required: false,
        separation_of_duties: true,
      }),
    ]);

    const req1 = await ctx.createRequirement(IDS.memberA, tpl.type, "C05-omitted", [
      { role: "tech_manager", users: [IDS.memberA] },
    ]);
    const agentGate = await ctx.submit(
      AGENT_TOKEN,
      req1.id,
      "agent_gate",
      "synthetic://c05-agent",
    );
    scenario.artifacts.omitted_executor_gate_id = agentGate.id;
    expect(agentGate).toMatchObject({
      status: "pending",
      stage: "agent_gate",
      submitted_by_kind: "agent",
      submitted_by_user: IDS.memberA,
      created_by: IDS.agentID,
      round: 1,
    });
    expect(agentGate.actual_executor_user_id ?? "").toBe("");
    expect(agentGate.allowed_actions).not.toContain("vote");
    const agentDetail = await ctx.get(AGENT_TOKEN, agentGate.id);
    expect(agentDetail.allowed_actions).not.toContain("vote");
    await expectApiError(
      ctx.vote(AGENT_TOKEN, agentGate.id, agentGate.rev, "pass"),
      403,
      "HUMAN_REQUIRED",
    );
    const memberPassed = await ctx.vote(IDS.memberA, agentGate.id, agentGate.rev, "pass", {
      reason: "effective user checks without inferred executor",
    });
    expect(memberPassed).toMatchObject({
      status: "passed",
      decided_by: IDS.memberA,
      submitted_by_kind: "agent",
      submitted_by_user: IDS.memberA,
    });
    expect(memberPassed.votes[0]).toMatchObject({
      actual_checker: IDS.memberA,
      separation_of_duties: true,
      separation_of_duties_override: false,
    });
    const snap1 = await ctx.snapshotRequirement(req1.id);
    const gates1 = snap1["gates"] as Array<Record<string, unknown>>;
    const events1 = snap1["gate_events"] as Array<Record<string, unknown>>;
    expect(gates1).toHaveLength(1);
    expect(gates1[0]).toMatchObject({
      id: agentGate.id,
      status: "passed",
      created_by: IDS.agentID,
      created_by_kind: "agent",
      submitted_by_user: IDS.memberA,
      actual_executor_user_id: null,
    });
    expect(eventTypes(events1)).toEqual(["gate.submitted", "gate.passed"]);
    expectUniqueEventIds(events1);
    expect(eventPayload(events1[0]!)).toMatchObject({
      gate_id: agentGate.id,
      submitted_by_kind: "agent",
      submitted_by_user: IDS.memberA,
      exempt: false,
    });
    expect(String(eventPayload(events1[0]!).actual_executor_user_id ?? "")).toBe("");
    ctx.step(scenario, "agent submit omits executor; effective user can vote; agent vote denied", {
      gate_id: agentGate.id,
      events: eventTypes(events1),
    });

    const req2 = await ctx.createRequirement(IDS.memberA, tpl.type, "C05-explicit", [
      { role: "tech_manager", users: [IDS.memberA] },
    ]);
    const explicitGate = await ctx.submit(
      AGENT_TOKEN,
      req2.id,
      "agent_gate",
      "synthetic://c05-agent-explicit",
      IDS.adminA,
    );
    scenario.artifacts.explicit_executor_gate_id = explicitGate.id;
    expect(explicitGate).toMatchObject({
      status: "pending",
      submitted_by_kind: "agent",
      submitted_by_user: IDS.memberA,
      actual_executor_user_id: IDS.adminA,
    });
    const explicitPassed = await ctx.vote(IDS.memberA, explicitGate.id, explicitGate.rev, "pass", {
      reason: "roster checker is not the executor",
    });
    expect(explicitPassed).toMatchObject({ status: "passed" });
    expect(explicitPassed.votes[0]).toMatchObject({
      actual_checker: IDS.memberA,
      separation_of_duties: true,
      separation_of_duties_override: false,
    });
    ctx.step(scenario, "agent explicit executor persists and non-executor checker passes", {
      gate_id: explicitGate.id,
      actual_executor_user_id: explicitGate.actual_executor_user_id,
    });

    const req3 = await ctx.createRequirement(IDS.memberA, tpl.type, "C05-empty", [
      { role: "tech_manager", users: [IDS.leadA] },
    ]);
    const emptyRes = await ctx.raw("/gates", {
      method: "POST",
      token: AGENT_TOKEN,
      body: {
        scope: PROJECT_SCOPE,
        subject: { kind: "requirement", id: req3.id },
        stage: "agent_gate",
        actual_executor_user_id: "",
      },
    });
    expect(emptyRes.status).toBe(201);
    const emptyData = emptyRes.body.data as Record<string, unknown>;
    expect(emptyData).toMatchObject({
      status: "pending",
      submitted_by_kind: "agent",
      submitted_by_user: IDS.memberA,
    });
    expect(String(emptyData.actual_executor_user_id ?? "")).toBe("");
    const snap3 = await ctx.snapshotRequirement(req3.id);
    const gates3 = snap3["gates"] as Array<Record<string, unknown>>;
    expect(gates3[0]).toMatchObject({ actual_executor_user_id: null });
    ctx.step(scenario, "explicit empty agent executor is accepted and stored as absent", {
      gate_id: emptyData.id,
    });

    const req4 = await ctx.createRequirement(IDS.memberA, tpl.type, "C05-uppercase", [
      { role: "tech_manager", users: [IDS.leadA] },
    ]);
    const upperRes = await ctx.raw("/gates", {
      method: "POST",
      token: AGENT_TOKEN,
      body: {
        scope: PROJECT_SCOPE,
        subject: { kind: "requirement", id: req4.id },
        stage: "agent_gate",
        actual_executor_user_id: "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA",
      },
    });
    expectRawBodyError(upperRes, 400, "INVALID_FIELD", "actual_executor_user_id");
    const upperSnap = await ctx.snapshotRequirement(req4.id);
    expect(upperSnap["gates"]).toEqual([]);
    expect(upperSnap["gate_events"]).toEqual([]);

    const req5 = await ctx.createRequirement(IDS.memberA, tpl.type, "C05-human", [
      { role: "tech_manager", users: [IDS.adminA] },
    ]);
    const differingRes = await ctx.raw("/gates", {
      method: "POST",
      token: IDS.memberA,
      body: {
        scope: PROJECT_SCOPE,
        subject: { kind: "requirement", id: req5.id },
        stage: "agent_gate",
        actual_executor_user_id: IDS.leadA,
      },
    });
    expectRawBodyError(differingRes, 400, "INVALID_FIELD", "actual_executor_user_id");
    const differingSnap = await ctx.snapshotRequirement(req5.id);
    expect(differingSnap["gates"]).toEqual([]);
    expect(differingSnap["gate_events"]).toEqual([]);

    const sameRes = await ctx.raw("/gates", {
      method: "POST",
      token: IDS.memberA,
      body: {
        scope: PROJECT_SCOPE,
        subject: { kind: "requirement", id: req5.id },
        stage: "agent_gate",
        actual_executor_user_id: IDS.memberA,
      },
    });
    expect(sameRes.status).toBe(201);
    const sameData = sameRes.body.data as Record<string, unknown>;
    expect(sameData).toMatchObject({
      status: "pending",
      submitted_by_kind: "user",
      submitted_by_user: IDS.memberA,
      actual_executor_user_id: IDS.memberA,
    });
    scenario.artifacts.human_executor_gate_id = sameData.id;
    ctx.step(scenario, "uppercase agent executor and differing human executor rejected; same human allowed", {
      uppercase_status: upperRes.status,
      differing_status: differingRes.status,
      same_status: sameRes.status,
    });
    ctx.finish(scenario);
  });

  it("T-11-C06@11b-J serves list views, filters, status validation and cursor pagination", async () => {
    const scenario = ctx.beginScenario(
      "T-11-C06@11b-J",
      "List views to_me/pending/submitted/all, status/stage/subject filters, validation and pagination",
    );
    const tpl = await ctx.createActiveTemplate(ctx.tag("c06"), [
      gateDef("list_alpha", { roles: ["tech_manager"], evidence_required: false }),
      gateDef("list_beta", { roles: ["dev_lead"], evidence_required: false }),
      gateDef("list_gamma", { roles: ["qa"], evidence_required: false }),
    ]);
    const req1 = await ctx.createRequirement(IDS.memberA, tpl.type, "C06-1", [
      { role: "tech_manager", users: [IDS.leadA, IDS.adminA] },
      { role: "dev_lead", users: [IDS.adminA] },
      { role: "qa", users: [IDS.memberA] },
    ]);
    const req2 = await ctx.createRequirement(IDS.memberA, tpl.type, "C06-2", [
      { role: "tech_manager", users: [IDS.leadA] },
    ]);
    const req3 = await ctx.createRequirement(IDS.memberA, tpl.type, "C06-3", [
      { role: "tech_manager", users: [IDS.leadA] },
    ]);
    const g1 = await ctx.submit(IDS.memberA, req1.id, "list_alpha");
    const g2 = await ctx.submit(IDS.adminA, req2.id, "list_alpha");
    const g3 = await ctx.submit(AGENT_TOKEN, req3.id, "list_alpha");
    scenario.artifacts.gates = { g1: g1.id, g2: g2.id, g3: g3.id };
    scenario.artifacts.requirements = { r1: req1.id, r2: req2.id, r3: req3.id };
    expect(g3).toMatchObject({
      submitted_by_kind: "agent",
      submitted_by_user: IDS.memberA,
      created_by: IDS.agentID,
    });

    const leadToMe = await ctx.list(IDS.leadA, { view: "to_me", stage: "list_alpha" });
    expect(sortedIds(leadToMe.items)).toEqual([g1.id, g2.id, g3.id].sort());
    const memberToMe = await ctx.list(IDS.memberA, { view: "to_me", stage: "list_alpha" });
    expect(memberToMe.items).toEqual([]);
    const adminToMe = await ctx.list(IDS.adminA, { view: "to_me", stage: "list_alpha" });
    expect(adminToMe.items.map((item) => item.id)).toEqual([g1.id]);
    const memberSubmitted = await ctx.list(IDS.memberA, {
      view: "submitted",
      stage: "list_alpha",
    });
    expect(sortedIds(memberSubmitted.items)).toEqual([g1.id, g3.id].sort());
    const adminSubmitted = await ctx.list(IDS.adminA, {
      view: "submitted",
      stage: "list_alpha",
    });
    expect(adminSubmitted.items.map((item) => item.id)).toEqual([g2.id]);
    const agentSubmitted = await ctx.list(AGENT_TOKEN, {
      view: "submitted",
      stage: "list_alpha",
    });
    expect(agentSubmitted.items.map((item) => item.id)).toEqual([g3.id]);
    const agentToMe = await ctx.list(AGENT_TOKEN, { view: "to_me", stage: "list_alpha" });
    expect(agentToMe.items).toEqual([]);
    const pendingAll = await ctx.list(IDS.leadA, { view: "pending", stage: "list_alpha" });
    expect(sortedIds(pendingAll.items)).toEqual([g1.id, g2.id, g3.id].sort());
    ctx.step(scenario, "canonical views resolve per actor", {
      leadA_to_me: sortedIds(leadToMe.items),
      memberA_to_me: 0,
      adminA_to_me: [g1.id],
      memberA_submitted: sortedIds(memberSubmitted.items),
      agent_submitted: [g3.id],
    });

    const bySubject = await ctx.list(IDS.leadA, {
      view: "all",
      subjectKind: "requirement",
      subjectId: req1.id,
    });
    expect(bySubject.items.map((item) => item.id)).toEqual([g1.id]);
    const byStage = await ctx.list(IDS.leadA, { view: "all", stage: "list_beta" });
    expect(byStage.items).toEqual([]);
    const rawSubject = await ctx.raw(
      listQuery({ view: "all", subject_kind: "requirement", subject_id: req1.id }),
      { token: IDS.leadA },
    );
    expect(rawSubject.status).toBe(200);
    expect((rawSubject.body.items as Array<Record<string, unknown>>).map((item) => item.id)).toEqual([
      g1.id,
    ]);
    const rawRequirementAlias = await ctx.raw(
      listQuery({ view: "all", requirement_id: req1.id }),
      { token: IDS.leadA },
    );
    expect(rawRequirementAlias.status).toBe(200);
    expect(
      (rawRequirementAlias.body.items as Array<Record<string, unknown>>).map((item) => item.id),
    ).toEqual([g1.id]);
    const allStatuses = await ctx.list(IDS.leadA, {
      view: "all",
      stage: "list_alpha",
      status: [...GATE_RECORD_RESULTS],
    });
    expect(sortedIds(allStatuses.items)).toEqual([g1.id, g2.id, g3.id].sort());
    const rawAllStatuses = await ctx.raw(
      listQuery({ view: "all", stage: "list_alpha", status: GATE_RECORD_RESULTS.join(",") }),
      { token: IDS.leadA },
    );
    expect(rawAllStatuses.status).toBe(200);
    expect((rawAllStatuses.body.items as Array<Record<string, unknown>>).length).toBe(3);
    const invalidStatus = await ctx.raw(
      listQuery({ view: "all", stage: "list_alpha", status: "bogus" }),
      { token: IDS.leadA },
    );
    expectRawBodyError(invalidStatus, 400, "INVALID_FIELD", "status");
    const invalidView = await ctx.raw(
      listQuery({ view: "bogus", stage: "list_alpha" }),
      { token: IDS.leadA },
    );
    expectRawBodyError(invalidView, 400, "INVALID_FIELD", "view");
    ctx.step(scenario, "stage, subject, alias and status filters validated", {
      subject_items: [g1.id],
      invalid_status: invalidStatus.status,
      invalid_view: invalidView.status,
    });

    const firstPage = await ctx.list(IDS.leadA, {
      view: "pending",
      stage: "list_alpha",
      limit: 1,
    });
    expect(firstPage.items).toHaveLength(1);
    expect(firstPage.next_cursor).toBeTruthy();
    const pagedIds: string[] = [];
    let cursor = firstPage.next_cursor;
    let guard = 0;
    while (cursor && guard < 10) {
      const page = await ctx.list(IDS.leadA, {
        view: "pending",
        stage: "list_alpha",
        limit: 1,
        cursor,
      });
      for (const item of page.items) pagedIds.push(item.id);
      cursor = page.next_cursor;
      guard += 1;
    }
    const allPaged = [...firstPage.items.map((item) => item.id), ...pagedIds];
    expect(allPaged).toHaveLength(3);
    expect(new Set(allPaged).size).toBe(3);
    expect(allPaged.sort()).toEqual([g1.id, g2.id, g3.id].sort());
    ctx.step(scenario, "cursor pagination returns each item once", { all_paged: allPaged });

    const g1Partial = await ctx.vote(IDS.leadA, g1.id, g1.rev, "pass", { reason: "lead pass" });
    expect(g1Partial.status).toBe("partially_passed");
    const leadToMeAfter = await ctx.list(IDS.leadA, { view: "to_me", stage: "list_alpha" });
    expect(sortedIds(leadToMeAfter.items)).toEqual([g2.id, g3.id].sort());
    const adminToMeAfter = await ctx.list(IDS.adminA, { view: "to_me", stage: "list_alpha" });
    expect(adminToMeAfter.items.map((item) => item.id)).toEqual([g1.id]);
    const memberSubmittedAfter = await ctx.list(IDS.memberA, {
      view: "submitted",
      stage: "list_alpha",
    });
    expect(sortedIds(memberSubmittedAfter.items)).toEqual([g1.id, g3.id].sort());
    const pendingAfterPartial = await ctx.list(IDS.leadA, {
      view: "pending",
      stage: "list_alpha",
    });
    expect(sortedIds(pendingAfterPartial.items)).toEqual([g1.id, g2.id, g3.id].sort());
    const partialFilter = await ctx.list(IDS.leadA, {
      view: "all",
      stage: "list_alpha",
      status: "partially_passed",
    });
    expect(partialFilter.items.map((item) => item.id)).toEqual([g1.id]);
    const pendingFilter = await ctx.list(IDS.leadA, {
      view: "all",
      stage: "list_alpha",
      status: "pending",
    });
    expect(sortedIds(pendingFilter.items)).toEqual([g2.id, g3.id].sort());

    const g1Passed = await ctx.vote(IDS.adminA, g1.id, g1Partial.rev, "pass", {
      reason: "admin pass",
    });
    expect(g1Passed.status).toBe("passed");
    const pendingAfterPass = await ctx.list(IDS.leadA, {
      view: "pending",
      stage: "list_alpha",
    });
    expect(sortedIds(pendingAfterPass.items)).toEqual([g2.id, g3.id].sort());
    const passedFilter = await ctx.list(IDS.leadA, {
      view: "all",
      stage: "list_alpha",
      status: "passed",
    });
    expect(passedFilter.items.map((item) => item.id)).toEqual([g1.id]);
    const memberSubmittedFinal = await ctx.list(IDS.memberA, {
      view: "submitted",
      stage: "list_alpha",
    });
    expect(sortedIds(memberSubmittedFinal.items)).toEqual([g1.id, g3.id].sort());
    const adminToMeFinal = await ctx.list(IDS.adminA, { view: "to_me", stage: "list_alpha" });
    expect(adminToMeFinal.items).toEqual([]);
    const allFinal = await ctx.list(IDS.leadA, { view: "all", stage: "list_alpha" });
    expect(sortedIds(allFinal.items)).toEqual([g1.id, g2.id, g3.id].sort());

    const g1Snap = await ctx.snapshotRequirement(req1.id);
    const g1Events = g1Snap["gate_events"] as Array<Record<string, unknown>>;
    expect(eventTypes(g1Events)).toEqual(["gate.submitted", "gate.partially_passed", "gate.passed"]);
    expectUniqueEventIds(g1Events);
    scenario.artifacts.database = {
      r1: g1Snap,
      r3: await ctx.snapshotRequirement(req3.id),
    };
    ctx.step(scenario, "view and status transitions reflected across list views", {
      passed_filter: [g1.id],
      pending_after_pass: sortedIds(pendingAfterPass.items),
      events: eventTypes(g1Events),
      event_ids: g1Events.map((event) => event.id),
    });
    ctx.finish(scenario);
  });

  it("joint@11b-J: stage completion, check trigger, return, resubmit, countersign pass and close", async () => {
    const scenario = ctx.beginScenario(
      "joint-workflow@11b-J",
      "Requirement lifecycle with stage gate full cycle and immutable event timeline",
    );
    const tpl = await ctx.createActiveTemplate(
      ctx.tag("joint"),
      [
        gateDef("s1_review", {
          name: "Stage 1 review",
          roles: ["tech_manager", "dev_lead"],
          countersign_mode: "all",
          evidence_required: true,
          return_to: "current",
        }),
        gateDef("s2_delivery", {
          name: "Stage 2 delivery",
          roles: ["engineer"],
          countersign_mode: "all",
          evidence_required: false,
          return_to: "current",
        }),
      ],
      "joint",
    );
    scenario.artifacts.template = {
      id: tpl.id,
      type: tpl.type,
      version: tpl.version,
      rev: tpl.rev,
    };
    const req = await ctx.createRequirement(
      IDS.memberA,
      tpl.type,
      "Joint",
      [
        { role: "owner", users: [IDS.memberA] },
        { role: "tech_manager", users: [IDS.leadA] },
        { role: "dev_lead", users: [IDS.adminA] },
        { role: "engineer", users: [IDS.memberA] },
      ],
      { impact: "high" },
    );
    const requirementId = req.id;
    scenario.artifacts.requirement_id = requirementId;
    expect(req.data).toMatchObject({
      state: "draft",
      rev: 1,
      template_id: tpl.id,
      template_version: tpl.version,
      template_rev: tpl.rev,
    });
    const before = await ctx.snapshotRequirement(requirementId);
    scenario.artifacts.db_before = before;
    ctx.step(scenario, "requirement created in draft with pinned template", {
      requirement_id: requirementId,
      template_id: tpl.id,
    });

    const reviewingRes = await ctx.raw(`/requirements/${requirementId}/transition`, {
      method: "POST",
      token: IDS.memberA,
      body: { to: "reviewing", values: { goal: "Ship joint scenario" } },
      ifMatch: 1,
    });
    expect(reviewingRes.status).toBe(200);
    expect(reviewingRes.body.data).toMatchObject({
      state: "reviewing",
      rev: 2,
      values: { goal: "Ship joint scenario", impact: "high" },
    });

    const s1Round1 = await ctx.submit(
      IDS.memberA,
      requirementId,
      "s1_review",
      "synthetic://joint-s1-v1",
    );
    scenario.artifacts.s1_round1_gate_id = s1Round1.id;
    expect(s1Round1).toMatchObject({
      status: "pending",
      round: 1,
      stage: "s1_review",
      next_executable_stage: "s1_review",
    });
    ctx.step(scenario, "stage completion transitioned to reviewing and triggered stage check", {
      stage: "s1_review",
      gate_id: s1Round1.id,
    });

    const partial1 = await ctx.vote(IDS.leadA, s1Round1.id, s1Round1.rev, "pass", {
      reason: "joint lead pass",
    });
    expect(partial1).toMatchObject({ status: "partially_passed", round: 1 });
    const returned1 = await ctx.vote(IDS.adminA, s1Round1.id, partial1.rev, "return", {
      reason: "Joint scenario: revise evidence",
      returnTo: "current",
    });
    expect(returned1).toMatchObject({
      status: "returned",
      round: 1,
      returned_stage: "s1_review",
      next_executable_stage: "s1_review",
      outcome_reason: "Joint scenario: revise evidence",
    });
    const afterReturn = await ctx.snapshotRequirement(requirementId);
    const gatesAfterReturn = afterReturn["gates"] as Array<Record<string, unknown>>;
    expect(gatesAfterReturn).toHaveLength(1);
    expect(gatesAfterReturn[0]).toMatchObject({ id: s1Round1.id, status: "returned", round: 1 });
    scenario.artifacts.db_after_return = afterReturn;
    ctx.step(scenario, "countersign return records returned stage and keeps round 1 votes", {
      gate_id: s1Round1.id,
      returned_stage: returned1.returned_stage,
    });

    const s1Round2 = await ctx.submit(
      IDS.memberA,
      requirementId,
      "s1_review",
      "synthetic://joint-s1-v2",
    );
    scenario.artifacts.s1_round2_gate_id = s1Round2.id;
    expect(s1Round2).toMatchObject({
      status: "pending",
      round: 2,
      previous_gate_id: s1Round1.id,
      stage: "s1_review",
    });
    expect(s1Round2.votes).toEqual([]);
    const partial2 = await ctx.vote(IDS.leadA, s1Round2.id, s1Round2.rev, "pass", {
      reason: "joint lead pass r2",
    });
    expect(partial2).toMatchObject({ status: "partially_passed", round: 2 });
    const passed2 = await ctx.vote(IDS.adminA, s1Round2.id, partial2.rev, "pass", {
      reason: "joint admin pass r2",
    });
    expect(passed2).toMatchObject({
      status: "passed",
      round: 2,
      next_executable_stage: "s2_delivery",
      previous_gate_id: s1Round1.id,
    });
    ctx.step(scenario, "resubmitted round 2 passes countersign and advances to next stage", {
      gate_id: s1Round2.id,
      next_executable_stage: passed2.next_executable_stage,
    });

    const approvedRes = await ctx.raw(`/requirements/${requirementId}/transition`, {
      method: "POST",
      token: IDS.memberA,
      body: {
        to: "approved",
        values: { scope: "Project scope" },
        comment: "Joint scenario approved",
      },
      ifMatch: 2,
    });
    expect(approvedRes.status).toBe(200);
    expect(approvedRes.body.data).toMatchObject({
      state: "approved",
      rev: 3,
      values: { scope: "Project scope" },
    });

    const s2 = await ctx.submit(IDS.leadA, requirementId, "s2_delivery");
    scenario.artifacts.s2_gate_id = s2.id;
    expect(s2).toMatchObject({
      status: "pending",
      round: 1,
      stage: "s2_delivery",
      submitted_by_kind: "user",
      submitted_by_user: IDS.leadA,
      actual_executor_user_id: IDS.leadA,
      next_executable_stage: "s2_delivery",
    });
    const s2Passed = await ctx.vote(IDS.memberA, s2.id, s2.rev, "pass", {
      reason: "joint delivery accepted",
    });
    expect(s2Passed).toMatchObject({
      status: "passed",
      round: 1,
      next_executable_stage: "",
    });

    const doneRes = await ctx.raw(`/requirements/${requirementId}/transition`, {
      method: "POST",
      token: IDS.memberA,
      body: { to: "done", comment: "Closing joint flow" },
      ifMatch: 3,
    });
    expect(doneRes.status).toBe(200);
    expect(doneRes.body.data).toMatchObject({ state: "done", rev: 4 });

    const after = await ctx.snapshotRequirement(requirementId);
    const reqRow = after["requirement"] as Record<string, unknown>;
    const gates = after["gates"] as Array<Record<string, unknown>>;
    const votes = after["votes"] as Array<Record<string, unknown>>;
    const events = after["gate_events"] as Array<Record<string, unknown>>;
    expect(reqRow).toMatchObject({ id: requirementId, state: "done", rev: "4" });
    expect(gates).toHaveLength(3);
    expect(gates.map((gate) => gate.status)).toEqual(["returned", "passed", "passed"]);
    expect(gates.map((gate) => gate.stage)).toEqual(["s1_review", "s1_review", "s2_delivery"]);
    expect(gates[1]).toMatchObject({
      id: s1Round2.id,
      previous_gate_id: s1Round1.id,
      next_executable_stage: "s2_delivery",
    });
    expect(gates[2]).toMatchObject({
      id: s2.id,
      next_executable_stage: "",
    });
    expect(votes).toHaveLength(5);
    expect(eventTypes(events)).toEqual([
      "gate.submitted",
      "gate.partially_passed",
      "gate.returned",
      "gate.resubmitted",
      "gate.partially_passed",
      "gate.passed",
      "gate.submitted",
      "gate.passed",
    ]);
    expectUniqueEventIds(events);
    const expectedGateIdByEventIndex = [
      s1Round1.id,
      s1Round1.id,
      s1Round1.id,
      s1Round2.id,
      s1Round2.id,
      s1Round2.id,
      s2.id,
      s2.id,
    ];
    const expectedRoundByEventIndex = [1, 1, 1, 2, 2, 2, 1, 1];
    events.forEach((event, index) => {
      expect(String(eventRefs(event).gate_id)).toBe(expectedGateIdByEventIndex[index]);
      expect(eventRefs(event)).toMatchObject({
        subject_kind: "requirement",
        subject_id: requirementId,
      });
      expect(Number(eventPayload(event).round)).toBe(expectedRoundByEventIndex[index]);
      expect(String(eventPayload(event).gate_id)).toBe(expectedGateIdByEventIndex[index]);
    });
    expect(Number(eventPayload(events[3]!).round)).toBe(2);
    expect(eventPayload(events[3]!).previous_gate_id).toBe(s1Round1.id);
    expect(eventPayload(events[5]!)).toMatchObject({
      gate_id: s1Round2.id,
      status: "passed",
      next_executable_stage: "s2_delivery",
    });
    expect(eventPayload(events[7]!)).toMatchObject({
      gate_id: s2.id,
      status: "passed",
      next_executable_stage: "",
    });
    scenario.artifacts.db_after = after;
    scenario.artifacts.event_ids = events.map((event) => event.id);
    ctx.step(scenario, "full joint cycle persisted with contiguous unique gate events", {
      requirement_state: reqRow.state,
      requirement_rev: reqRow.rev,
      gates: gates.length,
      votes: votes.length,
      events: eventTypes(events),
      event_ids: events.map((event) => event.id),
    });
    ctx.finish(scenario);
  });

  it("records final database counts for the synthetic tenant", async () => {
    const counts = await ctx.fullCounts();
    expect(counts.gates).toBeGreaterThan(0);
    expect(counts.votes).toBeGreaterThan(0);
    expect(counts.events).toBeGreaterThan(0);
    const scenario: ScenarioEvidence = {
      id: "db-final-counts",
      title: "Final synthetic database row counts",
      result: "recorded",
      steps: [],
      artifacts: counts,
    };
    ctx.scenarios.push(scenario);
  });
});
