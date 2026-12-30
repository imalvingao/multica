// @vitest-environment node
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import {
  AGENT_TOKEN,
  IDS,
  LIVE_BASE_URL,
  LIVE_DATABASE_URL,
  LiveAcceptanceContext,
  PROJECT_SCOPE,
  acceptanceDef,
  expectAcceptanceError,
  projectScope,
  proofOf,
} from "./test/acceptances-integration-harness";
import {
  expectRawError,
  gateDef,
  type RawResponse,
} from "./test/gates-integration-harness";
import { collabTemplateApi } from "./api";
import type { AcceptanceRecord } from "./acceptances";

/**
 * Live acceptance integration suite: T-12-C01..C07 @12b-J against the real
 * T-12a server commit over an isolated PostgreSQL database. Env-gated: the
 * suite is skipped unless both LIVE_BASE_URL and LIVE_DATABASE_URL are set.
 */
const describeLive = LIVE_BASE_URL && LIVE_DATABASE_URL ? describe : describe.skip;

const UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

function eventPayload(event: Record<string, unknown>): Record<string, unknown> {
  return (event.payload ?? {}) as Record<string, unknown>;
}

function eventRefs(event: Record<string, unknown>): Record<string, unknown> {
  return (event.refs ?? {}) as Record<string, unknown>;
}

function eventTypes(events: Array<Record<string, unknown>>): string[] {
  return events.map((event) => String(event.type));
}

function expectUniqueEventIds(events: Array<Record<string, unknown>>): void {
  const ids = events.map((event) => String(event.id));
  expect(new Set(ids).size).toBe(events.length);
  for (const id of ids) expect(id).toMatch(UUID_RE);
}

function idsOf(records: AcceptanceRecord[]): string[] {
  return records.map((record) => record.id);
}

async function rawDecide(
  ctx: LiveAcceptanceContext,
  token: string,
  id: string,
  rev: number,
  body: Record<string, unknown>,
): Promise<RawResponse> {
  return ctx.raw(`/acceptances/${id}/decide`, {
    method: "POST",
    token,
    ifMatch: rev,
    body,
  });
}

function rawListPath(scopeKindProject: string, extra: Record<string, string>): string {
  const params = new URLSearchParams({
    scope_kind: "project",
    tenant_id: IDS.tenantA,
    workspace_id: IDS.wsA1,
    project_id: scopeKindProject,
    ...extra,
  });
  return `/acceptances?${params.toString()}`;
}

function auditCode(row: Record<string, unknown>): string {
  const direct = typeof row.reason_code === "string" ? row.reason_code : "";
  if (direct) return direct;
  const metadata = row.metadata;
  if (metadata && typeof metadata === "object") {
    const code = (metadata as Record<string, unknown>).code;
    return typeof code === "string" ? code : "";
  }
  return "";
}

