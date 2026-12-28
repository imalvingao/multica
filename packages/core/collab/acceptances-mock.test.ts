// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ApiError, errorCode } from "../api/errors";
import {
  acceptanceDecideEligibility,
  buildFlowProgress,
  type CollabAcceptanceCreateInput,
} from "./acceptances";
import {
  createMockCollabAcceptanceApi,
  mockAcceptanceRecord,
} from "./acceptances-mock";
import { mockTemplateRecord, mockScope } from "./mock";
import { emptyTemplateConfig, type CollabScope, type TemplateAcceptance } from "./schema";

const QA_A = "00000000-0000-4000-8000-000000000001";
const REVIEWER_B = "00000000-0000-4000-8000-000000000002";
const OWNER = "00000000-0000-4000-8000-000000000003";
const LEAD = "00000000-0000-4000-8000-000000000004";
const CREATOR = "00000000-0000-4000-8000-000000000005";
const AGENT = "00000000-0000-4000-8000-000000000777";

function reqId(n: number): string {
  return `11111111-1111-4111-8111-${String(n).padStart(12, "0")}`;
}

const WS_SCOPE: CollabScope = mockScope("workspace", "t1", "ws1");
const PROJECT_SCOPE: CollabScope = mockScope("project", "t1", "ws1", "p1");

function def(overrides: Partial<TemplateAcceptance> = {}): TemplateAcceptance {
  return {
    key: "qa_acceptance",
    name: "QA acceptance",
    kind: "stage_acceptance",
    roles: ["qa"],
    assignees: [],
    criteria: "QA checklist completed",
    evidence_required: false,
    return_to: "resubmit",
    ...overrides,
  };
}

function templateWith(
  acceptances: TemplateAcceptance[],
  scope: CollabScope = WS_SCOPE,
  id = "00000000-0000-4000-8000-0000000000aa",
) {
  return mockTemplateRecord(
    id,
    {
      ...emptyTemplateConfig(scope),
      type: "requirement",
      name: "Requirement",
      acceptances,
    },
    { state: "active", version: 2, rev: 4 },
  );
}

const defaultDefs: TemplateAcceptance[] = [
  def(),
  def({
    key: "final_overall_acceptance",
    name: "Final overall acceptance",
    kind: "final_acceptance",
    roles: [],
    criteria: "All stages complete",
    evidence_required: true,
    return_to: "S3",
  }),
  def({
    key: "user_final_confirmation",
    name: "User final confirmation",
    kind: "user_final",
    roles: [],
    criteria: "User accepts delivery",
    evidence_required: false,
  }),
];

