// @vitest-environment node
import { describe, expect, it } from "vitest";
import { makeCollabScope } from "./schema";
import { mockGateRecord, type MockGateRecordOptions } from "./gates-mock";
import {
  gateBlockedRoles,
  gateIsAgentSubmitted,
  gateIsExempt,
  gateIsPending,
  gateMissingEvidence,
  gatePassedCount,
  gateProofOf,
  gateRoleBlockedReason,
  gateRolePassed,
  gateRoleStatus,
  gateRoleUsers,
  gateSamePersonRestriction,
  gateSelfCheckAllowed,
  gateSnapshotOf,
  gateVoteEligibility,
  isBlankProof,
  makeGateSubject,
  parseCollabGateList,
  parseGateRecord,
} from "./gates";

const scope = makeCollabScope("workspace", "t1", "ws1");
const ACTOR_A = "00000000-0000-4000-8000-000000000001";
const ACTOR_B = "00000000-0000-4000-8000-000000000002";
const SUBMITTER = "00000000-0000-4000-8000-000000000009";

function vote(actorId: string, result: "pass" | "return" | "reject", round = 1) {
  return {
    actor_id: actorId,
    actor_kind: "user" as const,
    actor_name: "",
    role: "reviewer",
    result,
    reason: "",
    return_to: "",
    round,
    voted_at: "2026-01-01T01:00:00Z",
  };
}

function record(overrides: Omit<MockGateRecordOptions, "scope">) {
  return mockGateRecord("gate-1", { ...overrides, scope });
}

describe("lenient gate record parsing", () => {
  it("accepts contract/REQ field aliases and fills normalized defaults", () => {
    const parsed = parseGateRecord({
      id: "gate-alias",
      scope: { kind: "project", tenant_id: "t1", workspace_id: "ws1", project_id: "p1" },
      subject: { kind: "story", id: "req-1" },
      stage: "arch_review",
      status: "passed",
      current_round: 2,
      rev: 4,
      submitter: { type: "agent", actor_id: "agent-1", name: "Dev Agent" },
      actual_checker: ACTOR_A,
      checked_at: "2026-01-02T00:00:00Z",
      return_target: "previous",
      proofs: [{ type: "pr", ref: "#12" }],
      gate_config: {
        stage: "arch_review",
        name: "Architecture review",
        enabled: true,
        roles: ["tech_manager", "dev_lead"],
        countersign_mode: "all",
        evidence_required: true,
        allow_exempt: true,
        separation_of_duties: true,
        handover_required: false,
        return_to: "previous",
      },
    });

    expect(parsed.result).toBe("passed");
    expect(parsed.round).toBe(2);
    expect(parsed.decided_by).toBe(ACTOR_A);
    expect(parsed.decided_at).toBe("2026-01-02T00:00:00Z");
    expect(parsed.return_to).toBe("previous");
    expect(parsed.submitted_by).toEqual({
      kind: "agent",
      id: "agent-1",
      name: "Dev Agent",
    });
    expect(parsed.evidence).toEqual([{ type: "pr", ref: "#12", note: "" }]);
    expect(parsed.snapshot.roles).toEqual(["tech_manager", "dev_lead"]);
    expect(parsed.snapshot.evidence_required).toBe(true);
    expect(parsed.snapshot.return_to).toBe("previous");
    expect(parsed.roles.map((role) => role.role)).toEqual(["tech_manager", "dev_lead"]);
    expect(parsed.roles.every((role) => role.mode === "all")).toBe(true);
    expect(gateIsAgentSubmitted(parsed)).toBe(true);
    expect(gateMissingEvidence(parsed)).toBe(false);
  });

  it("degrades safely on malformed raw records and unknown enums", () => {
    const parsed = parseGateRecord({
      id: "gate-bad",
      result: "unexpected",
      subject: "not-an-object",
      roles: "not-a-list",
      evidence: { type: "link", ref: "https://example.test/proof" },
    });
    expect(parsed.result).toBe("pending");
    expect(parsed.subject).toEqual({ kind: "requirement", id: "" });
    expect(parsed.roles).toEqual([]);
    expect(parsed.evidence).toEqual([
      { type: "link", ref: "https://example.test/proof", note: "" },
    ]);
    expect(parsed.round).toBe(1);
    expect(parsed.snapshot.countersign_mode).toBe("all");
  });

  it("normalizes role states, dedupes evidence, and derives missing submitter", () => {
    const parsed = parseGateRecord({
      id: "gate-roles",
      scope: { kind: "workspace", tenant_id: "t1", workspace_id: "ws1" },
      stage: "review",
      result: "pending",
      snapshot: {
        stage: "review",
        roles: ["reviewer"],
        countersign_mode: "any",
        separation_of_duties: false,
      },
      roles: ["reviewer"],
      submissions: [
        {
          id: "s1",
          round: 1,
          submitted_by: { actor_kind: "agent", user_id: "agent-9" },
          proofs: [{ type: "link", ref: "https://example.test/a" }],
          proof: { type: "link", ref: "https://example.test/a" },
        },
      ],
      evidence: [
        { type: "link", ref: "https://example.test/a" },
        { type: "link", ref: "https://example.test/a" },
      ],
      opinion: "needs work",
      source: "workspace",
    });
    expect(parsed.roles[0]?.role).toBe("reviewer");
    expect(parsed.roles[0]?.mode).toBe("any");
    expect(parsed.roles[0]?.source).toBe("workspace");
    expect(parsed.submitted_by).toEqual({
      kind: "agent",
      id: "agent-9",
      name: "",
    });
    expect(parsed.evidence).toHaveLength(1);
    expect(parsed.reason).toBe("needs work");
    expect(parsed.snapshot.separation_of_duties).toBe(false);
    expect(parsed.separation_of_duties).toBe(false);
  });

  it("parses gate list envelopes", () => {
    const raw = record({ rolesConfig: ["reviewer"], roleUsers: { reviewer: [ACTOR_A] } });
    const parsed = parseCollabGateList({
      items: [raw],
      next_cursor: "next",
      trace_id: "trace-1",
    });
    expect(parsed.items).toHaveLength(1);
    expect(parsed.next_cursor).toBe("next");
    expect(parsed.trace_id).toBe("trace-1");
  });
});

