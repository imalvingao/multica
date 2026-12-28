// @vitest-environment node
import { describe, expect, it } from "vitest";
import { errorCode } from "../api/errors";
import { gateIsAgentSubmitted, gateIsExempt } from "./gates";
import { createMockCollabGateApi } from "./gates-mock";
import { mockScope, mockTemplateRecord } from "./mock";
import type { TemplateGate } from "./schema";

/**
 * Contract-simulation scenarios for REQ-MUL-002 test cases T-11-C01..C06
 * against the T-11a final contract mock (`@11b-M`). These exercise the
 * frontend data layer and mock server semantics; they do not replace the live
 * `@11b-J` integration scenario against the real T-11a server.
 */

const ACTOR_A = "00000000-0000-4000-8000-000000000001";
const ACTOR_B = "00000000-0000-4000-8000-000000000002";
const SUBMITTER = "00000000-0000-4000-8000-000000000003";
const EFFECTIVE_USER = "00000000-0000-4000-8000-000000000004";
const AGENT = {
  kind: "agent" as const,
  id: "00000000-0000-4000-8000-000000000777",
  name: "Dev Agent",
};
const USER_A = { kind: "user" as const, id: ACTOR_A, name: "Tech Manager" };
const USER_B = { kind: "user" as const, id: ACTOR_B, name: "Dev Lead" };
const SCOPE = mockScope("project", "t1", "ws1", "p1");

function reqId(n: number): string {
  return `11111111-1111-4111-8111-${String(n).padStart(12, "0")}`;
}

function gate(overrides: Partial<TemplateGate> = {}): TemplateGate {
  return {
    stage: "arch_review",
    name: "Architecture review",
    enabled: true,
    roles: ["tech_manager", "dev_lead"],
    countersign_mode: "all",
    evidence_required: true,
    allow_exempt: false,
    separation_of_duties: true,
    handover_required: false,
    return_to: "previous",
    ...overrides,
  };
}

function template(id: string, gates: TemplateGate[]) {
  return mockTemplateRecord(id, {
    scope: SCOPE,
    type: "feature",
    name: "Feature",
    fields: [],
    states: [],
    edges: [],
    gates,
    acceptances: [],
  });
}

async function expectCode(promise: Promise<unknown>, status: number, code: string) {
  const error = await promise.then(
    () => {
      throw new Error("expected failure");
    },
    (caught: unknown) => caught,
  );
  expect(error).toMatchObject({ status });
  expect(errorCode(error)).toBe(code);
}

