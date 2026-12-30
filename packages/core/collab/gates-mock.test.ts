// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ApiError, errorCode } from "../api/errors";
import {
  gateIsExempt,
  type CollabGateSubmitInput,
  type GateActor,
  type GateRecord,
} from "./gates";
import { createMockCollabGateApi, mockGateRecord } from "./gates-mock";
import { mockScope, mockTemplateRecord } from "./mock";
import type { CollabScope, TemplateGate } from "./schema";

const ACTOR_A = "00000000-0000-4000-8000-000000000001";
const ACTOR_B = "00000000-0000-4000-8000-000000000002";
const SUBMITTER = "00000000-0000-4000-8000-000000000003";
const EFFECTIVE_USER = "00000000-0000-4000-8000-000000000005";
const AGENT: GateActor = {
  kind: "agent",
  id: "00000000-0000-4000-8000-000000000777",
  name: "Dev Agent",
};
const USER_A: GateActor = { kind: "user", id: ACTOR_A, name: "Alice" };
const USER_B: GateActor = { kind: "user", id: ACTOR_B, name: "Bob" };
const USER_SUBMITTER: GateActor = { kind: "user", id: SUBMITTER, name: "Submitter" };

const PROJECT_SCOPE = mockScope("project", "t1", "ws1", "p1");
const WORKSPACE_SCOPE = mockScope("workspace", "t1", "ws1");
const TENANT_SCOPE = mockScope("tenant", "t1");

function reqId(n: number): string {
  return `11111111-1111-4111-8111-${String(n).padStart(12, "0")}`;
}

function gate(overrides: Partial<TemplateGate> = {}): TemplateGate {
  return {
    stage: "arch_review",
    name: "Architecture review",
    enabled: true,
    roles: ["tech_manager"],
    countersign_mode: "all",
    evidence_required: false,
    allow_exempt: false,
    separation_of_duties: true,
    handover_required: false,
    return_to: "current",
    ...overrides,
  };
}

function template(
  id: string,
  scope: CollabScope,
  gates: TemplateGate[],
  overrides: { state?: "draft" | "active" | "archived"; version?: number; rev?: number } = {},
) {
  return mockTemplateRecord(
    id,
    {
      scope,
      type: "feature",
      name: "Feature",
      fields: [],
      states: [],
      edges: [],
      gates,
      acceptances: [],
    },
    overrides,
  );
}

function submitInput(
  scope = PROJECT_SCOPE,
  stage = "arch_review",
  subjectId = reqId(1),
): CollabGateSubmitInput {
  return {
    scope,
    subject: { kind: "requirement", id: subjectId },
    stage,
  };
}

async function expectApiError(
  promise: Promise<unknown>,
  status: number,
  code: string,
  field?: string,
): Promise<ApiError> {
  const error = await promise.then(
    () => {
      throw new Error("expected an ApiError");
    },
    (caught: unknown) => caught,
  );
  expect(error).toBeInstanceOf(ApiError);
  const apiError = error as ApiError;
  expect(apiError.status).toBe(status);
  expect(errorCode(apiError)).toBe(code);
  if (field) {
    expect((apiError.body as { field?: string }).field).toBe(field);
  }
  return apiError;
}

