// @vitest-environment node
import { describe, expect, it } from "vitest";
import { CollabApiError, CollabClient, isCollabError } from "./client";
import {
  applyDeltaToSnapshot,
  buildChangeDelta,
  buildDeltaFields,
  compareBaselines,
  describeDelta,
  diffCountLabel,
  snapshotValue,
} from "./baseline-diff";
import { canAct, errorKind, isActionDenied } from "./errors";
import { collabKeys, deriveBaselineGate } from "./queries";
import {
  BaselineSchema,
  ChangeRequestSchema,
  CollabEventSchema,
  RequirementSchema,
  ReviewRecordSchema,
  TemplateSchema,
  emptyImpact,
  makeScope,
} from "./schema";
import {
  isRequirementClosedState,
  isRequirementReopenTarget,
  requirementAllowedTransitions,
  requirementReopenTargets,
} from "./requirement-state";
import { CollabContractSimulator, createSimulatedCollabClient } from "./simulator";
import type {
  BaselineSnapshot,
  ChangeDelta,
  ChangeImpactAssessment,
  CollabTemplate,
  Proof,
} from "./types";

const scope = makeScope({
  tenantId: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  workspaceId: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
  projectId: "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
});

const proof: Proof = { type: "file", ref: "file-ref-1", note: "Signed baseline record" };

function snapshot(overrides: Partial<BaselineSnapshot> = {}): BaselineSnapshot {
  return {
    title: "Add audit export",
    goal: "Provide audited export for compliance",
    target: "baseline_confirmed",
    scope_boundary: "Workspace audit log export only",
    acceptance_criteria: ["Export completes within 5 minutes", "All rows are authorized"],
    priority: "high",
    constraints: ["No external credentials"],
    roles: [{ role: "owner", users: ["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1"] }],
    dependency_risks: ["Depends on audit storage retention"],
    expected_at: "2027-01-15T00:00:00Z",
    ...overrides,
  };
}

function delta(): ChangeDelta {
  return {
    acceptance_criteria: ["Export completes within 3 minutes", "All rows are authorized", "Exports are logged"],
  };
}

function impact(): ChangeImpactAssessment {
  return {
    affected_acceptance_criteria: ["Export completes within 5 minutes"],
    affected_epics: ["Epic A"],
    affected_stories: [],
    affected_iterations: [],
    affected_versions: [],
    affected_duration: "2 days",
  };
}

async function expectCollabError(promise: Promise<unknown>, status: number, code: string) {
  try {
    await promise;
  } catch (error) {
    expect(isCollabError(error)).toBe(true);
    const apiError = error as CollabApiError;
    expect(apiError.status).toBe(status);
    expect(apiError.code).toBe(code);
    return apiError;
  }
  throw new Error(`Expected CollabApiError ${status} ${code}`);
}

async function advanceToPendingConfirm(
  client: CollabClient,
  change: { id: string; rev: number },
): Promise<{ id: string; rev: number }> {
  const assessing = await client.updateChange(change.id, { state: "assessing" }, { ifMatch: change.rev });
  const pending = await client.updateChange(change.id, { state: "pending_confirm" }, { ifMatch: assessing.data.rev });
  return { id: pending.data.id, rev: pending.data.rev };
}

describe("collab schemas", () => {
  it("parses a minimal requirement with canonical current_baseline and template fields", () => {
    const requirement = RequirementSchema.parse({
      id: "r-1",
      title: "Export",
      extra: "ignored",
      current_baseline: null,
      template_id: "t-1",
      template_version: 2,
      template_rev: 3,
    });
    expect(requirement.id).toBe("r-1");
    expect(requirement.title).toBe("Export");
    expect(requirement.state).toBe("");
    expect(requirement.rev).toBe(1);
    expect(requirement.current_baseline).toBeNull();
    expect(requirement.template_id).toBe("t-1");
    expect(requirement.template_version).toBe(2);
    expect("allowed_transitions" in requirement).toBe(false);
    expect("reopen_transitions" in requirement).toBe(false);
  });

  it("normalizes baseline state aliases and canonical snapshot fields", () => {
    const baseline = BaselineSchema.parse({
      id: "b-1",
      state: "active",
      snapshot: {
        title: "Export",
        goal: "Goal fallback",
        target: "baseline_confirmed",
        acceptance_criteria: "line 1\nline 2",
        roles: [{ role: "owner", users: ["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1"] }],
      },
      acceptance_refs: [{ kind: "user_final", criteria: "Accept export", assignee: "owner" }],
    });
    expect(baseline.state).toBe("confirmed");
    expect(baseline.no).toBe(0);
    expect(baseline.snapshot.goal).toBe("Goal fallback");
    expect(baseline.snapshot.acceptance_criteria).toEqual(["line 1", "line 2"]);
    expect(baseline.acceptance_refs).toEqual([
      { kind: "user_final", criteria: "Accept export", assignee: "owner" },
    ]);
    expect(BaselineSchema.parse({ id: "b-2", state: "weird", snapshot: {} }).state).toBe("draft");
  });

  it("normalizes canonical change delta and impact fields", () => {
    const change = ChangeRequestSchema.parse({
      id: "c-1",
      from_id: "b-1",
      reason: "Clarify",
      delta: { goal: "New goal", acceptance_criteria: ["criterion"], acceptance_refs: [] },
      impact: {
        affected_acceptance_criteria: ["criterion"],
        affected_epics: [],
        affected_stories: [],
        affected_iterations: [],
        affected_versions: ["v1"],
        affected_duration: "3 days",
      },
      state: "pending_confirm",
    });
    expect(change.from_id).toBe("b-1");
    expect(change.delta.goal).toBe("New goal");
    expect(change.delta.acceptance_criteria).toEqual(["criterion"]);
    expect(change.impact.affected_versions).toEqual(["v1"]);
    expect(change.impact.affected_duration).toBe("3 days");
    expect(change.state).toBe("pending_confirm");
  });

  it("parses review records with authoritative enum and reviewer type", () => {
    expect(ReviewRecordSchema.parse({ id: "r-1", result: "passed", reviewer_type: "user" }).result).toBe("passed");
    expect(ReviewRecordSchema.parse({ id: "r-2", result: "returned", reviewer_type: "user" }).result).toBe("returned");
    expect(ReviewRecordSchema.parse({ id: "r-3", result: "rejected" }).result).toBe("rejected");
    expect(ReviewRecordSchema.parse({ id: "r-legacy", result: "confirmed" }).result).toBe("confirmed");
  });

  it("parses template states and edges", () => {
    const template = TemplateSchema.parse({
      id: "t-1",
      type: "requirement",
      version: 1,
      state: "active",
      states: [{ code: "base", baseline_confirmed: true }, { code: "draft", initial: true }],
      edges: [{ from: "draft", to: "base" }],
    });
    expect(template.states[0]).toMatchObject({ code: "base", baseline_confirmed: true });
    expect(template.edges[0]).toMatchObject({ from: "draft", to: "base" });
  });

  it("parses events without crashing on missing refs/payload/actor", () => {
    const event = CollabEventSchema.parse({ type: "demand.baseline.confirmed", occurred_at: "2026-12-27T10:00:00Z" });
    expect(event.type).toBe("demand.baseline.confirmed");
    expect(event.refs).toEqual({});
    expect(event.payload).toEqual({});
    expect(event.actor?.type).toBe("system");
  });
});