function makeMock(options: Parameters<typeof createMockCollabAcceptanceApi>[0] = {}) {
  return createMockCollabAcceptanceApi({
    actor: { kind: "user", id: QA_A },
    templates: [templateWith(defaultDefs)],
    roleUsers: { qa: [QA_A], reviewer: [REVIEWER_B] },
    requirements: {
      [reqId(1)]: {
        id: reqId(1),
        owner: OWNER,
        projectLead: LEAD,
        createdBy: CREATOR,
        baselineId: "baseline-1",
        baselineNo: 3,
      },
    },
    ...options,
  });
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

function createInput(overrides: Partial<CollabAcceptanceCreateInput> = {}): CollabAcceptanceCreateInput {
  return {
    scope: WS_SCOPE,
    subject: { kind: "requirement", id: reqId(1) },
    key: "qa_acceptance",
    ...overrides,
  };
}

describe("acceptance contract mock (T-12 contract simulation, not live T-12a)", () => {
  it("C01/C02 enforces template definitions, ad-hoc B1/B2 rules and stage assignee validation", async () => {
    const mock = makeMock();
    await expectApiError(
      mock.createAcceptance(createInput({ key: "unknown_key" })),
      400,
      "INVALID_FIELD",
      "key",
    );
    await expectApiError(
      mock.createAcceptance(createInput({ key: "qa_acceptance", kind: "final_acceptance" })),
      400,
      "INVALID_FIELD",
      "kind",
    );
    await expectApiError(
      mock.createAcceptance(createInput({ key: undefined, kind: undefined })),
      400,
      "INVALID_FIELD",
      "kind",
    );
    // Template configuring only stage acceptance has no definition of kind user_final.
    const stageOnly = makeMock({ templates: [templateWith([def()])] });
    await expectApiError(
      stageOnly.createAcceptance(createInput({ key: undefined, kind: "user_final" })),
      400,
      "INVALID_FIELD",
      "kind",
    );
    // Multiple definitions of a kind require key.
    const duplicated = makeMock({
      templates: [templateWith([def(), def({ key: "qa_second", name: "Second QA" })])],
    });
    await expectApiError(
      duplicated.createAcceptance(createInput({ key: undefined, kind: "stage_acceptance" })),
      400,
      "INVALID_FIELD",
      "kind",
    );

    // Template configures acceptances: omitted key resolves only a unique kind (B1).
    const uniqueKind = makeMock({ templates: [templateWith([def()])] });
    const matched = await uniqueKind.createAcceptance(
      createInput({ key: undefined, kind: "stage_acceptance" }),
    );
    expect(matched.key).toBe("qa_acceptance");
    expect(matched.source).toBe("configured_role");

    // Zero configured definitions: ad-hoc requires an explicit valid kind (B2).
    const zero = makeMock({ templates: [] });
    await expectApiError(
      zero.createAcceptance(createInput({ key: undefined, kind: undefined })),
      400,
      "INVALID_FIELD",
      "kind",
    );
    await expectApiError(
      zero.createAcceptance(createInput({ key: undefined, kind: "stage_acceptance", roles: [] })),
      422,
      "ROLE_UNMAPPED",
    );
    const adHocStage = await zero.createAcceptance(
      createInput({
        key: undefined,
        kind: "stage_acceptance",
        name: "Ad-hoc review",
        roles: ["qa"],
        criteria: "Manual review",
      }),
    );
    expect(adHocStage.kind).toBe("stage_acceptance");
    expect(adHocStage.key).toBe("stage_acceptance-1");
    expect(adHocStage.name).toBe("Ad-hoc review");
    expect(adHocStage.assignees).toEqual([QA_A]);
    expect(adHocStage.source).toBe("designated");
    expect(adHocStage.template_id).toBe("");
    await expectApiError(
      zero.createAcceptance(
        createInput({ subject: { kind: "requirement", id: "not-a-uuid" }, kind: "final_acceptance" }),
      ),
      400,
      "INVALID_FIELD",
      "subject.id",
    );
    await expectApiError(
      zero.createAcceptance(createInput({ key: "Bad Key", kind: "final_acceptance" })),
      400,
      "INVALID_FIELD",
      "key",
    );
    await expectApiError(
      zero.createAcceptance(
        createInput({ kind: "final_acceptance", criteria: "x".repeat(4001) }),
      ),
      400,
      "INVALID_FIELD",
      "criteria",
    );
  });

  it("C02/C03 creates configured stage acceptance from template snapshot and lists/filters independently", async () => {
    const mock = makeMock({
      templates: [
        templateWith([
          def({ evidence_required: true, return_to: "S3" }),
          ...defaultDefs.slice(1),
        ]),
      ],
    });
    const created = await mock.createAcceptance(createInput());
    expect(created).toMatchObject({
      key: "qa_acceptance",
      name: "QA acceptance",
      kind: "stage_acceptance",
      round: 1,
      status: "pending",
      source: "configured_role",
      assignees: [QA_A],
      roles: ["qa"],
      criteria: "QA checklist completed",
      evidence_required: true,
      return_to: "S3",
      template_id: "00000000-0000-4000-8000-0000000000aa",
      template_version: 2,
      template_rev: 4,
      baseline_id: "baseline-1",
      baseline_no: 3,
      created_by: QA_A,
    });
    expect(mock.events.map((event) => event.type)).toEqual(["acceptance.submitted"]);

    await expectApiError(
      mock.createAcceptance(createInput()),
      422,
      "INVALID_EDGE",
    );

    mock.setActor({ kind: "user", id: REVIEWER_B });
    const otherToMe = await mock.listAcceptances({ scope: WS_SCOPE, view: "to_me" });
    expect(otherToMe.items).toEqual([]);

    // Role resolution failures surface contract codes.
    const blockedUnmapped = makeMock({
      roleBlocked: { qa: "ROLE_UNMAPPED" },
    });
    await expectApiError(
      blockedUnmapped.createAcceptance(createInput()),
      422,
      "ROLE_UNMAPPED",
    );
    const blockedForbidden = makeMock({ roleBlocked: { qa: "ROLE_FORBIDDEN" } });
    await expectApiError(
      blockedForbidden.createAcceptance(createInput()),
      422,
      "ROLE_FORBIDDEN",
    );
    const noVerifier = makeMock({ templates: [templateWith([def({ roles: [] })])] });
    await expectApiError(
      noVerifier.createAcceptance(createInput()),
      422,
      "ROLE_UNMAPPED",
    );
    const fresh = makeMock();
    await expectApiError(
      fresh.createAcceptance(createInput({ assignees: ["not-a-user"] })),
      422,
      "ROLE_FORBIDDEN",
    );
    const designated = await fresh.createAcceptance(
      createInput({ key: "qa_acceptance", assignees: [REVIEWER_B] }),
    );
    expect(designated.source).toBe("designated");
    expect(designated.assignees).toContain(REVIEWER_B);
  });

  it("C03 lists independently by scope, view, status, kind, subject, key and cursor", async () => {
    const mine = mockAcceptanceRecord({
      id: "acc-mine",
      scope: WS_SCOPE,
      subjectId: reqId(1),
      key: "qa_acceptance",
      assignees: [QA_A],
      status: "pending",
      updatedAt: "2026-01-03T00:00:00Z",
    });
    const passed = mockAcceptanceRecord({
      id: "acc-passed",
      scope: WS_SCOPE,
      subjectId: reqId(1),
      key: "qa_acceptance",
      kind: "stage_acceptance",
      assignees: [QA_A],
      status: "passed",
      createdBy: CREATOR,
      updatedAt: "2026-01-02T00:00:00Z",
    });
    const otherSubject = mockAcceptanceRecord({
      id: "acc-other",
      scope: WS_SCOPE,
      subjectId: reqId(2),
      key: "design_acceptance",
      assignees: [REVIEWER_B],
      status: "pending",
      createdBy: QA_A,
      updatedAt: "2026-01-01T00:00:00Z",
    });
    const projectRecord = mockAcceptanceRecord({
      id: "acc-project",
      scope: PROJECT_SCOPE,
      subjectId: reqId(1),
      key: "qa_acceptance",
      assignees: [QA_A],
      status: "pending",
      createdBy: CREATOR,
      updatedAt: "2026-01-04T00:00:00Z",
    });
    const userFinal = mockAcceptanceRecord({
      id: "acc-user",
      scope: WS_SCOPE,
      subjectId: reqId(2),
      key: "user_final_confirmation",
      kind: "user_final",
      assignees: [CREATOR],
      status: "pending",
      createdBy: QA_A,
      updatedAt: "2026-01-05T00:00:00Z",
    });
    const mock = makeMock({ records: [mine, passed, otherSubject, projectRecord, userFinal] });

    const toMe = await mock.listAcceptances({ scope: WS_SCOPE, view: "to_me" });
    expect(toMe.items.map((item) => item.id)).toEqual(["acc-project", "acc-mine"]);
    expect(toMe.items.every((item) => item.status === "pending")).toBe(true);
    expect(toMe.items.every((item) => item.assignees.includes(QA_A))).toBe(true);

    const firstPage = await mock.listAcceptances({ scope: WS_SCOPE, view: "all", limit: 2 });
    expect(firstPage.items.map((item) => item.id)).toEqual(["acc-user", "acc-project"]);
    expect(firstPage.next_cursor).toBe("2");
    const secondPage = await mock.listAcceptances({
      scope: WS_SCOPE,
      view: "all",
      limit: 2,
      cursor: firstPage.next_cursor,
    });
    expect(secondPage.items.map((item) => item.id)).toEqual(["acc-mine", "acc-passed"]);
    expect(secondPage.next_cursor).toBe("4");
    const thirdPage = await mock.listAcceptances({
      scope: WS_SCOPE,
      view: "all",
      limit: 2,
      cursor: secondPage.next_cursor,
    });
    expect(thirdPage.items.map((item) => item.id)).toEqual(["acc-other"]);
    expect(thirdPage.next_cursor).toBe("");

    const filtered = await mock.listAcceptances({
      scope: WS_SCOPE,
      view: "all",
      status: ["passed", "returned"],
      kind: ["stage_acceptance"],
      subjectId: reqId(1),
      key: "qa_acceptance",
    });
    expect(filtered.items.map((item) => item.id)).toEqual(["acc-passed"]);

    const projectOnly = await mock.listAcceptances({ scope: PROJECT_SCOPE, view: "all" });
    expect(projectOnly.items.map((item) => item.id)).toEqual(["acc-project"]);
    const tenant = await mock.listAcceptances({ scope: mockScope("tenant", "t1"), view: "all" });
    expect(tenant.items).toHaveLength(5);

    const submitted = await mock.listAcceptances({ scope: WS_SCOPE, view: "submitted" });
    expect(submitted.items.map((item) => item.id)).toEqual([
      "acc-user",
      "acc-mine",
      "acc-other",
    ]);
    const pendingOnly = await mock.listAcceptances({ scope: WS_SCOPE, view: "pending" });
    expect(pendingOnly.items.every((item) => item.status === "pending")).toBe(true);
    expect(pendingOnly.items).toHaveLength(4);

    // List items stay independent and omit detail-only allowed_actions; detail resolves them.
    const detail = await mock.getAcceptance("acc-mine");
    expect(detail.allowed_actions).toEqual(["decide"]);
    const agentDetail = (() => {
      mock.setActor({ kind: "agent", id: AGENT });
      return mock.getAcceptance("acc-mine");
    })();
    await expect(agentDetail).resolves.toMatchObject({ allowed_actions: [] });

    await expectApiError(
      mock.listAcceptances({ scope: WS_SCOPE, view: "bad" as never }),
      400,
      "INVALID_FIELD",
      "view",
    );
    await expectApiError(
      mock.listAcceptances({ scope: WS_SCOPE, status: "bad" as never }),
      400,
      "INVALID_FIELD",
      "status",
    );
    await expectApiError(
      mock.listAcceptances({ scope: WS_SCOPE, limit: 501 }),
      400,
      "INVALID_FIELD",
      "limit",
    );
  });

  it("C02/C07 decides passed/returned/rejected with evidence, reasons, human-only boundary and events", async () => {
    const mock = makeMock({
      templates: [
        templateWith([def({ evidence_required: true, return_to: "S3" }), ...defaultDefs.slice(1)]),
      ],
    });
    const created = await mock.createAcceptance(createInput());

    await expectApiError(
      mock.decideAcceptance(created.id, { result: "passed" }, { rev: created.rev }),
      422,
      "EVIDENCE_REQUIRED",
      "proof",
    );
    await expectApiError(
      mock.decideAcceptance(
        created.id,
        { result: "returned" },
        { rev: created.rev },
      ),
      400,
      "INVALID_FIELD",
      "reason",
    );
    await expectApiError(
      mock.decideAcceptance(
        created.id,
        { result: "rejected", reason: "  " },
        { rev: created.rev },
      ),
      400,
      "INVALID_FIELD",
      "reason",
    );
    await expectApiError(
      mock.decideAcceptance(
        created.id,
        { result: "maybe" as never },
        { rev: created.rev },
      ),
      400,
      "INVALID_FIELD",
      "result",
    );

    // Agents cannot decide, even if assigned.
    mock.setActor({ kind: "agent", id: QA_A });
    await expectApiError(
      mock.decideAcceptance(
        created.id,
        { result: "passed", proof: { type: "link", ref: "https://example.test/run", note: "" } },
        { rev: created.rev },
      ),
      403,
      "HUMAN_REQUIRED",
    );

    // Non-assignee humans are denied.
    mock.setActor({ kind: "user", id: REVIEWER_B });
    await expectApiError(
      mock.decideAcceptance(
        created.id,
        { result: "passed", proof: { type: "link", ref: "https://example.test/run", note: "" } },
        { rev: created.rev },
      ),
      403,
      "DENIED",
    );

    // Stale rev conflicts and does not mutate state.
    mock.setActor({ kind: "user", id: QA_A });
    await expectApiError(
      mock.decideAcceptance(
        created.id,
        { result: "passed", proof: { type: "link", ref: "https://example.test/run", note: "" } },
        { rev: created.rev + 5 },
      ),
      409,
      "REV_CONFLICT",
    );

    const returned = await mock.decideAcceptance(
      created.id,
      {
        result: "returned",
        reason: "Add evidence for regression coverage",
        proof: { type: "test", ref: "pnpm test", note: "" },
      },
      { rev: created.rev, idempotencyKey: "idem-return" },
    );
    expect(returned).toMatchObject({
      status: "returned",
      result: "returned",
      state: "returned",
      reason: "Add evidence for regression coverage",
      returned_to: "S3",
      decided_by: QA_A,
      actual_acceptor: QA_A,
      rev: 2,
      allowed_actions: [],
    });
    expect(returned.decided_at).toBeTruthy();
    expect(mock.events.map((event) => event.type)).toEqual([
      "acceptance.submitted",
      "acceptance.returned",
    ]);

    // Already decided rows reject repeated decisions.
    await expectApiError(
      mock.decideAcceptance(created.id, { result: "passed" }, { rev: returned.rev }),
      422,
      "INVALID_EDGE",
    );

    // Permission revocation hides allowed_actions and denies decide.
    const round2 = await mock.createAcceptance(createInput());
    mock.setPermissions({ canDecide: false });
    const detail = await mock.getAcceptance(round2.id);
    expect(detail.allowed_actions).toEqual([]);
    await expectApiError(
      mock.decideAcceptance(round2.id, { result: "passed" }, { rev: round2.rev }),
      403,
      "DENIED",
    );
    const fresh = await mock.listAcceptances({ scope: WS_SCOPE, view: "all" });
    expect(fresh.items.every((item) => (item.allowed_actions ?? []).length === 0)).toBe(true);
    mock.setPermissions({ canDecide: true, canRead: false });
    await expectApiError(mock.getAcceptance(created.id), 403, "DENIED");
  });

  it("C06/C02 keeps returned rounds, resubmits with next round and allows pass/reject after resubmission", async () => {
    const mock = makeMock();
    const round1 = await mock.createAcceptance(createInput());
    const returned = await mock.decideAcceptance(
      round1.id,
      { result: "returned", reason: "Missing tests" },
      { rev: round1.rev, idempotencyKey: "decide-return-1" },
    );
    // Idempotent replay returns the same record without a new event.
    const replay = await mock.decideAcceptance(
      round1.id,
      { result: "returned", reason: "Missing tests" },
      { rev: returned.rev, idempotencyKey: "decide-return-1" },
    );
    expect(replay.id).toBe(returned.id);
    expect(replay.status).toBe("returned");
    expect(mock.events).toHaveLength(2);
    await expectApiError(
      mock.decideAcceptance(
        round1.id,
        { result: "passed" },
        { rev: returned.rev, idempotencyKey: "decide-return-1" },
      ),
      409,
      "KEY_REUSED",
    );

    const round2 = await mock.createAcceptance(createInput());
    expect(round2.round).toBe(2);
    expect(round2.previous_acceptance_id).toBe(round1.id);
    expect(round2.status).toBe("pending");
    expect(mock.events.map((event) => event.type)).toEqual([
      "acceptance.submitted",
      "acceptance.returned",
      "acceptance.resubmitted",
    ]);

    const rejected = await mock.decideAcceptance(
      round2.id,
      { result: "rejected", opinion: "Wrong approach" },
      { rev: round2.rev },
    );
    expect(rejected.status).toBe("rejected");
    expect(rejected.reason).toBe("Wrong approach");
    const round3 = await mock.createAcceptance(createInput());
    expect(round3.round).toBe(3);
    expect(round3.previous_acceptance_id).toBe(round2.id);

    const passed = await mock.decideAcceptance(
      round3.id,
      { result: "passed", reason: "Looks good" },
      { rev: round3.rev },
    );
    expect(passed.status).toBe("passed");
    expect(passed.reason).toBe("Looks good");
    expect(passed.returned_to).toBe("");
    await expectApiError(mock.createAcceptance(createInput()), 422, "INVALID_EDGE");

    const exempt = mockAcceptanceRecord({
      scope: WS_SCOPE,
      subjectId: reqId(2),
      key: "qa_acceptance",
      status: "exempt",
    });
    mock.seed([exempt]);
    await expectApiError(
      mock.createAcceptance(createInput({ subject: { kind: "requirement", id: reqId(2) } })),
      422,
      "INVALID_EDGE",
    );
  });

  it("C04 resolves final acceptance fallback owner -> project lead -> creator with no-fallthrough and actual acceptor", async () => {
    const mock = makeMock({
      requirements: {
        [reqId(1)]: { id: reqId(1), owner: OWNER, projectLead: LEAD, createdBy: CREATOR },
        [reqId(2)]: { id: reqId(2), projectLead: LEAD, createdBy: CREATOR },
        [reqId(3)]: { id: reqId(3), createdBy: CREATOR },
        [reqId(4)]: { id: reqId(4), projectLead: LEAD, createdBy: CREATOR },
        [reqId(5)]: { id: reqId(5), createdBy: CREATOR },
      },
    });
    const finalInput = (subjectId: string, scope: CollabScope = WS_SCOPE) =>
      createInput({
        scope,
        subject: { kind: "requirement", id: subjectId },
        key: "final_overall_acceptance",
        kind: "final_acceptance",
      });

    const ownerFinal = await mock.createAcceptance(finalInput(reqId(1)));
    expect(ownerFinal).toMatchObject({
      kind: "final_acceptance",
      source: "requirement_owner",
      fallback_source: "requirement_owner",
      assignees: [OWNER],
      evidence_required: true,
      return_to: "S3",
    });

    // Workspace scope skips project lead (only resolved under project scope).
    const wsNoOwner = await mock.createAcceptance(finalInput(reqId(2)));
    expect(wsNoOwner.assignees).toEqual([CREATOR]);
    expect(wsNoOwner.source).toBe("requirement_creator");
    expect(wsNoOwner.fallback_source).toBe("requirement_creator");

    // Project scope falls through to project lead then creator.
    const projectLead = await mock.createAcceptance(finalInput(reqId(4), PROJECT_SCOPE));
    expect(projectLead.assignees).toEqual([LEAD]);
    expect(projectLead.source).toBe("project_lead");
    const projectCreator = await mock.createAcceptance(finalInput(reqId(5), PROJECT_SCOPE));
    expect(projectCreator.assignees).toEqual([CREATOR]);
    expect(projectCreator.source).toBe("requirement_creator");

    // No eligible candidate: ROLE_UNMAPPED.
    await expectApiError(
      mock.createAcceptance(finalInput(reqId(9))),
      422,
      "ROLE_UNMAPPED",
    );
    // Specified candidate without permission blocks instead of falling through.
    const forbidden = makeMock({
      candidateAllowed: { [OWNER]: false },
      requirements: {
        [reqId(1)]: { id: reqId(1), owner: OWNER, projectLead: LEAD, createdBy: CREATOR },
      },
    });
    await expectApiError(
      forbidden.createAcceptance(finalInput(reqId(1))),
      422,
      "ROLE_FORBIDDEN",
    );

    // Actual acceptor is recorded when the fallback candidate decides.
    mock.setActor({ kind: "user", id: OWNER });
    const passed = await mock.decideAcceptance(
      ownerFinal.id,
      { result: "passed", proof: { type: "link", ref: "https://example.test/final", note: "" } },
      { rev: ownerFinal.rev },
    );
    expect(passed.actual_acceptor).toBe(OWNER);
    expect(passed.decided_by).toBe(OWNER);
    expect(passed.source).toBe("requirement_owner");
    expect(mock.events.at(-1)).toMatchObject({
      type: "acceptance.passed",
      actualAcceptor: OWNER,
      source: "requirement_owner",
      fallbackSource: "requirement_owner",
    });
    mock.setActor({ kind: "user", id: QA_A });
  });

  it("C05 keeps user final confirmation separate, resolves only the original creator and requires user_confirm", async () => {
    const mock = makeMock({
      requirements: {
        [reqId(1)]: { id: reqId(1), owner: OWNER, projectLead: LEAD, createdBy: CREATOR },
        [reqId(2)]: { id: reqId(2), owner: OWNER, projectLead: LEAD },
      },
    });
    const finalRow = await mock.createAcceptance(
      createInput({
        subject: { kind: "requirement", id: reqId(1) },
        key: "final_overall_acceptance",
        kind: "final_acceptance",
      }),
    );
    // Contract order rule: user final cannot be started before final passes.
    await expectApiError(
      mock.createAcceptance(
        createInput({
          subject: { kind: "requirement", id: reqId(1) },
          key: "user_final_confirmation",
          kind: "user_final",
        }),
      ),
      422,
      "INVALID_EDGE",
    );

    // Passing final acceptance never creates or passes user final confirmation.
    mock.setActor({ kind: "user", id: OWNER });
    await mock.decideAcceptance(
      finalRow.id,
      { result: "passed", proof: { type: "link", ref: "https://example.test/final", note: "" } },
      { rev: finalRow.rev },
    );
    let list = await mock.listAcceptances({ scope: WS_SCOPE, kind: "user_final", view: "all" });
    expect(list.items).toHaveLength(0);

    const userFinal = await mock.createAcceptance(
      createInput({
        subject: { kind: "requirement", id: reqId(1) },
        key: "user_final_confirmation",
        kind: "user_final",
      }),
    );
    expect(userFinal).toMatchObject({
      kind: "user_final",
      decision_source: "user_final",
      source: "requirement_creator",
      assignees: [CREATOR],
      evidence_required: false,
    });
    expect(userFinal.assignees).not.toContain(OWNER);
    list = await mock.listAcceptances({ scope: WS_SCOPE, kind: "user_final", view: "all" });
    expect(list.items).toHaveLength(1);
    expect(list.items[0]?.status).toBe("pending");
    list = await mock.listAcceptances({ scope: WS_SCOPE, view: "all" });
    expect(list.items.filter((item) => item.kind === "user_final")).toHaveLength(1);

    // Missing creator: ROLE_UNMAPPED; creator lacking permission: ROLE_FORBIDDEN.
    const missingCreator = makeMock({
      templates: [templateWith([defaultDefs[2]!])],
      requirements: { [reqId(2)]: { id: reqId(2), owner: OWNER, projectLead: LEAD } },
    });
    await expectApiError(
      missingCreator.createAcceptance(
        createInput({
          subject: { kind: "requirement", id: reqId(2) },
          key: "user_final_confirmation",
          kind: "user_final",
        }),
      ),
      422,
      "ROLE_UNMAPPED",
    );
    const forbidden = makeMock({
      templates: [templateWith([defaultDefs[2]!])],
      candidateAllowed: { [CREATOR]: false },
      requirements: { [reqId(1)]: { id: reqId(1), createdBy: CREATOR } },
    });
    await expectApiError(
      forbidden.createAcceptance(
        createInput({
          subject: { kind: "requirement", id: reqId(1) },
          key: "user_final_confirmation",
          kind: "user_final",
        }),
      ),
      422,
      "ROLE_FORBIDDEN",
    );

    // Only the creator can decide, and only with acceptance.user_confirm.
    mock.setActor({ kind: "user", id: OWNER });
    await expectApiError(
      mock.decideAcceptance(userFinal.id, { result: "passed" }, { rev: userFinal.rev }),
      403,
      "DENIED",
    );
    mock.setActor({ kind: "user", id: CREATOR });
    mock.setPermissions({ canUserConfirm: false });
    await expectApiError(
      mock.decideAcceptance(userFinal.id, { result: "passed" }, { rev: userFinal.rev }),
      403,
      "DENIED",
    );
    mock.setPermissions({ canUserConfirm: true });
    const confirmed = await mock.decideAcceptance(
      userFinal.id,
      { result: "passed" },
      { rev: userFinal.rev },
    );
    expect(confirmed.status).toBe("passed");
    expect(confirmed.decided_by).toBe(CREATOR);
    expect(confirmed.decision_source).toBe("user_final");
    expect(mock.events.at(-1)?.type).toBe("acceptance.passed");
    expect(mock.events.at(-1)?.kind).toBe("user_final");
  });

  it("enforces final gate order, user-final ordering and decision eligibility precedence", async () => {
    const gateTemplate = templateWith(defaultDefs);
    gateTemplate.gates = [
      ["S1", "Product"],
      ["S2", "Architecture"],
      ["S3", "Development"],
      ["S4", "Test"],
    ].map(([stage, name]) => ({
      stage: stage!,
      name: name!,
      enabled: true,
      roles: ["reviewer"],
      countersign_mode: "all" as const,
      evidence_required: false,
      allow_exempt: false,
      separation_of_duties: true,
      handover_required: false,
      return_to: "current" as const,
    }));
    const mock = makeMock({ templates: [gateTemplate], gates: [] });
    const finalInput = createInput({
      subject: { kind: "requirement", id: reqId(1) },
      key: "final_overall_acceptance",
      kind: "final_acceptance",
    });
    const userFinalInput = createInput({
      subject: { kind: "requirement", id: reqId(1) },
      key: "user_final_confirmation",
      kind: "user_final",
    });

    const blockedS1 = await expectApiError(
      mock.createAcceptance(finalInput),
      422,
      "INVALID_EDGE",
    );
    expect(blockedS1.message).toContain('"S1"');

    mock.setGates([
      { id: "g1", subjectId: reqId(1), stage: "S1", status: "passed", round: 1 },
      { id: "g2", subjectId: reqId(1), stage: "S2", status: "passed", round: 1 },
      { id: "g3", subjectId: reqId(1), stage: "S3", status: "exempt", round: 1 },
      { id: "g4", subjectId: reqId(1), stage: "S4", status: "pending", round: 1 },
    ]);
    const blockedS4 = await expectApiError(
      mock.createAcceptance(finalInput),
      422,
      "INVALID_EDGE",
    );
    expect(blockedS4.message).toContain('"S4"');

    // Gates for another requirement do not satisfy this requirement's order.
    mock.setGates([
      { id: "g1", subjectId: reqId(1), stage: "S1", status: "passed", round: 1 },
      { id: "g2", subjectId: reqId(1), stage: "S2", status: "passed", round: 1 },
      { id: "g3", subjectId: reqId(1), stage: "S3", status: "exempt", round: 1 },
      { id: "g4", subjectId: reqId(1), stage: "S4", status: "passed", round: 1 },
    ]);
    const finalRow = await mock.createAcceptance(finalInput);
    await expectApiError(mock.createAcceptance(userFinalInput), 422, "INVALID_EDGE");

    mock.setActor({ kind: "user", id: OWNER });
    await mock.decideAcceptance(
      finalRow.id,
      { result: "passed", proof: { type: "link", ref: "https://example.test/final", note: "" } },
      { rev: finalRow.rev },
    );
    const userFinal = await mock.createAcceptance(userFinalInput);

    // Decide-time order is rechecked: a returned final blocks user confirmation.
    mock.applyRemoteChange(finalRow.id, {
      status: "returned",
      result: "returned",
      state: "returned",
    });
    mock.setActor({ kind: "user", id: CREATOR });
    await expectApiError(
      mock.decideAcceptance(userFinal.id, { result: "passed" }, { rev: userFinal.rev }),
      422,
      "INVALID_EDGE",
    );
    mock.applyRemoteChange(finalRow.id, {
      status: "passed",
      result: "passed",
      state: "passed",
    });
    const confirmed = await mock.decideAcceptance(
      userFinal.id,
      { result: "passed" },
      { rev: userFinal.rev },
    );
    expect(confirmed.status).toBe("passed");

    // Non-assignee and agent eligibility are checked before payload validation.
    mock.setActor({ kind: "user", id: QA_A });
    const stage = await mock.createAcceptance(createInput({ key: "qa_acceptance" }));
    mock.setActor({ kind: "user", id: REVIEWER_B });
    await expectApiError(
      mock.decideAcceptance(stage.id, { result: "" as never }, { rev: stage.rev }),
      403,
      "DENIED",
    );
    mock.setActor({ kind: "agent", id: AGENT });
    await expectApiError(
      mock.decideAcceptance(stage.id, { result: "" as never }, { rev: stage.rev }),
      403,
      "HUMAN_REQUIRED",
    );
  });

  it("C02/C07 joint contract simulation: default S1–S4 gates + final + user final stay independent", async () => {
    const mock = makeMock({
      templates: [
        templateWith([
          def(),
          ...defaultDefs.slice(1),
        ]),
      ],
    });
    mock.setActor({ kind: "user", id: QA_A });
    const stage = await mock.createAcceptance(createInput());
    const stagePassed = await mock.decideAcceptance(
      stage.id,
      { result: "passed", proof: { type: "test", ref: "pnpm test", note: "" } },
      { rev: stage.rev },
    );

    mock.setActor({ kind: "user", id: OWNER });
    const finalRow = await mock.createAcceptance(
      createInput({ key: "final_overall_acceptance", kind: "final_acceptance" }),
    );
    const finalPassed = await mock.decideAcceptance(
      finalRow.id,
      { result: "passed", proof: { type: "link", ref: "https://example.test/summary", note: "" } },
      { rev: finalRow.rev },
    );

    // Before user final confirmation, flow progress keeps user final unconfirmed.
    const before = buildFlowProgress({
      subjectId: reqId(1),
      template: templateWith(defaultDefs),
      gates: [
        { id: "g1", stage: "S1", status: "passed", result: "passed", round: 1 },
        { id: "g2", stage: "S2", status: "passed", result: "passed", round: 1 },
        { id: "g3", stage: "S3", status: "passed", result: "passed", round: 1 },
        { id: "g4", stage: "S4", status: "exempt", result: "exempt", round: 1 },
      ],
      acceptances: [stagePassed, finalPassed],
    });
    expect(before.finalAcceptancePassed).toBe(true);
    expect(before.userFinal?.state).toBe("not_started");
    expect(before.userFinalConfirmed).toBe(false);
    expect(before.currentStepId).toBe("user_final:user_final_confirmation");

    await expectApiError(
      mock.decideAcceptance(finalRow.id, { result: "passed" }, { rev: finalPassed.rev }),
      422,
      "INVALID_EDGE",
    );
    const userFinalRow = await mock.createAcceptance(
      createInput({ key: "user_final_confirmation", kind: "user_final" }),
    );
    expect(userFinalRow.assignees).toEqual([CREATOR]);
    mock.setActor({ kind: "user", id: CREATOR });
    const userFinalPassed = await mock.decideAcceptance(
      userFinalRow.id,
      { result: "passed" },
      { rev: userFinalRow.rev },
    );
    expect(userFinalPassed.status).toBe("passed");

    const after = buildFlowProgress({
      subjectId: reqId(1),
      template: templateWith(defaultDefs),
      gates: [
        { id: "g1", stage: "S1", status: "passed", result: "passed", round: 1 },
        { id: "g2", stage: "S2", status: "passed", result: "passed", round: 1 },
        { id: "g3", stage: "S3", status: "passed", result: "passed", round: 1 },
        { id: "g4", stage: "S4", status: "exempt", result: "exempt", round: 1 },
      ],
      acceptances: [stagePassed, finalPassed, userFinalPassed],
    });
    expect(after.finalAcceptancePassed).toBe(true);
    expect(after.userFinalConfirmed).toBe(true);
    expect(after.internalStagesComplete).toBe(true);
    expect(after.currentStepId).toBeNull();

    // Every acceptance record is stored separately with its own key/kind/round.
    const all = await mock.listAcceptances({ scope: WS_SCOPE, view: "all" });
    expect(all.items.map((item) => `${item.key}:${item.kind}:${item.status}`).sort()).toEqual([
      "final_overall_acceptance:final_acceptance:passed",
      "qa_acceptance:stage_acceptance:passed",
      "user_final_confirmation:user_final:passed",
    ]);
    expect(
      acceptanceDecideEligibility(all.items[0]!, { id: QA_A, kind: "user" }).allowed,
    ).toBe(false);
    expect(
      mock.events.map((event) => `${event.type}:${event.kind}` as string),
    ).toEqual([
      "acceptance.submitted:stage_acceptance",
      "acceptance.passed:stage_acceptance",
      "acceptance.submitted:final_acceptance",
      "acceptance.passed:final_acceptance",
      "acceptance.submitted:user_final",
      "acceptance.passed:user_final",
    ]);
  });

  it("C07 enforces rev conflicts after remote changes and idempotent create replay", async () => {
    const mock = makeMock();
    const created = await mock.createAcceptance(createInput(), { idempotencyKey: "create-1" });
    const replay = await mock.createAcceptance(createInput(), { idempotencyKey: "create-1" });
    expect(replay.id).toBe(created.id);
    expect(mock.records).toHaveLength(1);
    await expectApiError(
      mock.createAcceptance(
        createInput({ subject: { kind: "requirement", id: reqId(2) } }),
        { idempotencyKey: "create-1" },
      ),
      409,
      "KEY_REUSED",
    );

    const changed = mock.applyRemoteChange(created.id, { rev: 4 });
    expect(changed.rev).toBe(5);
    await expectApiError(
      mock.decideAcceptance(created.id, { result: "passed" }, { rev: created.rev }),
      409,
      "REV_CONFLICT",
    );
    const decided = await mock.decideAcceptance(
      created.id,
      { result: "passed" },
      { rev: 5, idempotencyKey: "decide-after-reload" },
    );
    expect(decided.status).toBe("passed");
  });

  it("rejects malformed create/decide payloads and unknown fields", async () => {
    const mock = makeMock();
    const created = await mock.createAcceptance(createInput());
    await expectApiError(
      mock.createAcceptance({ ...createInput(), unknown_field: true } as never),
      400,
      "INVALID_FIELD",
      "unknown_field",
    );
    await expectApiError(
      mock.decideAcceptance(
        created.id,
        { result: "passed", extra: "nope" } as never,
        { rev: created.rev },
      ),
      400,
      "INVALID_FIELD",
      "extra",
    );
    await expectApiError(
      mock.decideAcceptance(
        created.id,
        { result: "passed", reason: "x".repeat(4001) },
        { rev: created.rev },
      ),
      400,
      "INVALID_FIELD",
      "reason",
    );
    await expectApiError(
      mock.createAcceptance(
        createInput({ proof: { type: "link", ref: "  ", note: "" } }),
      ),
      400,
      "INVALID_FIELD",
      "proof.ref",
    );
    await expectApiError(mock.getAcceptance("missing"), 404, "NOT_FOUND");
  });
});