describeLive("collab acceptance live integration @12b-J", () => {
  let ctx!: LiveAcceptanceContext;

  beforeAll(async () => {
    ctx = new LiveAcceptanceContext();
    await ctx.start();
  });

  afterAll(async () => {
    if (ctx) await ctx.stop();
  });

  it("T-12-C01@12b-J creates the default S1-S5 workflow template idempotently and enforces final and user-final order", async () => {
    const scenario = ctx.beginScenario(
      "T-12-C01@12b-J",
      "Default S1-S4 gate template, final overall acceptance fallback and separate user final confirmation with unit tests inside S3",
    );

    ctx.identity(IDS.adminA);
    const [first, second, third] = await Promise.all([
      collabTemplateApi.createDefaultTemplate(PROJECT_SCOPE, {
        idempotencyKey: ctx.nextKey("default"),
      }),
      collabTemplateApi.createDefaultTemplate(PROJECT_SCOPE, {
        idempotencyKey: ctx.nextKey("default"),
      }),
      collabTemplateApi.createDefaultTemplate(PROJECT_SCOPE, {
        idempotencyKey: ctx.nextKey("default"),
      }),
    ]);
    expect(second.id).toBe(first.id);
    expect(third.id).toBe(first.id);
    expect(second.rev).toBe(first.rev);
    expect(third.rev).toBe(first.rev);
    expect(first).toMatchObject({
      state: "active",
      type: "requirement",
      version: 1,
    });
    expect(first.gates.map((gate) => gate.stage)).toEqual(["S1", "S2", "S3", "S4"]);
    expect(first.gates.some((gate) => gate.stage === "S5" || gate.stage === "unit_test")).toBe(false);
    expect(first.gates[2]!.name).toContain("单元测试");
    for (const gate of first.gates) {
      expect(gate.enabled).toBe(true);
      expect(gate.countersign_mode).toBe("all");
      expect(gate.evidence_required).toBe(true);
      expect(gate.allow_exempt).toBe(false);
      expect(gate.separation_of_duties).toBe(true);
    }
    expect(first.acceptances.map((def) => [def.key, def.kind])).toEqual([
      ["final_overall_acceptance", "final_acceptance"],
      ["user_final_confirmation", "user_final"],
    ]);
    const finalDef = first.acceptances[0]!;
    expect(finalDef).toMatchObject({
      name: "最终整体验收",
      evidence_required: true,
      return_to: "S3",
    });
    expect(finalDef.roles).toEqual([]);
    expect(finalDef.assignees).toEqual([]);
    const userFinalDef = first.acceptances[1]!;
    expect(userFinalDef).toMatchObject({
      name: "用户最终验收",
      evidence_required: false,
      return_to: "resubmit",
    });
    expect(userFinalDef.roles).toEqual([]);
    expect(userFinalDef.assignees).toEqual([]);
    scenario.artifacts.template = {
      id: first.id,
      type: first.type,
      version: first.version,
      rev: first.rev,
      gates: first.gates.map((gate) => ({
        stage: gate.stage,
        name: gate.name,
        roles: gate.roles,
        evidence_required: gate.evidence_required,
      })),
      acceptances: first.acceptances.map((def) => ({
        key: def.key,
        kind: def.kind,
        name: def.name,
        evidence_required: def.evidence_required,
        return_to: def.return_to,
      })),
    };
    ctx.step(scenario, "POST /templates/default concurrently returns one active requirement template", {
      template_id: first.id,
      ids: [first.id, second.id, third.id],
      revs: [first.rev, second.rev, third.rev],
    });

    const req = await ctx.createRequirement({
      token: IDS.memberA,
      type: "requirement",
      owner: IDS.ownerA,
      roles: [
        { role: "product_manager", users: [IDS.memberA] },
        { role: "tech_manager", users: [IDS.leadA] },
        { role: "developer", users: [IDS.memberA] },
        { role: "tester", users: [IDS.leadA] },
      ],
      values: { target: "Synthetic S1-S5 flow target" },
    });
    const reqID = req.id;
    expect(req.data.template_id).toBe(first.id);
    scenario.artifacts.requirement_id = reqID;

    const finalPayload = {
      key: "final_overall_acceptance",
      proof: proofOf("c01-final-proof"),
    };
    const beforeGates = await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, reqID, finalPayload),
      422,
      "INVALID_EDGE",
    );
    expect(beforeGates.message).toContain("S1");

    const stageCheckers: Record<string, string> = {
      S1: IDS.memberA,
      S2: IDS.leadA,
      S3: IDS.memberA,
      S4: IDS.leadA,
    };
    const passedGates: Array<Record<string, unknown>> = [];
    for (const [index, stage] of ["S1", "S2", "S3", "S4"].entries()) {
      const submitted = await ctx.submitGate(
        PROJECT_SCOPE,
        IDS.adminA,
        reqID,
        stage,
        `c01-${stage}-proof`,
      );
      expect(submitted.stage).toBe(stage);
      expect(submitted.status).toBe("pending");
      let gateToPass = submitted;
      if (stage === "S2") {
        const pendingS2 = await expectAcceptanceError(
          ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, reqID, finalPayload),
          422,
          "INVALID_EDGE",
        );
        expect(pendingS2.message).toContain("S2");
      }
      const passed = await ctx.voteGate(
        stageCheckers[stage]!,
        gateToPass.id,
        gateToPass.rev,
        "pass",
        { reason: `${stage} passed (synthetic)` },
      );
      expect(passed.status).toBe("passed");
      if (stage === "S1") {
        const afterS1 = await expectAcceptanceError(
          ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, reqID, finalPayload),
          422,
          "INVALID_EDGE",
        );
        expect(afterS1.message).toContain("S2");
        expect(afterS1.message).not.toContain("S1");
      }
      const nextStages = ["S2", "S3", "S4", ""];
      expect(passed.next_executable_stage).toBe(nextStages[index]!);
      passedGates.push({
        id: passed.id,
        stage: passed.stage,
        name: passed.name,
        status: passed.status,
        next_executable_stage: passed.next_executable_stage,
      });
      gateToPass = passed;
    }
    scenario.artifacts.gates = passedGates;

    const beforeFinalList = await ctx.listAcceptances(IDS.memberA, {
      subjectId: reqID,
    });
    expect(beforeFinalList.items).toHaveLength(0);

    const finalAcc = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, reqID, finalPayload);
    expect(finalAcc).toMatchObject({
      key: "final_overall_acceptance",
      name: "最终整体验收",
      kind: "final_acceptance",
      status: "pending",
      round: 1,
      rev: 1,
      source: "requirement_owner",
      fallback_source: "requirement_owner",
      decision_source: "final",
      assignee: IDS.ownerA,
      return_to: "S3",
      evidence_required: true,
    });
    expect(finalAcc.template_id).toBe(first.id);

    const userFinalBeforeFinal = await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, reqID, {
        key: "user_final_confirmation",
      }),
      422,
      "INVALID_EDGE",
    );
    expect(userFinalBeforeFinal.message).toContain("final_overall_acceptance");
    expect(
      (await ctx.listAcceptances(IDS.memberA, { subjectId: reqID, kind: "user_final" })).items,
    ).toHaveLength(0);

    const finalPassed = await ctx.decideAcceptance(
      IDS.ownerA,
      finalAcc.id,
      finalAcc.rev,
      "passed",
      { reason: "整体验收通过（合成）", proof: proofOf("c01-final-decision-proof") },
    );
    expect(finalPassed).toMatchObject({
      status: "passed",
      actual_acceptor: IDS.ownerA,
      decided_by: IDS.ownerA,
      decision_source: "final",
      source: "requirement_owner",
      fallback_source: "requirement_owner",
      rev: 2,
    });

    const userFinal = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, reqID, {
      key: "user_final_confirmation",
    });
    expect(userFinal).toMatchObject({
      key: "user_final_confirmation",
      name: "用户最终验收",
      kind: "user_final",
      status: "pending",
      round: 1,
      source: "requirement_creator",
      fallback_source: "requirement_creator",
      decision_source: "user_final",
      assignee: IDS.memberA,
      evidence_required: false,
    });
    expect(userFinal.id).not.toBe(finalAcc.id);
    expect(
      (await ctx.listAcceptances(IDS.memberA, { subjectId: reqID, kind: "final_acceptance" }))
        .items,
    ).toHaveLength(1);
    const pendingUserFinals = await ctx.listAcceptances(IDS.memberA, {
      subjectId: reqID,
      kind: "user_final",
    });
    expect(pendingUserFinals.items).toHaveLength(1);
    expect(pendingUserFinals.items[0]).toMatchObject({
      id: userFinal.id,
      status: "pending",
    });

    const userFinalDecided = await ctx.decideAcceptance(
      IDS.memberA,
      userFinal.id,
      userFinal.rev,
      "passed",
      { reason: "用户确认接受（合成）" },
    );
    expect(userFinalDecided).toMatchObject({
      status: "passed",
      actual_acceptor: IDS.memberA,
      decision_source: "user_final",
      rev: 2,
    });

    const finalGates = await ctx.gateRows(reqID);
    expect(finalGates).toHaveLength(4);
    for (const gate of finalGates) {
      expect(gate.status).toBe("passed");
    }
    const acceptanceRows = await ctx.acceptanceRows(reqID);
    expect(acceptanceRows).toHaveLength(2);
    const events = await ctx.acceptanceEvents(reqID);
    expectUniqueEventIds(events);
    expect(eventTypes(events)).toEqual([
      "acceptance.submitted",
      "acceptance.passed",
      "acceptance.submitted",
      "acceptance.passed",
    ]);
    expect(eventPayload(events[0]!)).toMatchObject({
      key: "final_overall_acceptance",
      source: "requirement_owner",
      fallback_source: "requirement_owner",
      proof_present: true,
    });
    expect(eventPayload(events[2]!)).toMatchObject({
      key: "user_final_confirmation",
      source: "requirement_creator",
      proof_present: false,
    });
    for (const event of events) {
      expect(eventPayload(event)).not.toHaveProperty("proof");
      expect(eventPayload(event).source).toBe(eventPayload(event).fallback_source);
    }
    const eventIds = events.map((event) => String(event.id));
    const outbox = await ctx.outboxRows(eventIds);
    expect(outbox).toHaveLength(4);
    expect(outbox.every((row) => row.destination === "webhook")).toBe(true);
    const notices = await ctx.noticeRows(eventIds);
    expect(notices.some((row) => row.user_id === IDS.ownerA)).toBe(true);
    expect(notices.some((row) => row.user_id === IDS.memberA)).toBe(true);

    scenario.artifacts.final_acceptance_id = finalAcc.id;
    scenario.artifacts.user_final_acceptance_id = userFinal.id;
    scenario.artifacts.event_ids = eventIds;
    scenario.artifacts.snapshot = await ctx.snapshotRequirement(reqID);
    ctx.step(scenario, "S1-S4 gates passed; final acceptance and user final confirmation stayed separate records", {
      gates: finalGates.length,
      acceptances: acceptanceRows.length,
      event_types: eventTypes(events),
      notices: notices.length,
    });
    ctx.finish(scenario);
  });

  it("T-12-C02@12b-J creates configured acceptances and supports pass, return, reject, opinion, evidence and history", async () => {
    const scenario = ctx.beginScenario(
      "T-12-C02@12b-J",
      "Configured acceptance definitions resolve roles/assignees, enforce evidence and handle decision rounds and history",
    );
    const template = await ctx.createActiveTemplate(
      PROJECT_SCOPE,
      "configured_flow",
      "Configured acceptance workflow",
      [gateDef("S1", { name: "Product gate", enabled: false, roles: ["tester"], return_to: "current" })],
      [
        acceptanceDef("stage_review", "stage_acceptance", {
          name: "Stage review",
          roles: ["tester"],
          criteria: "stage criteria",
          evidence_required: true,
        }),
        acceptanceDef("second_review", "stage_acceptance", {
          name: "Second review",
          assignees: [IDS.leadA],
          criteria: "second criteria",
          return_to: "S1",
        }),
      ],
    );
    scenario.artifacts.template = { id: template.id, version: template.version, rev: template.rev };
    const req = await ctx.createRequirement({
      token: IDS.memberA,
      type: "configured_flow",
      owner: IDS.adminA,
      roles: [{ role: "tester", users: [IDS.memberA] }],
      values: { impact: "high", summary: "Synthetic configured acceptance requirement" },
    });
    scenario.artifacts.requirement_id = req.id;

    const created = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, {
      key: "stage_review",
    });
    expect(created).toMatchObject({
      key: "stage_review",
      name: "Stage review",
      kind: "stage_acceptance",
      status: "pending",
      round: 1,
      rev: 1,
      source: "configured_role",
      fallback_source: "configured_role",
      decision_source: "stage",
      assignee: IDS.memberA,
      criteria: "stage criteria",
      evidence_required: true,
      return_to: "resubmit",
    });
    expect(created.roles).toEqual(["tester"]);
    expect(created.template_id).toBe(template.id);
    expect(created.allowed_actions).toContain("decide");

    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, { key: "stage_review" }),
      422,
      "INVALID_EDGE",
    );
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, { key: "missing_key" }),
      400,
      "INVALID_FIELD",
    );
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, { kind: "bogus" as never }),
      400,
      "INVALID_FIELD",
    );

    expectRawError(
      await rawDecide(ctx, IDS.memberA, created.id, created.rev, { result: "maybe" }),
      400,
      "INVALID_FIELD",
    );
    expectRawError(
      await rawDecide(ctx, IDS.memberA, created.id, created.rev, { result: "returned" }),
      400,
      "INVALID_FIELD",
    );
    await expectAcceptanceError(
      ctx.decideAcceptance(IDS.memberA, created.id, created.rev, "passed"),
      422,
      "EVIDENCE_REQUIRED",
    );
    await expectAcceptanceError(
      ctx.decideAcceptance(IDS.leadA, created.id, created.rev, "passed", {
        proof: proofOf("c02-lead-proof"),
      }),
      403,
      "DENIED",
    );

    const passed = await ctx.decideAcceptance(
      IDS.memberA,
      created.id,
      created.rev,
      "passed",
      {
        reason: "stage accepted (synthetic)",
        opinion: "stage opinion (synthetic)",
        proof: proofOf("c02-stage-proof"),
      },
    );
    expect(passed).toMatchObject({
      status: "passed",
      actual_acceptor: IDS.memberA,
      decided_by: IDS.memberA,
      decision_source: "stage",
      rev: 2,
    });
    await expectAcceptanceError(
      ctx.decideAcceptance(IDS.memberA, created.id, passed.rev, "passed", {
        proof: proofOf("c02-again-proof"),
      }),
      422,
      "INVALID_EDGE",
    );

    const second = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, {
      key: "second_review",
    });
    expect(second).toMatchObject({
      key: "second_review",
      source: "configured_assignee",
      fallback_source: "configured_assignee",
      assignee: IDS.leadA,
      return_to: "S1",
      status: "pending",
      rev: 1,
    });
    await expectAcceptanceError(
      ctx.decideAcceptance(IDS.leadA, second.id, 2, "returned", {
        reason: "stale revision",
      }),
      409,
      "REV_CONFLICT",
    );
    const returned = await ctx.decideAcceptance(
      IDS.leadA,
      second.id,
      second.rev,
      "returned",
      { reason: "needs revision (synthetic)" },
    );
    expect(returned).toMatchObject({
      status: "returned",
      returned_to: "S1",
      reason: "needs revision (synthetic)",
      actual_acceptor: IDS.leadA,
      decision_source: "stage",
    });

    const round2 = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, {
      key: "second_review",
    });
    expect(round2).toMatchObject({
      round: 2,
      previous_acceptance_id: second.id,
      status: "pending",
    });
    let events = await ctx.acceptanceEvents(req.id);
    expect(eventTypes(events).at(-1)).toBe("acceptance.resubmitted");

    const rejected = await ctx.decideAcceptance(
      IDS.leadA,
      round2.id,
      round2.rev,
      "rejected",
      { reason: "rejected reason (synthetic)" },
    );
    expect(rejected).toMatchObject({
      status: "rejected",
      returned_to: "S1",
      reason: "rejected reason (synthetic)",
    });

    const round3 = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, {
      key: "second_review",
    });
    expect(round3).toMatchObject({
      round: 3,
      previous_acceptance_id: round2.id,
      status: "pending",
    });
    const opinionPassed = await ctx.decideAcceptance(
      IDS.leadA,
      round3.id,
      round3.rev,
      "passed",
      { opinion: "ok-opinion" },
    );
    expect(opinionPassed).toMatchObject({
      status: "passed",
      reason: "ok-opinion",
      opinion: "ok-opinion",
      decision_source: "stage",
    });
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, { key: "second_review" }),
      422,
      "INVALID_EDGE",
    );

    const history = await ctx.listAcceptances(IDS.leadA, {
      subjectId: req.id,
      key: "second_review",
    });
    expect(history.items).toHaveLength(3);
    expect(history.items.map((item) => [item.round, item.status])).toEqual([
      [3, "passed"],
      [2, "rejected"],
      [1, "returned"],
    ]);
    expect(history.items[0]!.previous_acceptance_id).toBe(round2.id);
    expect(history.items[1]!.previous_acceptance_id).toBe(second.id);

    const requirementAfter = await ctx.requirementRow(req.id);
    expect(requirementAfter).toMatchObject({ state: "draft" });
    expect(Number(requirementAfter?.rev)).toBe(1);
    expect(await ctx.gateRows(req.id)).toHaveLength(0);
    const dbRows = await ctx.acceptanceRows(req.id);
    expect(dbRows).toHaveLength(4);
    const secondRows = dbRows.filter((row) => row.key === "second_review");
    expect(secondRows.map((row) => [row.round, row.status, row.reason])).toEqual([
      [1, "returned", "needs revision (synthetic)"],
      [2, "rejected", "rejected reason (synthetic)"],
      [3, "passed", "ok-opinion"],
    ]);
    events = await ctx.acceptanceEvents(req.id);
    expectUniqueEventIds(events);
    expect(eventTypes(events)).toEqual([
      "acceptance.submitted",
      "acceptance.passed",
      "acceptance.submitted",
      "acceptance.returned",
      "acceptance.resubmitted",
      "acceptance.rejected",
      "acceptance.resubmitted",
      "acceptance.passed",
    ]);
    const outbox = await ctx.outboxRows(events.map((event) => String(event.id)));
    expect(outbox).toHaveLength(events.length);
    expect(outbox.every((row) => row.destination === "webhook")).toBe(true);

    scenario.artifacts.stage_review_id = created.id;
    scenario.artifacts.second_review_ids = [second.id, round2.id, round3.id];
    scenario.artifacts.event_ids = events.map((event) => String(event.id));
    scenario.artifacts.snapshot = await ctx.snapshotRequirement(req.id);
    ctx.step(scenario, "Configured acceptance passed, returned, rejected, resubmitted and retained full history", {
      history: history.items.map((item) => ({
        id: item.id,
        round: item.round,
        status: item.status,
        previous_acceptance_id: item.previous_acceptance_id ?? null,
      })),
      requirement_unchanged: requirementAfter,
      gate_count: 0,
    });
    ctx.finish(scenario);
  });

  it("T-12-C03@12b-J supports ad-hoc acceptances, idempotent create, list views, filters, pagination and scope isolation", async () => {
    const scenario = ctx.beginScenario(
      "T-12-C03@12b-J",
      "Zero-definition ad-hoc governance, idempotent create, list filters/views/pagination and project scope isolation",
    );
    await ctx.createActiveTemplate(PROJECT_SCOPE, "adhoc_flow", "Ad hoc acceptance workflow");
    const adhocReq = await ctx.createRequirement({
      token: IDS.memberA,
      type: "adhoc_flow",
      owner: IDS.leadA,
      values: { impact: "high", summary: "Synthetic ad-hoc requirement" },
    });
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, adhocReq.id, {}),
      400,
      "INVALID_FIELD",
    );
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, adhocReq.id, {
        key: "Bad Key",
        kind: "stage_acceptance",
        criteria: "bad key",
        assignees: [IDS.leadA],
      }),
      400,
      "INVALID_FIELD",
    );
    expectRawError(
      await ctx.raw("/acceptances", {
        method: "POST",
        token: IDS.memberA,
        body: {
          scope: PROJECT_SCOPE,
          subject: { kind: "requirement", id: adhocReq.id },
          key: "bad_kind",
          kind: "bogus",
        },
      }),
      400,
      "INVALID_FIELD",
    );
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, adhocReq.id, {
        key: "bad_roles",
        kind: "stage_acceptance",
        name: "Bad roles",
        criteria: "invalid role",
        roles: ["Bad Role"],
      }),
      400,
      "INVALID_FIELD",
    );
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, adhocReq.id, {
        key: "orphan_stage",
        kind: "stage_acceptance",
        name: "Orphan",
        criteria: "no assignee",
      }),
      422,
      "ROLE_UNMAPPED",
    );
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, adhocReq.id, {
        key: "unknown_role",
        kind: "stage_acceptance",
        name: "Unknown role",
        criteria: "unmapped role",
        roles: ["unmapped_role"],
      }),
      422,
      "ROLE_UNMAPPED",
    );

    const adhocStage = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, adhocReq.id, {
      key: "custom_check",
      kind: "stage_acceptance",
      name: "Custom check",
      criteria: "custom criteria",
      assignees: [IDS.leadA],
    });
    expect(adhocStage).toMatchObject({
      kind: "stage_acceptance",
      name: "Custom check",
      source: "designated",
      fallback_source: "designated",
      assignee: IDS.leadA,
      status: "pending",
    });
    expect(adhocStage.roles).toEqual([]);
    const adhocFinal = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, adhocReq.id, {
      key: "custom_final",
      kind: "final_acceptance",
      name: "Custom final",
      criteria: "final criteria",
      assignee: IDS.memberA,
    });
    expect(adhocFinal).toMatchObject({
      kind: "final_acceptance",
      source: "designated",
      assignee: IDS.memberA,
    });

    const idemKey = ctx.nextKey("idempotent-create");
    const idemFirst = await ctx.createAcceptance(
      IDS.memberA,
      PROJECT_SCOPE,
      adhocReq.id,
      {
        key: "idem_check",
        kind: "stage_acceptance",
        name: "Idempotent check",
        criteria: "idempotent criteria",
        assignees: [IDS.leadA],
      },
      idemKey,
    );
    const idemSecond = await ctx.createAcceptance(
      IDS.memberA,
      PROJECT_SCOPE,
      adhocReq.id,
      {
        key: "idem_check",
        kind: "stage_acceptance",
        name: "Idempotent check",
        criteria: "idempotent criteria",
        assignees: [IDS.leadA],
      },
      idemKey,
    );
    expect(idemSecond.id).toBe(idemFirst.id);
    expect(
      (await ctx.listAcceptances(IDS.memberA, { subjectId: adhocReq.id })).items,
    ).toHaveLength(3);
    expect((await ctx.acceptanceEvents(adhocReq.id)).length).toBe(3);

    await ctx.createActiveTemplate(
      PROJECT_SCOPE,
      "list_flow",
      "List acceptance workflow",
      [],
      [
        acceptanceDef("alpha", "stage_acceptance", {
          name: "Alpha",
          assignees: [IDS.memberA],
          criteria: "alpha criteria",
        }),
        acceptanceDef("beta", "stage_acceptance", {
          name: "Beta",
          assignees: [IDS.memberA],
          criteria: "beta criteria",
        }),
      ],
    );
    const listReq = await ctx.createRequirement({
      token: IDS.leadA,
      type: "list_flow",
      owner: IDS.memberA,
      values: { impact: "high", summary: "Synthetic list requirement" },
    });
    const alpha = await ctx.createAcceptance(IDS.leadA, PROJECT_SCOPE, listReq.id, { key: "alpha" });
    const beta = await ctx.createAcceptance(IDS.leadA, PROJECT_SCOPE, listReq.id, { key: "beta" });

    expect(
      (await ctx.listAcceptances(IDS.memberA, { subjectId: listReq.id, view: "to_me" })).items,
    ).toHaveLength(2);
    expect(
      (await ctx.listAcceptances(IDS.leadA, { subjectId: listReq.id, view: "to_me" })).items,
    ).toHaveLength(0);
    expect(
      (await ctx.listAcceptances(IDS.leadA, { subjectId: listReq.id, view: "submitted" })).items,
    ).toHaveLength(2);
    expect(
      (await ctx.listAcceptances(IDS.memberA, { subjectId: listReq.id, view: "submitted" })).items,
    ).toHaveLength(0);
    expect(
      (await ctx.listAcceptances(IDS.memberA, { subjectId: listReq.id, view: "pending" })).items,
    ).toHaveLength(2);
    expect(
      (await ctx.listAcceptances(IDS.guestA, { subjectId: listReq.id })).items,
    ).toHaveLength(2);
    const guestDetail = await ctx.getAcceptance(IDS.guestA, alpha.id);
    expect(guestDetail.id).toBe(alpha.id);

    const passed = await ctx.decideAcceptance(
      IDS.memberA,
      alpha.id,
      alpha.rev,
      "passed",
      { reason: "alpha accepted (synthetic)" },
    );
    expect(passed.status).toBe("passed");
    const pendingAfter = await ctx.listAcceptances(IDS.memberA, {
      subjectId: listReq.id,
      view: "pending",
    });
    expect(idsOf(pendingAfter.items)).toEqual([beta.id]);
    expect(
      idsOf(
        (await ctx.listAcceptances(IDS.memberA, { subjectId: listReq.id, status: "passed" })).items,
      ),
    ).toEqual([alpha.id]);
    expect(
      (await ctx.listAcceptances(IDS.memberA, { subjectId: listReq.id, kind: "stage_acceptance" }))
        .items,
    ).toHaveLength(2);
    expect(
      idsOf((await ctx.listAcceptances(IDS.memberA, { subjectId: listReq.id, key: "alpha" })).items),
    ).toEqual([alpha.id]);
    expect(
      (await ctx.listAcceptances(IDS.memberA, { subjectId: listReq.id, view: "to_me" })).items,
    ).toHaveLength(1);

    const alias = await ctx.raw(
      rawListPath(IDS.projA1, { requirement_id: listReq.id }),
      { token: IDS.memberA },
    );
    expect(alias.status).toBe(200);
    expect((alias.body.items as unknown[]).length).toBe(2);
    const aliasState = await ctx.raw(
      rawListPath(IDS.projA1, {
        subject_id: listReq.id,
        state: "passed",
        acceptance_kind: "stage_acceptance",
      }),
      { token: IDS.memberA },
    );
    expect(aliasState.status).toBe(200);
    expect((aliasState.body.items as Array<Record<string, unknown>>).map((item) => item.id)).toEqual([
      alpha.id,
    ]);

    const invalidQueries = [
      "view=bogus",
      "status=done",
      "kind=bogus",
      "subject_kind=gate",
      "subject_id=not-a-uuid",
      "key=Bad%20Key",
    ];
    for (const query of invalidQueries) {
      expectRawError(
        await ctx.raw(
          `/acceptances?scope_kind=project&tenant_id=${IDS.tenantA}&workspace_id=${IDS.wsA1}&project_id=${IDS.projA1}&${query}`,
          { token: IDS.memberA },
        ),
        400,
        "INVALID_FIELD",
      );
    }

    const firstPage = await ctx.listAcceptances(IDS.memberA, {
      subjectId: listReq.id,
      limit: 1,
    });
    expect(firstPage.items).toHaveLength(1);
    expect(firstPage.next_cursor).not.toBe("");
    const secondPage = await ctx.listAcceptances(IDS.memberA, {
      subjectId: listReq.id,
      limit: 1,
      cursor: firstPage.next_cursor,
    });
    expect(secondPage.items).toHaveLength(1);
    expect(secondPage.items[0]!.id).not.toBe(firstPage.items[0]!.id);
    expect(secondPage.next_cursor).toBe("");
    expect(new Set([firstPage.items[0]!.id, secondPage.items[0]!.id])).toEqual(
      new Set([alpha.id, beta.id]),
    );

    const scopedOut = await ctx.listAcceptances(IDS.memberA, {
      scope: projectScope(IDS.projNoLead),
      subjectId: listReq.id,
    });
    expect(scopedOut.items).toHaveLength(0);
    const scopedOutAll = await ctx.listAcceptances(IDS.memberA, {
      scope: projectScope(IDS.projNoLead),
    });
    const scopedOutIds = idsOf(scopedOutAll.items);
    expect(scopedOutIds).not.toContain(alpha.id);
    expect(scopedOutIds).not.toContain(beta.id);

    scenario.artifacts.adhoc_requirement_id = adhocReq.id;
    scenario.artifacts.list_requirement_id = listReq.id;
    scenario.artifacts.acceptance_ids = {
      adhoc_stage: adhocStage.id,
      adhoc_final: adhocFinal.id,
      idempotent: idemFirst.id,
      alpha: alpha.id,
      beta: beta.id,
    };
    scenario.artifacts.snapshot = await ctx.snapshotRequirement(listReq.id);
    ctx.step(scenario, "Ad-hoc rules, idempotency, filters, pagination and scope isolation verified", {
      adhoc_rows: 3,
      list_view_counts: { to_me: 2, submitted: 2, pending: 2, after_pass_pending: 1 },
      pagination: {
        first: firstPage.items[0]!.id,
        second: secondPage.items[0]!.id,
        first_cursor: firstPage.next_cursor,
        second_cursor: secondPage.next_cursor,
      },
      scope_isolated: scopedOut.items.length === 0,
    });
    ctx.finish(scenario);
  });

  it("T-12-C04@12b-J resolves the final acceptance fallback chain and blocks unauthorized candidates without fallthrough", async () => {
    const scenario = ctx.beginScenario(
      "T-12-C04@12b-J",
      "Final acceptance fallback chain requirement owner -> project lead -> requirement creator with ROLE_FORBIDDEN blocks and unmapped role blocks",
    );
    const finalDef = acceptanceDef("final_check", "final_acceptance", {
      name: "Final check",
      criteria: "final criteria",
    });
    await ctx.createActiveTemplate(
      PROJECT_SCOPE,
      "fallback_flow",
      "Fallback workflow project",
      [],
      [finalDef],
    );
    await ctx.createActiveTemplate(
      projectScope(IDS.projNoLead),
      "fallback_flow",
      "Fallback workflow no lead",
      [],
      [finalDef],
    );
    await ctx.createActiveTemplate(
      projectScope(IDS.projGuestLead),
      "fallback_flow",
      "Fallback workflow guest lead",
      [],
      [finalDef],
    );
    await ctx.createActiveTemplate(
      PROJECT_SCOPE,
      "unmapped_flow",
      "Unmapped role workflow",
      [],
      [
        acceptanceDef("final_check", "final_acceptance", {
          name: "Final check",
          criteria: "final criteria",
          roles: ["unmapped_role"],
        }),
      ],
    );

    const ownerReq = await ctx.createRequirement({
      token: IDS.memberA,
      type: "fallback_flow",
      owner: IDS.ownerA,
    });
    const ownerFinal = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, ownerReq.id, {
      key: "final_check",
    });
    expect(ownerFinal).toMatchObject({
      source: "requirement_owner",
      fallback_source: "requirement_owner",
      assignee: IDS.ownerA,
      decision_source: "final",
      status: "pending",
    });
    const ownerDecided = await ctx.decideAcceptance(
      IDS.ownerA,
      ownerFinal.id,
      ownerFinal.rev,
      "passed",
      { reason: "owner accepted (synthetic)" },
    );
    expect(ownerDecided).toMatchObject({
      status: "passed",
      source: "requirement_owner",
      fallback_source: "requirement_owner",
      actual_acceptor: IDS.ownerA,
      decision_source: "final",
    });

    const leadReq = await ctx.createRequirement({
      token: IDS.memberA,
      type: "fallback_flow",
    });
    const leadFinal = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, leadReq.id, {
      key: "final_check",
    });
    expect(leadFinal).toMatchObject({
      source: "project_lead",
      fallback_source: "project_lead",
      assignee: IDS.leadA,
    });
    const leadDecided = await ctx.decideAcceptance(
      IDS.leadA,
      leadFinal.id,
      leadFinal.rev,
      "passed",
      { reason: "lead accepted (synthetic)" },
    );
    expect(leadDecided).toMatchObject({
      status: "passed",
      actual_acceptor: IDS.leadA,
      source: "project_lead",
    });

    const noLeadScope = projectScope(IDS.projNoLead);
    const creatorReq = await ctx.createRequirement({
      token: IDS.memberA,
      scope: noLeadScope,
      type: "fallback_flow",
    });
    const creatorFinal = await ctx.createAcceptance(
      IDS.memberA,
      noLeadScope,
      creatorReq.id,
      { key: "final_check" },
    );
    expect(creatorFinal).toMatchObject({
      source: "requirement_creator",
      fallback_source: "requirement_creator",
      assignee: IDS.memberA,
    });

    const badOwnerReq = await ctx.createRequirement({
      token: IDS.memberA,
      type: "fallback_flow",
      owner: IDS.guestA,
    });
    const badOwnerError = await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, badOwnerReq.id, { key: "final_check" }),
      422,
      "ROLE_FORBIDDEN",
    );
    expect(
      (await ctx.listAcceptances(IDS.memberA, { subjectId: badOwnerReq.id })).items,
    ).toHaveLength(0);

    const guestLeadScope = projectScope(IDS.projGuestLead);
    const guestLeadReq = await ctx.createRequirement({
      token: IDS.memberA,
      scope: guestLeadScope,
      type: "fallback_flow",
    });
    const guestLeadDenyId = "00000000-0000-4000-8000-000000009100";
    await ctx.addDenyPolicy({
      id: guestLeadDenyId,
      projectId: IDS.projGuestLead,
      userId: IDS.guestA,
      action: "acceptance.decide",
    });
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, guestLeadScope, guestLeadReq.id, {
        key: "final_check",
      }),
      422,
      "ROLE_FORBIDDEN",
    );
    await ctx.removePolicy(guestLeadDenyId);
    expect(
      (
        await ctx.listAcceptances(IDS.memberA, {
          scope: guestLeadScope,
          subjectId: guestLeadReq.id,
        })
      ).items,
    ).toHaveLength(0);

    const agentOwnerReq = await ctx.createRequirement({
      token: IDS.memberA,
      type: "fallback_flow",
      owner: IDS.agentID,
    });
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, agentOwnerReq.id, {
        key: "final_check",
      }),
      422,
      "ROLE_FORBIDDEN",
    );

    const explicitAgentReq = await ctx.createRequirement({
      token: IDS.memberA,
      type: "fallback_flow",
      owner: IDS.ownerA,
    });
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, explicitAgentReq.id, {
        key: "final_check",
        assignee: IDS.agentID,
      }),
      422,
      "ROLE_FORBIDDEN",
    );
    expect(
      (await ctx.listAcceptances(IDS.memberA, { subjectId: explicitAgentReq.id })).items,
    ).toHaveLength(0);

    const unmappedReq = await ctx.createRequirement({
      token: IDS.memberA,
      type: "unmapped_flow",
    });
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, unmappedReq.id, { key: "final_check" }),
      422,
      "ROLE_UNMAPPED",
    );

    scenario.artifacts.requirements = {
      owner: ownerReq.id,
      lead: leadReq.id,
      creator: creatorReq.id,
      bad_owner: badOwnerReq.id,
      guest_lead: guestLeadReq.id,
      agent_owner: agentOwnerReq.id,
      explicit_agent: explicitAgentReq.id,
      unmapped: unmappedReq.id,
    };
    scenario.artifacts.acceptances = {
      owner: ownerFinal.id,
      lead: leadFinal.id,
      creator: creatorFinal.id,
    };
    scenario.artifacts.error_messages = {
      bad_owner: badOwnerError.message,
    };
    scenario.artifacts.snapshots = {
      owner: await ctx.snapshotRequirement(ownerReq.id),
      creator: await ctx.snapshotRequirement(creatorReq.id),
    };
    ctx.step(scenario, "Fallback chain produced owner, project lead and creator with no fallthrough on forbidden candidates", {
      resolved: [
        { level: "requirement_owner", assignee: ownerFinal.assignee, source: ownerFinal.source },
        { level: "project_lead", assignee: leadFinal.assignee, source: leadFinal.source },
        { level: "requirement_creator", assignee: creatorFinal.assignee, source: creatorFinal.source },
      ],
      blocked: [
        { case: "guest_owner", code: "ROLE_FORBIDDEN" },
        { case: "guest_project_lead", code: "ROLE_FORBIDDEN" },
        { case: "agent_owner", code: "ROLE_FORBIDDEN" },
        { case: "explicit_agent_assignee", code: "ROLE_FORBIDDEN" },
        { case: "unmapped_role", code: "ROLE_UNMAPPED" },
      ],
    });
    ctx.finish(scenario);
  });

  it("T-12-C05@12b-J keeps user final confirmation layered and separate with its own dynamic permission", async () => {
    const scenario = ctx.beginScenario(
      "T-12-C05@12b-J",
      "Internal completion/final acceptance never auto-create or auto-pass user final confirmation; acceptance.user_confirm is checked separately",
    );
    const scope = projectScope(IDS.projDynamic);
    await ctx.createActiveTemplate(scope, "user_final_flow", "User final isolation workflow", [], [
      acceptanceDef("stage_check", "stage_acceptance", {
        name: "Stage check",
        assignees: [IDS.memberA],
        criteria: "stage criteria",
      }),
      acceptanceDef("final_check", "final_acceptance", {
        name: "Final check",
        assignees: [IDS.memberA],
        criteria: "final criteria",
      }),
      acceptanceDef("user_confirm", "user_final", {
        name: "User confirm",
        criteria: "user criteria",
      }),
      acceptanceDef("user_confirm_2", "user_final", {
        name: "User confirm 2",
        criteria: "user criteria 2",
      }),
    ]);
    const req = await ctx.createRequirement({
      token: IDS.memberA,
      scope,
      type: "user_final_flow",
      owner: IDS.leadA,
      values: { impact: "high", summary: "Synthetic user final isolation requirement" },
    });

    const stage = await ctx.createAcceptance(IDS.memberA, scope, req.id, { key: "stage_check" });
    const final = await ctx.createAcceptance(IDS.memberA, scope, req.id, { key: "final_check" });
    const finalPassed = await ctx.decideAcceptance(
      IDS.memberA,
      final.id,
      final.rev,
      "passed",
      { reason: "final accepted (synthetic)" },
    );
    expect(finalPassed).toMatchObject({
      status: "passed",
      decision_source: "final",
    });
    expect(
      (await ctx.listAcceptances(IDS.memberA, { scope, subjectId: req.id, kind: "user_final" }))
        .items,
    ).toHaveLength(0);

    const userConfirm = await ctx.createAcceptance(IDS.memberA, scope, req.id, {
      key: "user_confirm",
    });
    expect(userConfirm).toMatchObject({
      kind: "user_final",
      status: "pending",
      source: "requirement_creator",
      assignee: IDS.memberA,
      decision_source: "user_final",
    });
    expect(userConfirm.id).not.toBe(final.id);
    expect((await ctx.getAcceptance(IDS.memberA, final.id)).status).toBe("passed");
    expect((await ctx.getAcceptance(IDS.memberA, stage.id)).status).toBe("pending");

    const decideDenyId = "00000000-0000-4000-8000-000000009001";
    await ctx.addDenyPolicy({
      id: decideDenyId,
      projectId: IDS.projDynamic,
      userId: IDS.memberA,
      action: "acceptance.decide",
    });
    await expectAcceptanceError(
      ctx.decideAcceptance(IDS.memberA, stage.id, stage.rev, "passed", {
        reason: "stage denied by policy",
      }),
      403,
      "DENIED",
    );
    const stageAfterDeny = await ctx.getAcceptance(IDS.memberA, stage.id);
    expect(stageAfterDeny).toMatchObject({ status: "pending", rev: 1 });
    const stageAudit = await ctx.audit(stage.id);
    expect(
      stageAudit.some(
        (row) =>
          row.action === "acceptance.decide" &&
          row.result === "denied" &&
          auditCode(row) === "DENIED",
      ),
    ).toBe(true);

    const userConfirmed = await ctx.decideAcceptance(
      IDS.memberA,
      userConfirm.id,
      userConfirm.rev,
      "passed",
      { reason: "user confirmed (synthetic)" },
    );
    expect(userConfirmed).toMatchObject({
      status: "passed",
      actual_acceptor: IDS.memberA,
      decision_source: "user_final",
    });
    expect((await ctx.getAcceptance(IDS.memberA, final.id)).status).toBe("passed");

    const userConfirm2 = await ctx.createAcceptance(IDS.memberA, scope, req.id, {
      key: "user_confirm_2",
    });
    const confirmDenyId = "00000000-0000-4000-8000-000000009002";
    await ctx.addDenyPolicy({
      id: confirmDenyId,
      projectId: IDS.projDynamic,
      userId: IDS.memberA,
      action: "acceptance.user_confirm",
    });
    await expectAcceptanceError(
      ctx.decideAcceptance(IDS.memberA, userConfirm2.id, userConfirm2.rev, "passed", {
        reason: "user confirm denied by policy",
      }),
      403,
      "DENIED",
    );
    expect(await ctx.getAcceptance(IDS.memberA, userConfirm2.id)).toMatchObject({
      status: "pending",
      kind: "user_final",
      rev: 1,
    });
    expect((await ctx.getAcceptance(IDS.memberA, final.id)).status).toBe("passed");

    await ctx.removePolicy(decideDenyId);
    await ctx.removePolicy(confirmDenyId);
    const stageRecovered = await ctx.decideAcceptance(
      IDS.memberA,
      stage.id,
      stageAfterDeny.rev,
      "passed",
      { reason: "stage accepted after policy removal" },
    );
    expect(stageRecovered).toMatchObject({ status: "passed", decision_source: "stage" });
    const userConfirm2Recovered = await ctx.decideAcceptance(
      IDS.memberA,
      userConfirm2.id,
      userConfirm2.rev,
      "passed",
      { reason: "user confirmed after policy removal" },
    );
    expect(userConfirm2Recovered).toMatchObject({
      status: "passed",
      decision_source: "user_final",
    });

    const events = await ctx.acceptanceEvents(req.id);
    expectUniqueEventIds(events);
    expect(eventTypes(events)).toEqual([
      "acceptance.submitted",
      "acceptance.submitted",
      "acceptance.passed",
      "acceptance.submitted",
      "acceptance.passed",
      "acceptance.submitted",
      "acceptance.passed",
      "acceptance.passed",
    ]);
    scenario.artifacts.requirement_id = req.id;
    scenario.artifacts.acceptance_ids = {
      stage: stage.id,
      final: final.id,
      user_confirm: userConfirm.id,
      user_confirm_2: userConfirm2.id,
    };
    scenario.artifacts.policy_deny_ids = [decideDenyId, confirmDenyId];
    scenario.artifacts.snapshot = await ctx.snapshotRequirement(req.id);
    ctx.step(scenario, "User final confirmation stayed separate from final acceptance and honored the distinct dynamic permission", {
      final_status_before_user_final: finalPassed.status,
      user_final_rows_after_final_pass: 0,
      acceptance_decide_deny_result: "403 DENIED",
      user_confirm_still_passed_under_decide_deny: userConfirmed.status,
      acceptance_user_confirm_deny_result: "403 DENIED",
      recovered_after_policy_removal: {
        stage: stageRecovered.status,
        user_confirm_2: userConfirm2Recovered.status,
      },
    });
    ctx.finish(scenario);
  });

  it("T-12-C06@12b-J records return/reject history with rounds, previous links and no requirement or gate mutation", async () => {
    const scenario = ctx.beginScenario(
      "T-12-C06@12b-J",
      "Returned and rejected acceptance rounds retain history, link previous rounds, resubmit same key and never mutate requirement or gates",
    );
    await ctx.createActiveTemplate(
      PROJECT_SCOPE,
      "rounds_flow",
      "Rounds acceptance workflow",
      [gateDef("S1", { name: "Product gate", enabled: false, roles: ["tester"], return_to: "current" })],
      [
        acceptanceDef("round_check", "stage_acceptance", {
          name: "Round check",
          assignees: [IDS.leadA],
          criteria: "round criteria",
          return_to: "S1",
        }),
      ],
    );
    const req = await ctx.createRequirement({
      token: IDS.memberA,
      type: "rounds_flow",
      owner: IDS.leadA,
      values: { impact: "high", summary: "Synthetic rounds requirement" },
    });
    const requirementBefore = await ctx.requirementRow(req.id);
    const gatesBefore = await ctx.gateRows(req.id);

    const round1 = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, {
      key: "round_check",
    });
    const round1Decided = await ctx.decideAcceptance(
      IDS.leadA,
      round1.id,
      round1.rev,
      "returned",
      { reason: "round1 needs revision (synthetic)" },
    );
    expect(round1Decided).toMatchObject({
      status: "returned",
      returned_to: "S1",
      reason: "round1 needs revision (synthetic)",
    });
    expect(await ctx.requirementRow(req.id)).toEqual(requirementBefore);
    expect(await ctx.gateRows(req.id)).toEqual(gatesBefore);

    const round2 = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, {
      key: "round_check",
    });
    expect(round2).toMatchObject({
      round: 2,
      previous_acceptance_id: round1.id,
      status: "pending",
    });
    let events = await ctx.acceptanceEvents(req.id);
    expect(eventTypes(events).at(-1)).toBe("acceptance.resubmitted");
    expect(eventRefs(events.at(-1)!)).toMatchObject({
      acceptance_id: round2.id,
      key: "round_check",
      round: 2,
    });
    expect(eventPayload(events.at(-1)!)).toMatchObject({
      round: 2,
      previous_acceptance_id: round1.id,
      proof_present: false,
    });
    const round2Decided = await ctx.decideAcceptance(
      IDS.leadA,
      round2.id,
      round2.rev,
      "rejected",
      { reason: "round2 rejected reason (synthetic)" },
    );
    expect(round2Decided).toMatchObject({
      status: "rejected",
      returned_to: "S1",
      reason: "round2 rejected reason (synthetic)",
    });
    expect(await ctx.requirementRow(req.id)).toEqual(requirementBefore);
    expect(await ctx.gateRows(req.id)).toEqual(gatesBefore);

    const round3 = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, {
      key: "round_check",
    });
    expect(round3).toMatchObject({
      round: 3,
      previous_acceptance_id: round2.id,
      status: "pending",
    });
    const round3Decided = await ctx.decideAcceptance(
      IDS.leadA,
      round3.id,
      round3.rev,
      "passed",
      { reason: "round3 passed (synthetic)" },
    );
    expect(round3Decided.status).toBe("passed");

    const history = await ctx.listAcceptances(IDS.leadA, {
      subjectId: req.id,
      key: "round_check",
    });
    expect(history.items.map((item) => [item.round, item.status])).toEqual([
      [3, "passed"],
      [2, "rejected"],
      [1, "returned"],
    ]);
    expect(history.items[0]!.previous_acceptance_id).toBe(round2.id);
    expect(history.items[1]!.previous_acceptance_id).toBe(round1.id);
    expect(history.items[2]!.previous_acceptance_id ?? null).toBeNull();

    events = await ctx.acceptanceEvents(req.id);
    expectUniqueEventIds(events);
    expect(eventTypes(events)).toEqual([
      "acceptance.submitted",
      "acceptance.returned",
      "acceptance.resubmitted",
      "acceptance.rejected",
      "acceptance.resubmitted",
      "acceptance.passed",
    ]);
    for (const event of events) {
      const payload = eventPayload(event);
      expect(payload).not.toHaveProperty("reason");
      expect(String(JSON.stringify(payload))).not.toContain("synthetic)");
      expect(payload.proof_present).toBe(false);
    }
    const outbox = await ctx.outboxRows(events.map((event) => String(event.id)));
    expect(outbox).toHaveLength(6);
    const dbRows = await ctx.acceptanceRows(req.id);
    expect(dbRows.map((row) => [row.round, row.status, row.reason])).toEqual([
      [1, "returned", "round1 needs revision (synthetic)"],
      [2, "rejected", "round2 rejected reason (synthetic)"],
      [3, "passed", "round3 passed (synthetic)"],
    ]);
    expect(await ctx.requirementRow(req.id)).toEqual(requirementBefore);
    expect(await ctx.gateRows(req.id)).toEqual(gatesBefore);

    scenario.artifacts.requirement_id = req.id;
    scenario.artifacts.acceptance_ids = [round1.id, round2.id, round3.id];
    scenario.artifacts.event_ids = events.map((event) => String(event.id));
    scenario.artifacts.snapshot = await ctx.snapshotRequirement(req.id);
    ctx.step(scenario, "Three rounds preserved history and links while requirement and gates stayed identical", {
      rounds: dbRows.map((row) => ({
        id: row.id,
        round: row.round,
        status: row.status,
        reason: row.reason,
        previous_acceptance_id: row.previous_acceptance_id,
      })),
      requirement_before: requirementBefore,
      requirement_after: await ctx.requirementRow(req.id),
      gate_count_before: gatesBefore.length,
      gate_count_after: (await ctx.gateRows(req.id)).length,
      event_types: eventTypes(events),
    });
    ctx.finish(scenario);
  });

  it("T-12-C07@12b-J blocks agent and non-assignee decisions, records denied audit and redacts raw proof from events/outbox/audit", async () => {
    const scenario = ctx.beginScenario(
      "T-12-C07@12b-J",
      "Human-only decision enforcement, eligibility-before-payload denial with audit, agent-created requirement hint contract, and proof redaction",
    );
    const createProof = "SYNTHETIC_CREATE_PROOF_123";
    const decisionProof = "SYNTHETIC_DECISION_PROOF_456";
    const deniedProof = "SYNTHETIC_DENIED_PROOF_999";
    const stageProof = "SYNTHETIC_STAGE_PROOF_777";
    await ctx.createActiveTemplate(PROJECT_SCOPE, "eligibility_flow", "Eligibility workflow", [], [
      acceptanceDef("stage_check", "stage_acceptance", {
        name: "Stage check",
        assignees: [IDS.leadA],
        criteria: "stage criteria",
        evidence_required: true,
      }),
      acceptanceDef("proof_check", "stage_acceptance", {
        name: "Proof check",
        assignees: [IDS.leadA],
        criteria: "proof criteria",
        evidence_required: true,
      }),
      acceptanceDef("final_check", "final_acceptance", {
        name: "Final check",
        assignees: [IDS.memberA],
        criteria: "final criteria",
      }),
      acceptanceDef("user_confirm", "user_final", {
        name: "User confirm",
        criteria: "user criteria",
      }),
    ]);
    await ctx.createActiveTemplate(PROJECT_SCOPE, "agent_flow", "Agent requirement workflow", [], [
      acceptanceDef("user_confirm", "user_final", {
        name: "User confirm",
        criteria: "user criteria",
      }),
    ]);
    const req = await ctx.createRequirement({
      token: IDS.memberA,
      type: "eligibility_flow",
      owner: IDS.leadA,
      values: { impact: "high", summary: "Synthetic eligibility requirement" },
    });
    const stage = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, {
      key: "stage_check",
    });
    const proofAcc = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, {
      key: "proof_check",
      proof: proofOf(createProof),
    });
    const final = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, {
      key: "final_check",
    });
    const createdDetail = await ctx.getAcceptance(IDS.memberA, proofAcc.id);
    expect(createdDetail.proof?.ref).toBe(createProof);

    await expectAcceptanceError(
      ctx.createAcceptance(IDS.guestA, PROJECT_SCOPE, req.id, { key: "stage_check" }),
      403,
      "DENIED",
    );

    const agentDetail = await ctx.getAcceptance(AGENT_TOKEN, stage.id);
    expect(agentDetail.allowed_actions).toEqual([]);
    await expectAcceptanceError(
      ctx.decideAcceptance(AGENT_TOKEN, stage.id, stage.rev, "passed", {
        reason: "agent decision",
      }),
      403,
      "HUMAN_REQUIRED",
    );
    await expectAcceptanceError(
      ctx.decideAcceptance(AGENT_TOKEN, final.id, final.rev, "passed", {
        reason: "agent decision",
      }),
      403,
      "HUMAN_REQUIRED",
    );

    const deniedPayloads: Array<Record<string, unknown>> = [
      { result: "passed" },
      { result: "returned" },
      { result: "maybe", reason: "bad value" },
      {
        result: "passed",
        reason: "full",
        proof: { type: "text", ref: deniedProof },
      },
    ];
    for (const payload of deniedPayloads) {
      const err = expectRawError(
        await rawDecide(ctx, IDS.memberA, stage.id, stage.rev, payload),
        403,
        "DENIED",
      );
      expect(String(err.message ?? "").toLowerCase()).toContain("assignee");
    }
    expect(await ctx.getAcceptance(IDS.memberA, stage.id)).toMatchObject({
      status: "pending",
      rev: 1,
    });
    expect((await ctx.acceptanceEvents(req.id)).length).toBe(3);

    await expectAcceptanceError(
      ctx.decideAcceptance(IDS.leadA, stage.id, stage.rev, "passed"),
      422,
      "EVIDENCE_REQUIRED",
    );
    const stagePassed = await ctx.decideAcceptance(
      IDS.leadA,
      stage.id,
      stage.rev,
      "passed",
      { reason: "stage accepted with evidence", proof: proofOf(stageProof) },
    );
    expect(stagePassed).toMatchObject({
      status: "passed",
      actual_acceptor: IDS.leadA,
      decision_source: "stage",
    });

    const proofPassed = await ctx.decideAcceptance(
      IDS.leadA,
      proofAcc.id,
      proofAcc.rev,
      "passed",
      { reason: "proof checked", proof: proofOf(decisionProof) },
    );
    expect(proofPassed).toMatchObject({
      status: "passed",
      actual_acceptor: IDS.leadA,
      decision_source: "stage",
    });
    const decidedDetail = await ctx.getAcceptance(IDS.memberA, proofAcc.id);
    expect(decidedDetail.proof?.ref).toBe(decisionProof);

    const finalPassed = await ctx.decideAcceptance(
      IDS.memberA,
      final.id,
      final.rev,
      "passed",
      { reason: "final accepted" },
    );
    expect(finalPassed.status).toBe("passed");
    const userFinal = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, req.id, {
      key: "user_confirm",
    });
    expect(userFinal).toMatchObject({
      status: "pending",
      kind: "user_final",
      source: "requirement_creator",
      assignee: IDS.memberA,
      decision_source: "user_final",
    });
    await expectAcceptanceError(
      ctx.decideAcceptance(AGENT_TOKEN, userFinal.id, userFinal.rev, "passed", {
        reason: "agent user final decision",
      }),
      403,
      "HUMAN_REQUIRED",
    );
    const userFinalPassed = await ctx.decideAcceptance(
      IDS.memberA,
      userFinal.id,
      userFinal.rev,
      "passed",
      { reason: "user confirmed" },
    );
    expect(userFinalPassed).toMatchObject({
      status: "passed",
      actual_acceptor: IDS.memberA,
      decision_source: "user_final",
    });

    // Agent-created requirement: creator is the agent, so creator-based user
    // final resolution is blocked with ROLE_FORBIDDEN until a human assignee
    // is explicitly designated.
    const agentReq = await ctx.createRequirement({
      token: AGENT_TOKEN,
      type: "agent_flow",
      owner: IDS.leadA,
    });
    const agentReqRow = await ctx.requirementRow(agentReq.id);
    expect(agentReqRow?.created_by).toBe(IDS.agentID);
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, agentReq.id, { key: "user_confirm" }),
      422,
      "ROLE_FORBIDDEN",
    );
    expect(
      (await ctx.listAcceptances(IDS.memberA, { subjectId: agentReq.id })).items,
    ).toHaveLength(0);
    await expectAcceptanceError(
      ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, agentReq.id, {
        key: "user_confirm",
        assignee: IDS.agentID,
      }),
      422,
      "ROLE_FORBIDDEN",
    );
    const agentReqFinal = await ctx.createAcceptance(IDS.memberA, PROJECT_SCOPE, agentReq.id, {
      key: "user_confirm",
      assignee: IDS.memberA,
    });
    expect(agentReqFinal).toMatchObject({
      status: "pending",
      kind: "user_final",
      source: "designated",
      assignee: IDS.memberA,
    });

    const events = await ctx.acceptanceEvents(req.id);
    expectUniqueEventIds(events);
    expect(eventTypes(events)).toEqual([
      "acceptance.submitted",
      "acceptance.submitted",
      "acceptance.submitted",
      "acceptance.passed",
      "acceptance.passed",
      "acceptance.passed",
      "acceptance.submitted",
      "acceptance.passed",
    ]);
    const eventIds = events.map((event) => String(event.id));
    const eventJSON = JSON.stringify(events);
    for (const secret of [createProof, decisionProof, deniedProof, stageProof]) {
      expect(eventJSON).not.toContain(secret);
    }
    for (const event of events) {
      expect(eventPayload(event)).not.toHaveProperty("proof");
    }
    const proofEvents = events.filter((event) => {
      const refs = eventRefs(event);
      return refs.acceptance_id === proofAcc.id;
    });
    expect(proofEvents).toHaveLength(2);
    for (const event of proofEvents) {
      expect(eventPayload(event).proof_present).toBe(true);
    }
    const outbox = await ctx.outboxRows(eventIds);
    expect(outbox).toHaveLength(events.length);
    expect(outbox.every((row) => row.destination === "webhook")).toBe(true);
    const outboxJSON = JSON.stringify(outbox);
    for (const secret of [createProof, decisionProof, deniedProof, stageProof]) {
      expect(outboxJSON).not.toContain(secret);
    }
    const noticeRows = await ctx.noticeRows(eventIds);
    const proofEventIds = proofEvents.map((event) => String(event.id));
    const proofNotices = noticeRows.filter((row) =>
      proofEventIds.includes(String(row.event_id)),
    );
    expect(proofNotices.some((row) => row.user_id === IDS.leadA)).toBe(true);
    expect(proofNotices.some((row) => row.user_id === IDS.memberA)).toBe(true);

    const stageAudit = await ctx.audit(stage.id);
    const deniedDecides = stageAudit.filter(
      (row) =>
        row.action === "acceptance.decide" &&
        row.result === "denied" &&
        auditCode(row) === "DENIED" &&
        row.actor_id === IDS.memberA,
    );
    expect(deniedDecides.length).toBeGreaterThanOrEqual(deniedPayloads.length);
    expect(
      stageAudit.some(
        (row) =>
          row.action === "acceptance.decide" &&
          row.result === "denied" &&
          auditCode(row) === "HUMAN_REQUIRED" &&
          row.actor_id === IDS.agentID,
      ),
    ).toBe(true);
    const stageSuccessAudit = stageAudit.find(
      (row) => row.action === "acceptance.decide" && row.result === "success",
    );
    expect(stageSuccessAudit).toBeTruthy();
    expect((stageSuccessAudit!.metadata as Record<string, unknown>).actual_acceptor).toBe(
      IDS.leadA,
    );
    const stageAuditJSON = JSON.stringify(stageAudit);
    for (const secret of [createProof, decisionProof, deniedProof, stageProof]) {
      expect(stageAuditJSON).not.toContain(secret);
    }
    for (const row of stageAudit) {
      const metadata = (row.metadata ?? {}) as Record<string, unknown>;
      expect(metadata).not.toHaveProperty("proof");
    }
    const proofAudit = await ctx.audit(proofAcc.id);
    const proofCreateAudit = proofAudit.find(
      (row) => row.action === "acceptance.create" && row.result === "success",
    );
    expect(proofCreateAudit).toBeTruthy();
    expect((proofCreateAudit!.metadata as Record<string, unknown>).proof_present).toBe(true);
    expect((proofCreateAudit!.metadata as Record<string, unknown>).fallback_source).toBe(
      "configured_assignee",
    );

    scenario.artifacts.requirement_id = req.id;
    scenario.artifacts.agent_requirement_id = agentReq.id;
    scenario.artifacts.acceptance_ids = {
      stage: stage.id,
      proof_check: proofAcc.id,
      final: final.id,
      user_confirm: userFinal.id,
      agent_requirement_designated_user_confirm: agentReqFinal.id,
    };
    scenario.artifacts.event_ids = eventIds;
    scenario.artifacts.snapshots = {
      requirement: await ctx.snapshotRequirement(req.id),
      agent_requirement: await ctx.snapshotRequirement(agentReq.id),
    };
    ctx.step(scenario, "Agent and non-assignee denials, audit trail, proof redaction and agent-created requirement behavior verified", {
      denied_payloads: deniedPayloads.length,
      denied_audit_rows: deniedDecides.length,
      human_required_audit_rows: stageAudit.filter(
        (row) => row.reason_code === "HUMAN_REQUIRED",
      ).length,
      proof_present_events: proofEvents.map((event) => ({
        id: event.id,
        type: event.type,
        proof_present: eventPayload(event).proof_present,
      })),
      outbox_rows: outbox.length,
      notices: proofNotices.map((row) => row.user_id),
      agent_requirement_creator: agentReqRow?.created_by,
    });
    ctx.finish(scenario);
  });
});