describe("baseline comparison and canonical delta", () => {
  it("compares two snapshots field-by-field and counts changes", () => {
    const before = snapshot();
    const after = snapshot({
      goal: "Provide audited export with retention",
      acceptance_criteria: ["Export completes within 3 minutes", "All rows are authorized"],
    });
    const comparison = compareBaselines(before, after);
    expect(comparison.changedCount).toBe(2);
    const changed = comparison.rows.filter((row) => row.changed).map((row) => row.field);
    expect(changed).toEqual(["goal", "acceptance_criteria"]);
    expect(comparison.rows.find((row) => row.field === "goal")?.labelKey).toBe("fields.goal");
  });

  it("treats whitespace-only differences as unchanged", () => {
    const before = snapshot();
    const after = snapshot({ acceptance_criteria: ["  Export completes within 5 minutes  ", "All rows are authorized"] });
    expect(compareBaselines(before, after).changedCount).toBe(0);
  });

  it("builds a partial canonical delta from changed fields only and applies it back", () => {
    const source = snapshot();
    const proposed = snapshot({
      goal: "New goal",
      acceptance_criteria: ["Export completes within 3 minutes", "All rows are authorized"],
    });
    const result = buildChangeDelta(source, proposed);
    expect(Object.keys(result).sort()).toEqual(["acceptance_criteria", "goal"]);
    expect(result.goal).toBe("New goal");
    expect(result.acceptance_criteria).toEqual([
      "Export completes within 3 minutes",
      "All rows are authorized",
    ]);
    expect(diffCountLabel(result)).toBe(2);
    expect(buildDeltaFields(source, proposed).map((row) => row.field)).toEqual(["goal", "acceptance_criteria"]);
    const rebuilt = applyDeltaToSnapshot(source, result);
    expect(rebuilt.goal).toBe("New goal");
    expect(rebuilt.acceptance_criteria).toEqual(["Export completes within 3 minutes", "All rows are authorized"]);
    expect(rebuilt.constraints).toEqual(source.constraints);
  });

  it("round-trips roles, unicode and delimiters inside canonical delta values", () => {
    const source = snapshot();
    const proposed = snapshot({
      acceptance_criteria: ["Supports commas, colons: and quotes \"here\"", "Supports multi-line\ntext and 中文"],
      constraints: ["Line with \\ slashes and / paths"],
      roles: [{ role: "owner: lead", users: ["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1"] }],
    });
    const result = buildChangeDelta(source, proposed);
    expect(Object.keys(result).sort()).toEqual(["acceptance_criteria", "constraints", "roles"]);
    const rebuilt = applyDeltaToSnapshot(source, result);
    expect(rebuilt.acceptance_criteria).toEqual(proposed.acceptance_criteria);
    expect(rebuilt.constraints).toEqual(proposed.constraints);
    expect(rebuilt.roles).toEqual(proposed.roles);
    expect(snapshotValue(snapshot(), "roles")).toBe("owner: aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1");
    expect(describeDelta(source, { goal: "Changed" })[0]).toMatchObject({
      field: "goal",
      before: source.goal,
      after: "Changed",
      changed: true,
    });
  });
});

describe("baseline gate", () => {
  const base = {
    requirement_id: "r-1",
    target: "baseline_confirmed",
    title: "Add audit export",
    snapshot: snapshot(),
    state: "draft" as const,
    acceptance_refs: [],
    rev: 1,
    created_at: "2026-12-27T10:00:00Z",
    updated_at: "2026-12-27T10:00:00Z",
  };

  it("blocks when there is no baseline or only a draft", () => {
    expect(deriveBaselineGate([])).toMatchObject({ blocked: true, current: null });
    const draftOnly = deriveBaselineGate([{ ...base, id: "b-1", no: 0, state: "draft" }]);
    expect(draftOnly.blocked).toBe(true);
    expect(draftOnly.latestDraft?.id).toBe("b-1");
  });

  it("opens on a confirmed baseline and ignores superseded versions", () => {
    const gate = deriveBaselineGate([
      { ...base, id: "b-1", no: 1, state: "confirmed" },
      { ...base, id: "b-2", no: 2, state: "superseded" },
      { ...base, id: "b-3", no: 3, state: "confirmed" },
      { ...base, id: "b-4", no: 0, state: "draft" },
    ]);
    expect(gate.blocked).toBe(false);
    expect(gate.current?.id).toBe("b-3");
    expect(gate.confirmed.map((item) => item.no)).toEqual([3, 1]);
    expect(gate.latestDraft?.id).toBe("b-4");
  });
});