describe("countersign and role state helpers", () => {
  it("requires all resolved users to pass in all mode", () => {
    const base = record({
      rolesConfig: ["reviewer"],
      roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
      roles: [
        {
          role: "reviewer",
          users: [ACTOR_A, ACTOR_B],
          candidates: [],
          source: "project",
          mode: "all",
          exempt: false,
          blocked_reason: null,
          votes: [vote(ACTOR_A, "pass")],
        },
      ],
    });
    expect(gateRolePassed(base, base.roles[0]!)).toBe(false);
    expect(gateRoleStatus(base, base.roles[0]!)).toBe("pending");
    const passed = {
      ...base,
      roles: [
        {
          ...base.roles[0]!,
          votes: [...base.roles[0]!.votes, vote(ACTOR_B, "pass")],
        },
      ],
    };
    expect(gateRolePassed(passed, passed.roles[0]!)).toBe(true);
    expect(gateRoleStatus(passed, passed.roles[0]!)).toBe("passed");
  });

  it("supports any and sequential countersign modes", () => {
    const any = record({
      rolesConfig: ["reviewer"],
      roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
      snapshot: { countersign_mode: "any" },
      roles: [
        {
          role: "reviewer",
          users: [ACTOR_A, ACTOR_B],
          candidates: [],
          source: "project",
          mode: "any",
          exempt: false,
          blocked_reason: null,
          votes: [vote(ACTOR_A, "pass")],
        },
      ],
    });
    expect(gateRolePassed(any, any.roles[0]!)).toBe(true);

    const sequentialPartial = record({
      rolesConfig: ["reviewer"],
      roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
      snapshot: { countersign_mode: "sequential" },
      roles: [
        {
          role: "reviewer",
          users: [ACTOR_A, ACTOR_B],
          candidates: [],
          source: "project",
          mode: "sequential",
          exempt: false,
          blocked_reason: null,
          votes: [vote(ACTOR_A, "pass")],
        },
      ],
    });
    expect(gateRolePassed(sequentialPartial, sequentialPartial.roles[0]!)).toBe(false);
    const sequentialDone = {
      ...sequentialPartial,
      roles: [
        {
          ...sequentialPartial.roles[0]!,
          votes: [...sequentialPartial.roles[0]!.votes, vote(ACTOR_B, "pass")],
        },
      ],
    };
    expect(gateRolePassed(sequentialDone, sequentialDone.roles[0]!)).toBe(true);
  });

  it("ignores votes from earlier rounds", () => {
    const rolled = record({
      rolesConfig: ["reviewer"],
      roleUsers: { reviewer: [ACTOR_A] },
      round: 2,
      roles: [
        {
          role: "reviewer",
          users: [ACTOR_A],
          candidates: [],
          source: "project",
          mode: "all",
          exempt: false,
          blocked_reason: null,
          votes: [vote(ACTOR_A, "pass", 1)],
        },
      ],
    });
    expect(gateRolePassed(rolled, rolled.roles[0]!)).toBe(false);
  });

  it("reports blocked roles and counts passed roles", () => {
    const blocked = record({
      rolesConfig: ["tech_manager", "dev_lead"],
      roleBlocked: { tech_manager: "ROLE_UNMAPPED", dev_lead: "ROLE_FORBIDDEN" },
    });
    expect(gateRoleBlockedReason(blocked, blocked.roles[0]!)).toBe("ROLE_UNMAPPED");
    expect(gateBlockedRoles(blocked)).toEqual([
      { role: "tech_manager", reason: "ROLE_UNMAPPED" },
      { role: "dev_lead", reason: "ROLE_FORBIDDEN" },
    ]);
    expect(gateRoleStatus(blocked, blocked.roles[0]!)).toBe("blocked");

    const emptyUsers = record({ rolesConfig: ["reviewer"] });
    expect(gateRoleBlockedReason(emptyUsers, emptyUsers.roles[0]!)).toBe("ROLE_UNMAPPED");
    // Explicit candidates resolve users as a fallback.
    const candidateRole = {
      ...emptyUsers.roles[0]!,
      candidates: [ACTOR_A],
    };
    expect(gateRoleUsers(candidateRole)).toEqual([ACTOR_A]);
    expect(gateRoleBlockedReason(emptyUsers, candidateRole)).toBeNull();
  });

  it("treats disabled or exempt gates and roles as exempt without blocking", () => {
    const disabled = mockGateRecord("gate-disabled", {
      scope,
      rolesConfig: ["reviewer"],
      snapshot: { enabled: false },
      result: "exempt",
    });
    expect(gateIsExempt(disabled)).toBe(true);
    expect(gateIsPending(disabled)).toBe(false);
    expect(gateRoleBlockedReason(disabled, disabled.roles[0]!)).toBeNull();
    expect(gateRoleStatus(disabled, disabled.roles[0]!)).toBe("exempt");
    expect(gateBlockedRoles(disabled)).toEqual([]);
    expect(gatePassedCount(disabled)).toEqual({ passed: 1, total: 1 });
    expect(gateSnapshotOf(disabled).enabled).toBe(false);
  });
});

