// @vitest-environment node
import { describe, expect, it } from "vitest";
import { errorCode } from "../api/errors";
import { gateIsAgentSubmitted, gateIsExempt } from "./gates";
import { createMockCollabGateApi } from "./gates-mock";
import { mockScope, mockTemplateRecord } from "./mock";
import type { TemplateGate } from "./schema";

/**
 * Contract-simulation scenarios for REQ-MUL-002 test cases T-11-C01..C06
 * against the T-00b HTTP contract mock (`@11b-M`). These exercise the frontend
 * data layer and mock server semantics; they do not replace the live
 * `@11b-J` integration scenario, which requires T-11a.
 */

const ACTOR_A = "00000000-0000-4000-8000-000000000001";
const ACTOR_B = "00000000-0000-4000-8000-000000000002";
const SUBMITTER = "00000000-0000-4000-8000-000000000003";
const AGENT = {
  kind: "agent" as const,
  id: "00000000-0000-4000-8000-000000000777",
  name: "Dev Agent",
};
const USER_A = { kind: "user" as const, id: ACTOR_A, name: "Tech Manager" };
const USER_B = { kind: "user" as const, id: ACTOR_B, name: "Dev Lead" };
const SCOPE = mockScope("project", "t1", "ws1", "p1");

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
  it("T-11-C01@11b-M: template gate configuration is captured as the check snapshot", async () => {
    const reviewGate = gate({
      roles: ["tech_manager", "dev_lead"],
      countersign_mode: "all",
      evidence_required: true,
      allow_exempt: true,
      separation_of_duties: true,
      handover_required: true,
      return_to: "previous",
    });
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A], dev_lead: [ACTOR_B] },
      templates: [template("tpl-c01", [reviewGate])],
    });
    const created = await api.submitGate(
      {
        scope: SCOPE,
        subject: { kind: "requirement", id: "req-c01" },
        stage: "arch_review",
        proof: { type: "link", ref: "https://example.test/design", note: "Design doc" },
      },
      { idempotencyKey: "c01-submit" },
    );
    expect(created.template_id).toBe("tpl-c01");
    expect(created.snapshot).toEqual(reviewGate);
    expect(created.roles.map((role) => role.role)).toEqual(["tech_manager", "dev_lead"]);
    expect(created.roles.every((role) => role.mode === "all")).toBe(true);
    expect(created.evidence).toEqual([
      { type: "link", ref: "https://example.test/design", note: "Design doc" },
    ]);
    expect(created.result).toBe("pending");
  });

  it("T-11-C02@11b-M: enabled gates require a check while disabled gates auto-pass as exempt", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-c02", [
          gate({ stage: "arch_review", roles: ["tech_manager"] }),
          gate({
            stage: "release_review",
            name: "Release review",
            enabled: false,
            roles: ["tech_manager"],
            evidence_required: false,
          }),
        ]),
      ],
    });

    const required = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: "req-c02" },
      stage: "arch_review",
    });
    expect(required.result).toBe("pending");
    expect(gateIsExempt(required)).toBe(false);

    const exempt = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: "req-c02" },
      stage: "release_review",
    });
    expect(exempt.result).toBe("exempt");
    expect(exempt.source).toBe("exempt");
    expect(exempt.allow_basis).toBe("exempt");
    expect(exempt.decided_by).toBeNull();
    expect(gateIsExempt(exempt)).toBe(true);
    expect(exempt.roles[0]).toMatchObject({ exempt: true, users: [], source: "exempt" });
  });

  it("T-11-C03@11b-M: countersign, return with reason, and resubmission round proceed to pass", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
      nextStage: "development",
      templates: [
        template("tpl-c03", [
          gate({
            stage: "arch_review",
            roles: ["reviewer"],
            countersign_mode: "all",
            evidence_required: true,
            return_to: "previous",
          }),
        ]),
      ],
    });
    const first = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: "req-c03" },
      stage: "arch_review",
      proof: { type: "test", ref: "run/1", note: "Initial run" },
    });
    api.setActor(USER_A);
    const partial = await api.voteGate(first.id, { result: "pass" }, { rev: first.rev });
    expect(partial.result).toBe("pending");
    expect(partial.roles[0]?.votes).toHaveLength(1);

    api.setActor(USER_B);
    const returned = await api.voteGate(
      first.id,
      { result: "return", reason: "Add failure-path tests", returnTo: "previous" },
      { rev: partial.rev },
    );
    expect(returned.result).toBe("returned");
    expect(returned.return_to).toBe("previous");
    expect(returned.reason).toBe("Add failure-path tests");
    expect(returned.decided_by).toBe(ACTOR_B);

    api.setActor(AGENT);
    const second = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: "req-c03" },
      stage: "arch_review",
      proof: { type: "test", ref: "run/2", note: "Failure-path tests" },
    });
    expect(second.round).toBe(2);
    expect(second.id).not.toBe(first.id);
    expect(second.roles[0]?.votes).toEqual([]);

    api.setActor(USER_A);
    const afterA = await api.voteGate(second.id, { result: "pass" }, { rev: second.rev });
    expect(afterA.result).toBe("pending");
    api.setActor(USER_B);
    const passed = await api.voteGate(
      second.id,
      { result: "pass" },
      { rev: afterA.rev },
    );
    expect(passed.result).toBe("passed");
    expect(passed.next_stage).toBe("development");
    expect(passed.decided_by).toBe(ACTOR_B);
  });

  it("T-11-C04@11b-M: separation of duties blocks self-check unless explicitly disabled, recording the checker", async () => {
    const enforced = createMockCollabGateApi({
      actor: { kind: "user", id: SUBMITTER, name: "Submitter" },
      roleUsers: { tech_manager: [SUBMITTER, ACTOR_A] },
      templates: [
        template("tpl-c04-on", [
          gate({ roles: ["tech_manager"], countersign_mode: "any", evidence_required: false }),
        ]),
      ],
    });
    const submitted = await enforced.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: "req-c04" },
      stage: "arch_review",
    });
    await expectCode(
      enforced.voteGate(submitted.id, { result: "pass" }, { rev: submitted.rev }),
      422,
      "INVALID_FIELD",
    );
    const unchanged = await enforced.getGate(submitted.id);
    expect(unchanged.result).toBe("pending");
    expect(unchanged.roles[0]?.votes).toEqual([]);
    enforced.setActor(USER_A);
    const checkedByOther = await enforced.voteGate(
      submitted.id,
      { result: "pass" },
      { rev: unchanged.rev },
    );
    expect(checkedByOther.result).toBe("passed");
    expect(checkedByOther.decided_by).toBe(ACTOR_A);

    const explicitOff = createMockCollabGateApi({
      actor: { kind: "user", id: SUBMITTER, name: "Submitter" },
      roleUsers: { tech_manager: [SUBMITTER] },
      templates: [
        template("tpl-c04-off", [
          gate({
            roles: ["tech_manager"],
            evidence_required: false,
            separation_of_duties: false,
          }),
        ]),
      ],
    });
    const offRecord = await explicitOff.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: "req-c04-off" },
      stage: "arch_review",
    });
    expect(offRecord.snapshot.separation_of_duties).toBe(false);
    const selfChecked = await explicitOff.voteGate(
      offRecord.id,
      { result: "pass" },
      { rev: offRecord.rev },
    );
    expect(selfChecked.result).toBe("passed");
    expect(selfChecked.decided_by).toBe(SUBMITTER);
    expect(selfChecked.roles[0]?.votes[0]).toMatchObject({
      actor_id: SUBMITTER,
      actor_kind: "user",
      result: "pass",
    });
  });

  it("T-11-C05@11b-M: an agent submits evidence but cannot confirm a human stage check", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-c05", [
          gate({ roles: ["tech_manager"], evidence_required: true }),
        ]),
      ],
    });
    const submitted = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: "req-c05" },
      stage: "arch_review",
      proof: { type: "pr", ref: "https://example.test/pr/77", note: "Implementation" },
    });
    expect(gateIsAgentSubmitted(submitted)).toBe(true);
    expect(submitted.submitted_by).toEqual(AGENT);
    expect(submitted.result).toBe("pending");
    expect(submitted.allowed_actions).toEqual([]);

    await expectCode(
      api.voteGate(submitted.id, { result: "pass" }, { rev: submitted.rev }),
      403,
      "HUMAN_REQUIRED",
    );
    const stillPending = await api.getGate(submitted.id);
    expect(stillPending.result).toBe("pending");
    expect(stillPending.decided_by).toBeNull();

    api.setActor(USER_A);
    const passed = await api.voteGate(
      submitted.id,
      { result: "pass" },
      { rev: stillPending.rev },
    );
    expect(passed.result).toBe("passed");
    expect(passed.decided_by).toBe(ACTOR_A);
  });

  it("T-11-C06@11b-M: architecture review requires tech-manager check and dev feasibility countersign, and rejection returns it", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A], dev_lead: [ACTOR_B] },
      nextStage: "development",
      templates: [
        template("tpl-c06", [
          gate({
            stage: "arch_review",
            roles: ["tech_manager", "dev_lead"],
            countersign_mode: "all",
            evidence_required: true,
            return_to: "previous",
          }),
        ]),
      ],
    });

    const passPath = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: "req-c06-pass" },
      stage: "arch_review",
      proof: { type: "link", ref: "https://example.test/arch", note: "" },
    });
    api.setActor(USER_A);
    const techPass = await api.voteGate(
      passPath.id,
      { result: "pass" },
      { rev: passPath.rev },
    );
    expect(techPass.result).toBe("pending");
    expect(techPass.roles.map((role) => role.votes.length)).toEqual([1, 0]);
    api.setActor(USER_B);
    const fullyPassed = await api.voteGate(
      passPath.id,
      { result: "pass" },
      { rev: techPass.rev },
    );
    expect(fullyPassed.result).toBe("passed");
    expect(fullyPassed.next_stage).toBe("development");

    api.setActor(AGENT);
    const rejectPath = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: "req-c06-reject" },
      stage: "arch_review",
      proof: { type: "link", ref: "https://example.test/arch-2", note: "" },
    });
    api.setActor(USER_A);
    const rejected = await api.voteGate(
      rejectPath.id,
      { result: "reject", reason: "Feasibility not demonstrated" },
      { rev: rejectPath.rev },
    );
    expect(rejected.result).toBe("rejected");
    expect(rejected.reason).toBe("Feasibility not demonstrated");
    expect(rejected.decided_by).toBe(ACTOR_A);

    api.setActor(AGENT);
    const resubmitted = await api.submitGate({
      scope: SCOPE,
      subject: { kind: "requirement", id: "req-c06-reject" },
      stage: "arch_review",
      proof: { type: "link", ref: "https://example.test/arch-3", note: "" },
    });
    expect(resubmitted.round).toBe(2);
    expect(resubmitted.result).toBe("pending");
  });
});
