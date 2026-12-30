// @vitest-environment node
import { describe, expect, it } from "vitest";
import { makeCollabScope } from "./schema";
import { mockGateRecord } from "./gates-mock";
import {
  gateBlockedRoles,
  gateCanReopen,
  gateIsAgentSubmitted,
  gateIsExempt,
  gateIsPaused,
  gateIsPending,
  gateIsSequential,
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
  gateVoteIsSodOverride,
  isBlankProof,
  makeGateSubject,
  normalizeGateRecord,
  parseCollabGateList,
  parseGateRecord,
  type GateVote,
} from "./gates";
import { GateRecordSchema } from "./gates";

const scope = makeCollabScope("workspace", "t1", "ws1");
const ACTOR_A = "00000000-0000-4000-8000-000000000001";
const ACTOR_B = "00000000-0000-4000-8000-000000000002";
const ACTOR_C = "00000000-0000-4000-8000-000000000003";
const SUBMITTER = "00000000-0000-4000-8000-000000000009";
const AGENT_ID = "00000000-0000-4000-8000-000000000777";
const REQUIREMENT_ID = "11111111-1111-4111-8111-111111111111";

function vote(
  actorId: string,
  result: "pass" | "return" | "reject",
  round = 1,
  role = "reviewer",
): GateVote {
  return normalizeGateRecord(
    GateRecordSchema.parse({
      id: "gate-1",
      stage: "arch_review",
      status: "pending",
      votes: [
        {
          id: `vote-${actorId}-${round}`,
          gate_id: "gate-1",
          user_id: actorId,
          actual_checker: actorId,
          role,
          result,
          round,
          voted_at: "2026-01-01T01:00:00Z",
        },
      ],
    }),
  ).votes[0]!;
}

function baseRecord(overrides: Record<string, unknown> = {}) {
  return parseGateRecord({
    id: "gate-1",
    scope: { kind: "workspace", tenant_id: "t1", workspace_id: "ws1" },
    rev: 1,
    subject: { kind: "requirement", id: REQUIREMENT_ID },
    stage: "S2",
    name: "Architecture design",
    round: 1,
    template_id: "tpl-1",
    template_version: 2,
    template_rev: 3,
    status: "pending",
    source: "votes",
    config: {
      stage: "S2",
      name: "Architecture design",
      enabled: true,
      roles: ["tech_manager", "developer"],
      countersign_mode: "all",
      evidence_required: false,
      allow_exempt: false,
      separation_of_duties: true,
      handover_required: false,
      return_to: "current",
      stage_order: ["S1", "S2", "S3"],
    },
    roster: [
      {
        role: "tech_manager",
        users: [ACTOR_A],
        source: "project",
        mode: "all",
        policy_rev: 3,
      },
      {
        role: "developer",
        users: [ACTOR_B],
        source: "project",
        mode: "all",
        policy_rev: 3,
      },
    ],
    checkers: [ACTOR_A, ACTOR_B],
    votes: [],
    submitted_by: AGENT_ID,
    submitted_by_kind: "agent",
    submitted_by_user: ACTOR_C,
    next_executable_stage: "S2",
    created_by: AGENT_ID,
    updated_by: AGENT_ID,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  });
}

