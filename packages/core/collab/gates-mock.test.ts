// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ApiError } from "../api/errors";
import { errorCode } from "../api/errors";
import {
  gateBlockedRoles,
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
const AGENT: GateActor = {
  kind: "agent",
  id: "00000000-0000-4000-8000-000000000777",
  name: "Dev Agent",
};
const USER_A: GateActor = { kind: "user", id: ACTOR_A, name: "Alice" };
const USER_B: GateActor = { kind: "user", id: ACTOR_B, name: "Bob" };

const PROJECT_SCOPE = mockScope("project", "t1", "ws1", "p1");
const WORKSPACE_SCOPE = mockScope("workspace", "t1", "ws1");
const TENANT_SCOPE = mockScope("tenant", "t1");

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
): CollabGateSubmitInput {
  return {
    scope,
    subject: { kind: "requirement", id: "req-1" },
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
              roles: ["tech_manager", "dev_lead"],
              name: "Project review",
              evidence_required: true,
            }),
          ],
          { version: 3, rev: 7 },
        ),
        template("tpl-draft", PROJECT_SCOPE, [
          gate({ roles: ["tech_manager"], name: "Draft review" }),
        ], { state: "draft", version: 9 }),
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
    expect(created.result).toBe("pending");
    expect(created.template_id).toBe("tpl-project");
    expect(created.template_version).toBe(3);
    expect(created.template_rev).toBe(7);
    expect(created.snapshot).toMatchObject({
      stage: "arch_review",
      name: "Project review",
      roles: ["tech_manager", "dev_lead"],
      evidence_required: true,
    });
    expect(created.submitted_by).toEqual(AGENT);
    expect(created.submissions).toHaveLength(1);
    expect(created.submissions[0]?.proofs).toEqual([
      { type: "pr", ref: "https://example.test/pr/8", note: "Ready" },
    ]);
    expect(created.evidence).toEqual([
      { type: "pr", ref: "https://example.test/pr/8", note: "Ready" },
    ]);
    expect(created.roles.map((role) => [role.role, role.users])).toEqual([
      ["tech_manager", [ACTOR_A]],
      ["dev_lead", [ACTOR_B]],
    ]);
    expect(created.allowed_actions).toEqual([]);
    expect(api.records).toHaveLength(1);

    const workspace = await api.submitGate({
      ...submitInput(WORKSPACE_SCOPE),
      subject: { kind: "epic", id: "epic-1" },
    });
    expect(workspace.template_id).toBe("tpl-workspace");
    expect(workspace.result).toBe("pending");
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
    expect(created.result).toBe("pending");

    await expectApiError(
      api.voteGate(created.id, { result: "pass" }, { rev: created.rev }),
      403,
      "HUMAN_REQUIRED",
    );
    const after = await api.getGate(created.id);
    expect(after.result).toBe("pending");
    expect(after.roles[0]?.votes).toEqual([]);
    expect(after.decided_by).toBeNull();
  });

  it("rejects client supplied exemption and invalid request fields", async () => {
    const api = createMockCollabGateApi({
      actor: USER_A,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [template("tpl-1", PROJECT_SCOPE, [gate()])],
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
      api.submitGate({ ...submitInput(), subject: { kind: "epic", id: " " } }),
      400,
      "INVALID_FIELD",
      "subject",
    );
    await expectApiError(
      api.submitGate({ ...submitInput(), stage: "bad stage!" }),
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
      400,
      "INVALID_FIELD",
      "stage",
    );

    const created = await api.submitGate(submitInput());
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
  });

  it("enforces read, create, and vote permissions", async () => {
    const seeded = mockGateRecord("gate-1", {
      scope: PROJECT_SCOPE,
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
    await expectApiError(api.submitGate(submitInput()), 403, "DENIED");
    api.setPermissions({ canCreate: true, canVote: false });
    await expectApiError(
      api.voteGate("gate-1", { result: "pass" }, { rev: seeded.rev }),
      403,
      "DENIED",
    );
  });

  it("auto-passes disabled gates as exempt with source, basis, and empty users", async () => {
    const api = createMockCollabGateApi({
      actor: USER_A,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-disabled", PROJECT_SCOPE, [
          gate({ enabled: false, roles: ["tech_manager"] }),
        ]),
      ],
    });
    const created = await api.submitGate(submitInput());
    expect(created.result).toBe("exempt");
    expect(created.source).toBe("exempt");
    expect(created.allow_basis).toBe("exempt");
    expect(created.decided_by).toBeNull();
    expect(gateIsExempt(created)).toBe(true);
    expect(created.roles).toHaveLength(1);
    expect(created.roles[0]).toMatchObject({
      role: "tech_manager",
      users: [],
      source: "exempt",
      exempt: true,
    });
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

  it("requires evidence for pass decisions when configured", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-evidence", PROJECT_SCOPE, [
          gate({ evidence_required: true }),
        ]),
      ],
    });
    const created = await api.submitGate(submitInput());
    api.setActor(USER_A);
    expect(created.evidence).toEqual([]);
    await expectApiError(
      api.voteGate(created.id, { result: "pass" }, { rev: created.rev }),
      422,
      "EVIDENCE_REQUIRED",
      "proof",
    );

    const provided = await api.voteGate(
      created.id,
      {
        result: "pass",
        proof: { type: "test", ref: "run/56", note: "Tests pass" },
      },
      { rev: created.rev },
    );
    expect(provided.result).toBe("passed");
    expect(provided.evidence).toEqual([
      { type: "test", ref: "run/56", note: "Tests pass" },
    ]);

    api.setActor(AGENT);
    const withSubmitProof = await api.submitGate({
      ...submitInput(),
      subject: { kind: "requirement", id: "req-2" },
      proof: { type: "link", ref: "https://example.test/evidence", note: "" },
    });
    api.setActor(USER_A);
    const passed = await api.voteGate(
      withSubmitProof.id,
      { result: "pass" },
      { rev: withSubmitProof.rev },
    );
    expect(passed.result).toBe("passed");
  });

  it("blocks voting when configured roles are unmapped or forbidden", async () => {
    const unmapped = createMockCollabGateApi({
      actor: USER_A,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-unmapped", PROJECT_SCOPE, [
          gate({ roles: ["tech_manager", "dev_lead"] }),
        ]),
      ],
    });
    const unmappedRecord = await unmapped.submitGate(submitInput());
    expect(gateBlockedRoles(unmappedRecord)).toEqual([
      { role: "dev_lead", reason: "ROLE_UNMAPPED" },
    ]);
    expect(unmappedRecord.allowed_actions).toEqual([]);
    await expectApiError(
      unmapped.voteGate(unmappedRecord.id, { result: "pass" }, { rev: unmappedRecord.rev }),
      422,
      "ROLE_UNMAPPED",
    );

    const forbidden = createMockCollabGateApi({
      actor: USER_A,
      roleUsers: { tech_manager: [ACTOR_A] },
      roleBlocked: { tech_manager: "ROLE_FORBIDDEN" },
      templates: [template("tpl-forbidden", PROJECT_SCOPE, [gate()])],
    });
    const forbiddenRecord = await forbidden.submitGate(submitInput());
    expect(gateBlockedRoles(forbiddenRecord)).toEqual([
      { role: "tech_manager", reason: "ROLE_FORBIDDEN" },
    ]);
    await expectApiError(
      forbidden.voteGate(forbiddenRecord.id, { result: "pass" }, { rev: forbiddenRecord.rev }),
      422,
      "ROLE_FORBIDDEN",
    );
  });

  it("evaluates all, any, sequential, and multi-role countersign modes", async () => {
    const all = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
      nextStage: "development",
      templates: [
        template("tpl-all", PROJECT_SCOPE, [
          gate({ roles: ["reviewer"], countersign_mode: "all" }),
        ]),
      ],
    });
    const allRecord = await all.submitGate({
      ...submitInput(),
      subject: { kind: "requirement", id: "req-all" },
    });
    all.setActor(USER_A);
    const afterA = await all.voteGate(
      allRecord.id,
      { result: "pass" },
      { rev: allRecord.rev },
    );
    expect(afterA.result).toBe("pending");
    expect(afterA.allowed_actions).toEqual([]);
    all.setActor(USER_B);
    const afterB = await all.voteGate(
      allRecord.id,
      { result: "pass" },
      { rev: afterA.rev },
    );
    expect(afterB.result).toBe("passed");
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
    const anyRecord = await any.submitGate({
      ...submitInput(),
      subject: { kind: "requirement", id: "req-any" },
    });
    any.setActor(USER_A);
    const anyPassed = await any.voteGate(
      anyRecord.id,
      { result: "pass" },
      { rev: anyRecord.rev },
    );
    expect(anyPassed.result).toBe("passed");

    const sequential = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { reviewer: [ACTOR_A, ACTOR_B] },
      templates: [
        template("tpl-seq", PROJECT_SCOPE, [
          gate({ roles: ["reviewer"], countersign_mode: "sequential" }),
        ]),
      ],
    });
    const seqRecord = await sequential.submitGate({
      ...submitInput(),
      subject: { kind: "requirement", id: "req-seq" },
    });
    sequential.setActor(USER_A);
    const seqA = await sequential.voteGate(
      seqRecord.id,
      { result: "pass" },
      { rev: seqRecord.rev },
    );
    expect(seqA.result).toBe("pending");
    sequential.setActor(USER_B);
    const seqB = await sequential.voteGate(
      seqRecord.id,
      { result: "pass" },
      { rev: seqA.rev },
    );
    expect(seqB.result).toBe("passed");

    const multiRole = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A], dev_lead: [ACTOR_B] },
      templates: [
        template("tpl-multi", PROJECT_SCOPE, [
          gate({ roles: ["tech_manager", "dev_lead"], countersign_mode: "all" }),
        ]),
      ],
    });
    const multiRecord = await multiRole.submitGate({
      ...submitInput(),
      subject: { kind: "requirement", id: "req-multi" },
    });
    multiRole.setActor(USER_A);
    const techPass = await multiRole.voteGate(
      multiRecord.id,
      { result: "pass" },
      { rev: multiRecord.rev },
    );
    expect(techPass.result).toBe("pending");
    multiRole.setActor(USER_B);
    const finalPass = await multiRole.voteGate(
      multiRecord.id,
      { result: "pass" },
      { rev: techPass.rev },
    );
    expect(finalPass.result).toBe("passed");
    expect(finalPass.roles.every((role) => role.votes.length === 1)).toBe(true);
  });

  it("records return targets and blocks previous returns disabled by configuration", async () => {
    const currentApi = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-current", PROJECT_SCOPE, [
          gate({ return_to: "current" }),
        ]),
      ],
    });
    const record = await currentApi.submitGate(submitInput());
    currentApi.setActor(USER_A);
    await expectApiError(
      currentApi.voteGate(
        record.id,
        { result: "return", reason: "Missing rollback plan", returnTo: "previous" },
        { rev: record.rev },
      ),
      400,
      "INVALID_FIELD",
      "return_to",
    );
    const returned = await currentApi.voteGate(
      record.id,
      { result: "return", reason: "Missing rollback plan", returnTo: "current" },
      { rev: record.rev },
    );
    expect(returned.result).toBe("returned");
    expect(returned.return_to).toBe("current");
    expect(returned.reason).toBe("Missing rollback plan");
    expect(returned.decided_by).toBe(ACTOR_A);
    expect(returned.decided_at).toBeTruthy();

    const previousApi = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [
        template("tpl-previous", PROJECT_SCOPE, [
          gate({ return_to: "previous" }),
        ]),
      ],
    });
    const previousRecord = await previousApi.submitGate(submitInput());
    previousApi.setActor(USER_A);
    const returnedPrevious = await previousApi.voteGate(
      previousRecord.id,
      { result: "return", reason: "Revise requirements", returnTo: "previous" },
      { rev: previousRecord.rev },
    );
    expect(returnedPrevious.result).toBe("returned");
    expect(returnedPrevious.return_to).toBe("previous");
  });

  it("starts a new round on resubmission and keeps the returned record immutable", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [template("tpl-1", PROJECT_SCOPE, [gate()])],
    });
    const first = await api.submitGate(submitInput());
    api.setActor(USER_A);
    const returned = await api.voteGate(
      first.id,
      { result: "return", reason: "Add evidence" },
      { rev: first.rev },
    );
    expect(returned.result).toBe("returned");
    const snapshotOfReturned = JSON.stringify(returned);

    api.setActor(AGENT);
    const second = await api.submitGate({
      ...submitInput(),
      proof: { type: "link", ref: "https://example.test/new-proof", note: "" },
    });
    api.setActor(USER_A);
    expect(second.id).not.toBe(first.id);
    expect(second.round).toBe(2);
    expect(second.result).toBe("pending");
    expect(second.submissions).toHaveLength(1);
    expect(second.submissions[0]?.round).toBe(2);
    expect(second.roles[0]?.votes).toEqual([]);

    const storedFirst = api.records.find((item) => item.id === first.id);
    expect(JSON.stringify(storedFirst)).toBe(snapshotOfReturned);
    expect(strimmedResults(api.records)).toEqual(["pending", "returned"]);

    const passed = await api.voteGate(
      second.id,
      { result: "pass" },
      { rev: second.rev },
    );
    expect(passed.result).toBe("passed");
    expect(passed.round).toBe(2);
    // The prior immutable record remains untouched by the later round decision.
    expect(api.records.find((item) => item.id === first.id)).toEqual(storedFirst);
  });

  it("rejects a gate and allows a new submission round", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [template("tpl-1", PROJECT_SCOPE, [gate()])],
    });
    const first = await api.submitGate(submitInput());
    api.setActor(USER_A);
    const rejected = await api.voteGate(
      first.id,
      { result: "reject", reason: "Out of scope" },
      { rev: first.rev },
    );
    expect(rejected.result).toBe("rejected");
    expect(rejected.return_to).toBe("");
    expect(rejected.reason).toBe("Out of scope");
    api.setActor(AGENT);
    const second = await api.submitGate(submitInput());
    expect(second.round).toBe(2);
    expect(second.result).toBe("pending");
  });

  it("enforces separation of duties and records the actual checker when explicitly disabled", async () => {
    const enforced = createMockCollabGateApi({
      actor: { kind: "user", id: SUBMITTER, name: "Tech Lead" },
      roleUsers: { tech_manager: [SUBMITTER, ACTOR_A] },
      templates: [
        template("tpl-sod", PROJECT_SCOPE, [gate({ countersign_mode: "any" })]),
      ],
    });
    const enforcedRecord = await enforced.submitGate(submitInput());
    await expectApiError(
      enforced.voteGate(
        enforcedRecord.id,
        { result: "pass" },
        { rev: enforcedRecord.rev },
      ),
      422,
      "INVALID_FIELD",
      "separation_of_duties",
    );
    const stillPending = await enforced.getGate(enforcedRecord.id);
    expect(stillPending.result).toBe("pending");
    expect(stillPending.roles[0]?.votes).toEqual([]);
    enforced.setActor(USER_A);
    const checkedByOther = await enforced.voteGate(
      enforcedRecord.id,
      { result: "pass" },
      { rev: stillPending.rev },
    );
    expect(checkedByOther.result).toBe("passed");
    expect(checkedByOther.decided_by).toBe(ACTOR_A);

    const disabled = createMockCollabGateApi({
      actor: { kind: "user", id: SUBMITTER, name: "Tech Lead" },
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
    const selfChecked = await disabled.voteGate(
      disabledRecord.id,
      { result: "pass" },
      { rev: disabledRecord.rev },
    );
    expect(selfChecked.result).toBe("passed");
    expect(selfChecked.decided_by).toBe(SUBMITTER);
    expect(selfChecked.roles[0]?.votes[0]?.actor_id).toBe(SUBMITTER);
  });

  it("detects stale If-Match revisions and accepts the refreshed revision", async () => {
    const api = createMockCollabGateApi({
      actor: AGENT,
      roleUsers: { tech_manager: [ACTOR_A] },
      templates: [template("tpl-1", PROJECT_SCOPE, [gate()])],
    });
    const created = await api.submitGate(submitInput());
    api.setActor(USER_A);
    api.applyRemoteChange(created.id, { reason: "Remote note" });
    await expectApiError(
      api.voteGate(created.id, { result: "pass" }, { rev: created.rev }),
      409,
      "REV_CONFLICT",
      "If-Match",
    );
    const refreshed = await api.getGate(created.id);
    expect(refreshed.rev).toBe(created.rev + 1);
    expect(refreshed.reason).toBe("Remote note");
    const passed = await api.voteGate(
      created.id,
      { result: "pass" },
      { rev: refreshed.rev },
    );
    expect(passed.result).toBe("passed");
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
        { ...submitInput(), stage: "arch_review", subject: { kind: "epic", id: "epic-9" } },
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
    expect(voted.result).toBe("passed");
    const voteReplay = await api.voteGate(
      first.id,
      { result: "pass" },
      { rev: first.rev, idempotencyKey: "vote-key" },
    );
    expect(voteReplay.result).toBe("passed");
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

  it("lists records with view, status, stage, subject, scope containment, and cursor filters", async () => {
    const records: GateRecord[] = [
      mockGateRecord("gate-p1-pending", {
        scope: PROJECT_SCOPE,
        stage: "arch_review",
        subject: { kind: "requirement", id: "req-1" },
        rolesConfig: ["reviewer"],
        roleUsers: { reviewer: [ACTOR_A] },
      }),
      mockGateRecord("gate-p1-passed", {
        scope: PROJECT_SCOPE,
        stage: "arch_review",
        subject: { kind: "epic", id: "epic-1" },
        result: "passed",
        rolesConfig: ["reviewer"],
        roleUsers: { reviewer: [ACTOR_A] },
      }),
      mockGateRecord("gate-p2-pending", {
        scope: mockScope("project", "t1", "ws1", "p2"),
        stage: "code_review",
        subject: { kind: "requirement", id: "req-1" },
        rolesConfig: ["reviewer"],
        roleUsers: { reviewer: [ACTOR_A] },
      }),
      mockGateRecord("gate-workspace-pending", {
        scope: WORKSPACE_SCOPE,
        stage: "arch_review",
        subject: { kind: "story", id: "story-1" },
        rolesConfig: ["reviewer"],
        roleUsers: { reviewer: [ACTOR_A] },
      }),
      mockGateRecord("gate-tenant-pending", {
        scope: TENANT_SCOPE,
        stage: "arch_review",
        subject: { kind: "requirement", id: "req-tenant" },
        rolesConfig: ["reviewer"],
        roleUsers: { reviewer: [ACTOR_A] },
      }),
    ];
    const api = createMockCollabGateApi({ actor: USER_A, records });

    const project = await api.listGates({ scope: PROJECT_SCOPE, view: "all" });
    expect(project.items.map((item) => item.id).sort()).toEqual([
      "gate-p1-passed",
      "gate-p1-pending",
    ]);
    const workspacePending = await api.listGates({
      scope: WORKSPACE_SCOPE,
      view: "pending",
    });
    expect(workspacePending.items.map((item) => item.id).sort()).toEqual([
      "gate-p1-pending",
      "gate-p2-pending",
      "gate-workspace-pending",
    ]);
    const tenantAll = await api.listGates({ scope: TENANT_SCOPE, view: "all" });
    expect(tenantAll.items).toHaveLength(5);

    const passed = await api.listGates({ scope: TENANT_SCOPE, status: "passed" });
    expect(passed.items.map((item) => item.id)).toEqual(["gate-p1-passed"]);
    const byStage = await api.listGates({
      scope: TENANT_SCOPE,
      stage: "arch_review",
    });
    expect(byStage.items).toHaveLength(4);
    const bySubject = await api.listGates({
      scope: WORKSPACE_SCOPE,
      subjectKind: "requirement",
      subjectId: "req-1",
    });
    expect(bySubject.items.map((item) => item.id).sort()).toEqual([
      "gate-p1-pending",
      "gate-p2-pending",
    ]);

    const page1 = await api.listGates({ scope: TENANT_SCOPE, limit: 2 });
    expect(page1.items).toHaveLength(2);
    expect(page1.next_cursor).toBe("2");
    const page2 = await api.listGates({
      scope: TENANT_SCOPE,
      limit: 2,
      cursor: page1.next_cursor,
    });
    expect(page2.items).toHaveLength(2);
    expect(page2.next_cursor).toBe("4");
    const page3 = await api.listGates({
      scope: TENANT_SCOPE,
      limit: 2,
      cursor: page2.next_cursor,
    });
    expect(page3.items).toHaveLength(1);
    expect(page3.next_cursor).toBe("");
    const seen = new Set(
      [...page1.items, ...page2.items, ...page3.items].map((item) => item.id),
    );
    expect(seen.size).toBe(5);

    await expectApiError(
      api.listGates({ scope: TENANT_SCOPE, view: "mine" as never }),
      400,
      "INVALID_FIELD",
      "view",
    );
    await expectApiError(
      api.listGates({ scope: TENANT_SCOPE, status: "unknown" as never }),
      400,
      "INVALID_FIELD",
      "status",
    );
  });
});

function strimmedResults(records: GateRecord[]): string[] {
  return records.map((record) => record.result).sort();
}
