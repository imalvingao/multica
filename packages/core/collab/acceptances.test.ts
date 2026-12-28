// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  ACCEPTANCE_FALLBACK_SOURCES,
  DEFAULT_FLOW_ACCEPTANCES,
  DEFAULT_FLOW_GATES,
  acceptanceDecideEligibility,
  acceptanceHistoryFor,
  acceptanceIsExempt,
  acceptanceIsFallbackSource,
  acceptanceIsFinal,
  acceptanceIsPassed,
  acceptanceIsPending,
  acceptanceIsSettled,
  acceptanceIsStage,
  acceptanceIsUserFinal,
  acceptanceLatestFor,
  acceptanceNeedsEvidence,
  acceptanceProofOf,
  acceptanceRequiresReason,
  buildFlowProgress,
  isBlankAcceptanceProof,
  makeAcceptanceSubject,
  parseAcceptanceList,
  parseAcceptanceRecord,
} from "./acceptances";
import { mockAcceptanceRecord } from "./acceptances-mock";
import { makeCollabScope, emptyTemplateConfig } from "./schema";
import { mockTemplateRecord } from "./mock";

function templateWith({
  gatesEnabled = true,
  acceptanceDefs = true,
} = {}) {
  const scope = makeCollabScope("workspace", "t1", "ws1");
  const config = emptyTemplateConfig(scope);
  return mockTemplateRecord("tpl-default", {
    ...config,
    type: "requirement",
    name: "默认需求流程",
    gates: [
      {
        stage: "S1",
        name: "产品确认",
        enabled: gatesEnabled,
        roles: ["product_manager"],
        countersign_mode: "all",
        evidence_required: true,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
      },
      {
        stage: "S2",
        name: "架构确认",
        enabled: true,
        roles: ["tech_manager"],
        countersign_mode: "all",
        evidence_required: true,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
      },
      {
        stage: "S3",
        name: "开发确认（含单元测试）",
        enabled: true,
        roles: ["developer"],
        countersign_mode: "all",
        evidence_required: true,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
      },
      {
        stage: "S4",
        name: "测试确认",
        enabled: true,
        roles: ["tester"],
        countersign_mode: "all",
        evidence_required: true,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
      },
    ],
    acceptances: acceptanceDefs
      ? [
          {
            key: "final_overall_acceptance",
            name: "最终整体验收",
            kind: "final_acceptance",
            roles: [],
            assignees: [],
            criteria: "整体交付满足需求",
            evidence_required: true,
            return_to: "S3",
          },
          {
            key: "user_final_confirmation",
            name: "用户最终验收",
            kind: "user_final",
            roles: [],
            assignees: [],
            criteria: "用户确认验收",
            evidence_required: false,
            return_to: "resubmit",
          },
        ]
      : [],
  });
}

const REQ_ID = "11111111-1111-4111-8111-111111111111";
const OWNER = "00000000-0000-4000-8000-000000000001";
const ACTOR = "00000000-0000-4000-8000-000000000002";