describe("lenient gate record parsing", () => {
  it("parses the T-11a contract GateView fields and derives workbench state", () => {
    const parsed = baseRecord({
      proof: { type: "link", ref: "https://docs.example/architecture-v1" },
      status: "pending",
    });
    expect(parsed.status).toBe("pending");
    expect(parsed.result).toBe("pending");
    expect(parsed.snapshot).toMatchObject({
      stage: "S2",
      name: "Architecture design",
      roles: ["tech_manager", "developer"],
      countersign_mode: "all",
      stage_order: ["S1", "S2", "S3"],
    });
    expect(parsed.roles.map((role) => [role.role, role.users, role.mode])).toEqual([
      ["tech_manager", [ACTOR_A], "all"],
      ["developer", [ACTOR_B], "all"],
    ]);
    expect(parsed.checkers).toEqual([ACTOR_A, ACTOR_B]);
    expect(parsed.submitted_by).toEqual({ kind: "agent", id: AGENT_ID, name: "" });
    expect(parsed.submitted_by_kind).toBe("agent");
    expect(parsed.submitted_by_user).toBe(ACTOR_C);
    expect(parsed.actual_executor_user_id).toBeNull();
    expect(gateIsAgentSubmitted(parsed)).toBe(true);
    expect(gateMissingEvidence(parsed)).toBe(false);
    expect(parsed.evidence).toEqual([
      { type: "link", ref: "https://docs.example/architecture-v1", note: "" },
    ]);
    expect(parsed.submissions).toHaveLength(1);
    expect(parsed.submissions[0]?.round).toBe(1);
  });

  it("preserves actual executor, returned stage, superseding and basis fields", () => {
    const returned = baseRecord({
      status: "returned",
      return_to: "previous",
      returned_stage: "S1",
      outcome_reason: "Revise design",
      decided_by: ACTOR_A,
      decided_at: "2026-01-02T00:00:00Z",
      actual_executor_user_id: SUBMITTER,
      previous_gate_id: "00000000-0000-4000-8000-000000000999",
      votes: [
        {
          id: "vote-1",
          gate_id: "gate-1",
          user_id: ACTOR_A,
          actual_checker: ACTOR_A,
          role: "tech_manager",
          round: 1,
          result: "return",
          reason: "Revise design",
          separation_of_duties: true,
          separation_of_duties_override: false,
          voted_at: "2026-01-02T00:00:00Z",
        },
      ],
    });
    expect(returned.result).toBe("returned");
    expect(returned.return_to).toBe("previous");
    expect(returned.returned_stage).toBe("S1");
    expect(returned.reason).toBe("Revise design");
    expect(returned.actual_executor_user_id).toBe(SUBMITTER);
    expect(returned.previous_gate_id).toBe("00000000-0000-4000-8000-000000000999");
    expect(returned.decided_by).toBe(ACTOR_A);
    expect(returned.votes[0]).toMatchObject({
      actor_id: ACTOR_A,
      actual_checker: ACTOR_A,
      result: "return",
      reason: "Revise design",
    });
    expect(returned.roles[0]?.votes).toHaveLength(1);

    const overridden = baseRecord({
      status: "passed",
      config: {
        stage: "S2",
        name: "Architecture design",
        enabled: true,
        roles: ["tech_manager"],
        countersign_mode: "all",
        evidence_required: false,
        allow_exempt: false,
        separation_of_duties: false,
        handover_required: false,
        return_to: "current",
        stage_order: ["S1", "S2", "S3"],
      },
      roster: [
        {
          role: "tech_manager",
          users: [SUBMITTER],
          source: "project",
          mode: "all",
          policy_rev: 3,
        },
      ],
      votes: [
        {
          id: "vote-2",
          gate_id: "gate-1",
          user_id: SUBMITTER,
          actual_checker: SUBMITTER,
          role: "tech_manager",
          round: 1,
          result: "pass",
          separation_of_duties: false,
          separation_of_duties_override: true,
          separation_of_duties_override_basis: "stage_gate.separation_of_duties=false",
          voted_at: "2026-01-02T00:00:00Z",
        },
      ],
    });
    expect(overridden.votes[0]).toMatchObject({
      separation_of_duties: false,
      separation_of_duties_override: true,
      separation_of_duties_override_basis: "stage_gate.separation_of_duties=false",
    });
  });

  it("parses explicit whole-gate exemption records with empty roster", () => {
    const exempt = baseRecord({
      status: "exempt",
      source: "exempt",
      basis: "template_allow_exempt",
      exempt: true,
      roster: [],
      checkers: [],
      votes: [],
      proof: { type: "link", ref: "https://docs.example/evidence" },
      decided_by: "",
      decided_at: "",
      next_executable_stage: "S3",
    });
    expect(exempt.result).toBe("exempt");
    expect(gateIsExempt(exempt)).toBe(true);
    expect(gateIsPending(exempt)).toBe(false);
    expect(exempt.roles).toEqual([]);
    expect(exempt.allow_basis).toBe("template_allow_exempt");
    expect(exempt.decided_by).toBeNull();
    expect(exempt.next_stage).toBe("S3");
    expect(gatePassedCount(exempt)).toEqual({ passed: 0, total: 0 });
  });

  it("accepts legacy field aliases leniently and degrades on malformed payloads", () => {
    const legacy = parseGateRecord({
      id: "gate-alias",
      scope: { kind: "project", tenant_id: "t1", workspace_id: "ws1", project_id: "p1" },
      subject: { kind: "requirement", id: REQUIREMENT_ID },
      stage: "arch_review",
      result: "passed",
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
    expect(legacy.result).toBe("passed");
    expect(legacy.round).toBe(2);
    expect(legacy.decided_by).toBe(ACTOR_A);
    expect(legacy.return_to).toBe("previous");
    expect(legacy.submitted_by).toEqual({ kind: "agent", id: "agent-1", name: "Dev Agent" });
    expect(legacy.evidence).toEqual([{ type: "pr", ref: "#12", note: "" }]);
    expect(legacy.snapshot.roles).toEqual(["tech_manager", "dev_lead"]);
    expect(legacy.roles.map((role) => role.role)).toEqual(["tech_manager", "dev_lead"]);
    expect(legacy.roles.every((role) => role.mode === "all")).toBe(true);

    const malformed = parseGateRecord({
      id: "gate-bad",
      result: "unexpected",
      subject: "not-an-object",
      roster: "not-a-list",
      status: "unknown",
    });
    expect(malformed.status).toBe("pending");
    expect(malformed.result).toBe("pending");
    expect(malformed.subject).toEqual({ kind: "requirement", id: "" });
    expect(malformed.roles).toEqual([]);
    expect(malformed.round).toBe(1);
    expect(malformed.snapshot.countersign_mode).toBe("all");
  });

  it("parses gate list envelopes and normalizes items", () => {
    const raw = mockGateRecord("00000000-0000-4000-8000-000000000123", {
      scope,
      subject: { kind: "requirement", id: REQUIREMENT_ID },
      rolesConfig: ["reviewer"],
      roleUsers: { reviewer: [ACTOR_A] },
    });
    const parsed = parseCollabGateList({
      items: [raw],
      next_cursor: "next",
      trace_id: "trace-1",
    });
    expect(parsed.items).toHaveLength(1);
    expect(parsed.items[0]?.roles[0]?.users).toEqual([ACTOR_A]);
    expect(parsed.next_cursor).toBe("next");
    expect(parsed.trace_id).toBe("trace-1");
  });
});

describe("countersign and role state helpers", () => {
  it("requires all resolved users to pass in all mode", () => {
    const base = baseRecord({
      roster: [
        {
          role: "reviewer",
          users: [ACTOR_A, ACTOR_B],
          source: "project",
          mode: "all",
          policy_rev: 1,
        },
      ],
      config: {
        stage: "S2",
        name: "Architecture design",
        enabled: true,
        roles: ["reviewer"],
        countersign_mode: "all",
        evidence_required: false,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
        stage_order: ["S1", "S2", "S3"],
      },
      votes: [vote(ACTOR_A, "pass", 1, "reviewer")],
    });
    expect(gateRolePassed(base, base.roles[0]!)).toBe(false);
    expect(gateRoleStatus(base, base.roles[0]!)).toBe("pending");
    const passed = baseRecord({
      ...base,
      status: "passed",
      votes: [vote(ACTOR_A, "pass", 1, "reviewer"), vote(ACTOR_B, "pass", 1, "reviewer")],
    });
    expect(gateRolePassed(passed, passed.roles[0]!)).toBe(true);
    expect(gateRoleStatus(passed, passed.roles[0]!)).toBe("passed");
  });

  it("supports any and sequential countersign modes and ignores earlier rounds", () => {
    const any = baseRecord({
      roster: [
        { role: "reviewer", users: [ACTOR_A, ACTOR_B], source: "project", mode: "any", policy_rev: 1 },
      ],
      config: {
        stage: "S2",
        name: "Architecture design",
        enabled: true,
        roles: ["reviewer"],
        countersign_mode: "any",
        evidence_required: false,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
        stage_order: ["S1", "S2", "S3"],
      },
      votes: [vote(ACTOR_A, "pass", 1, "reviewer")],
    });
    expect(gateRolePassed(any, any.roles[0]!)).toBe(true);

    const sequentialPartial = baseRecord({
      roster: [
        { role: "reviewer", users: [ACTOR_A, ACTOR_B], source: "project", mode: "sequential", policy_rev: 1 },
      ],
      config: {
        stage: "S2",
        name: "Architecture design",
        enabled: true,
        roles: ["reviewer"],
        countersign_mode: "sequential",
        evidence_required: false,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
        stage_order: ["S1", "S2", "S3"],
      },
      votes: [vote(ACTOR_A, "pass", 1, "reviewer")],
    });
    expect(gateRolePassed(sequentialPartial, sequentialPartial.roles[0]!)).toBe(false);
    const sequentialDone = baseRecord({
      ...sequentialPartial,
      votes: [
        vote(ACTOR_A, "pass", 1, "reviewer"),
        vote(ACTOR_B, "pass", 1, "reviewer"),
      ],
    });
    expect(gateRolePassed(sequentialDone, sequentialDone.roles[0]!)).toBe(true);

    const rolled = baseRecord({
      roster: [
        { role: "reviewer", users: [ACTOR_A], source: "project", mode: "all", policy_rev: 1 },
      ],
      round: 2,
      votes: [vote(ACTOR_A, "pass", 1, "reviewer")],
    });
    expect(gateRolePassed(rolled, rolled.roles[0]!)).toBe(false);
  });

  it("splits comma-joined vote roles across frozen role groups", () => {
    const record = baseRecord({
      roster: [
        { role: "tech_manager", users: [ACTOR_A], source: "project", mode: "all", policy_rev: 1 },
        { role: "developer", users: [ACTOR_A], source: "project", mode: "all", policy_rev: 1 },
      ],
      votes: [vote(ACTOR_A, "pass", 1, "tech_manager,developer")],
    });
    expect(record.roles[0]?.votes).toHaveLength(1);
    expect(record.roles[1]?.votes).toHaveLength(1);
    expect(record.roles.every((role) => gateRolePassed(record, role))).toBe(true);
  });

  it("reports blocked roles and treats only explicit exemption as exempt", () => {
    const blocked = mockGateRecord("gate-blocked", {
      scope,
      rolesConfig: ["tech_manager", "dev_lead"],
      roleBlocked: { tech_manager: "ROLE_UNMAPPED", dev_lead: "ROLE_FORBIDDEN" },
    });
    expect(gateRoleBlockedReason(blocked, blocked.roles[0]!)).toBe("ROLE_UNMAPPED");
    expect(gateBlockedRoles(blocked)).toEqual([
      { role: "tech_manager", reason: "ROLE_UNMAPPED" },
      { role: "dev_lead", reason: "ROLE_FORBIDDEN" },
    ]);
    expect(gateRoleStatus(blocked, blocked.roles[0]!)).toBe("blocked");

    const candidateRole = {
      ...blocked.roles[0]!,
      users: [],
      candidates: [ACTOR_A],
      blocked_reason: null,
    };
    expect(gateRoleUsers(candidateRole)).toEqual([ACTOR_A]);
    expect(gateRoleBlockedReason(blocked, candidateRole)).toBeNull();

    const disabled = baseRecord({
      status: "pending",
      config: {
        stage: "S2",
        name: "Architecture design",
        enabled: false,
        roles: ["tech_manager"],
        countersign_mode: "all",
        evidence_required: false,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
        stage_order: ["S2"],
      },
    });
    expect(gateIsExempt(disabled)).toBe(false);
    expect(gateSnapshotOf(disabled).enabled).toBe(false);
  });
});

describe("evidence, separation of duties, and vote eligibility", () => {
  it("detects missing required evidence and proof helpers", () => {
    const required = baseRecord({
      config: {
        stage: "S2",
        name: "Architecture design",
        enabled: true,
        roles: ["tech_manager"],
        countersign_mode: "all",
        evidence_required: true,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
        stage_order: ["S2"],
      },
    });
    expect(gateMissingEvidence(required)).toBe(true);
    const provided = baseRecord({
      config: {
        stage: "S2",
        name: "Architecture design",
        enabled: true,
        roles: ["tech_manager"],
        countersign_mode: "all",
        evidence_required: true,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
        stage_order: ["S2"],
      },
      proof: gateProofOf("link", " https://example.test/pr ", " PR note "),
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
    expect(makeGateSubject("requirement", " " + REQUIREMENT_ID + " ")).toEqual({
      kind: "requirement",
      id: REQUIREMENT_ID,
    });
  });

  it("compares separation of duties with the actual executor only", () => {
    const restricted = baseRecord({
      roster: [
        {
          role: "tech_manager",
          users: [SUBMITTER, ACTOR_A],
          source: "project",
          mode: "all",
          policy_rev: 1,
        },
      ],
      actual_executor_user_id: SUBMITTER,
      submitted_by: SUBMITTER,
      submitted_by_kind: "user",
      submitted_by_user: SUBMITTER,
    });
    expect(gateSamePersonRestriction(restricted)).toBe(true);
    expect(gateSelfCheckAllowed(restricted)).toBe(false);
    expect(gateVoteEligibility(restricted, { id: SUBMITTER, kind: "user" })).toEqual({
      allowed: false,
      reason: "sod",
      role: "tech_manager",
    });
    expect(gateVoteEligibility(restricted, { id: ACTOR_A, kind: "user" })).toEqual({
      allowed: true,
      role: "tech_manager",
    });

    // Pure agent submission without an executor never blocks the effective user.
    const agentNoExecutor = baseRecord({
      roster: [
        { role: "tech_manager", users: [ACTOR_C], source: "project", mode: "all", policy_rev: 1 },
      ],
      submitted_by: AGENT_ID,
      submitted_by_kind: "agent",
      submitted_by_user: ACTOR_C,
      actual_executor_user_id: null,
    });
    expect(gateSamePersonRestriction(agentNoExecutor)).toBe(false);
    expect(gateVoteEligibility(agentNoExecutor, { id: ACTOR_C, kind: "user" })).toEqual({
      allowed: true,
      role: "tech_manager",
    });

    const allowed = baseRecord({
      roster: [
        { role: "tech_manager", users: [SUBMITTER], source: "project", mode: "all", policy_rev: 1 },
      ],
      config: {
        stage: "S2",
        name: "Architecture design",
        enabled: true,
        roles: ["tech_manager"],
        countersign_mode: "all",
        evidence_required: false,
        allow_exempt: false,
        separation_of_duties: false,
        handover_required: false,
        return_to: "current",
        stage_order: ["S2"],
      },
      actual_executor_user_id: SUBMITTER,
    });
    expect(gateSamePersonRestriction(allowed)).toBe(false);
    expect(gateSelfCheckAllowed(allowed)).toBe(true);
    expect(gateVoteIsSodOverride(allowed, SUBMITTER)).toBe(true);
    expect(gateVoteEligibility(allowed, { id: SUBMITTER, kind: "user" })).toEqual({
      allowed: true,
      role: "tech_manager",
    });
  });

  it("returns precise eligibility reasons including sequential order and pause", () => {
    const pending = baseRecord({
      roster: [
        { role: "reviewer", users: [ACTOR_A], source: "project", mode: "all", policy_rev: 1 },
      ],
      allowed_actions: ["vote"],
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
    // List items have no per-item allowed_actions and still compute eligibility.
    const listItem = baseRecord({
      roster: pending.roster,
      allowed_actions: [],
    });
    expect(gateVoteEligibility(listItem, { id: ACTOR_A, kind: "user" })).toEqual({
      allowed: true,
      role: "reviewer",
    });

    const partially = baseRecord({
      status: "partially_passed",
      roster: [
        { role: "reviewer", users: [ACTOR_A, ACTOR_B], source: "project", mode: "all", policy_rev: 1 },
      ],
      votes: [vote(ACTOR_A, "pass", 1, "reviewer")],
    });
    expect(gateIsPending(partially)).toBe(true);
    expect(gateVoteEligibility(partially, { id: ACTOR_A, kind: "user" })).toEqual({
      allowed: false,
      reason: "already_voted",
      role: "reviewer",
    });
    expect(gateVoteEligibility(partially, { id: ACTOR_B, kind: "user" })).toEqual({
      allowed: true,
      role: "reviewer",
    });

    const sequential = baseRecord({
      roster: [
        { role: "reviewer", users: [ACTOR_A, ACTOR_B], source: "project", mode: "sequential", policy_rev: 1 },
      ],
      config: {
        stage: "S2",
        name: "Architecture design",
        enabled: true,
        roles: ["reviewer"],
        countersign_mode: "sequential",
        evidence_required: false,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
        stage_order: ["S2"],
      },
    });
    expect(gateIsSequential(sequential)).toBe(true);
    expect(gateVoteEligibility(sequential, { id: ACTOR_B, kind: "user" })).toEqual({
      allowed: false,
      reason: "sequential",
      role: "reviewer",
    });
    const sequentialAfterA = baseRecord({
      ...sequential,
      votes: [vote(ACTOR_A, "pass", 1, "reviewer")],
    });
    expect(
      gateVoteEligibility(sequentialAfterA, { id: ACTOR_B, kind: "user" }),
    ).toEqual({ allowed: true, role: "reviewer" });

    const finalized = baseRecord({ status: "passed" });
    expect(gateVoteEligibility(finalized, { id: ACTOR_A, kind: "user" })).toEqual({
      allowed: false,
      reason: "finalized",
    });
    const paused = baseRecord({ status: "paused", allowed_actions: ["reopen"] });
    expect(gateIsPaused(paused)).toBe(true);
    expect(gateCanReopen(paused)).toBe(true);
    expect(gateVoteEligibility(paused, { id: ACTOR_A, kind: "user" })).toEqual({
      allowed: false,
      reason: "paused",
    });
    const exempt = baseRecord({ status: "exempt", source: "exempt", roster: [] });
    expect(gateVoteEligibility(exempt, { id: ACTOR_A, kind: "user" })).toEqual({
      allowed: false,
      reason: "exempt",
    });
    const blocked = mockGateRecord("gate-1", {
      scope,
      rolesConfig: ["reviewer"],
      roleBlocked: { reviewer: "ROLE_FORBIDDEN" },
    });
    expect(gateVoteEligibility(blocked, { id: ACTOR_A, kind: "user" })).toEqual({
      allowed: false,
      reason: "role_blocked",
      role: "reviewer",
    });
    const detailDenied = baseRecord({
      roster: pending.roster,
      allowed_actions: [],
      // detail endpoint explicitly returns empty actions when ineligible
    });
    expect(gateVoteEligibility(detailDenied, { id: ACTOR_C, kind: "user" })).toEqual({
      allowed: false,
      reason: "not_resolver",
    });
  });
});