describe("requirement transitions derived from template", () => {
  it("filters baseline-confirmed and handover edges from template transitions", () => {
    const template: CollabTemplate = {
      id: "t-1",
      type: "requirement",
      version: 1,
      state: "active",
      rev: 1,
      states: [
        { code: "draft" },
        { code: "closed" },
        { code: "baseline_confirmed", baseline_confirmed: true },
      ],
      edges: [
        { from: "draft", to: "closed" },
        { from: "draft", to: "baseline_confirmed" },
        { from: "draft", to: "handover", handover_required: true },
      ],
    };
    expect(requirementAllowedTransitions({ state: "draft" }, template)).toEqual(["closed"]);
    expect(
      requirementAllowedTransitions({ state: "draft", current_baseline: "b-1" }, template),
    ).toEqual(["closed", "baseline_confirmed"]);
  });

  it("derives reopen targets from closed states without a reopen_transitions field", () => {
    for (const state of ["closed", "rejected", "cancelled", "canceled", "archived"]) {
      expect(isRequirementClosedState(state)).toBe(true);
      expect(requirementReopenTargets({ state }, ["reviewing", "closed"])).toEqual(
        state === "closed" ? ["reviewing"] : ["reviewing", "closed"],
      );
      expect(isRequirementReopenTarget({ state }, ["reviewing"], "reviewing")).toBe(true);
    }
    expect(requirementReopenTargets({ state: "reviewing" }, ["reviewing"])).toEqual([]);
  });
});

describe("collab errors and query keys", () => {
  it("maps contract error codes to UI error kinds", () => {
    const make = (code: string) =>
      new CollabApiError({ code, message: code, status: 400, retryable: false });
    expect(errorKind(make("DENIED"))).toBe("denied");
    expect(errorKind(make("ROLE_FORBIDDEN"))).toBe("denied");
    expect(errorKind(make("NOT_FOUND"))).toBe("not_found");
    expect(errorKind(make("SCOPE_MISMATCH"))).toBe("not_found");
    expect(errorKind(make("REV_CONFLICT"))).toBe("rev_conflict");
    expect(errorKind(make("KEY_REUSED"))).toBe("key_reused");
    expect(errorKind(make("BASELINE_REQUIRED"))).toBe("baseline_required");
    expect(errorKind(make("HUMAN_REQUIRED"))).toBe("human_required");
    expect(errorKind(make("INVALID_EDGE"))).toBe("invalid_edge");
    expect(errorKind(make("SYNC_UNAVAILABLE"))).toBe("sync_unavailable");
    expect(errorKind(make("HANDOVER_LOCKED"))).toBe("handover_locked");
    expect(errorKind(new Error("boom"))).toBe("unknown");
  });

  it("denies actions when allowed_actions is absent or lacks the action", () => {
    expect(canAct(undefined, "confirm")).toBe(false);
    expect(canAct([], "confirm")).toBe(false);
    expect(canAct(["view"], "confirm")).toBe(false);
    expect(canAct(["view", "confirm"], "confirm")).toBe(true);
    expect(isActionDenied(undefined, "confirm")).toBe(true);
    expect(isActionDenied(["view"], "confirm")).toBe(true);
    expect(isActionDenied(["view", "confirm"], "confirm")).toBe(false);
  });

  it("scopes query keys by workspace, scope and permission version", () => {
    const ctx = { workspaceId: "ws-1", scope, permissionVersion: "v1" };
    const key = collabKeys.baselines(ctx, "r-1");
    expect(key).toEqual([
      "collab",
      "ws-1",
      "project:aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa:bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb:cccccccc-cccc-4ccc-8ccc-cccccccccccc",
      "v1",
      "baselines",
      "r-1",
    ]);
    expect(collabKeys.baselines({ ...ctx, permissionVersion: "v2" }, "r-1")).not.toEqual(key);
    expect(collabKeys.template(ctx, "t-1")).toContain("template");
  });
});

describe("contract simulator: reviews", () => {
  it("submits a review with If-Match and emits demand.review.submitted", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement({ title: "Audit export" });
    const created = await client.createReview(
      requirement.id,
      { result: "returned", opinion: "Clarify acceptance criteria" },
      { ifMatch: requirement.rev },
    );
    expect(created.data.result).toBe("returned");
    expect(created.data.allowed_actions).toEqual(["view"]);
    const fetched = await client.getReview(created.data.id);
    expect(fetched.data.opinion).toBe("Clarify acceptance criteria");
    const listed = await client.listReviews(requirement.id);
    expect(listed.items).toHaveLength(1);
    expect(simulator.events.map((event) => event.type)).toEqual(["demand.review.submitted"]);
    expect(simulator.syncEvents()).toHaveLength(0);
  });

  it("rejects stale rev, unknown result and unknown fields", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    await expectCollabError(
      client.createReview(requirement.id, { result: "passed", opinion: "ok" }, { ifMatch: requirement.rev + 1 }),
      409,
      "REV_CONFLICT",
    );
    for (const invalid of ["meh", "changes_requested", "confirmed", "passed_legacy"]) {
      await expectCollabError(
        client.createReview(requirement.id, { result: invalid as never, opinion: "ok" }, { ifMatch: requirement.rev }),
        400,
        "INVALID_FIELD",
      );
    }
    await expectCollabError(
      client.createReview(requirement.id, { result: "passed", opinion: "" }, { ifMatch: requirement.rev }),
      400,
      "INVALID_FIELD",
    );
    await expectCollabError(
      client.createReview(requirement.id, { result: "passed", opinion: "ok", extra: true } as never, {
        ifMatch: requirement.rev,
      }),
      400,
      "INVALID_FIELD",
    );
  });

  it("accepts all three authoritative review results", async () => {
    const { client, simulator } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    for (const result of ["passed", "returned", "rejected"] as const) {
      const created = await client.createReview(
        requirement.id,
        { result, opinion: `result ${result}` },
        { ifMatch: (await client.getRequirement(requirement.id)).data.rev },
      );
      expect(created.data.result).toBe(result);
      expect(created.data.reviewer_type).toBe("user");
    }
  });
});