describe("acceptance schema normalization helpers", () => {
  it("normalizes legacy and alternate result shapes leniently", () => {
    const record = parseAcceptanceRecord({
      id: "acc-1",
      scope: { kind: "workspace", tenant_id: "t1", workspace_id: "ws1" },
      rev: 3,
      subject: REQ_ID,
      key: " final_overall_acceptance ",
      kind: "final_acceptance",
      status: { status: "passed" },
      result: { result: "passed" },
      source: "requirement_owner",
      assignees: ["  ", OWNER, OWNER],
      assignee: "",
      proof: { type: "link", ref: "  https://example.test/evidence  ", note: " note " },
      reason: "ok",
      decided_by: OWNER,
      return_to: "S3",
      previous_acceptance: "acc-0",
    });

    expect(record.subject).toEqual({ kind: "requirement", id: REQ_ID });
    expect(record.key).toBe("final_overall_acceptance");
    expect(record.name).toBe("final_overall_acceptance");
    expect(record.status).toBe("passed");
    expect(record.result).toBe("passed");
    expect(record.state).toBe("passed");
    expect(record.decision_source).toBe("final");
    expect(record.fallback_source).toBe("requirement_owner");
    expect(record.assignees).toEqual([OWNER]);
    expect(record.assignee).toBe(OWNER);
    expect(record.proof).toEqual({ type: "link", ref: "https://example.test/evidence", note: "note" });
    expect(record.opinion).toBe("ok");
    expect(record.actual_acceptor).toBe(OWNER);
    expect(record.previous_acceptance_id).toBe("acc-0");
    expect(record.returned_to).toBe("");
  });

  it("fills derived fields for user final rows and returned rounds", () => {
    const userFinal = parseAcceptanceRecord({
      id: "acc-user",
      kind: "user_final",
      status: "pending",
      subject: { kind: "requirement", id: REQ_ID },
    });
    expect(userFinal.decision_source).toBe("user_final");
    expect(userFinal.return_to).toBe("resubmit");
    expect(userFinal.fallback_source).toBe("");
    expect(userFinal.name).toBe("user_final");

    const returned = parseAcceptanceRecord({
      id: "acc-returned",
      kind: "stage_acceptance",
      status: "returned",
      return_to: "S3",
      opinion: "补充证据",
    });
    expect(returned.status).toBe("returned");
    expect(returned.returned_to).toBe("S3");
    expect(returned.reason).toBe("补充证据");
    expect(returned.decision_source).toBe("stage");
  });

  it("falls back safely on empty, unknown, or malformed records and lists", () => {
    const blank = parseAcceptanceRecord(null);
    expect(blank.id).toBe("");
    expect(blank.kind).toBe("stage_acceptance");
    expect(blank.status).toBe("pending");
    expect(blank.round).toBe(1);
    expect(blank.allowed_actions).toEqual([]);

    const unknown = parseAcceptanceRecord({
      kind: "something_new",
      status: "cancelled",
      round: "3",
      assignees: "not-an-array",
    });
    expect(unknown.kind).toBe("stage_acceptance");
    expect(unknown.status).toBe("pending");
    expect(unknown.round).toBe(3);
    expect(unknown.assignees).toEqual([]);

    const list = parseAcceptanceList({
      items: [
        { id: "a", status: "passed", subject: { kind: "requirement", id: REQ_ID } },
      ],
      next_cursor: 12,
      trace_id: 7,
    });
    expect(list.next_cursor).toBe("");
    expect(list.items).toHaveLength(1);
    expect(list.items[0]?.status).toBe("passed");
    expect(parseAcceptanceList("bad").items).toEqual([]);
    expect(parseAcceptanceList({ items: "not-an-array" }).items).toEqual([]);
  });

  it("provides proof, subject, classification and evidence helpers", () => {
    expect(acceptanceProofOf("test", "  pnpm test  ", "  evidence  ")).toEqual({
      type: "test",
      ref: "pnpm test",
      note: "evidence",
    });
    expect(isBlankAcceptanceProof(null)).toBe(true);
    expect(isBlankAcceptanceProof({ type: "text", ref: "  ", note: "" })).toBe(true);
    expect(isBlankAcceptanceProof({ type: "text", ref: "ok", note: "" })).toBe(false);
    expect(makeAcceptanceSubject(` ${REQ_ID} `)).toEqual({ kind: "requirement", id: REQ_ID });

    const pending = mockAcceptanceRecord({ status: "pending" });
    const passed = mockAcceptanceRecord({ status: "passed" });
    const exempt = mockAcceptanceRecord({ status: "exempt" });
    const returned = mockAcceptanceRecord({ status: "returned" });
    expect(acceptanceIsPending(pending)).toBe(true);
    expect(acceptanceIsPassed(passed)).toBe(true);
    expect(acceptanceIsExempt(exempt)).toBe(true);
    expect(acceptanceIsSettled(passed)).toBe(true);
    expect(acceptanceIsSettled(exempt)).toBe(true);
    expect(acceptanceIsSettled(returned)).toBe(false);
    expect(acceptanceIsStage(pending)).toBe(true);
    expect(acceptanceIsFinal(mockAcceptanceRecord({ kind: "final_acceptance" }))).toBe(true);
    expect(acceptanceIsUserFinal(mockAcceptanceRecord({ kind: "user_final" }))).toBe(true);

    for (const source of ACCEPTANCE_FALLBACK_SOURCES) {
      expect(acceptanceIsFallbackSource(source)).toBe(true);
    }
    expect(acceptanceIsFallbackSource("configured_role")).toBe(false);
    expect(acceptanceIsFallbackSource("")).toBe(false);

    expect(acceptanceRequiresReason("returned")).toBe(true);
    expect(acceptanceRequiresReason("rejected")).toBe(true);
    expect(acceptanceRequiresReason("passed")).toBe(false);

    expect(acceptanceNeedsEvidence(mockAcceptanceRecord({ evidenceRequired: true }))).toBe(true);
    expect(
      acceptanceNeedsEvidence(
        mockAcceptanceRecord({
          evidenceRequired: true,
          proof: { type: "link", ref: "https://example.test/run", note: "" },
        }),
      ),
    ).toBe(false);
    expect(acceptanceNeedsEvidence(mockAcceptanceRecord({ evidenceRequired: false }))).toBe(false);
  });

  it("computes decide eligibility for humans, agents, non-assignees and allowed actions", () => {
    const pending = mockAcceptanceRecord({
      status: "pending",
      assignees: [ACTOR],
      allowedActions: ["decide"],
    });
    expect(acceptanceDecideEligibility(pending, { id: ACTOR, kind: "user" })).toEqual({
      allowed: true,
    });
    expect(acceptanceDecideEligibility(pending, { id: OWNER, kind: "user" })).toEqual({
      allowed: false,
      reason: "not_assignee",
    });
    expect(acceptanceDecideEligibility(pending, { id: ACTOR, kind: "agent" })).toEqual({
      allowed: false,
      reason: "agent",
    });
    expect(
      acceptanceDecideEligibility(
        mockAcceptanceRecord({ status: "passed", assignees: [ACTOR] }),
        { id: ACTOR, kind: "user" },
      ),
    ).toEqual({ allowed: false, reason: "not_pending" });
    expect(
      acceptanceDecideEligibility(pending, { id: "  ", kind: "user" }),
    ).toEqual({ allowed: false, reason: "not_assignee" });

    // The server's caller-scoped allowed_actions is authoritative when present.
    expect(
      acceptanceDecideEligibility(pending, { id: OWNER, kind: "user" }, { allowedActions: ["decide"] }),
    ).toEqual({ allowed: true });
    expect(
      acceptanceDecideEligibility(pending, { id: ACTOR, kind: "user" }, { allowedActions: ["view"] }),
    ).toEqual({ allowed: false, reason: "no_permission" });
    expect(
      acceptanceDecideEligibility(
        mockAcceptanceRecord({ status: "pending", assignees: [ACTOR], allowedActions: ["view"] }),
        { id: ACTOR, kind: "user" },
      ),
    ).toEqual({ allowed: false, reason: "no_permission" });
  });

  it("groups round history by subject and key and picks the latest round", () => {
    const older = mockAcceptanceRecord({
      id: "acc-r1",
      subjectId: REQ_ID,
      key: "qa",
      round: 1,
      status: "returned",
      updatedAt: "2026-01-01T00:00:00.000Z",
    });
    const newer = mockAcceptanceRecord({
      id: "acc-r2",
      subjectId: REQ_ID,
      key: "qa",
      round: 2,
      status: "pending",
      updatedAt: "2026-01-02T00:00:00.000Z",
      previousAcceptanceId: "acc-r1",
    });
    const otherKey = mockAcceptanceRecord({
      id: "acc-other",
      subjectId: REQ_ID,
      key: "final_overall_acceptance",
      round: 1,
    });
    const otherSubject = mockAcceptanceRecord({
      id: "acc-other-subject",
      subjectId: OWNER,
      key: "qa",
      round: 3,
    });

    expect(acceptanceHistoryFor([newer, older, otherKey, otherSubject], newer).map((r) => r.id)).toEqual([
      "acc-r1",
      "acc-r2",
    ]);
    expect(acceptanceLatestFor([older, newer, otherKey, otherSubject], REQ_ID, "qa")?.id).toBe(
      "acc-r2",
    );
    expect(acceptanceLatestFor([older, newer], OTHER_SUBJECT, "qa")).toBeNull();
    expect(
      acceptanceHistoryFor(
        [mockAcceptanceRecord({ id: "nokey-1", key: "", round: 1 }), mockAcceptanceRecord({ id: "nokey-2", key: "", round: 2 })],
        mockAcceptanceRecord({ id: "nokey-1", key: "", round: 1 }),
      ).map((r) => r.id),
    ).toEqual(["nokey-1"]);
  });
});