describe("stage gate contract mock", () => {
  it("submits a pending check from the most specific active template snapshot", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      effectiveUserId: EFFECTIVE_USER,
      roleUsers: { tech_manager: [ACTOR_A], dev_lead: [ACTOR_B] },
      templates: [
        template("tpl-tenant", TENANT_SCOPE, [
          gate({ roles: ["tech_manager"], name: "Tenant review" }),
        ]),
        template("tpl-workspace", WORKSPACE_SCOPE, [
          gate({ roles: ["tech_manager"], name: "Workspace review" }),
        ]),
        template(
          "tpl-project",
          PROJECT_SCOPE,
          [
            gate({
              stage: "arch_review",
              roles: ["tech_manager", "dev_lead"],
              name: "Project review",
              evidence_required: true,
            }),
            gate({ stage: "development", name: "Development review" }),
          ],
          { version: 3, rev: 7 },
        ),
        template(
          "tpl-draft",
          PROJECT_SCOPE,
          [gate({ roles: ["tech_manager"], name: "Draft review" })],
          { state: "draft", version: 9 },
        ),
      ],
    });

    const created = await api.submitGate(
      {
        ...submitInput(),
        proof: { type: "pr", ref: "https://example.test/pr/8", note: "Ready" },
      },
      { idempotencyKey: "submit-1" },
    );

    expect(created.id).toBeTruthy();
    expect(created.status).toBe("pending");
    expect(created.result).toBe("pending");
    expect(created.template_id).toBe("tpl-project");
    expect(created.template_version).toBe(3);
    expect(created.template_rev).toBe(7);
    expect(created.snapshot).toMatchObject({
      stage: "arch_review",
      name: "Project review",
      roles: ["tech_manager", "dev_lead"],
      evidence_required: true,
      stage_order: ["arch_review", "development"],
    });
    expect(created.submitted_by).toEqual(AGENT);
    expect(created.submitted_by_kind).toBe("agent");
    expect(created.submitted_by_user).toBe(EFFECTIVE_USER);
    expect(created.actual_executor_user_id).toBeNull();
    expect(created.submissions).toHaveLength(1);
    expect(created.submissions[0]?.proofs).toEqual([
      { type: "pr", ref: "https://example.test/pr/8", note: "Ready" },
    ]);
    expect(created.evidence).toEqual([
      { type: "pr", ref: "https://example.test/pr/8", note: "Ready" },
    ]);
    expect(created.roles.map((role) => [role.role, role.users, role.mode])).toEqual([
      ["tech_manager", [ACTOR_A], "all"],
      ["dev_lead", [ACTOR_B], "all"],
    ]);
    expect(created.checkers).toEqual([ACTOR_A, ACTOR_B]);
    expect(created.source).toBe("votes");
    expect(created.next_executable_stage).toBe("arch_review");
    expect(created.allowed_actions).toEqual([]);
    expect(api.records).toHaveLength(1);

    const workspace = await api.submitGate({
      ...submitInput(WORKSPACE_SCOPE, "arch_review", reqId(2)),
    });
    expect(workspace.template_id).toBe("tpl-workspace");
    expect(workspace.status).toBe("pending");
  });

  it("keeps agent evidence submission separate from human confirmation", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [template("tpl-1", PROJECT_SCOPE, [gate()])],
    });
    const created = await api.submitGate({
      ...submitInput(),
      proof: { type: "test", ref: "run/55", note: "" },
    });
    expect(created.submitted_by?.kind).toBe("agent");
    expect(created.status).toBe("pending");

    await expectApiError(
      api.voteGate(created.id, { result: "pass" }, { rev: created.rev }),
      403,
      "HUMAN_REQUIRED",
    );
    const after = await api.getGate(created.id);
    expect(after.status).toBe("pending");
    expect(after.roles[0]?.votes).toEqual([]);
    expect(after.decided_by).toBeNull();
  });

  it("rejects client supplied exemption and invalid request fields", async () => {
    const api = createMockCollabGateApi({
      actor: USER_A,
      roleUsers: { tech_manager: [ACTOR_A, ACTOR_B] },
      templates: [
        template("tpl-1", PROJECT_SCOPE, [
          gate({ countersign_mode: "any", roles: ["tech_manager"] }),
        ]),
      ],
    });

    await expectApiError(
      api.submitGate({ ...submitInput(), exempt: true } as never),
      400,
      "INVALID_FIELD",
      "exempt",
    );
    await expectApiError(
      api.submitGate({
        ...submitInput(),
        scope: { kind: "project", tenant_id: "t1", workspace_id: "ws1" },
      } as never),
      400,
      "INVALID_FIELD",
      "scope.project_id",
    );
    await expectApiError(
      api.submitGate({
        ...submitInput(),
        subject: { kind: "epic", id: reqId(1) },
      } as never),
      400,
      "INVALID_FIELD",
      "subject.kind",
    );
    await expectApiError(
      api.submitGate({ ...submitInput(), subject: { kind: "requirement", id: " " } }),
      400,
      "INVALID_FIELD",
      "subject.id",
    );
    await expectApiError(
      api.submitGate({
        ...submitInput(),
        subject: {
          kind: "requirement",
          id: "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA",
        },
      }),
      400,
      "INVALID_FIELD",
      "subject.id",
    );
    await expectApiError(
      api.submitGate({ ...submitInput(), stage: " " }),
      400,
      "INVALID_FIELD",
      "stage",
    );
    await expectApiError(
      api.submitGate({
        ...submitInput(),
        proof: { type: "pr", ref: " ", note: "" },
      }),
      400,
      "INVALID_FIELD",
      "proof.ref",
    );
    await expectApiError(
      api.submitGate({
        ...submitInput(),
        proof: { type: "pr", ref: "ok", extra: true },
      } as never),
      400,
      "INVALID_FIELD",
      "proof.extra",
    );
    await expectApiError(
      api.submitGate({ ...submitInput(PROJECT_SCOPE, "unknown_stage") }),
      422,
      "INVALID_EDGE",
    );
    await expectApiError(
      api.submitGate({
        ...submitInput(),
        actualExecutorUserId: "not-a-uuid",
      }),
      400,
      "INVALID_FIELD",
      "actual_executor_user_id",
    );

    const created = await api.submitGate(submitInput());
    // Human submissions persist the submitter as actual executor; differing values fail.
    expect(created.actual_executor_user_id).toBe(ACTOR_A);
    await expectApiError(
      api.submitGate(
        { ...submitInput(PROJECT_SCOPE, "arch_review", reqId(3)), actualExecutorUserId: ACTOR_B },
      ),
      400,
      "INVALID_FIELD",
      "actual_executor_user_id",
    );
    await expectApiError(
      api.voteGate(created.id, { result: "approve" } as never, { rev: created.rev }),
      400,
      "INVALID_FIELD",
      "result",
    );
    await expectApiError(
      api.voteGate(created.id, { result: "return", reason: " " }, { rev: created.rev }),
      400,
      "INVALID_FIELD",
      "reason",
    );
    await expectApiError(
      api.voteGate(created.id, { result: "reject", reason: "" }, { rev: created.rev }),
      400,
      "INVALID_FIELD",
      "reason",
    );
    await expectApiError(
      api.voteGate(
        created.id,
        { result: "return", reason: "redo", returnTo: "baseline" as never },
        { rev: created.rev },
      ),
      400,
      "INVALID_FIELD",
      "return_to",
    );
    await expectApiError(
      api.voteGate(created.id, { result: "pass", bypass: true } as never, {
        rev: created.rev,
      }),
      400,
      "INVALID_FIELD",
      "bypass",
    );
    await expectApiError(api.getGate("missing-id"), 404, "NOT_FOUND");
    await expectApiError(
      api.voteGate("missing-id", { result: "pass" }, { rev: 1 }),
      404,
      "NOT_FOUND",
    );
    await expectApiError(
      api.reopenGate("missing-id", {}, { rev: 1 }),
      404,
      "NOT_FOUND",
    );
  });

  it("enforces read, create, and vote permissions", async () => {
    const seeded = mockGateRecord("gate-1", {
      scope: PROJECT_SCOPE,
      subject: { kind: "requirement", id: reqId(1) },
      rolesConfig: ["tech_manager"],
      roleUsers: { tech_manager: [ACTOR_A] },
    });
    const api = createMockCollabGateApi({
      actor: USER_A,
      records: [seeded],
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [template("tpl-1", PROJECT_SCOPE, [gate()])],
    });

    api.setPermissions({ canRead: false });
    await expectApiError(api.listGates({ scope: PROJECT_SCOPE }), 403, "DENIED");
    await expectApiError(api.getGate("gate-1"), 403, "DENIED");
    api.setPermissions({ canRead: true, canCreate: false });
    await expectApiError(
      api.submitGate(submitInput(PROJECT_SCOPE, "arch_review", reqId(2))),
      403,
      "DENIED",
    );
    api.setPermissions({ canCreate: true, canVote: false });
    await expectApiError(
      api.voteGate("gate-1", { result: "pass" }, { rev: seeded.rev }),
      403,
      "DENIED",
    );
  });

  it("creates explicit whole-gate exemption only after evidence validation", async () => {
    const api = createMockCollabGateApi({
      actor: USER_A,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-exempt", PROJECT_SCOPE, [
          gate({ stage: "arch_review", evidence_required: true, allow_exempt: true }),
          gate({ stage: "development", name: "Development review", evidence_required: false }),
        ]),
      ],
    });
    await expectApiError(api.submitGate(submitInput()), 422, "EVIDENCE_REQUIRED", "proof");
    expect(api.records).toHaveLength(0);

    const created = await api.submitGate({
      ...submitInput(),
      proof: { type: "link", ref: "https://example.test/evidence", note: "" },
    });
    expect(created.status).toBe("exempt");
    expect(created.result).toBe("exempt");
    expect(created.source).toBe("exempt");
    expect(created.basis).toBe("template_allow_exempt");
    expect(created.allow_basis).toBe("template_allow_exempt");
    expect(created.exempt).toBe(true);
    expect(created.decided_by).toBeNull();
    expect(created.decided_at).toBeNull();
    expect(created.roster).toEqual([]);
    expect(created.checkers).toEqual([]);
    expect(created.roles).toEqual([]);
    expect(created.next_executable_stage).toBe("development");
    expect(gateIsExempt(created)).toBe(true);
    expect(created.allowed_actions).toEqual([]);

    await expectApiError(
      api.voteGate(created.id, { result: "pass" }, { rev: created.rev }),
      422,
      "INVALID_EDGE",
    );
    const pending = await api.listGates({ scope: PROJECT_SCOPE, view: "pending" });
    expect(pending.items).toHaveLength(0);
    const all = await api.listGates({ scope: PROJECT_SCOPE, view: "all" });
    expect(all.items.map((item) => item.result)).toEqual(["exempt"]);
  });

  it("rejects disabled or unconfigured stages instead of auto-exempting them", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-disabled", PROJECT_SCOPE, [
          gate({ stage: "release_review", enabled: false }),
        ]),
      ],
    });
    const error = await expectApiError(
      api.submitGate(submitInput(PROJECT_SCOPE, "release_review")),
      422,
      "INVALID_EDGE",
    );
    expect(error.message).toContain("disabled");
    await expectApiError(
      api.submitGate(submitInput(PROJECT_SCOPE, "missing_stage")),
      422,
      "INVALID_EDGE",
    );
    expect(api.records).toHaveLength(0);
  });

  it("enforces stage order, in-flight duplicates, terminal rounds and resubmission chains", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-order", PROJECT_SCOPE, [
          gate({ stage: "S1", name: "Product confirmation" }),
          gate({ stage: "S2", name: "Architecture approval" }),
          gate({ stage: "S3", name: "Development check" }),
        ]),
      ],
    });
    const s2Early = await expectApiError(
      api.submitGate(submitInput(PROJECT_SCOPE, "S2")),
      422,
      "INVALID_EDGE",
    );
    expect(s2Early.message).toContain("prior stage gate");

    const s1 = await api.submitGate(submitInput(PROJECT_SCOPE, "S1"));
    expect(s1.status).toBe("pending");
    expect(s1.next_executable_stage).toBe("S1");
    await expectApiError(
      api.submitGate(submitInput(PROJECT_SCOPE, "S1")),
      422,
      "INVALID_EDGE",
    );

    api.setActor(USER_A);
    const s1Passed = await api.voteGate(s1.id, { result: "pass" }, { rev: s1.rev });
    expect(s1Passed.status).toBe("passed");
    expect(s1Passed.next_executable_stage).toBe("S2");
    await expectApiError(
      api.submitGate(submitInput(PROJECT_SCOPE, "S1")),
      422,
      "INVALID_EDGE",
    );

    api.setActor(AGENT);
    const s2 = await api.submitGate(submitInput(PROJECT_SCOPE, "S2"));
    expect(s2.status).toBe("pending");
    api.setActor(USER_A);
    const s2Returned = await api.voteGate(
      s2.id,
      { result: "return", reason: "Revise architecture" },
      { rev: s2.rev },
    );
    expect(s2Returned.status).toBe("returned");
    expect(s2Returned.next_executable_stage).toBe("S2");
    expect(s2Returned.returned_stage).toBe("S2");

    api.setActor(AGENT);
    const s2Rework = await api.submitGate(
      {
        ...submitInput(PROJECT_SCOPE, "S2"),
        proof: { type: "link", ref: "https://example.test/rework", note: "" },
      },
    );
    expect(s2Rework.status).toBe("pending");
    expect(s2Rework.round).toBe(2);
    expect(s2Rework.previous_gate_id).toBe(s2.id);
    expect(s2Rework.votes).toEqual([]);
    expect(api.records.find((item) => item.id === s2.id)?.status).toBe("returned");
  });

  it("reports role resolution errors before creating any gate row", async () => {
    const unmapped = createMockCollabGateApi({
      actor: USER_A,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-unmapped", PROJECT_SCOPE, [
          gate({ roles: ["tech_manager", "dev_lead"] }),
        ]),
      ],
    });
    const unmappedError = await expectApiError(
      unmapped.submitGate(submitInput()),
      422,
      "ROLE_UNMAPPED",
    );
    expect(unmappedError.message).toContain("角色未分配");
    expect(unmapped.records).toHaveLength(0);

    const forbidden = createMockCollabGateApi({
      actor: USER_A,
      roleUsers: { tech_manager: [ACTOR_A] },
      roleBlocked: { tech_manager: "ROLE_FORBIDDEN" },
      templates: [template("tpl-forbidden", PROJECT_SCOPE, [gate()])],
    });
    await expectApiError(
      forbidden.submitGate(submitInput()),
      422,
      "ROLE_FORBIDDEN",
    );
    expect(forbidden.records).toHaveLength(0);

    const noRoles = createMockCollabGateApi({
      actor: USER_A,
      templates: [template("tpl-no-roles", PROJECT_SCOPE, [gate({ roles: [] })])],
    });
    await expectApiError(noRoles.submitGate(submitInput()), 422, "ROLE_UNMAPPED");
  });

  it("evaluates all, any, sequential, and multi-role countersign modes", async () => {
    const all = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
      templates: [
        template("tpl-all", PROJECT_SCOPE, [
          gate({ roles: ["reviewer"], countersign_mode: "all" }),
          gate({ stage: "development", name: "Development" }),
        ]),
      ],
    });
    const allRecord = await all.submitGate({
      ...submitInput(PROJECT_SCOPE, "arch_review", reqId(10)),
    });
    all.setActor(USER_A);
    const afterA = await all.voteGate(allRecord.id, { result: "pass" }, { rev: allRecord.rev });
    expect(afterA.status).toBe("partially_passed");
    expect(afterA.result).toBe("partially_passed");
    expect(afterA.allowed_actions).toEqual([]);
    expect(afterA.decided_by).toBeNull();
    all.setActor(USER_B);
    const afterB = await all.voteGate(afterA.id, { result: "pass" }, { rev: afterA.rev });
    expect(afterB.status).toBe("passed");
    expect(afterB.next_executable_stage).toBe("development");
    expect(afterB.next_stage).toBe("development");
    expect(afterB.decided_by).toBe(ACTOR_B);

    const any = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
      templates: [
        template("tpl-any", PROJECT_SCOPE, [
          gate({ roles: ["reviewer"], countersign_mode: "any" }),
        ]),
      ],
    });
    const anyRecord = await any.submitGate(submitInput(PROJECT_SCOPE, "arch_review", reqId(11)));
    any.setActor(USER_A);
    const anyPassed = await any.voteGate(anyRecord.id, { result: "pass" }, { rev: anyRecord.rev });
    expect(anyPassed.status).toBe("passed");

    const sequential = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
      templates: [
        template("tpl-seq", PROJECT_SCOPE, [
          gate({ roles: ["reviewer"], countersign_mode: "sequential" }),
        ]),
      ],
    });
    const seqRecord = await sequential.submitGate(
      submitInput(PROJECT_SCOPE, "arch_review", reqId(12)),
    );
    sequential.setActor(USER_B);
    await expectApiError(
      sequential.voteGate(seqRecord.id, { result: "pass" }, { rev: seqRecord.rev }),
      403,
      "DENIED",
    );
    await expectApiError(
      sequential.voteGate(
        seqRecord.id,
        { result: "return", reason: "Late return" },
        { rev: seqRecord.rev },
      ),
      403,
      "DENIED",
    );
    await expectApiError(
      sequential.voteGate(
        seqRecord.id,
        { result: "reject", reason: "Late reject" },
        { rev: seqRecord.rev },
      ),
      403,
      "DENIED",
    );
    sequential.setActor(USER_A);
    const seqA = await sequential.voteGate(
      seqRecord.id,
      { result: "pass" },
      { rev: seqRecord.rev },
    );
    expect(seqA.status).toBe("partially_passed");
    sequential.setActor(USER_B);
    const seqB = await sequential.voteGate(seqA.id, { result: "pass" }, { rev: seqA.rev });
    expect(seqB.status).toBe("passed");

    // Sequential return/reject are allowed only for the next expected checker.
    const seqReturnApi = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
      templates: [
        template("tpl-seq-return", PROJECT_SCOPE, [
          gate({ roles: ["reviewer"], countersign_mode: "sequential" }),
        ]),
      ],
    });
    const seqReturnRecord = await seqReturnApi.submitGate(
      submitInput(PROJECT_SCOPE, "arch_review", reqId(13)),
    );
    seqReturnApi.setActor(USER_B);
    await expectApiError(
      seqReturnApi.voteGate(
        seqReturnRecord.id,
        { result: "return", reason: "Out of order" },
        { rev: seqReturnRecord.rev },
      ),
      403,
      "DENIED",
    );
    seqReturnApi.setActor(USER_A);
    const seqReturned = await seqReturnApi.voteGate(
      seqReturnRecord.id,
      { result: "return", reason: "Out of order check" },
      { rev: seqReturnRecord.rev },
    );
    expect(seqReturned.status).toBe("returned");

    const multiRole = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A], dev_lead: [ACTOR_B] },
      templates: [
        template("tpl-multi", PROJECT_SCOPE, [
          gate({ roles: ["tech_manager", "dev_lead"], countersign_mode: "all" }),
        ]),
      ],
    });
    const multiRecord = await multiRole.submitGate(
      submitInput(PROJECT_SCOPE, "arch_review", reqId(14)),
    );
    multiRole.setActor(USER_A);
    const techPass = await multiRole.voteGate(
      multiRecord.id,
      { result: "pass" },
      { rev: multiRecord.rev },
    );
    expect(techPass.status).toBe("partially_passed");
    multiRole.setActor(USER_B);
    const finalPass = await multiRole.voteGate(
      multiRecord.id,
      { result: "pass" },
      { rev: techPass.rev },
    );
    expect(finalPass.status).toBe("passed");
    expect(finalPass.roles.every((role) => role.votes.length === 1)).toBe(true);
  });

  it("records return targets, rejects disabled previous returns, and supersedes later rounds", async () => {
    const currentApi = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [template("tpl-current", PROJECT_SCOPE, [gate({ return_to: "current" })])],
    });
    const record = await currentApi.submitGate(submitInput());
    currentApi.setActor(USER_A);
    await expectApiError(
      currentApi.voteGate(
        record.id,
        { result: "return", reason: "Missing rollback plan", returnTo: "previous" },
        { rev: record.rev },
      ),
      422,
      "INVALID_EDGE",
    );
    const returned = await currentApi.voteGate(
      record.id,
      { result: "return", reason: "Missing rollback plan", returnTo: "current" },
      { rev: record.rev },
    );
    expect(returned.status).toBe("returned");
    expect(returned.return_to).toBe("current");
    expect(returned.returned_stage).toBe("arch_review");
    expect(returned.outcome_reason).toBe("Missing rollback plan");
    expect(returned.decided_by).toBe(ACTOR_A);
    expect(returned.decided_at).toBeTruthy();

    const previousApi = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-previous", PROJECT_SCOPE, [
          gate({ stage: "S1", name: "Product confirmation", return_to: "current" }),
          gate({ stage: "S2", name: "Architecture approval", return_to: "previous" }),
        ]),
      ],
    });
    const s1 = await previousApi.submitGate(submitInput(PROJECT_SCOPE, "S1"));
    previousApi.setActor(USER_A);
    const s1Passed = await previousApi.voteGate(s1.id, { result: "pass" }, { rev: s1.rev });
    previousApi.setActor(AGENT);
    const s2 = await previousApi.submitGate(submitInput(PROJECT_SCOPE, "S2"));
    previousApi.setActor(USER_A);
    const s2Returned = await previousApi.voteGate(
      s2.id,
      { result: "return", reason: "Revise requirements", returnTo: "previous" },
      { rev: s2.rev },
    );
    expect(s2Returned.status).toBe("returned");
    expect(s2Returned.return_to).toBe("previous");
    expect(s2Returned.returned_stage).toBe("S1");
    expect(s2Returned.next_executable_stage).toBe("S1");
    expect(previousApi.records.find((item) => item.id === s1Passed.id)?.status).toBe(
      "superseded",
    );

    previousApi.setActor(AGENT);
    const blocked = await expectApiError(
      previousApi.submitGate(submitInput(PROJECT_SCOPE, "S2")),
      422,
      "INVALID_EDGE",
    );
    expect(blocked.message).toContain("S1");
    const s1Rework = await previousApi.submitGate(
      submitInput(PROJECT_SCOPE, "S1", reqId(1)),
    );
    expect(s1Rework.status).toBe("pending");
    expect(s1Rework.round).toBe(2);
    expect(s1Rework.previous_gate_id).toBe(s1Passed.id);
  });

  it("enforces separation of duties with the actual executor and records explicit overrides", async () => {
    const anyEnforced = createMockCollabGateApi({
      actor: USER_SUBMITTER,
      roleUsers: { tech_manager: [SUBMITTER, ACTOR_A] },
      templates: [
        template("tpl-sod-any", PROJECT_SCOPE, [
          gate({ roles: ["tech_manager"], countersign_mode: "any" }),
        ]),
      ],
    });
    const enforcedRecord = await anyEnforced.submitGate(submitInput());
    expect(enforcedRecord.actual_executor_user_id).toBe(SUBMITTER);
    await expectApiError(
      anyEnforced.voteGate(enforcedRecord.id, { result: "pass" }, { rev: enforcedRecord.rev }),
      403,
      "DENIED",
    );
    const stillPending = await anyEnforced.getGate(enforcedRecord.id);
    expect(stillPending.status).toBe("pending");
    expect(stillPending.roles[0]?.votes).toEqual([]);
    anyEnforced.setActor(USER_A);
    const checkedByOther = await anyEnforced.voteGate(
      enforcedRecord.id,
      { result: "pass" },
      { rev: stillPending.rev },
    );
    expect(checkedByOther.status).toBe("passed");
    expect(checkedByOther.decided_by).toBe(ACTOR_A);

    const impossible = createMockCollabGateApi({
      actor: USER_SUBMITTER,
      roleUsers: { tech_manager: [SUBMITTER, ACTOR_A] },
      templates: [template("tpl-sod-all", PROJECT_SCOPE, [gate()])],
    });
    const impossibleError = await expectApiError(
      impossible.submitGate(submitInput()),
      422,
      "INVALID_EDGE",
    );
    expect(impossibleError.message).toBe(
      "检查人与执行人相同且职责分离已开启，请改派检查人或显式配置兼任",
    );
    expect(impossible.records).toHaveLength(0);

    const agentNoExecutor = createMockCollabGateApi({
      actor: AGENT,
      effectiveUserId: ACTOR_A,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [template("tpl-agent", PROJECT_SCOPE, [gate()])],
    });
    const agentRecord = await agentNoExecutor.submitGate(submitInput());
    expect(agentRecord.actual_executor_user_id).toBeNull();
    expect(agentRecord.submitted_by_user).toBe(ACTOR_A);
    agentNoExecutor.setActor(USER_A);
    const agentPassed = await agentNoExecutor.voteGate(
      agentRecord.id,
      { result: "pass" },
      { rev: agentRecord.rev },
    );
    expect(agentPassed.status).toBe("passed");
    expect(agentPassed.decided_by).toBe(ACTOR_A);

    const agentWithExecutor = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_B, ACTOR_A] },
      templates: [
        template("tpl-agent-exec", PROJECT_SCOPE, [
          gate({
            roles: ["tech_manager"],
            countersign_mode: "any",
            evidence_required: false,
          }),
        ]),
      ],
    });
    const agentExecRecord = await agentWithExecutor.submitGate({
      ...submitInput(),
      actualExecutorUserId: ACTOR_B,
    });
    expect(agentExecRecord.actual_executor_user_id).toBe(ACTOR_B);
    agentWithExecutor.setActor(USER_B);
    await expectApiError(
      agentWithExecutor.voteGate(
        agentExecRecord.id,
        { result: "pass" },
        { rev: agentExecRecord.rev },
      ),
      403,
      "DENIED",
    );

    const disabled = createMockCollabGateApi({
      actor: USER_SUBMITTER,
      roleUsers: { tech_manager: [SUBMITTER] },
      templates: [
        template("tpl-sod-off", PROJECT_SCOPE, [
          gate({ separation_of_duties: false }),
        ]),
      ],
    });
    const disabledRecord = await disabled.submitGate(submitInput());
    expect(disabledRecord.snapshot.separation_of_duties).toBe(false);
    expect(disabledRecord.separation_of_duties).toBe(false);
    await expectApiError(
      disabled.voteGate(disabledRecord.id, { result: "pass" }, { rev: disabledRecord.rev }),
      400,
      "INVALID_FIELD",
      "reason",
    );
    const selfChecked = await disabled.voteGate(
      disabledRecord.id,
      { result: "pass", reason: "Explicit same-person confirmation" },
      { rev: disabledRecord.rev },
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

  it("detects stale If-Match revisions and accepts the refreshed revision", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [template("tpl-1", PROJECT_SCOPE, [gate()])],
    });
    const created = await api.submitGate(submitInput());
    api.setActor(USER_A);
    api.applyRemoteChange(created.id, { outcome_reason: "Remote note" });
    await expectApiError(
      api.voteGate(created.id, { result: "pass" }, { rev: created.rev }),
      409,
      "REV_CONFLICT",
    );
    const refreshed = await api.getGate(created.id);
    expect(refreshed.rev).toBe(created.rev + 1);
    expect(refreshed.reason).toBe("Remote note");
    const passed = await api.voteGate(
      created.id,
      { result: "pass" },
      { rev: refreshed.rev },
    );
    expect(passed.status).toBe("passed");
  });

  it("replays idempotent writes and reports key reuse with different content", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [template("tpl-1", PROJECT_SCOPE, [gate()])],
    });
    const first = await api.submitGate(submitInput(), { idempotencyKey: "submit-key" });
    const replay = await api.submitGate(submitInput(), { idempotencyKey: "submit-key" });
    expect(replay.id).toBe(first.id);
    expect(api.records).toHaveLength(1);
    await expectApiError(
      api.submitGate(
        {
          ...submitInput(PROJECT_SCOPE, "arch_review", reqId(2)),
        },
        { idempotencyKey: "submit-key" },
      ),
      409,
      "KEY_REUSED",
    );

    api.setActor(USER_A);
    const voted = await api.voteGate(
      first.id,
      { result: "pass" },
      { rev: first.rev, idempotencyKey: "vote-key" },
    );
    expect(voted.status).toBe("passed");
    const voteReplay = await api.voteGate(
      first.id,
      { result: "pass" },
      { rev: first.rev, idempotencyKey: "vote-key" },
    );
    expect(voteReplay.status).toBe("passed");
    expect(voteReplay.rev).toBe(voted.rev);
    await expectApiError(
      api.voteGate(
        first.id,
        { result: "reject", reason: "changed body" },
        { rev: first.rev, idempotencyKey: "vote-key" },
      ),
      409,
      "KEY_REUSED",
    );
  });

  it("reopens the latest paused round preserving the executor and never infers the operator", async () => {
    const pausedEmpty = mockGateRecord("gate-paused-empty", {
      scope: PROJECT_SCOPE,
      subject: { kind: "requirement", id: reqId(20) },
      stage: "S2",
      stageName: "Architecture approval",
      rolesConfig: ["tech_manager"],
      roleUsers: { tech_manager: [ACTOR_A, ACTOR_B] },
      result: "paused",
      submittedBy: AGENT,
      actualExecutorUserId: null,
    });
    const api = createMockCollabGateApi({
      actor: USER_A,
      records: [pausedEmpty],
      roleUsers: { tech_manager: [ACTOR_A, ACTOR_B] },
    });
    const detail = await api.getGate("gate-paused-empty");
    expect(detail.allowed_actions).toEqual(["reopen"]);
    await expectApiError(
      api.reopenGate(pausedEmpty.id, {}, { rev: pausedEmpty.rev - 1 }),
      409,
      "REV_CONFLICT",
    );
    const reopened = await api.reopenGate(
      pausedEmpty.id,
      {},
      { rev: detail.rev, idempotencyKey: "reopen-1" },
    );
    expect(reopened.id).not.toBe(pausedEmpty.id);
    expect(reopened.status).toBe("pending");
    expect(reopened.round).toBe(2);
    expect(reopened.previous_gate_id).toBe(pausedEmpty.id);
    expect(reopened.actual_executor_user_id).toBeNull();
    expect(reopened.submitted_by_kind).toBe("user");
    expect(reopened.submitted_by?.id).toBe(ACTOR_A);
    expect(reopened.submitted_by_user).toBe(ACTOR_A);
    expect(reopened.roles[0]?.users).toEqual([ACTOR_A, ACTOR_B]);
    expect(api.records.find((item) => item.id === pausedEmpty.id)?.status).toBe("paused");
    const replay = await api.reopenGate(
      pausedEmpty.id,
      {},
      { rev: detail.rev, idempotencyKey: "reopen-1" },
    );
    expect(replay.id).toBe(reopened.id);

    // The reopening operator is not inferred as executor and may vote when the
    // preserved executor is empty.
    const passed = await api.voteGate(
      reopened.id,
      { result: "pass" },
      { rev: reopened.rev },
    );
    expect(passed.status).toBe("partially_passed");
    expect(passed.roles[0]?.votes[0]?.actor_id).toBe(ACTOR_A);

    const pausedWithExecutor = mockGateRecord("gate-paused-exec", {
      scope: PROJECT_SCOPE,
      subject: { kind: "requirement", id: reqId(21) },
      stage: "S2",
      stageName: "Architecture approval",
      rolesConfig: ["tech_manager"],
      roleUsers: { tech_manager: [SUBMITTER, ACTOR_A] },
      snapshot: { countersign_mode: "any" },
      result: "paused",
      submittedBy: AGENT,
      actualExecutorUserId: SUBMITTER,
    });
    const preserveApi = createMockCollabGateApi({
      actor: USER_A,
      records: [pausedWithExecutor],
      roleUsers: { tech_manager: [SUBMITTER, ACTOR_A] },
    });
    await expectApiError(
      preserveApi.reopenGate(
        pausedWithExecutor.id,
        { actualExecutorUserId: ACTOR_B },
        { rev: pausedWithExecutor.rev },
      ),
      400,
      "INVALID_FIELD",
      "actual_executor_user_id",
    );
    const preserved = await preserveApi.reopenGate(
      pausedWithExecutor.id,
      { actualExecutorUserId: SUBMITTER },
      { rev: pausedWithExecutor.rev },
    );
    expect(preserved.actual_executor_user_id).toBe(SUBMITTER);
    await expectApiError(
      preserveApi.voteGate(
        pausedWithExecutor.id,
        { result: "pass" },
        { rev: pausedWithExecutor.rev },
      ),
      422,
      "INVALID_EDGE",
    );
    expect(preserved.status).toBe("pending");
  });

  it("lists records with to_me/pending/submitted/all views, comma status, scope and pagination", async () => {
    // Mirrors the mock API's derived record fields for seeded rows.
    const p1Scope = PROJECT_SCOPE;
    const p2Scope = mockScope("project", "t1", "ws1", "p2");
    const records: GateRecord[] = [
      mockGateRecord("gate-p1-pending", {
        scope: p1Scope,
        stage: "arch_review",
        subject: { kind: "requirement", id: reqId(30) },
        rolesConfig: ["reviewer"],
        roleUsers: { reviewer: [ACTOR_A] },
      }),
      mockGateRecord("gate-p1-passed", {
        scope: p1Scope,
        stage: "arch_review",
        subject: { kind: "requirement", id: reqId(31) },
        result: "passed",
        rolesConfig: ["reviewer"],
        roleUsers: { reviewer: [ACTOR_A] },
      }),
      mockGateRecord("gate-p1-partial", {
        scope: p1Scope,
        stage: "design_review",
        subject: { kind: "requirement", id: reqId(32) },
        result: "partially_passed",
        rolesConfig: ["reviewer"],
        roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
        submittedBy: AGENT,
        submittedByUser: ACTOR_A,
      }),
      mockGateRecord("gate-p2-pending", {
        scope: p2Scope,
        stage: "code_review",
        subject: { kind: "requirement", id: reqId(30) },
        rolesConfig: ["reviewer"],
        roleUsers: { reviewer: [ACTOR_A] },
      }),
      mockGateRecord("gate-workspace-pending", {
        scope: WORKSPACE_SCOPE,
        stage: "arch_review",
        subject: { kind: "requirement", id: reqId(33) },
        rolesConfig: ["reviewer"],
        roleUsers: { reviewer: [ACTOR_A] },
        submittedBy: AGENT,
        submittedByUser: ACTOR_A,
      }),
      mockGateRecord("gate-tenant-pending", {
        scope: TENANT_SCOPE,
        stage: "arch_review",
        subject: { kind: "requirement", id: reqId(34) },
        rolesConfig: ["reviewer"],
        roleUsers: { reviewer: [ACTOR_A] },
      }),
      mockGateRecord("gate-paused", {
        scope: p1Scope,
        stage: "paused_stage",
        subject: { kind: "requirement", id: reqId(35) },
        result: "paused",
        rolesConfig: ["reviewer"],
        roleUsers: { reviewer: [ACTOR_A] },
      }),
    ];
    const api = createMockCollabGateApi({ actor: USER_A, records });

    const project = await api.listGates({ scope: PROJECT_SCOPE, view: "all" });
    expect(project.items.map((item) => item.id).sort()).toEqual([
      "gate-p1-partial",
      "gate-p1-passed",
      "gate-p1-pending",
      "gate-paused",
    ]);
    expect(project.items.every((item) => item.allowed_actions.length === 0)).toBe(true);

    const toMe = await api.listGates({ scope: TENANT_SCOPE, view: "to_me" });
    expect(toMe.items.map((item) => item.id).sort()).toEqual([
      "gate-p1-partial",
      "gate-p1-pending",
      "gate-p2-pending",
      "gate-tenant-pending",
      "gate-workspace-pending",
    ]);

    const active = await api.listGates({ scope: TENANT_SCOPE, view: "pending" });
    expect(active.items.map((item) => item.id).sort()).toEqual([
      "gate-p1-partial",
      "gate-p1-pending",
      "gate-p2-pending",
      "gate-tenant-pending",
      "gate-workspace-pending",
    ]);

    const submitted = await api.listGates({ scope: TENANT_SCOPE, view: "submitted" });
    expect(submitted.items.map((item) => item.id).sort()).toEqual([
      "gate-p1-partial",
      "gate-workspace-pending",
    ]);

    const statusFiltered = await api.listGates({
      scope: TENANT_SCOPE,
      status: ["passed", "partially_passed"],
    });
    expect(statusFiltered.items.map((item) => item.id).sort()).toEqual([
      "gate-p1-partial",
      "gate-p1-passed",
    ]);

    const byStage = await api.listGates({ scope: TENANT_SCOPE, stage: "arch_review" });
    expect(byStage.items.map((item) => item.id).sort()).toEqual([
      "gate-p1-passed",
      "gate-p1-pending",
      "gate-tenant-pending",
      "gate-workspace-pending",
    ]);
    const bySubject = await api.listGates({
      scope: WORKSPACE_SCOPE,
      subjectKind: "requirement",
      subjectId: reqId(30),
    });
    expect(bySubject.items.map((item) => item.id).sort()).toEqual([
      "gate-p1-pending",
      "gate-p2-pending",
    ]);
    await expectApiError(
      api.listGates({ scope: TENANT_SCOPE, view: "todo" as never }),
      400,
      "INVALID_FIELD",
      "view",
    );

    const page1 = await api.listGates({ scope: TENANT_SCOPE, limit: 3 });
    expect(page1.items).toHaveLength(3);
    expect(page1.next_cursor).toBe("3");
    const page2 = await api.listGates({
      scope: TENANT_SCOPE,
      limit: 3,
      cursor: page1.next_cursor,
    });
    expect(page2.items).toHaveLength(3);
    expect(page2.next_cursor).toBe("6");
    const page3 = await api.listGates({
      scope: TENANT_SCOPE,
      limit: 3,
      cursor: page2.next_cursor,
    });
    expect(page3.items).toHaveLength(1);
    expect(page3.next_cursor).toBe("");
    const seen = new Set(
      [...page1.items, ...page2.items, ...page3.items].map((item) => item.id),
    );
    expect(seen.size).toBe(7);
  });
});