describe("contract simulator: baselines", () => {
  it("creates a draft baseline without events or gate opening", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const created = await client.createBaseline({
      scope,
      requirement_id: requirement.id,
      snapshot: snapshot(),
      target: "baseline_confirmed",
    });
    expect(created.data.no).toBe(0);
    expect(created.data.state).toBe("draft");
    expect(created.data.allowed_actions).toContain("confirm");
    expect(created.data.acceptance_refs).toEqual([]);
    expect(simulator.events).toHaveLength(0);
    expect(simulator.syncEvents()).toHaveLength(0);
    const after = await client.getRequirement(requirement.id);
    expect(after.data.current_baseline).toBeNull();
    const gate = deriveBaselineGate((await client.listBaselines({ requirementId: requirement.id, scope })).items);
    expect(gate.blocked).toBe(true);
  });

  it("confirms a baseline as human after a passed review, issues number/event, and opens the gate", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const draft = (
      await client.createBaseline({
        scope,
        requirement_id: requirement.id,
        snapshot: snapshot(),
        target: "baseline_confirmed",
      })
    ).data;
    await expectCollabError(
      client.confirmBaseline(draft.id, proof, { ifMatch: draft.rev }),
      422,
      "EVIDENCE_REQUIRED",
    );
    simulator.seedReview({ requirementId: requirement.id, result: "passed", opinion: "Reviewed" });
    const confirmed = await client.confirmBaseline(draft.id, proof, { ifMatch: draft.rev });
    expect(confirmed.data.no).toBe(1);
    expect(confirmed.data.target).toBe("baseline_confirmed");
    expect(confirmed.data.requirement_id).toBe(requirement.id);
    expect(confirmed.data.event_id).toBeTruthy();
    expect(confirmed.data.confirmed_at).toBeTruthy();
    expect(confirmed.data.allowed_actions).toEqual(["view", "history"]);

    const baseline = (await client.getBaseline(draft.id)).data;
    expect(baseline.state).toBe("confirmed");
    expect(baseline.no).toBe(1);
    expect(simulator.events.map((event) => event.type)).toEqual(["demand.baseline.confirmed"]);
    expect(simulator.syncEvents()).toHaveLength(1);
    const after = (await client.getRequirement(requirement.id)).data;
    expect(after.current_baseline).toBe(draft.id);
    const gate = deriveBaselineGate((await client.listBaselines({ requirementId: requirement.id, scope })).items);
    expect(gate.blocked).toBe(false);
    expect(gate.current?.id).toBe(draft.id);
  });

  it("keeps a confirmed baseline immutable and rejects stale rev with REV_CONFLICT", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "baseline_confirmed" })
    ).data;
    simulator.seedReview({ requirementId: requirement.id });
    await client.confirmBaseline(draft.id, proof, { ifMatch: draft.rev });
    await expectCollabError(client.confirmBaseline(draft.id, proof, { ifMatch: 1 }), 409, "REV_CONFLICT");
    const confirmed = (await client.getBaseline(draft.id)).data;
    await expectCollabError(client.confirmBaseline(draft.id, proof, { ifMatch: confirmed.rev }), 422, "INVALID_EDGE");
    expect(simulator.syncEvents()).toHaveLength(1);
  });

  it("requires human confirmation and requires the human-only permission", async () => {
    const { simulator, client } = createSimulatedCollabClient({
      actor: { type: "agent", id: "agent-1", name: "Bot" },
    });
    const requirement = simulator.seedRequirement();
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "baseline_confirmed" })
    ).data;
    expect(draft.allowed_actions).not.toContain("confirm");
    await expectCollabError(client.confirmBaseline(draft.id, proof, { ifMatch: draft.rev }), 403, "HUMAN_REQUIRED");
    const event = simulator.audit.find((entry) => entry.action === "baseline.confirm");
    expect(event?.result).toBe("denied");
  });

  it("validates snapshot shape, target, proof and unknown fields", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const wrongType = { ...snapshot(), goal: 1 };
    const error = await expectCollabError(
      client.createBaseline({ scope, requirement_id: requirement.id, snapshot: wrongType as never, target: "baseline_confirmed" }),
      400,
      "INVALID_FIELD",
    );
    expect(error.field).toBe("snapshot.goal");
    const transport = simulator.asTransport();
    const strict = await transport({
      method: "POST",
      path: "/baselines",
      headers: { "Idempotency-Key": "strict-key" },
      body: {
        scope,
        requirement_id: requirement.id,
        snapshot: snapshot(),
        target: "baseline_confirmed",
        extra: 1,
      },
    });
    expect(strict.status).toBe(400);
    expect((strict.body as { code: string; field?: string }).code).toBe("INVALID_FIELD");
    expect((strict.body as { field?: string }).field).toBe("extra");
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "baseline_confirmed" })
    ).data;
    await expectCollabError(
      client.confirmBaseline(draft.id, { type: "file", ref: "" }, { ifMatch: draft.rev }),
      400,
      "INVALID_FIELD",
    );
  });

  it("enforces visibility (404) versus action permission (403)", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "baseline_confirmed" })
    ).data;
    simulator.actor = { type: "user", id: "u-limited", permissions: ["requirement.read", "baseline.read"] };
    const readable = await client.listBaselines({ requirementId: requirement.id, scope });
    expect(readable.items).toHaveLength(1);
    expect(readable.items[0]?.allowed_actions).toBeUndefined();
    await expectCollabError(
      client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "baseline_confirmed" }),
      403,
      "DENIED",
    );
    await expectCollabError(client.confirmBaseline(draft.id, proof, { ifMatch: 1 }), 403, "DENIED");

    simulator.actor = { type: "user", id: "u-hidden", permissions: ["requirement.read"] };
    await expectCollabError(client.listBaselines({ requirementId: requirement.id, scope }), 404, "NOT_FOUND");
    await expectCollabError(client.getBaseline(draft.id), 404, "NOT_FOUND");
    await expectCollabError(client.confirmBaseline(draft.id, proof, { ifMatch: 1 }), 404, "NOT_FOUND");
  });

  it("replays identical idempotent writes and rejects reused keys with a different body", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const input = {
      scope,
      requirement_id: requirement.id,
      snapshot: snapshot(),
      target: "baseline_confirmed",
    };
    const first = await client.createBaseline(input, { idempotencyKey: "idem-baseline-1" });
    const replay = await client.createBaseline(input, { idempotencyKey: "idem-baseline-1" });
    expect(replay.data.id).toBe(first.data.id);
    expect(simulator.baselines).toHaveLength(1);
    await expectCollabError(
      client.createBaseline({ ...input, target: "in_development" }, { idempotencyKey: "idem-baseline-1" }),
      409,
      "KEY_REUSED",
    );
  });

  it("checks Idempotency-Key and If-Match preconditions at the transport level", async () => {
    const simulator = new CollabContractSimulator();
    const requirement = simulator.seedRequirement();
    const response = await simulator.handle({
      method: "POST",
      path: "/baselines",
      body: { scope, requirement_id: requirement.id, snapshot: snapshot(), target: "baseline_confirmed" },
    });
    expect(response.status).toBe(400);
    expect((response.body as { code: string }).code).toBe("INVALID_FIELD");
  });

  it("accepts only JSON object bodies and rejects weak or missing If-Match", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "baseline_confirmed" })
    ).data;
    const transport = simulator.asTransport();
    const missing = await transport({
      method: "POST",
      path: `/baselines/${draft.id}/confirm`,
      headers: { "Idempotency-Key": "k-1" },
      body: { proof },
    });
    expect(missing.status).toBe(400);
    const weak = await transport({
      method: "POST",
      path: `/baselines/${draft.id}/confirm`,
      headers: { "Idempotency-Key": "k-2", "If-Match": 'W/"1"' },
      body: { proof },
    });
    expect(weak.status).toBe(400);
    const stale = await transport({
      method: "POST",
      path: `/baselines/${draft.id}/confirm`,
      headers: { "Idempotency-Key": "k-3", "If-Match": "9" },
      body: { proof },
    });
    expect(stale.status).toBe(409);
    expect((stale.body as { code: string }).code).toBe("REV_CONFLICT");
  });

  it("allows draft creation when a baseline exists but never advertises confirm and rejects confirm with 422 INVALID_EDGE", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "baseline_confirmed" })
    ).data;
    simulator.seedReview({ requirementId: requirement.id });
    await client.confirmBaseline(draft.id, proof, { ifMatch: draft.rev });
    const secondDraft = await client.createBaseline({
      scope,
      requirement_id: requirement.id,
      snapshot: snapshot(),
      target: "baseline_confirmed",
    });
    expect(secondDraft.data.state).toBe("draft");
    expect(secondDraft.data.allowed_actions).not.toContain("confirm");
    const confirmError = await expectCollabError(
      client.confirmBaseline(secondDraft.data.id, proof, { ifMatch: secondDraft.data.rev }),
      422,
      "INVALID_EDGE",
    );
    expect(confirmError.field).toBe("requirement_id");
    expect(simulator.baselines).toHaveLength(2);
    expect(simulator.syncEvents()).toHaveLength(1);
  });
});