describe("evidence, separation of duties, and vote eligibility", () => {
  it("detects missing required evidence and proof helpers", () => {
    const required = record({
      rolesConfig: ["reviewer"],
      roleUsers: { reviewer: [ACTOR_A] },
      snapshot: { evidence_required: true },
    });
    expect(gateMissingEvidence(required)).toBe(true);
    const provided = record({
      rolesConfig: ["reviewer"],
      roleUsers: { reviewer: [ACTOR_A] },
      snapshot: { evidence_required: true },
      evidence: [gateProofOf("link", " https://example.test/pr ", " PR note ")],
    });
    expect(gateMissingEvidence(provided)).toBe(false);
    expect(provided.evidence[0]).toEqual({
      type: "link",
      ref: "https://example.test/pr",
      note: "PR note",
    });
    expect(isBlankProof(null)).toBe(true);
    expect(isBlankProof(gateProofOf("text", "   "))).toBe(true);
    expect(isBlankProof(gateProofOf("text", "ok"))).toBe(false);
    expect(makeGateSubject("epic", "e-1")).toEqual({ kind: "epic", id: "e-1" });
  });

  it("enforces separation of duties for user submitters and allows explicit same-person checks", () => {
    const restricted = record({
      rolesConfig: ["tech_manager"],
      roleUsers: { tech_manager: [SUBMITTER, ACTOR_A] },
      submittedBy: { kind: "user", id: SUBMITTER, name: "Tech Lead" },
    });
    expect(gateSamePersonRestriction(restricted)).toBe(true);
    expect(gateSelfCheckAllowed(restricted)).toBe(false);
    expect(
      gateVoteEligibility(restricted, { id: SUBMITTER, kind: "user" }),
    ).toEqual({ allowed: false, reason: "sod", role: "tech_manager" });
    expect(
      gateVoteEligibility(restricted, { id: ACTOR_A, kind: "user" }),
    ).toEqual({ allowed: true, role: "tech_manager" });

    const allowed = record({
      rolesConfig: ["tech_manager"],
      roleUsers: { tech_manager: [SUBMITTER] },
      submittedBy: { kind: "user", id: SUBMITTER, name: "Tech Lead" },
      separationOfDuties: false,
    });
    expect(gateSamePersonRestriction(allowed)).toBe(false);
    expect(gateSelfCheckAllowed(allowed)).toBe(true);
    expect(
      gateVoteEligibility(allowed, { id: SUBMITTER, kind: "user" }),
    ).toEqual({ allowed: true, role: "tech_manager" });
  });

  it("returns precise eligibility reasons for agents, finalized gates, resolvers, and duplicate votes", () => {
    const pending = record({
      rolesConfig: ["reviewer"],
      roleUsers: { reviewer: [ACTOR_A] },
      allowedActions: ["vote"],
    });
    expect(gateVoteEligibility(pending, { id: ACTOR_A, kind: "agent" })).toEqual({
      allowed: false,
      reason: "agent",
    });
    expect(gateVoteEligibility(pending, { id: ACTOR_B, kind: "user" })).toEqual({
      allowed: false,
      reason: "not_resolver",
    });
    expect(gateVoteEligibility(pending, { id: ACTOR_A, kind: "user" })).toEqual({
      allowed: true,
      role: "reviewer",
    });

    const alreadyVoted = record({
      rolesConfig: ["reviewer"],
      roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
      roles: [
        {
          role: "reviewer",
          users: [ACTOR_A, ACTOR_B],
          candidates: [],
          source: "project",
          mode: "all",
          exempt: false,
          blocked_reason: null,
          votes: [vote(ACTOR_A, "pass")],
        },
      ],
    });
    expect(gateVoteEligibility(alreadyVoted, { id: ACTOR_A, kind: "user" })).toEqual({
      allowed: false,
      reason: "already_voted",
      role: "reviewer",
    });

    const finalized = record({
      rolesConfig: ["reviewer"],
      roleUsers: { reviewer: [ACTOR_A] },
      result: "passed",
    });
    expect(gateVoteEligibility(finalized, { id: ACTOR_A, kind: "user" })).toEqual({
      allowed: false,
      reason: "finalized",
    });

    const exempt = record({
      rolesConfig: ["reviewer"],
      roleUsers: { reviewer: [ACTOR_A] },
      result: "exempt",
      snapshot: { enabled: false },
    });
    expect(gateVoteEligibility(exempt, { id: ACTOR_A, kind: "user" })).toEqual({
      allowed: false,
      reason: "exempt",
    });

    const blocked = record({
      rolesConfig: ["reviewer"],
      roleBlocked: { reviewer: "ROLE_FORBIDDEN" },
    });
    expect(gateVoteEligibility(blocked, { id: ACTOR_A, kind: "user" })).toEqual({
      allowed: false,
      reason: "role_blocked",
      role: "reviewer",
    });
  });
});