const OTHER_SUBJECT = OWNER;

function gate(
  stage: string,
  result: string,
  round = 1,
  extra: Record<string, unknown> = {},
) {
  return {
    id: `gate-${stage}-${round}`,
    stage,
    result,
    round,
    updated_at: "2026-01-01T00:00:00.000Z",
    ...extra,
  };
}

describe("buildFlowProgress default S1–S5 flow and record projection", () => {
  it("describes the default flow as S1–S4 gates plus final acceptance and separate user final", () => {
    const progress = buildFlowProgress({});
    expect(progress.usesDefaultFlow).toBe(true);
    expect(progress.subjectId).toBe("");
    expect(progress.steps.map((step) => step.id)).toEqual([
      "gate:S1",
      "gate:S2",
      "gate:S3",
      "gate:S4",
      "final_acceptance:final_overall_acceptance",
      "user_final:user_final_confirmation",
    ]);
    expect(progress.steps.map((step) => step.kind)).toEqual([
      "gate",
      "gate",
      "gate",
      "gate",
      "final_acceptance",
      "user_final",
    ]);
    expect(progress.steps[2]?.name).toContain("单元测试");
    expect(progress.steps.some((step) => /unit/i.test(step.key) || step.kind === "gate" && step.key === "S5")).toBe(
      false,
    );
    expect(progress.steps.every((step) => step.state === "not_started")).toBe(true);
    expect(progress.stageSteps).toHaveLength(4);
    expect(progress.finalAcceptance?.key).toBe("final_overall_acceptance");
    expect(progress.userFinal?.key).toBe("user_final_confirmation");
    expect(progress.currentStepId).toBe("gate:S1");
    expect(progress.internalStagesComplete).toBe(false);
    expect(progress.finalAcceptancePassed).toBe(false);
    expect(progress.userFinalConfirmed).toBe(false);
    expect(DEFAULT_FLOW_GATES.map((item) => item.stage)).toEqual(["S1", "S2", "S3", "S4"]);
    expect(DEFAULT_FLOW_ACCEPTANCES.map((item) => item.key)).toEqual([
      "final_overall_acceptance",
      "user_final_confirmation",
    ]);
  });

  it("tracks gate results and never infers user final confirmation from final acceptance", () => {
    const finalPassed = mockAcceptanceRecord({
      id: "acc-final",
      subjectId: REQ_ID,
      key: "final_overall_acceptance",
      kind: "final_acceptance",
      status: "passed",
      source: "requirement_owner",
      fallbackSource: "requirement_owner",
      decidedBy: OWNER,
      assignees: [OWNER],
    });
    const progress = buildFlowProgress({
      subjectId: REQ_ID,
      gates: [
        gate("S1", "passed", 1, { decided_by: OWNER, decided_at: "2026-01-01T01:00:00Z" }),
        gate("S2", "passed", 1, { decided_by: OWNER }),
        gate("S3", "passed", 2, { decided_by: OWNER }),
        gate("S4", "exempt", 1),
      ],
      acceptances: [finalPassed],
    });

    expect(progress.usesDefaultFlow).toBe(true);
    expect(progress.stageSteps.slice(0, 4).map((step) => step.state)).toEqual([
      "passed",
      "passed",
      "passed",
      "exempt",
    ]);
    expect(progress.stageSteps[2]?.round).toBe(2);
    expect(progress.stageSteps[0]?.decidedBy).toBe(OWNER);
    expect(progress.internalStagesComplete).toBe(true);
    expect(progress.finalAcceptance?.state).toBe("passed");
    expect(progress.finalAcceptance?.isFallback).toBe(true);
    expect(progress.finalAcceptance?.fallbackSource).toBe("requirement_owner");
    expect(progress.finalAcceptance?.actualAcceptor).toBe(OWNER);
    expect(progress.finalAcceptancePassed).toBe(true);
    expect(progress.userFinal).not.toBeNull();
    expect(progress.userFinal?.state).toBe("not_started");
    expect(progress.userFinalConfirmed).toBe(false);
    expect(progress.currentStepId).toBe("user_final:user_final_confirmation");
  });

  it("records an explicit passed user final confirmation separately from the final acceptance", () => {
    const userFinalPassed = mockAcceptanceRecord({
      id: "acc-user",
      subjectId: REQ_ID,
      key: "user_final_confirmation",
      kind: "user_final",
      status: "passed",
      source: "requirement_creator",
      fallbackSource: "requirement_creator",
      decidedBy: OWNER,
      assignees: [OWNER],
    });
    const progress = buildFlowProgress({
      subjectId: REQ_ID,
      gates: [gate("S1", "passed"), gate("S2", "passed"), gate("S3", "passed"), gate("S4", "passed")],
      acceptances: [userFinalPassed],
    });
    expect(progress.finalAcceptance?.state).toBe("not_started");
    expect(progress.finalAcceptancePassed).toBe(false);
    expect(progress.userFinal?.state).toBe("passed");
    expect(progress.userFinalConfirmed).toBe(true);
    expect(progress.currentStepId).toBe("final_acceptance:final_overall_acceptance");
  });

  it("projects configured template gates and acceptances including disabled gates and stage acceptance", () => {
    const template = templateWith();
    const stageAcceptance = mockAcceptanceRecord({
      id: "acc-qa",
      subjectId: REQ_ID,
      key: "final_overall_acceptance",
      kind: "final_acceptance",
      status: "returned",
      reason: "缺少整体验收证据",
      returnTo: "S3",
      returnedTo: "S3",
      round: 2,
      source: "requirement_owner",
      fallbackSource: "requirement_owner",
    });
    const progress = buildFlowProgress({
      subjectId: REQ_ID,
      template,
      gates: [gate("S1", "partially_passed"), gate("S2", "returned"), gate("S3", "rejected")],
      acceptances: [stageAcceptance, mockAcceptanceRecord({ subjectId: OTHER_SUBJECT, kind: "stage_acceptance", key: "other" })],
    });

    expect(progress.usesDefaultFlow).toBe(false);
    expect(progress.stageSteps.filter((step) => step.kind === "gate").map((step) => step.id)).toEqual([
      "gate:S1",
      "gate:S2",
      "gate:S3",
      "gate:S4",
    ]);
    expect(progress.stageSteps[0]).toMatchObject({ state: "blocked", placeholder: false });
    expect(progress.stageSteps[1]?.state).toBe("returned");
    expect(progress.stageSteps[2]?.state).toBe("rejected");
    expect(progress.stageSteps[3]).toMatchObject({ state: "not_started", placeholder: true });
    expect(progress.stageSteps.some((step) => step.id === "acceptance:other")).toBe(false);
    expect(progress.finalAcceptance).toMatchObject({
      state: "returned",
      round: 2,
      reason: "缺少整体验收证据",
      isFallback: true,
      placeholder: false,
    });
    expect(progress.userFinal?.state).toBe("not_started");

    const disabled = buildFlowProgress({
      subjectId: REQ_ID,
      template: templateWith({ gatesEnabled: false, acceptanceDefs: false }),
    });
    expect(disabled.stageSteps.map((step) => step.id)).toEqual(["gate:S2", "gate:S3", "gate:S4"]);
    expect(disabled.finalAcceptance).toBeNull();
    expect(disabled.userFinal).toBeNull();
  });

  it("shows ad-hoc stage acceptance records when a template configures zero acceptance definitions", () => {
    const adHoc = mockAcceptanceRecord({
      id: "acc-adhoc",
      subjectId: REQ_ID,
      key: "qa",
      kind: "stage_acceptance",
      status: "pending",
      roles: ["tester"],
      assignees: [OWNER],
      source: "configured_role",
    });
    const progress = buildFlowProgress({
      subjectId: REQ_ID,
      template: templateWith({ acceptanceDefs: false }),
      acceptances: [adHoc],
    });
    expect(progress.steps.map((step) => step.id)).toEqual([
      "gate:S1",
      "gate:S2",
      "gate:S3",
      "gate:S4",
      "acceptance:qa",
    ]);
    expect(progress.steps.at(-1)).toMatchObject({
      kind: "stage_acceptance",
      state: "pending",
      key: "qa",
      recordId: "acc-adhoc",
      roles: ["tester"],
    });
    expect(progress.currentStepId).toBe("gate:S1");
  });

  it("picks the latest round for gate and acceptance records and keeps no-template records visible", () => {
    const oldGate = gate("S1", "returned", 1, { updated_at: "2026-01-01T00:00:00Z" });
    const newGate = gate("S1", "passed", 2, { updated_at: "2026-01-02T00:00:00Z" });
    const oldStage = mockAcceptanceRecord({
      id: "acc-old",
      subjectId: REQ_ID,
      key: "qa",
      round: 1,
      status: "returned",
      source: "configured_role",
      updatedAt: "2026-01-01T00:00:00Z",
    });
    const newStage = mockAcceptanceRecord({
      id: "acc-new",
      subjectId: REQ_ID,
      key: "qa",
      round: 2,
      status: "pending",
      source: "configured_role",
      updatedAt: "2026-01-02T00:00:00Z",
      previousAcceptanceId: "acc-old",
    });
    const finalRecord = mockAcceptanceRecord({
      id: "acc-final",
      subjectId: REQ_ID,
      key: "final_overall_acceptance",
      kind: "final_acceptance",
      status: "passed",
      source: "project_lead",
      fallbackSource: "project_lead",
      decidedBy: OWNER,
    });

    const progress = buildFlowProgress({
      subjectId: REQ_ID,
      gates: [oldGate, newGate],
      acceptances: [oldStage, newStage, finalRecord],
    });
    expect(progress.usesDefaultFlow).toBe(true);
    expect(progress.stageSteps.find((step) => step.id === "gate:S1")?.state).toBe("passed");
    expect(progress.stageSteps.find((step) => step.id === "gate:S1")?.round).toBe(2);
    expect(progress.stageSteps.find((step) => step.id === "acceptance:qa")).toMatchObject({
      state: "pending",
      round: 2,
      recordId: "acc-new",
    });
    expect(progress.finalAcceptance).toMatchObject({
      state: "passed",
      isFallback: true,
      fallbackSource: "project_lead",
      actualAcceptor: OWNER,
    });
    expect(progress.internalStagesComplete).toBe(false);
    expect(progress.currentStepId).toBe("gate:S2");
  });

  it("does not treat final-only progress as complete internal stages", () => {
    const progress = buildFlowProgress({
      subjectId: REQ_ID,
      template: templateWith(),
      acceptances: [
        mockAcceptanceRecord({
          subjectId: REQ_ID,
          key: "final_overall_acceptance",
          kind: "final_acceptance",
          status: "passed",
        }),
      ],
    });
    expect(progress.internalStagesComplete).toBe(false);
    expect(progress.currentStepId).toBe("gate:S1");
    expect(progress.finalAcceptancePassed).toBe(true);
    expect(progress.userFinalConfirmed).toBe(false);
  });
});
