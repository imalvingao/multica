// @vitest-environment node
import { describe, expect, it } from "vitest";
import { CollabApiError, CollabClient, isCollabError } from "./client";
import {
  applyDeltaToSnapshot,
  buildDeltaFields,
  compareBaselines,
  parseHandoverTarget,
  snapshotFormValue,
  snapshotValue,
  diffCountLabel,
} from "./baseline-diff";
import { canAct, errorKind, isActionDenied } from "./errors";
import { collabKeys, deriveBaselineGate } from "./queries";
import {
  BaselineSchema,
  ChangeRequestSchema,
  CollabEventSchema,
  RequirementSchema,
  ReviewRecordSchema,
  emptyImpact,
  makeScope,
} from "./schema";
import { isRequirementReopenTarget, requirementReopenTargets } from "./requirement-state";
import { CollabContractSimulator, createSimulatedCollabClient } from "./simulator";
import type { BaselineSnapshot, ChangeDelta, ChangeImpactAssessment, Proof } from "./types";

const scope = makeScope({
  tenantId: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  workspaceId: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
  projectId: "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
});

const proof: Proof = { type: "file", ref: "file-ref-1", note: "Signed baseline record" };

function snapshot(overrides: Partial<BaselineSnapshot> = {}): BaselineSnapshot {
  return {
    title: "Add audit export",
    objective: "Provide audited export for compliance",
    scope_boundary: "Workspace audit log export only",
    acceptance_criteria: ["Export completes within 5 minutes", "All rows are authorized"],
    priority: "high",
    constraints: ["No external credentials"],
    roles: [{ role: "owner", assignee: "user-1" }],
    dependencies_risks: ["Depends on audit storage retention"],
    expected_at: "2027-01-15T00:00:00Z",
    handover_target: { project_id: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", scope: "workspace" },
    ...overrides,
  };
}

function delta(): ChangeDelta {
  return {
    summary: "Tighten acceptance criteria",
    fields: [
      {
        field: "acceptance_criteria",
        before: JSON.stringify(["Export completes within 5 minutes", "All rows are authorized"]),
        after: JSON.stringify([
          "Export completes within 3 minutes",
          "All rows are authorized",
          "Exports are logged",
        ]),
      },
    ],
  };
}

function impact(): ChangeImpactAssessment {
  return {
    affected_criteria: ["Export completes within 5 minutes"],
    affected_epics: ["Epic A"],
    affected_stories: [],
    affected_iterations: [],
    affected_releases: [],
    schedule_days: 2,
    notes: "No scope impact",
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

describe("collab schemas", () => {
  it("parses a minimal requirement and defaults missing optional fields", () => {
    const requirement = RequirementSchema.parse({ id: "r-1", title: "Export", extra: "ignored" });
    expect(requirement.id).toBe("r-1");
    expect(requirement.title).toBe("Export");
    expect(requirement.state).toBe("");
    expect(requirement.rev).toBe(1);
    expect(requirement.allowed_transitions).toEqual([]);
    expect(requirement.reopen_transitions).toBeUndefined();

    const withReopen = RequirementSchema.parse({
      id: "r-2",
      allowed_transitions: ["reviewing", "closed"],
      reopen_transitions: ["reviewing"],
    });
    expect(withReopen.reopen_transitions).toEqual(["reviewing"]);
    expect(
      requirementReopenTargets({ allowed_transitions: ["closed"], reopen_transitions: ["reviewing", "closed"] }),
    ).toEqual(["closed"]);
  });

  it("normalizes baseline status aliases and snapshot fallbacks", () => {
    const baseline = BaselineSchema.parse({
      id: "b-1",
      status: "active",
      snapshot: { title: "Export", goal: "Goal fallback", acceptance_criteria: "line 1\nline 2" },
    });
    expect(baseline.status).toBe("confirmed");
    expect(baseline.no).toBe(1);
    expect(baseline.snapshot.objective).toBe("Goal fallback");
    expect(baseline.snapshot.acceptance_criteria).toEqual(["line 1", "line 2"]);
    expect(baseline.snapshot.roles).toEqual([]);
    expect(BaselineSchema.parse({ id: "b-2", status: "weird", snapshot: {} }).status).toBe("draft");
  });

  it("normalizes change requests from legacy from_baseline_id and missing impact", () => {
    const change = ChangeRequestSchema.parse({
      id: "c-1",
      from_baseline_id: "b-1",
      reason: "Clarify",
      delta: { summary: "s", fields: [{ field: "objective", after: "new" }] },
      status: "pending",
    });
    expect(change.from_id).toBe("b-1");
    expect(change.delta.fields[0]).toMatchObject({ field: "objective", after: "new" });
    expect(change.impact.affected_criteria).toEqual([]);
    expect(change.impact.schedule_days).toBeNull();
  });

  it("parses events without crashing on missing refs/payload/actor", () => {
    const event = CollabEventSchema.parse({ type: "demand.baseline.confirmed", occurred_at: "2026-12-27T10:00:00Z" });
    expect(event.type).toBe("demand.baseline.confirmed");
    expect(event.refs).toEqual({});
    expect(event.payload).toEqual({});
    expect(event.actor?.type).toBe("system");
  });
});

describe("baseline comparison", () => {
  it("compares two snapshots field-by-field and counts changes", () => {
    const before = snapshot();
    const after = snapshot({
      objective: "Provide audited export with retention",
      acceptance_criteria: ["Export completes within 3 minutes", "All rows are authorized"],
    });
    const comparison = compareBaselines(before, after);
    expect(comparison.changedCount).toBe(2);
    const changed = comparison.rows.filter((row) => row.changed).map((row) => row.field);
    expect(changed).toEqual(["objective", "acceptance_criteria"]);
    expect(comparison.rows.find((row) => row.field === "objective")?.labelKey).toBe("fields.objective");
  });

  it("treats whitespace-only differences as unchanged", () => {
    const before = snapshot();
    const after = snapshot({ acceptance_criteria: ["  Export completes within 5 minutes  ", "All rows are authorized"] });
    expect(compareBaselines(before, after).changedCount).toBe(0);
  });

  it("builds a delta from changed fields only and applies it back", () => {
    const source = snapshot();
    const proposed = snapshot({
      objective: "New objective",
      acceptance_criteria: ["Export completes within 3 minutes", "All rows are authorized"],
    });
    const fields = buildDeltaFields(source, proposed);
    expect(fields.map((field) => field.field)).toEqual(["objective", "acceptance_criteria"]);
    expect(fields[0]).toMatchObject({ field: "objective", after: "New objective" });
    expect(JSON.parse(fields[1]!.after)).toEqual([
      "Export completes within 3 minutes",
      "All rows are authorized",
    ]);
    expect(diffCountLabel({ summary: "s", fields })).toBe(2);
    const rebuilt = applyDeltaToSnapshot(source, { summary: "s", fields });
    expect(rebuilt.objective).toBe("New objective");
    expect(rebuilt.acceptance_criteria).toEqual(["Export completes within 3 minutes", "All rows are authorized"]);
    expect(rebuilt.constraints).toEqual(source.constraints);
  });

  it("round-trips roles and handover target through delta formatting", () => {
    const target = { project_id: "p-1", scope: "workspace" };
    expect(parseHandoverTarget(JSON.stringify(target))).toEqual(target);
    expect(parseHandoverTarget("project_id: p-1\nscope: workspace")).toEqual(target);
    expect(parseHandoverTarget("project: p-2 / scope: project")).toEqual({ project_id: "p-2", scope: "project" });
    expect(parseHandoverTarget("handing_over")).toEqual({ scope: "handing_over" });
    expect(snapshotFormValue(snapshot(), "handover_target")).toContain("project_id:");
    expect(snapshotValue(snapshot(), "roles")).toBe("owner: user-1");
    const source = snapshot();
    const rebuilt = applyDeltaToSnapshot(source, {
      summary: "roles",
      fields: [{ field: "roles", after: "reviewer: user-2\napprover: user-3" }],
    });
    expect(rebuilt.roles).toEqual([
      { role: "reviewer", assignee: "user-2" },
      { role: "approver", assignee: "user-3" },
    ]);
  });

  it("round-trips delimiters, newlines and unicode through reversible encoding", () => {
    const source = snapshot();
    const proposed = snapshot({
      acceptance_criteria: [
        "Supports commas, colons: and quotes \"here\"",
        "Supports multi-line\ntext and 中文",
      ],
      constraints: ["Line with \\ slashes and / paths"],
      roles: [
        { role: "owner: lead", assignee: "user,2" },
        { role: "reviewer", assignee: "user:3" },
      ],
      handover_target: { project_id: "p:1", scope: "scope with\nnewline" },
    });
    const fields = buildDeltaFields(source, proposed);
    expect(fields.map((item) => item.field).sort()).toEqual([
      "acceptance_criteria",
      "constraints",
      "handover_target",
      "roles",
    ]);
    const rebuilt = applyDeltaToSnapshot(source, { summary: "encoded", fields });
    expect(rebuilt.acceptance_criteria).toEqual(proposed.acceptance_criteria);
    expect(rebuilt.constraints).toEqual(proposed.constraints);
    expect(rebuilt.roles).toEqual(proposed.roles);
    expect(rebuilt.handover_target).toEqual(proposed.handover_target);
  });
});

describe("baseline gate", () => {
  const base = {
    requirement_id: "r-1",
    target: "handing_over",
    snapshot: snapshot(),
    rev: 1,
    created_at: "2026-12-27T10:00:00Z",
    updated_at: "2026-12-27T10:00:00Z",
  };

  it("blocks when there is no baseline or only a draft", () => {
    expect(deriveBaselineGate([])).toMatchObject({ blocked: true, current: null });
    const draftOnly = deriveBaselineGate([{ ...base, id: "b-1", no: 1, status: "draft" }]);
    expect(draftOnly.blocked).toBe(true);
    expect(draftOnly.latestDraft?.id).toBe("b-1");
  });

  it("opens on a confirmed baseline and ignores superseded versions", () => {
    const gate = deriveBaselineGate([
      { ...base, id: "b-1", no: 1, status: "confirmed" },
      { ...base, id: "b-2", no: 2, status: "superseded" },
      { ...base, id: "b-3", no: 3, status: "confirmed" },
      { ...base, id: "b-4", no: 4, status: "draft" },
    ]);
    expect(gate.blocked).toBe(false);
    expect(gate.current?.id).toBe("b-3");
    expect(gate.confirmed.map((item) => item.no)).toEqual([3, 1]);
    expect(gate.latestDraft?.id).toBe("b-4");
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
  });
});

describe("contract simulator: reviews", () => {
  it("submits a review with If-Match and emits demand.review.submitted", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement({ title: "Audit export" });
    const created = await client.createReview(
      requirement.id,
      { result: "changes_requested", opinion: "Clarify acceptance criteria" },
      { ifMatch: requirement.rev },
    );
    expect(created.data.result).toBe("changes_requested");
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
    for (const invalid of ["meh", "confirmed", "passed_legacy"]) {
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

  it("accepts all three review results and tolerates historical values on read", async () => {
    const { client, simulator } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    for (const result of ["passed", "changes_requested", "rejected"] as const) {
      const created = await client.createReview(
        requirement.id,
        { result, opinion: `result ${result}` },
        { ifMatch: (await client.getRequirement(requirement.id)).data.rev },
      );
      expect(created.data.result).toBe(result);
    }
    expect(ReviewRecordSchema.parse({ id: "r-legacy", result: "confirmed" }).result).toBe("confirmed");
    expect(ReviewRecordSchema.parse({ id: "r-legacy-2", result: "passed_legacy" }).result).toBe("passed_legacy");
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
      target: "handing_over",
    });
    expect(created.data.no).toBe(1);
    expect(created.data.status).toBe("draft");
    expect(created.data.sync_status).toBeNull();
    expect(created.data.allowed_actions).toContain("confirm");
    expect(simulator.events).toHaveLength(0);
    expect(simulator.syncEvents()).toHaveLength(0);
    const after = await client.getRequirement(requirement.id);
    expect(after.data.baseline_confirmed).toBe(false);
    expect(after.data.current_baseline_id).toBeNull();
    const gate = deriveBaselineGate((await client.listBaselines({ requirementId: requirement.id, scope })).items);
    expect(gate.blocked).toBe(true);
  });

  it("confirms a baseline as human, issues number/event, and opens the gate", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const draft = (
      await client.createBaseline({
        scope,
        requirement_id: requirement.id,
        snapshot: snapshot(),
        target: "handing_over",
      })
    ).data;
    const confirmed = await client.confirmBaseline(draft.id, proof, { ifMatch: draft.rev });
    expect(confirmed.data.no).toBe(1);
    expect(confirmed.data.target).toBe("handing_over");
    expect(confirmed.data.requirement_id).toBe(requirement.id);
    expect(confirmed.data.event_id).toBeTruthy();
    expect(confirmed.data.confirmed_at).toBeTruthy();
    expect(confirmed.data.allowed_actions).toEqual(["view", "history"]);

    const baseline = (await client.getBaseline(draft.id)).data;
    expect(baseline.status).toBe("confirmed");
    expect(baseline.event_id).toBe(confirmed.data.event_id);
    expect(baseline.sync_status).toBe("pending");
    expect(simulator.events.map((event) => event.type)).toEqual(["demand.baseline.confirmed"]);
    expect(simulator.syncEvents()).toHaveLength(1);
    const after = (await client.getRequirement(requirement.id)).data;
    expect(after.state).toBe("baselined");
    expect(after.current_baseline_id).toBe(draft.id);
    expect(after.current_baseline_no).toBe(1);
    expect(after.baseline_confirmed).toBe(true);
    const gate = deriveBaselineGate((await client.listBaselines({ requirementId: requirement.id, scope })).items);
    expect(gate.blocked).toBe(false);
    expect(gate.current?.id).toBe(draft.id);
  });

  it("keeps a confirmed baseline immutable and reports a conflict", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "handing_over" })
    ).data;
    await client.confirmBaseline(draft.id, proof, { ifMatch: draft.rev });
    await expectCollabError(client.confirmBaseline(draft.id, proof, { ifMatch: 2 }), 409, "INVALID_FIELD");
    const confirmed = (await client.getBaseline(draft.id)).data;
    await expectCollabError(client.confirmBaseline(draft.id, proof, { ifMatch: confirmed.rev }), 409, "INVALID_FIELD");
    expect(simulator.syncEvents()).toHaveLength(1);
  });

  it("requires human confirmation and requires the human-only permission", async () => {
    const { simulator, client } = createSimulatedCollabClient({
      actor: { type: "agent", id: "agent-1", name: "Bot" },
    });
    const requirement = simulator.seedRequirement();
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "handing_over" })
    ).data;
    expect(draft.allowed_actions).not.toContain("confirm");
    await expectCollabError(client.confirmBaseline(draft.id, proof, { ifMatch: draft.rev }), 403, "HUMAN_REQUIRED");
    const event = simulator.audit.find((entry) => entry.action === "baseline.confirm");
    expect(event?.result).toBe("denied");
  });

  it("validates required snapshot fields, proof and unknown fields", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const missing = snapshot();
    (missing as { objective: string }).objective = "";
    const error = await expectCollabError(
      client.createBaseline({ scope, requirement_id: requirement.id, snapshot: missing, target: "handing_over" }),
      400,
      "INVALID_FIELD",
    );
    expect(error.field).toBe("snapshot.objective");
    const transport = simulator.asTransport();
    const strict = await transport({
      method: "POST",
      path: "/baselines",
      headers: { "Idempotency-Key": "strict-key" },
      body: {
        scope,
        requirement_id: requirement.id,
        snapshot: snapshot(),
        target: "handing_over",
        extra: 1,
      },
    });
    expect(strict.status).toBe(400);
    expect((strict.body as { code: string; field?: string }).code).toBe("INVALID_FIELD");
    expect((strict.body as { field?: string }).field).toBe("extra");
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "handing_over" })
    ).data;
    await expectCollabError(
      client.confirmBaseline(draft.id, { type: "file", ref: "" }, { ifMatch: draft.rev }),
      400,
      "INVALID_FIELD",
    );
  });

  it("enforces visibility (404) versus action permission (403) and human-only rules", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "handing_over" })
    ).data;
    simulator.actor = { type: "user", id: "u-limited", permissions: ["requirement.read", "baseline.read"] };
    const readable = await client.listBaselines({ requirementId: requirement.id, scope });
    expect(readable.items).toHaveLength(1);
    await expectCollabError(
      client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "handing_over" }),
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
      target: "handing_over",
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
      body: { scope, requirement_id: requirement.id, snapshot: snapshot(), target: "handing_over" },
    });
    expect(response.status).toBe(400);
    expect((response.body as { code: string }).code).toBe("INVALID_FIELD");
  });

  it("accepts only JSON object bodies and rejects weak or missing If-Match", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "handing_over" })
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

  it("rejects direct draft creation and direct confirmation once a confirmed baseline exists", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement();
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "handing_over" })
    ).data;
    await client.confirmBaseline(draft.id, proof, { ifMatch: draft.rev });
    const createError = await expectCollabError(
      client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "handing_over" }),
      409,
      "INVALID_EDGE",
    );
    expect(createError.field).toBe("requirement_id");
    const staleDraft = simulator.seedBaseline({ requirementId: requirement.id, status: "draft", no: 2 });
    const confirmError = await expectCollabError(
      client.confirmBaseline(staleDraft.id, proof, { ifMatch: staleDraft.rev }),
      409,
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
    const draft = (
      await client.createBaseline({ scope, requirement_id: requirement.id, snapshot: snapshot(), target: "handing_over" })
    ).data;
    const first = await client.confirmBaseline(draft.id, proof, { ifMatch: draft.rev });
    return { simulator, client, requirement, baseline: (await client.getBaseline(draft.id)).data, first };
  }

  it("creates a pending change without touching the baseline or emitting sync events", async () => {
    const { simulator, client, requirement, baseline } = await seeded();
    const beforeEvents = simulator.events.length;
    const beforeSync = simulator.syncEvents().length;
    const created = await client.createChange({
      scope,
      from_id: baseline.id,
      reason: "Tighten acceptance",
      delta: delta(),
      impact: impact(),
    });
    expect(created.data.status).toBe("pending");
    expect(created.data.from_no).toBe(1);
    expect(created.data.to_baseline_id).toBeNull();
    expect(created.data.allowed_actions).toEqual(["view", "update", "archive", "decide"]);
    expect(simulator.events).toHaveLength(beforeEvents + 1);
    expect(simulator.events.at(-1)?.type).toBe("demand.change.created");
    expect(simulator.syncEvents()).toHaveLength(beforeSync);
    expect(simulator.baselines).toHaveLength(1);
    expect(simulator.currentBaseline(requirement.id)?.id).toBe(baseline.id);
    expect((await client.getBaseline(baseline.id)).data.snapshot.acceptance_criteria).toEqual(
      snapshot().acceptance_criteria,
    );
  });

  it("approves a change into a new confirmed baseline version and emits events", async () => {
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
    const decided = await client.decideChange(change.id, "approved", proof, { ifMatch: change.rev });
    expect(decided.data.status).toBe("confirmed");
    expect(decided.data.baseline_no).toBe(2);
    expect(decided.data.baseline_id).toBeTruthy();
    expect(decided.data.event_id).toBeTruthy();

    const baselines = (await client.listBaselines({ requirementId: requirement.id, scope })).items;
    expect(baselines).toHaveLength(2);
    const old = baselines.find((item) => item.id === baseline.id)!;
    const created = baselines.find((item) => item.id === decided.data.baseline_id)!;
    expect(old.status).toBe("superseded");
    expect(old.superseded_by_baseline_id).toBe(created.id);
    expect(created.status).toBe("confirmed");
    expect(created.no).toBe(2);
    expect(created.source_change_id).toBe(change.id);
    expect(created.supersedes_baseline_id).toBe(baseline.id);
    expect(created.snapshot.acceptance_criteria).toEqual([
      "Export completes within 3 minutes",
      "All rows are authorized",
      "Exports are logged",
    ]);
    expect(created.snapshot.objective).toBe(baseline.snapshot.objective);

    const updatedRequirement = (await client.getRequirement(requirement.id)).data;
    expect(updatedRequirement.current_baseline_id).toBe(created.id);
    expect(updatedRequirement.current_baseline_no).toBe(2);
    expect(updatedRequirement.baseline_confirmed).toBe(true);

    const updatedChange = (await client.getChange(change.id)).data;
    expect(updatedChange.status).toBe("confirmed");
    expect(updatedChange.to_baseline_id).toBe(created.id);
    expect(updatedChange.to_baseline_no).toBe(2);

    expect(simulator.syncEvents()).toHaveLength(2);
    expect(simulator.events.map((event) => event.type)).toEqual([
      "demand.baseline.confirmed",
      "demand.change.created",
      "demand.baseline.confirmed",
      "demand.change.confirmed",
    ]);
    const syncEvent = simulator.syncEvents().at(-1)!;
    expect(syncEvent.payload).toMatchObject({
      baseline_id: created.id,
      requirement_id: requirement.id,
      no: 2,
      target: "handing_over",
    });

    const comparison = compareBaselines(old, created);
    expect(comparison.changedCount).toBe(1);
    expect(comparison.rows.find((row) => row.changed)?.field).toBe("acceptance_criteria");
  });

  it("rejects a change without altering the baseline pointer or emitting sync events", async () => {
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
    const syncBefore = simulator.syncEvents().length;
    const decided = await client.decideChange(change.id, "rejected", proof, { ifMatch: change.rev });
    expect(decided.data.status).toBe("rejected");
    expect(decided.data.baseline_id).toBeNull();
    expect(decided.data.event_id).toBeNull();
    const updated = (await client.getChange(change.id)).data;
    expect(updated.status).toBe("rejected");
    expect(updated.to_baseline_id).toBeNull();
    expect(simulator.baselines).toHaveLength(1);
    expect(simulator.currentBaseline(requirement.id)?.id).toBe(baseline.id);
    expect((await client.getRequirement(requirement.id)).data.current_baseline_id).toBe(baseline.id);
    expect(simulator.syncEvents()).toHaveLength(syncBefore);
    expect(simulator.events.at(-1)?.type).toBe("demand.change.rejected");
    expect(simulator.events.at(-1)?.payload).toMatchObject({ change_id: change.id, result: "rejected" });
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
        delta: { ...delta(), summary: "Edited delta" },
        impact: { ...impact(), schedule_days: 5 },
      },
      { ifMatch: change.rev },
    );
    expect(updated.data.rev).toBe(change.rev + 1);
    expect(updated.data.reason).toBe("Edited reason");
    expect(updated.data.impact.schedule_days).toBe(5);
    const archived = await client.archiveChange(change.id, { ifMatch: updated.data.rev });
    expect(archived.data?.status).toBe("closed");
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
    await client.decideChange(change.id, "approved", proof, { ifMatch: change.rev });
    const confirmed = (await client.getChange(change.id)).data;
    await expectCollabError(client.updateChange(change.id, { reason: "late" }, { ifMatch: confirmed.rev }), 409, "INVALID_FIELD");
    await expectCollabError(client.archiveChange(change.id, { ifMatch: confirmed.rev }), 409, "INVALID_FIELD");
    await expectCollabError(client.decideChange(change.id, "rejected", proof, { ifMatch: confirmed.rev }), 409, "INVALID_EDGE");
  });

  it("requires a current confirmed source baseline and human decision permission", async () => {
    const { simulator, client, baseline } = await seeded();
    const draft = simulator.seedBaseline({
      requirementId: baseline.requirement_id,
      status: "draft",
      no: 2,
      snapshot: { objective: "Draft objective" },
    });
    await expectCollabError(
      client.createChange({ scope, from_id: draft.id, reason: "x", delta: delta(), impact: impact() }),
      409,
      "REV_CONFLICT",
    );

    const fresh = createSimulatedCollabClient();
    const requirement = fresh.simulator.seedRequirement();
    const onlyDraft = (
      await fresh.client.createBaseline({
        scope,
        requirement_id: requirement.id,
        snapshot: snapshot(),
        target: "handing_over",
      })
    ).data;
    await expectCollabError(
      fresh.client.createChange({ scope, from_id: onlyDraft.id, reason: "x", delta: delta(), impact: impact() }),
      409,
      "BASELINE_REQUIRED",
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
    simulator.actor = { type: "agent", id: "agent-2" };
    expect((await client.getChange(change.id)).data.allowed_actions).not.toContain("decide");
    await expectCollabError(client.decideChange(change.id, "approved", proof, { ifMatch: change.rev }), 403, "HUMAN_REQUIRED");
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
    await expectCollabError(
      client.decideChange(change.id, "approved", { type: "file", ref: "" }, { ifMatch: change.rev }),
      400,
      "INVALID_FIELD",
    );
    await expectCollabError(
      client.decideChange(change.id, "maybe" as never, proof, { ifMatch: change.rev }),
      400,
      "INVALID_FIELD",
    );
    await expectCollabError(
      client.decideChange(change.id, "confirmed" as never, proof, { ifMatch: change.rev }),
      400,
      "INVALID_FIELD",
    );
    expect((await client.getChange(change.id)).data.status).toBe("pending");
  });

  it("validates delta write shape, canonical encoding, authoritative before and strict impact", async () => {
    const { client, baseline } = await seeded();
    const canonicalAfter = JSON.stringify([
      "Export completes within 3 minutes",
      "All rows are authorized",
    ]);
    const baseInput = {
      scope,
      from_id: baseline.id,
      reason: "Strict delta",
    };

    const missingAfter = await expectCollabError(
      client.createChange({
        ...baseInput,
        delta: {
          summary: "missing after",
          fields: [{ field: "acceptance_criteria", before: JSON.stringify(baseline.snapshot.acceptance_criteria) }],
        } as never,
        impact: impact(),
      }),
      400,
      "INVALID_FIELD",
    );
    expect(missingAfter.field).toBe("delta.fields.after");

    const legacyAfter = await expectCollabError(
      client.createChange({
        ...baseInput,
        delta: {
          summary: "legacy line encoding",
          fields: [{ field: "acceptance_criteria", after: "one\ntwo" }],
        },
        impact: impact(),
      }),
      400,
      "INVALID_FIELD",
    );
    expect(legacyAfter.field).toBe("delta.fields.after");

    const wrongBefore = await expectCollabError(
      client.createChange({
        ...baseInput,
        delta: {
          summary: "wrong before",
          fields: [{ field: "acceptance_criteria", before: JSON.stringify(["stale"]), after: canonicalAfter }],
        },
        impact: impact(),
      }),
      400,
      "INVALID_FIELD",
    );
    expect(wrongBefore.field).toBe("delta.fields.before");

    const unknownFieldError = await expectCollabError(
      client.createChange({
        ...baseInput,
        delta: { summary: "unknown", fields: [{ field: "title", after: "new" }] as never },
        impact: impact(),
      }),
      400,
      "INVALID_FIELD",
    );
    expect(unknownFieldError.field).toBe("delta.fields.field");

    const duplicateField = await expectCollabError(
      client.createChange({
        ...baseInput,
        delta: {
          summary: "dup",
          fields: [
            { field: "acceptance_criteria", after: canonicalAfter },
            { field: "acceptance_criteria", after: canonicalAfter },
          ],
        },
        impact: impact(),
      }),
      400,
      "INVALID_FIELD",
    );
    expect(duplicateField.field).toBe("delta.fields.field");

    const created = await client.createChange({
      ...baseInput,
      delta: {
        summary: "omitted before",
        fields: [{ field: "acceptance_criteria", after: canonicalAfter }],
      },
      impact: impact(),
    });
    expect(created.data.delta.fields[0]?.before).toBe(
      JSON.stringify(baseline.snapshot.acceptance_criteria),
    );
    expect(created.data.delta.fields[0]?.after).toBe(canonicalAfter);

    const { notes: _notes, ...missingNotes } = impact();
    const { affected_epics: _epics, ...missingEpics } = impact();
    for (const badImpact of [
      missingNotes,
      missingEpics,
      { ...impact(), schedule_days: "2" },
      { ...impact(), schedule_days: undefined },
      { ...impact(), affected_releases: "release-1" },
      { ...impact(), notes: 3 },
      { ...impact(), extra: true },
    ]) {
      const error = await expectCollabError(
        client.createChange({
          ...baseInput,
          delta: { summary: "ok", fields: [{ field: "objective", after: "New objective" }] },
          impact: badImpact as never,
        }),
        400,
        "INVALID_FIELD",
      );
      expect(error.field).toBe("impact");
    }
    const explicitEmpty = await client.createChange({
      ...baseInput,
      delta: { summary: "explicit empty", fields: [{ field: "objective", after: "New objective" }] },
      impact: {
        affected_criteria: [],
        affected_epics: [],
        affected_stories: [],
        affected_iterations: [],
        affected_releases: [],
        schedule_days: null,
        notes: "No downstream impact",
      },
    });
    expect(explicitEmpty.data.impact).toMatchObject({
      affected_criteria: [],
      schedule_days: null,
      notes: "No downstream impact",
    });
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
        delta: { summary: "Objective", fields: [{ field: "objective", after: "Second objective" }] },
        impact: impact(),
      })
    ).data;
    const decided = await client.decideChange(first.id, "approved", proof, { ifMatch: first.rev });
    expect(decided.data.baseline_no).toBe(2);
    const inFlight = (await client.getChange(second.id)).data;
    expect(inFlight.from_id).toBe(baseline.id);
    expect(inFlight.status).toBe("pending");
    await expectCollabError(
      client.decideChange(second.id, "approved", proof, { ifMatch: inFlight.rev }),
      409,
      "REV_CONFLICT",
    );
    expect(simulator.currentBaseline(requirement.id)?.id).toBe(decided.data.baseline_id);
    expect((await client.getBaseline(baseline.id)).data.status).toBe("superseded");
  });

  it("lists changes by requirement and events by requirement", async () => {
    const { simulator, client, requirement, baseline } = await seeded();
    const other = simulator.seedRequirement({ title: "Other" });
    await client.createChange({ scope, from_id: baseline.id, reason: "One", delta: delta(), impact: impact() });
    const changes = await client.listChanges({ requirementId: requirement.id, scope });
    expect(changes.items).toHaveLength(1);
    expect((await client.listChanges({ requirementId: other.id, scope })).items).toHaveLength(0);
    const events = await client.listEvents({ requirementId: requirement.id, scope });
    expect(events.items.map((event) => event.type)).toEqual(["demand.baseline.confirmed", "demand.change.created"]);
    const entityEvents = await client.listEvents({ entity: `requirement:${requirement.id}`, scope });
    expect(entityEvents.items).toHaveLength(2);
  });
});