describe("contract simulator: change requests and new baseline versions", () => {
  async function seeded() {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement({ title: "Audit export" });
    simulator.seedReview({ requirementId: requirement.id, result: "passed", opinion: "Reviewed" });
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "baseline_confirmed" })
    ).data;
    const first = await client.confirmBaseline(draft.id, proof, { ifMatch: draft.rev });
    return { simulator, client, requirement, baseline: (await client.getBaseline(draft.id)).data, first };
  }

  it("creates a draft change without touching the baseline or emitting events", async () => {
    const { simulator, client, requirement, baseline } = await seeded();
    const beforeEvents = simulator.events.length;
    const created = await client.createChange({
      scope,
      from_id: baseline.id,
      reason: "Tighten acceptance",
      delta: delta(),
      impact: impact(),
    });
    expect(created.data.state).toBe("draft");
    expect(created.data.from_id).toBe(baseline.id);
    expect(created.data.to_id).toBeNull();
    expect(created.data.allowed_actions).toEqual(["view", "update", "archive"]);
    expect(simulator.events).toHaveLength(beforeEvents);
    expect(simulator.syncEvents()).toHaveLength(1);
    expect(simulator.baselines).toHaveLength(1);
    expect(simulator.currentBaseline(requirement.id)?.id).toBe(baseline.id);
    expect((await client.getBaseline(baseline.id)).data.snapshot.acceptance_criteria).toEqual(
      snapshot().acceptance_criteria,
    );
  });

  it("advances draft -> assessing -> pending_confirm and approves into a new confirmed baseline version", async () => {
    const { simulator, client, requirement, baseline } = await seeded();
    const change = (
      await client.createChange({
        scope,
        from_id: baseline.id,
        reason: "Tighten acceptance",
        delta: delta(),
        impact: impact(),
      })
    ).data;
    await expectCollabError(
      client.decideChange(change.id, "approve", proof, { ifMatch: change.rev }),
      422,
      "INVALID_EDGE",
    );
    const pending = await advanceToPendingConfirm(client, change);
    expect((await client.getChange(change.id)).data.state).toBe("pending_confirm");
    const decided = await client.decideChange(pending.id, "approve", proof, { ifMatch: pending.rev });
    expect(decided.data.state).toBe("confirmed");
    expect(decided.data.no).toBe(2);
    expect(decided.data.baseline_id).toBeTruthy();
    expect(decided.data.event_id).toBeTruthy();

    const baselines = (await client.listBaselines({ requirementId: requirement.id, scope })).items;
    expect(baselines).toHaveLength(2);
    const old = baselines.find((item) => item.id === baseline.id)!;
    const created = baselines.find((item) => item.id === decided.data.baseline_id)!;
    expect(old.state).toBe("superseded");
    expect(created.state).toBe("confirmed");
    expect(created.no).toBe(2);
    expect(created.source_change_id).toBe(change.id);
    expect(created.source_baseline_id).toBe(baseline.id);
    expect(created.snapshot.acceptance_criteria).toEqual([
      "Export completes within 3 minutes",
      "All rows are authorized",
      "Exports are logged",
    ]);
    expect(created.snapshot.goal).toBe(baseline.snapshot.goal);

    const updatedRequirement = (await client.getRequirement(requirement.id)).data;
    expect(updatedRequirement.current_baseline).toBe(created.id);

    const updatedChange = (await client.getChange(change.id)).data;
    expect(updatedChange.state).toBe("confirmed");
    expect(updatedChange.to_id).toBe(created.id);
    expect(updatedChange.decision_proof?.ref).toBe(proof.ref);

    expect(simulator.syncEvents()).toHaveLength(2);
    expect(simulator.events.map((event) => event.type)).toEqual([
      "demand.baseline.confirmed",
      "demand.baseline.confirmed",
      "demand.change.confirmed",
    ]);
    const syncEvent = simulator.syncEvents().at(-1)!;
    expect(syncEvent.payload).toMatchObject({
      baseline_id: created.id,
      requirement_id: requirement.id,
      no: 2,
      target: "baseline_confirmed",
    });

    const comparison = compareBaselines(old, created);
    expect(comparison.changedCount).toBe(1);
    expect(comparison.rows.find((row) => row.changed)?.field).toBe("acceptance_criteria");
  });

  it("rejects a change without altering the baseline pointer or emitting events", async () => {
    const { simulator, client, requirement, baseline } = await seeded();
    const change = (
      await client.createChange({
        scope,
        from_id: baseline.id,
        reason: "Tighten acceptance",
        delta: delta(),
        impact: impact(),
      })
    ).data;
    const pending = await advanceToPendingConfirm(client, change);
    const eventsBefore = simulator.events.length;
    const syncBefore = simulator.syncEvents().length;
    const decided = await client.decideChange(pending.id, "reject", proof, { ifMatch: pending.rev });
    expect(decided.data.state).toBe("rejected");
    expect(decided.data.baseline_id).toBeUndefined();
    expect(decided.data.event_id).toBeUndefined();
    const updated = (await client.getChange(change.id)).data;
    expect(updated.state).toBe("rejected");
    expect(updated.to_id).toBeNull();
    expect(simulator.baselines).toHaveLength(1);
    expect(simulator.currentBaseline(requirement.id)?.id).toBe(baseline.id);
    expect((await client.getRequirement(requirement.id)).data.current_baseline).toBe(baseline.id);
    expect(simulator.syncEvents()).toHaveLength(syncBefore);
    expect(simulator.events).toHaveLength(eventsBefore);
  });

  it("lets the author edit and archive unconfirmed changes with If-Match", async () => {
    const { simulator, client, baseline } = await seeded();
    const change = (
      await client.createChange({
        scope,
        from_id: baseline.id,
        reason: "Initial reason",
        delta: delta(),
        impact: impact(),
      })
    ).data;
    await expectCollabError(
      client.updateChange(change.id, { reason: "Edited" }, { ifMatch: change.rev + 1 }),
      409,
      "REV_CONFLICT",
    );
    const updated = await client.updateChange(
      change.id,
      {
        reason: "Edited reason",
        delta: { ...delta(), goal: "Edited goal" },
        impact: { ...impact(), affected_duration: "5 days" },
      },
      { ifMatch: change.rev },
    );
    expect(updated.data.rev).toBe(change.rev + 1);
    expect(updated.data.reason).toBe("Edited reason");
    expect(updated.data.impact.affected_duration).toBe("5 days");
    const archived = await client.archiveChange(change.id, { ifMatch: updated.data.rev });
    expect(archived.data?.archived).toBe(true);
    expect(archived.data?.state).toBe("draft");
    expect(simulator.baselines).toHaveLength(1);
  });

  it("refuses edits, archive and decisions on finalized changes", async () => {
    const { client, baseline } = await seeded();
    const change = (
      await client.createChange({
        scope,
        from_id: baseline.id,
        reason: "Tighten acceptance",
        delta: delta(),
        impact: impact(),
      })
    ).data;
    const pending = await advanceToPendingConfirm(client, change);
    await client.decideChange(pending.id, "approve", proof, { ifMatch: pending.rev });
    const confirmed = (await client.getChange(change.id)).data;
    await expectCollabError(
      client.updateChange(change.id, { reason: "late" }, { ifMatch: confirmed.rev }),
      422,
      "INVALID_EDGE",
    );
    await expectCollabError(client.archiveChange(change.id, { ifMatch: confirmed.rev }), 422, "INVALID_EDGE");
    await expectCollabError(
      client.decideChange(change.id, "reject", proof, { ifMatch: confirmed.rev }),
      422,
      "INVALID_EDGE",
    );
  });

  it("requires a current confirmed source baseline and human decision permission", async () => {
    const { simulator, client, baseline } = await seeded();
    const draft = simulator.seedBaseline({
      requirementId: baseline.requirement_id,
      state: "draft",
      snapshot: { goal: "Draft goal" },
    });
    await expectCollabError(
      client.createChange({ scope, from_id: draft.id, reason: "x", delta: delta(), impact: impact() }),
      422,
      "INVALID_EDGE",
    );

    const fresh = createSimulatedCollabClient();
    const requirement = fresh.simulator.seedRequirement();
    const onlyDraft = (
      await fresh.client.createBaseline({
        scope,
        requirement_id: requirement.id,
        snapshot: snapshot(),
        target: "baseline_confirmed",
      })
    ).data;
    await expectCollabError(
      fresh.client.createChange({ scope, from_id: onlyDraft.id, reason: "x", delta: delta(), impact: impact() }),
      422,
      "INVALID_EDGE",
    );

    const change = (
      await client.createChange({
        scope,
        from_id: baseline.id,
        reason: "Tighten acceptance",
        delta: delta(),
        impact: impact(),
      })
    ).data;
    const pending = await advanceToPendingConfirm(client, change);
    simulator.actor = { type: "agent", id: "agent-2" };
    expect((await client.getChange(change.id)).data.allowed_actions).not.toContain("decide");
    await expectCollabError(
      client.decideChange(change.id, "approve", proof, { ifMatch: pending.rev }),
      403,
      "HUMAN_REQUIRED",
    );
  });

  it("requires proof and valid decision values", async () => {
    const { client, baseline } = await seeded();
    const change = (
      await client.createChange({
        scope,
        from_id: baseline.id,
        reason: "Tighten acceptance",
        delta: delta(),
        impact: impact(),
      })
    ).data;
    const pending = await advanceToPendingConfirm(client, change);
    await expectCollabError(
      client.decideChange(pending.id, "approve", { type: "file", ref: "" }, { ifMatch: pending.rev }),
      400,
      "INVALID_FIELD",
    );
    await expectCollabError(
      client.decideChange(pending.id, "maybe" as never, proof, { ifMatch: pending.rev }),
      400,
      "INVALID_FIELD",
    );
    expect((await client.getChange(change.id)).data.state).toBe("pending_confirm");
  });

  it("validates canonical delta and impact shape strictly", async () => {
    const { client, baseline } = await seeded();
    const baseInput = {
      scope,
      from_id: baseline.id,
      reason: "Strict delta",
      impact: impact(),
    };
    const unknownDeltaKey = await expectCollabError(
      client.createChange({
        ...baseInput,
        delta: { summary: "legacy", fields: [] } as never,
      }),
      400,
      "INVALID_FIELD",
    );
    expect(unknownDeltaKey.field).toBe("delta.summary");

    const badImpact = await expectCollabError(
      client.createChange({
        ...baseInput,
        delta: { goal: "New goal" },
        impact: { ...impact(), affected_duration: "" } as never,
      }),
      400,
      "INVALID_FIELD",
    );
    expect(badImpact.field).toBe("impact.affected_duration");

    const legacyImpactKey = await expectCollabError(
      client.createChange({
        ...baseInput,
        delta: { goal: "New goal" },
        impact: { ...impact(), affected_criteria: [] } as never,
      }),
      400,
      "INVALID_FIELD",
    );
    expect(legacyImpactKey.field).toBe("impact.affected_criteria");

    const created = await client.createChange({
      ...baseInput,
      delta: { acceptance_criteria: ["one", "two"] },
      impact: { ...impact(), affected_duration: "No impact" },
    });
    expect(created.data.delta).toEqual({ acceptance_criteria: ["one", "two"] });
    expect(created.data.impact.affected_acceptance_criteria).toEqual(["Export completes within 5 minutes"]);
  });

  it("keeps in-flight old change references after approval supersedes the source baseline", async () => {
    const { simulator, client, requirement, baseline } = await seeded();
    const first = (
      await client.createChange({
        scope,
        from_id: baseline.id,
        reason: "First approved change",
        delta: delta(),
        impact: impact(),
      })
    ).data;
    const second = (
      await client.createChange({
        scope,
        from_id: baseline.id,
        reason: "In-flight change",
        delta: { goal: "Second goal" },
        impact: impact(),
      })
    ).data;
    const firstPending = await advanceToPendingConfirm(client, first);
    const secondPending = await advanceToPendingConfirm(client, second);
    const decided = await client.decideChange(firstPending.id, "approve", proof, { ifMatch: firstPending.rev });
    expect(decided.data.no).toBe(2);
    const inFlight = (await client.getChange(second.id)).data;
    expect(inFlight.from_id).toBe(baseline.id);
    expect(inFlight.state).toBe("pending_confirm");
    await expectCollabError(
      client.decideChange(second.id, "approve", proof, { ifMatch: secondPending.rev }),
      409,
      "REV_CONFLICT",
    );
    expect(simulator.currentBaseline(requirement.id)?.id).toBe(decided.data.baseline_id);
    expect((await client.getBaseline(baseline.id)).data.state).toBe("superseded");
  });

  it("lists changes by requirement and events by requirement", async () => {
    const { simulator, client, requirement, baseline } = await seeded();
    const other = simulator.seedRequirement({ title: "Other" });
    simulator.seedReview({ requirementId: other.id, result: "passed", opinion: "Reviewed" });
    const otherDraft = (
      await client.createBaseline({ scope, requirement_id: other.id, snapshot: snapshot({ title: "Other" }), target: "baseline_confirmed" })
    ).data;
    await client.confirmBaseline(otherDraft.id, proof, { ifMatch: otherDraft.rev });
    await client.createChange({ scope, from_id: baseline.id, reason: "One", delta: delta(), impact: impact() });
    const changes = await client.listChanges({ requirementId: requirement.id, scope });
    expect(changes.items).toHaveLength(1);
    expect((await client.listChanges({ requirementId: other.id, scope })).items).toHaveLength(0);
    const events = await client.listEvents({ requirementId: requirement.id, scope });
    expect(events.items).toHaveLength(1);
    expect(events.items[0]?.refs?.requirement_id).toBe(requirement.id);
    const entityEvents = await client.listEvents({ entity: `requirement:${requirement.id}`, scope });
    expect(entityEvents.items).toHaveLength(1);
    const otherEvents = await client.listEvents({ requirementId: other.id, scope });
    expect(otherEvents.items).toHaveLength(1);
    expect(otherEvents.items[0]?.refs?.requirement_id).toBe(other.id);
  });

  it("sends requirement event queries as entity=requirement:<uuid>", async () => {
    const paths: string[] = [];
    const client = new CollabClient(async (request) => {
      paths.push(request.path);
      return { status: 200, body: { items: [], next_cursor: null, trace_id: "trace-1" } };
    });
    await client.listEvents({ requirementId: "r-1", scope });
    await client.listEvents({ entity: "requirement:r-2", scope });
    expect(paths[0]).toContain("entity=requirement%3Ar-1");
    expect(paths[0]).not.toContain("requirement_id");
    expect(paths[1]).toContain("entity=requirement%3Ar-2");
  });
});