describe("T-11 stage check flows (contract mock @11b-M)", () => {
  it("T-11-C01@11b-M: template gate configuration is frozen as the per-round snapshot", async () => {
    const reviewGate = gate({
      stage: "arch_review",
      roles: ["tech_manager", "dev_lead"],
      countersign_mode: "all",
      evidence_required: true,
      allow_exempt: false,
      separation_of_duties: true,
      handover_required: true,
      return_to: "previous",
    });
    const nextGate = gate({
      stage: "development",
      name: "Development check",
      roles: ["dev_lead"],
      evidence_required: false,
      allow_exempt: false,
      return_to: "current",
    });
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A], dev_lead: [ACTOR_B] },
      templates: [template("tpl-c01", [reviewGate, nextGate])],
    });
    const created = await api.submitGate(
      {
        scope: SCOPE,
        subject: { kind: "requirement", id: reqId(101) },
        stage: "arch_review",
        proof: { type: "link", ref: "https://example.test/design", note: "Design doc" },
      },
      { idempotencyKey: "c01-submit" },
    );
    expect(created.template_id).toBe("tpl-c01");
    expect(created.snapshot).toMatchObject(reviewGate);
    expect(created.snapshot.stage_order).toEqual(["arch_review", "development"]);
    expect(created.roles.map((role) => role.role)).toEqual(["tech_manager", "dev_lead"]);
    expect(created.roles.every((role) => role.mode === "all")).toBe(true);
    expect(created.evidence).toEqual([
      { type: "link", ref: "https://example.test/design", note: "Design doc" },
    ]);
    expect(created.status).toBe("pending");
    expect(created.next_executable_stage).toBe("arch_review");
  });

  it("T-11-C02@11b-M: enabled gates require a check, disabled stages reject, and only whole-gate allow_exempt exempts after evidence validation", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-c02", [
          gate({
            stage: "arch_review",
            roles: ["tech_manager"],
            evidence_required: false,
            allow_exempt: false,
            return_to: "current",
          }),
          gate({
            stage: "release_review",
            name: "Release review",
            enabled: false,
            roles: ["tech_manager"],
            evidence_required: false,
            return_to: "current",
          }),
          gate({
            stage: "emergency_review",
            name: "Emergency review",
            roles: ["tech_manager"],
            evidence_required: true,
            allow_exempt: true,
            return_to: "current",
          }),
        ]),
      ],
    });

    const required = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: reqId(201) },
      stage: "arch_review",
    });
    expect(required.status).toBe("pending");
    expect(gateIsExempt(required)).toBe(false);
    await expectCode(
      api.submitGate({
        scope: SCOPE,
        subject: { kind: "requirement", id: reqId(201) },
        stage: "arch_review",
      }),
      422,
      "INVALID_EDGE",
    );

    // Disabled or unconfigured stages are rejected; they are not auto-exempt.
    await expectCode(
      api.submitGate({
        scope: SCOPE,
        subject: { kind: "requirement", id: reqId(201) },
        stage: "release_review",
      }),
      422,
      "INVALID_EDGE",
    );
    await expectCode(
      api.submitGate({
        scope: SCOPE,
        subject: { kind: "requirement", id: reqId(201) },
        stage: "unconfigured_stage",
      }),
      422,
      "INVALID_EDGE",
    );

    // Evidence validation runs before the exemption branch.
    await expectCode(
      api.submitGate({
        scope: SCOPE,
        subject: { kind: "requirement", id: reqId(201) },
        stage: "emergency_review",
      }),
      422,
      "EVIDENCE_REQUIRED",
    );
    expect(api.records).toHaveLength(1);

    // The exemption branch is only reachable after prior enabled stages pass.
    api.setActor(USER_A);
    const passedRequired = await api.voteGate(
      required.id,
      { result: "pass" },
      { rev: required.rev },
    );
    expect(passedRequired.status).toBe("passed");
    api.setActor(AGENT);
    const exempt = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: reqId(201) },
      stage: "emergency_review",
      proof: { type: "link", ref: "https://example.test/emergency", note: "" },
    });
    expect(exempt.status).toBe("exempt");
    expect(exempt.result).toBe("exempt");
    expect(exempt.source).toBe("exempt");
    expect(exempt.basis).toBe("template_allow_exempt");
    expect(exempt.allow_basis).toBe("template_allow_exempt");
    expect(exempt.decided_by).toBeNull();
    expect(exempt.roster).toEqual([]);
    expect(exempt.checkers).toEqual([]);
    expect(exempt.roles).toEqual([]);
    expect(gateIsExempt(exempt)).toBe(true);
  });

  it("T-11-C03@11b-M: countersign, return with reason, resubmission round, and pass proceed correctly", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
      templates: [
        template("tpl-c03", [
          gate({
            stage: "arch_review",
            roles: ["reviewer"],
            countersign_mode: "all",
            evidence_required: true,
            return_to: "previous",
          }),
          gate({ stage: "development", name: "Development", roles: ["reviewer"] }),
        ]),
      ],
    });
    const first = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: reqId(301) },
      stage: "arch_review",
      proof: { type: "test", ref: "run/1", note: "Initial run" },
    });
    api.setActor(USER_A);
    const partial = await api.voteGate(first.id, { result: "pass" }, { rev: first.rev });
    expect(partial.status).toBe("partially_passed");
    expect(partial.roles[0]?.votes).toHaveLength(1);

    api.setActor(USER_B);
    const returned = await api.voteGate(
      first.id,
      { result: "return", reason: "Add failure-path tests", returnTo: "current" },
      { rev: partial.rev },
    );
    expect(returned.status).toBe("returned");
    expect(returned.return_to).toBe("current");
    expect(returned.returned_stage).toBe("arch_review");
    expect(returned.outcome_reason).toBe("Add failure-path tests");
    expect(returned.decided_by).toBe(ACTOR_B);

    api.setActor(AGENT);
    const second = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: reqId(301) },
      stage: "arch_review",
      proof: { type: "test", ref: "run/2", note: "Failure-path tests" },
    });
    expect(second.round).toBe(2);
    expect(second.previous_gate_id).toBe(first.id);
    expect(second.id).not.toBe(first.id);
    expect(second.roles[0]?.votes).toEqual([]);
    expect(second.status).toBe("pending");

    api.setActor(USER_A);
    const afterA = await api.voteGate(second.id, { result: "pass" }, { rev: second.rev });
    expect(afterA.status).toBe("partially_passed");
    api.setActor(USER_B);
    const passed = await api.voteGate(afterA.id, { result: "pass" }, { rev: afterA.rev });
    expect(passed.status).toBe("passed");
    expect(passed.next_executable_stage).toBe("development");
    expect(passed.decided_by).toBe(ACTOR_B);
  });

  it("T-11-C04@11b-M: separation of duties blocks the actual executor and records explicit overrides", async () => {
    const enforced = createMockCollabGateApi({
      actor: { kind: "user", id: SUBMITTER, name: "Submitter" },
      roleUsers: { tech_manager: [SUBMITTER, ACTOR_A] },
      templates: [
        template("tpl-c04-on", [
          gate({
            roles: ["tech_manager"],
            countersign_mode: "any",
            evidence_required: false,
          }),
        ]),
      ],
    });
    const submitted = await enforced.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: reqId(401) },
      stage: "arch_review",
    });
    expect(submitted.actual_executor_user_id).toBe(SUBMITTER);
    await expectCode(
      enforced.voteGate(submitted.id, { result: "pass" }, { rev: submitted.rev }),
      403,
      "DENIED",
    );
    const unchanged = await enforced.getGate(submitted.id);
    expect(unchanged.status).toBe("pending");
    expect(unchanged.roles[0]?.votes).toEqual([]);
    enforced.setActor(USER_A);
    const checkedByOther = await enforced.voteGate(
      submitted.id,
      { result: "pass" },
      { rev: unchanged.rev },
    );
    expect(checkedByOther.status).toBe("passed");
    expect(checkedByOther.decided_by).toBe(ACTOR_A);

    // An all/sequential group containing the executor is rejected at submit time.
    const unsatisfiable = createMockCollabGateApi({
      actor: { kind: "user", id: SUBMITTER, name: "Submitter" },
      roleUsers: { tech_manager: [SUBMITTER, ACTOR_A] },
      templates: [
        template("tpl-c04-all", [
          gate({
            roles: ["tech_manager"],
            countersign_mode: "all",
            evidence_required: false,
          }),
        ]),
      ],
    });
    await expectCode(
      unsatisfiable.submitGate({
        scope: SCOPE,
        subject: { kind: "requirement", id: reqId(402) },
        stage: "arch_review",
      }),
      422,
      "INVALID_EDGE",
    );
    expect(unsatisfiable.records).toHaveLength(0);

    const explicitOff = createMockCollabGateApi({
      actor: { kind: "user", id: SUBMITTER, name: "Submitter" },
      roleUsers: { tech_manager: [SUBMITTER] },
      templates: [
        template("tpl-c04-off", [
          gate({
            stage: "arch_review",
            roles: ["tech_manager"],
            evidence_required: false,
            separation_of_duties: false,
          }),
        ]),
      ],
    });
    const offRecord = await explicitOff.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: reqId(403) },
      stage: "arch_review",
    });
    expect(offRecord.snapshot.separation_of_duties).toBe(false);
    await expectCode(
      explicitOff.voteGate(offRecord.id, { result: "pass" }, { rev: offRecord.rev }),
      400,
      "INVALID_FIELD",
    );
    const selfChecked = await explicitOff.voteGate(
      offRecord.id,
      { result: "pass", reason: "Explicit same-person confirmation" },
      { rev: offRecord.rev },
    );
    expect(selfChecked.status).toBe("passed");
    expect(selfChecked.decided_by).toBe(SUBMITTER);
    expect(selfChecked.roles[0]?.votes[0]).toMatchObject({
      actor_id: SUBMITTER,
      actual_checker: SUBMITTER,
      separation_of_duties: false,
      separation_of_duties_override: true,
      separation_of_duties_override_basis: "stage_gate.separation_of_duties=false",
    });
  });

  it("T-11-C05@11b-M: an agent can submit evidence but cannot confirm; effective user is not the executor", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      effectiveUserId: EFFECTIVE_USER,
      roleUsers: { tech_manager: [ACTOR_A, EFFECTIVE_USER] },
      templates: [
        template("tpl-c05", [
          gate({
            roles: ["tech_manager"],
            countersign_mode: "any",
            evidence_required: true,
          }),
        ]),
      ],
    });
    const submitted = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: reqId(501) },
      stage: "arch_review",
      proof: { type: "pr", ref: "https://example.test/pr/77", note: "Implementation" },
    });
    expect(gateIsAgentSubmitted(submitted)).toBe(true);
    expect(submitted.submitted_by).toEqual(AGENT);
    expect(submitted.submitted_by_kind).toBe("agent");
    expect(submitted.submitted_by_user).toBe(EFFECTIVE_USER);
    expect(submitted.actual_executor_user_id).toBeNull();
    expect(submitted.status).toBe("pending");
    expect(submitted.allowed_actions).toEqual([]);

    await expectCode(
      api.voteGate(submitted.id, { result: "pass" }, { rev: submitted.rev }),
      403,
      "HUMAN_REQUIRED",
    );
    const stillPending = await api.getGate(submitted.id);
    expect(stillPending.status).toBe("pending");
    expect(stillPending.decided_by).toBeNull();

    // Pure agent submission without an executor: the effective user can vote.
    api.setActor({ kind: "user", id: EFFECTIVE_USER, name: "Effective User" });
    const passed = await api.voteGate(
      submitted.id,
      { result: "pass" },
      { rev: stillPending.rev },
    );
    expect(passed.status).toBe("passed");
    expect(passed.decided_by).toBe(EFFECTIVE_USER);
  });

  it("T-11-C06@11b-M: architecture review requires tech-manager approval and developer countersign, and rejection returns it", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A], dev_lead: [ACTOR_B] },
      templates: [
        template("tpl-c06", [
          gate({
            stage: "arch_review",
            roles: ["tech_manager", "dev_lead"],
            countersign_mode: "all",
            evidence_required: true,
            return_to: "previous",
          }),
          gate({ stage: "development", name: "Development", roles: ["tech_manager"] }),
        ]),
      ],
    });

    const passPath = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: reqId(601) },
      stage: "arch_review",
      proof: { type: "link", ref: "https://example.test/arch", note: "" },
    });
    api.setActor(USER_A);
    const techPass = await api.voteGate(
      passPath.id,
      { result: "pass" },
      { rev: passPath.rev },
    );
    expect(techPass.status).toBe("partially_passed");
    expect(techPass.roles.map((role) => role.votes.length)).toEqual([1, 0]);
    api.setActor(USER_B);
    const fullyPassed = await api.voteGate(
      passPath.id,
      { result: "pass" },
      { rev: techPass.rev },
    );
    expect(fullyPassed.status).toBe("passed");
    expect(fullyPassed.next_executable_stage).toBe("development");

    api.setActor(AGENT);
    const rejectPath = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: reqId(602) },
      stage: "arch_review",
      proof: { type: "link", ref: "https://example.test/arch-2", note: "" },
    });
    api.setActor(USER_A);
    const rejected = await api.voteGate(
      rejectPath.id,
      { result: "reject", reason: "Feasibility not demonstrated" },
      { rev: rejectPath.rev },
    );
    expect(rejected.status).toBe("rejected");
    expect(rejected.outcome_reason).toBe("Feasibility not demonstrated");
    expect(rejected.decided_by).toBe(ACTOR_A);

    api.setActor(AGENT);
    const resubmitted = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: reqId(602) },
      stage: "arch_review",
      proof: { type: "link", ref: "https://example.test/arch-3", note: "" },
    });
    expect(resubmitted.round).toBe(2);
    expect(resubmitted.previous_gate_id).toBe(rejectPath.id);
    expect(resubmitted.status).toBe("pending");
  });
});