describe("contract simulator: transitions and history", () => {
  it("records transitions through server allowed transitions without a separate reopen permission", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    const requirement = simulator.seedRequirement({ state: "reviewing" });
    const suspended = await client.transitionRequirement(
      requirement.id,
      { to: "suspended", comment: "Wait for legal" },
      { ifMatch: requirement.rev },
    );
    expect(suspended.data.state).toBe("suspended");
    simulator.actor = {
      type: "user",
      id: "u-editor",
      permissions: ["requirement.read", "requirement.transition"],
    };
    const detail = await client.getRequirement(requirement.id);
    expect(detail.allowed_actions).toEqual(["view", "transition"]);
    expect(detail.data.allowed_actions).toEqual(["view", "transition"]);
    expect(detail.data.allowed_actions).not.toContain("requirement.reopen");
    expect(detail.data.allowed_transitions).toEqual(["reviewing", "closed"]);
    expect(detail.data.reopen_transitions).toEqual(["reviewing"]);
    const reopened = await client.transitionRequirement(
      requirement.id,
      { to: "reviewing", comment: "Legal approved" },
      { ifMatch: suspended.data.rev },
    );
    expect(reopened.data.state).toBe("reviewing");
    expect(reopened.data.allowed_actions).toEqual(["view", "transition"]);
    const reopenEvent = simulator.events.at(-1)!;
    expect(reopenEvent.type).toBe("demand.requirement.transitioned");
    expect(reopenEvent.payload).toMatchObject({
      from_state: "suspended",
      to_state: "reviewing",
      reopen: true,
      reason: "Legal approved",
    });
    const allTransitions = simulator.events.filter((event) => event.type === "demand.requirement.transitioned");
    expect(allTransitions).toHaveLength(2);

    simulator.actor = {
      type: "user",
      id: "u-reader",
      permissions: ["requirement.read"],
    };
    const readOnly = await client.getRequirement(requirement.id);
    expect(readOnly.data.allowed_actions).toEqual(["view"]);
    expect(readOnly.data.allowed_transitions).toEqual([]);
    expect(readOnly.data.reopen_transitions).toEqual([]);
    await expectCollabError(
      client.transitionRequirement(requirement.id, { to: "closed" }, { ifMatch: reopened.data.rev }),
      403,
      "DENIED",
    );
  });

  it("drives reopen recognition from server template metadata for rejected, cancelled, closed and suspended states", async () => {
    const cases: Array<[string, string[]]> = [
      ["suspended", ["reviewing"]],
      ["closed", ["reviewing"]],
      ["rejected", ["clarifying", "reviewing"]],
      ["cancelled", ["clarifying", "reviewing"]],
      ["done", ["reviewing"]],
    ];
    for (const [state, expectedTargets] of cases) {
      const { simulator, client } = createSimulatedCollabClient();
      simulator.actor = {
        type: "user",
        id: "u-editor",
        permissions: ["requirement.read", "requirement.transition"],
      };
      const requirement = simulator.seedRequirement({ state });
      const detail = await client.getRequirement(requirement.id);
      expect(detail.data.reopen_transitions).toEqual(expectedTargets);
      expect(requirementReopenTargets(detail.data)).toEqual(expectedTargets);
      const target = expectedTargets[0]!;
      expect(isRequirementReopenTarget(detail.data, target)).toBe(true);
      expect(isRequirementReopenTarget(detail.data, "closed")).toBe(false);
      const moved = await client.transitionRequirement(
        requirement.id,
        { to: target, comment: `Reopen from ${state}` },
        { ifMatch: requirement.rev },
      );
      expect(moved.data.state).toBe(target);
      expect(simulator.events.at(-1)?.payload).toMatchObject({
        from_state: state,
        to_state: target,
        reopen: true,
        reason: `Reopen from ${state}`,
      });
    }
  });

  it("honors template reopen metadata for custom states and does not infer reopens from state codes", async () => {
    const { simulator, client } = createSimulatedCollabClient();
    simulator.actor = {
      type: "user",
      id: "u-editor",
      permissions: ["requirement.read", "requirement.transition"],
    };
    const custom = simulator.seedRequirement({
      state: "archived",
      allowed_transitions: ["reviewing"],
      reopen_transitions: ["reviewing"],
    });
    const customDetail = await client.getRequirement(custom.id);
    expect(customDetail.data.reopen_transitions).toEqual(["reviewing"]);
    expect(isRequirementReopenTarget(customDetail.data, "reviewing")).toBe(true);
    const reopened = await client.transitionRequirement(
      custom.id,
      { to: "reviewing", comment: "Template allows reopen" },
      { ifMatch: custom.rev },
    );
    expect(reopened.data.state).toBe("reviewing");
    expect(simulator.events.at(-1)?.payload).toMatchObject({ reopen: true });

    const nonReopen = simulator.seedRequirement({
      state: "closed",
      allowed_transitions: ["reviewing"],
      reopen_transitions: [],
    });
    const nonReopenDetail = await client.getRequirement(nonReopen.id);
    expect(isRequirementReopenTarget(nonReopenDetail.data, "reviewing")).toBe(false);
    const moved = await client.transitionRequirement(
      nonReopen.id,
      { to: "reviewing", comment: "Template does not mark reopen" },
      { ifMatch: nonReopen.rev },
    );
    expect(moved.data.state).toBe("reviewing");
    expect(simulator.events.at(-1)?.payload).not.toHaveProperty("reopen");
  });

  it("overrides resource-inline allowed_actions with the response envelope", async () => {
    const rawClient = new CollabClient(async () => ({
      status: 200,
      body: {
        data: {
          id: "b-1",
          status: "draft",
          rev: 1,
          allowed_actions: ["view", "confirm"],
          snapshot: {},
        },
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
        data: {
          id: "b-1",
          status: "draft",
          rev: 1,
          allowed_actions: ["view"],
          snapshot: {},
        },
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

  it("exposes emptyImpact and snapshot helpers consistently", () => {
    expect(emptyImpact()).toMatchObject({ schedule_days: null, notes: "" });
    expect(scope).toEqual({
      kind: "project",
      tenant_id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      workspace_id: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      project_id: "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
    });
  });
});