describe("contract simulator: transitions, templates and envelopes", () => {
  it("records transitions through template edges and writes reopen audit metadata for closed states", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement({ state: "reviewing" });
    const closed = await client.transitionRequirement(
      requirement.id,
      { to: "closed", comment: "Wait for legal" },
      { ifMatch: requirement.rev },
    );
    expect(closed.data.state).toBe("closed");
    simulator.actor = {
      type: "user",
      id: "u-editor",
      permissions: ["requirement.read", "requirement.transition", "template.read"],
    };
    const detail = await client.getRequirement(requirement.id);
    expect(detail.allowed_actions).toEqual(["view", "transition"]);
    expect(detail.data.allowed_actions).toEqual(["view", "transition"]);
    expect("allowed_transitions" in detail.data).toBe(false);
    const template = await client.getTemplate(detail.data.template_id ?? "");
    expect(requirementAllowedTransitions(detail.data, template.data)).toEqual(["reviewing", "suspended"]);
    expect(requirementReopenTargets(detail.data, ["reviewing", "suspended"])).toEqual(["reviewing", "suspended"]);
    const reopened = await client.transitionRequirement(
      requirement.id,
      { to: "reviewing", comment: "Legal approved" },
      { ifMatch: closed.data.rev },
    );
    expect(reopened.data.state).toBe("reviewing");
    const reopenEvent = simulator.events.at(-1)!;
    expect(reopenEvent.type).toBe("demand.requirement.transitioned");
    expect(reopenEvent.payload).toMatchObject({
      from_state: "closed",
      to_state: "reviewing",
      reopen: true,
      reason: "Legal approved",
    });
  });

  it("derives reopen UI targets for every closed state from template transitions", async () => {
    const cases: Array<[string, string[]]> = [
      ["closed", ["reviewing", "suspended"]],
      ["rejected", ["clarifying", "reviewing"]],
      ["cancelled", ["clarifying", "reviewing"]],
    ];
    for (const [state, expected] of cases) {
      const { simulator, client } = createSimulatedCollabClient();
      simulator.actor = {
        type: "user",
        id: "u-editor",
        permissions: ["requirement.read", "requirement.transition", "template.read"],
      };
      const requirement = simulator.seedRequirement({ state });
      const detail = await client.getRequirement(requirement.id);
      const template = await client.getTemplate(detail.data.template_id ?? "");
      const allowed = requirementAllowedTransitions(detail.data, template.data);
      expect(allowed).toEqual(expected);
      expect(requirementReopenTargets(detail.data, allowed)).toEqual(expected);
      const moved = await client.transitionRequirement(
        requirement.id,
        { to: expected[0]!, comment: `Reopen from ${state}` },
        { ifMatch: requirement.rev },
      );
      expect(moved.data.state).toBe(expected[0]!);
      expect(simulator.events.at(-1)?.payload).toMatchObject({
        from_state: state,
        to_state: expected[0],
        reopen: true,
        reason: `Reopen from ${state}`,
      });
    }
  });

  it("overrides resource-inline allowed_actions with the response envelope", async () => {
    const rawClient = new CollabClient(async () => ({
      status: 200,
      body: {
        data: { id: "b-1", state: "draft", rev: 1, allowed_actions: ["view", "confirm"], snapshot: {} },
        allowed_actions: [],
        trace_id: "trace-a3",
      },
    }));
    const denied = await rawClient.getBaseline("b-1");
    expect(denied.allowed_actions).toEqual([]);
    expect(denied.data.allowed_actions).toEqual([]);
    expect(canAct(denied.data.allowed_actions, "confirm")).toBe(false);

    const permittedClient = new CollabClient(async () => ({
      status: 200,
      body: {
        data: { id: "b-1", state: "draft", rev: 1, allowed_actions: ["view"], snapshot: {} },
        allowed_actions: ["view", "confirm"],
        trace_id: "trace-a3",
      },
    }));
    const permitted = await permittedClient.getBaseline("b-1");
    expect(permitted.allowed_actions).toEqual(["view", "confirm"]);
    expect(permitted.data.allowed_actions).toEqual(["view", "confirm"]);
  });

  it("rejects invalid transition edges", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement({ state: "reviewing" });
    await expectCollabError(
      client.transitionRequirement(requirement.id, { to: "done" }, { ifMatch: requirement.rev }),
      422,
      "INVALID_EDGE",
    );
  });

  it("exposes emptyImpact and scope helpers consistently", () => {
    expect(emptyImpact()).toMatchObject({
      affected_acceptance_criteria: [],
      affected_versions: [],
      affected_duration: "",
    });
    expect(scope).toEqual({
      kind: "project",
      tenant_id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      workspace_id: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      project_id: "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
    });
  });
});
