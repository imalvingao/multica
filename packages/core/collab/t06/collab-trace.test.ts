// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "../../api";
import {
  COLLAB_AUDIT_ACTIONS,
  COLLAB_AUDIT_ACTION_PREFIXES,
  COLLAB_ENTITY_TYPES,
  COLLAB_EVENT_TYPES,
  COLLAB_FAILURE_EVENT_TYPES,
  EMPTY_CONTEXT_PACK,
  EMPTY_EVENT_LIST,
  CONTRACT_ACCEPTANCE_ID,
  CONTRACT_AGENT_ID,
  CONTRACT_AUDIT_LIST_WIRE,
  CONTRACT_AUDIT_SAMPLES,
  CONTRACT_BASELINE_ID,
  CONTRACT_CONTEXT_SAMPLE,
  CONTRACT_CONTEXT_WIRE,
  CONTRACT_EVENT_LIST_WIRE,
  CONTRACT_EVENT_SAMPLES,
  CONTRACT_FAILURE_EVENT_SAMPLES,
  CONTRACT_FILE_ID,
  CONTRACT_HANDOVER_ID,
  CONTRACT_ITERATION_ID,
  CONTRACT_REQUIREMENT_ID,
  CONTRACT_STORY_ID,
  CONTRACT_TASK_ID,
  CONTRACT_USER_ID,
  CONTRACT_WORKSPACE_ID,
  CONTRACT_PROJECT_ID,
  CONTRACT_TENANT_ID,
  buildAuditParams,
  buildContextParams,
  buildEventsParams,
  collabApi,
  collabAuditInfiniteOptions,
  collabAuditQueryFromInput,
  collabContextOptions,
  collabEventsInfiniteOptions,
  collabEventsQueryFromServerFilters,
  collabKeys,
  asOfIso,
  auditActionMatches,
  contextPrincipalFields,
  contextSectionFor,
  entityFilterValue,
  eventActorTypeKey,
  eventCategory,
  eventKey,
  eventSourceKey,
  eventTypeKey,
  extractEventChanges,
  extractEventCorrection,
  extractEventEvidence,
  extractEventRefs,
  failureKind,
  failureKindFromType,
  filterCollabEvents,
  formatValue,
  hasActiveHistoryFilters,
  activeHistoryFilterCount,
  eventTypeList,
  historyExportBlocker,
  historyServerFilters,
  isFailureEvent,
  isUuid,
  normalizeContextRefs,
  normalizeContextRelations,
  parseStreamId,
  sinceIso,
  sortEventsDescending,
  uniqueActors,
  uniqueEventTypes,
  untilIso,
  CollabEventListSchema,
  CollabEventSchema,
  CollabAuditRecordSchema,
  CollabContextPackSchema,
  EMPTY_HISTORY_FILTERS,
  type CollabEvent,
} from "./index";
import type { CollabScope } from "./queries";

const SCOPE: CollabScope = {
  wsId: CONTRACT_WORKSPACE_ID,
  tenantId: CONTRACT_TENANT_ID,
  projectId: CONTRACT_PROJECT_ID,
};

const API_SCOPE = {
  tenantId: CONTRACT_TENANT_ID,
  workspaceId: CONTRACT_WORKSPACE_ID,
  projectId: CONTRACT_PROJECT_ID,
};

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("collab schema (lenient parsing)", () => {
  it("parses all seven contract v0.1 event samples through the event schema", () => {
    expect(CONTRACT_EVENT_SAMPLES).toHaveLength(7);
    for (const sample of CONTRACT_EVENT_SAMPLES) {
      const parsed = CollabEventSchema.parse(sample);
      expect(parsed.event_id).toBe(sample.event_id);
      expect(parsed.scope.kind).toBe("project");
      expect(parsed.schema_version).toBe("v0.1");
      expect(parsed.type).toBe(sample.type);
    }
    expect(new Set(CONTRACT_EVENT_SAMPLES.map((event) => event.type))).toEqual(
      new Set([
        "demand.baseline.confirmed",
        "handover.accepted",
        "planning.iteration.changed",
        "planning.release.changed",
        "delivery.progress.changed",
        "delivery.acceptance.changed",
        "delivery.merge.changed",
      ]),
    );
  });

  it("fills defaults for missing fields and keeps unknown fields", () => {
    const parsed = CollabEventSchema.parse({
      type: "delivery.progress.changed",
      future_field: "kept-for-forward-compat",
      actor: { type: "agent" },
    });
    expect(parsed.event_id).toBe("");
    expect(parsed.source).toBe("demand");
    expect(parsed.seq).toBe(0);
    expect(parsed.schema_version).toBe("v0.1");
    expect(parsed.scope.kind).toBe("tenant");
    expect(parsed.actor).toMatchObject({ type: "agent", id: null, task_id: null });
    expect(parsed.refs).toEqual({});
    expect(parsed.payload).toEqual({});
    expect((parsed as unknown as Record<string, unknown>).future_field).toBe(
      "kept-for-forward-compat",
    );
  });

  it("keeps unknown server enum values as strings and normalizes list envelopes", () => {
    const parsed = CollabEventListSchema.parse({
      items: [{ type: "future.event", source: "future-source", actor: { type: "service" } }],
      next_cursor: null,
      trace_id: "trace-1",
      extra: true,
    });
    expect(parsed.items[0]?.type).toBe("future.event");
    expect(parsed.items[0]?.source).toBe("future-source");
    expect(parsed.items[0]?.actor.type).toBe("service");
    expect(parsed.next_cursor).toBeNull();
    expect(parsed.trace_id).toBe("trace-1");

    const empty = CollabEventListSchema.parse({ items: "not-a-list" });
    expect(empty.items).toEqual([]);
  });

  it("parses audit records and the context pack wire sample", () => {
    expect(CollabAuditRecordSchema.parse(CONTRACT_AUDIT_SAMPLES[0])).toMatchObject({
      id: "a0000000-0000-4000-8000-000000000001",
      category: "collab",
      result: "success",
    });
    const pack = CollabContextPackSchema.parse(CONTRACT_CONTEXT_SAMPLE);
    expect(pack.valid_at).toBe("2027-01-08T09:00:00Z");
    expect(pack.task_id).toBeNull();
    expect(pack.principal.actor_id).toBe(CONTRACT_AGENT_ID);
    expect(EMPTY_CONTEXT_PACK.refs).toEqual({});
  });
});

describe("event helpers and failure classification (T-13-C01/C06)", () => {
  it("parses <object_type>:<stable_id> stream ids and falls back safely", () => {
    expect(parseStreamId(`requirement:${CONTRACT_REQUIREMENT_ID}`)).toEqual({
      entityType: "requirement",
      entityId: CONTRACT_REQUIREMENT_ID,
      raw: `requirement:${CONTRACT_REQUIREMENT_ID}`,
    });
    expect(parseStreamId("no-separator")).toEqual({
      entityType: "no-separator",
      entityId: "",
      raw: "no-separator",
    });
    expect(parseStreamId("release:a:b").entityId).toBe("a:b");
    expect(COLLAB_ENTITY_TYPES).toEqual(
      expect.arrayContaining(["requirement", "epic", "story", "iteration", "release"]),
    );
  });

  it("maps known event types, sources, actors and categories", () => {
    expect(eventTypeKey("demand.baseline.confirmed")).toBe("demandBaselineConfirmed");
    expect(eventTypeKey("demand.requirement.updated")).toBe("demandRequirementUpdated");
    expect(eventTypeKey("delivery.solution.activated")).toBe("deliverySolutionActivated");
    expect(eventTypeKey("blocking.role_unmapped")).toBe("blockingRoleUnmapped");
    expect(eventTypeKey("event.corrected")).toBe("eventCorrected");
    expect(eventTypeKey("sync.failed")).toBe("syncFailed");
    expect(eventTypeKey("future.event")).toBeNull();
    expect(eventCategory("demand.requirement.updated")).toBe("requirement");
    expect(eventCategory("demand.baseline.confirmed")).toBe("baseline");
    expect(eventCategory("delivery.solution.changed")).toBe("solution");
    expect(eventCategory("handover.accepted")).toBe("handover");
    expect(eventCategory("gate.voted")).toBe("gate");
    expect(eventCategory("delivery.gate.changed")).toBe("gate");
    expect(eventCategory("planning.iteration.changed")).toBe("planning");
    expect(eventCategory("delivery.merge.changed")).toBe("delivery");
    expect(eventCategory("sync.failed")).toBe("failure");
    expect(eventCategory("event.corrected")).toBe("correction");
    expect(eventCategory("future.event")).toBe("other");
    for (const type of COLLAB_EVENT_TYPES) {
      expect(eventTypeKey(type)).not.toBeNull();
    }
    for (const type of COLLAB_FAILURE_EVENT_TYPES) {
      expect(failureKindFromType(type)).not.toBeNull();
    }
    expect(COLLAB_AUDIT_ACTIONS).toEqual(
      expect.arrayContaining(["requirement.transition", "template.update", "policy.manage", "sync.retry"]),
    );
    expect(COLLAB_AUDIT_ACTION_PREFIXES).toEqual(["status.", "config.", "permission.", "sync."]);
    expect(auditActionMatches("sync.retry", { action: "sync.retry" })).toBe(true);
    expect(auditActionMatches("sync.retry", { action: "sync" })).toBe(false);
    expect(auditActionMatches("sync.retry", { actionPrefix: "sync." })).toBe(true);
    expect(auditActionMatches("requirement.transition", { actionPrefix: "sync." })).toBe(false);
    expect(eventSourceKey("demand")).toBe("demand");
    expect(eventSourceKey("execution")).toBe("execution");
    expect(eventSourceKey("other")).toBeNull();
    expect(eventActorTypeKey("user")).toBe("user");
    expect(eventActorTypeKey("agent")).toBe("agent");
    expect(eventActorTypeKey("system")).toBe("system");
    expect(eventActorTypeKey("service")).toBeNull();
  });

  it("does not flag ordinary events as failures and classifies all failure kinds", () => {
    for (const event of CONTRACT_EVENT_SAMPLES) {
      expect(failureKind(event)).toBeNull();
      expect(isFailureEvent(event)).toBe(false);
    }
    const kinds = CONTRACT_FAILURE_EVENT_SAMPLES.map((event) => failureKind(event));
    expect(kinds).toEqual(["sync_failed", "role_unmapped", "agent_failed"]);
    expect(CONTRACT_FAILURE_EVENT_SAMPLES.every(isFailureEvent)).toBe(true);

    const base = CONTRACT_EVENT_SAMPLES[0]!;
    const agentBlocked: CollabEvent = {
      ...base,
      payload: { state: "blocked" },
      actor: { type: "agent", id: CONTRACT_AGENT_ID, task_id: CONTRACT_TASK_ID },
    };
    expect(failureKind(agentBlocked)).toBe("agent_blocked");
    expect(failureKind({ ...base, payload: { blocked: true } })).toBe("blocked");
    expect(failureKind({ ...base, payload: { error: "boom" } })).toBe("failed");
    expect(failureKind({ ...base, type: "sync.failed" })).toBe("sync_failed");
    expect(failureKind({ ...base, type: "blocking.role_unmapped" })).toBe("role_unmapped");
    expect(failureKind({ ...base, type: "agent.blocked" })).toBe("agent_blocked");
    expect(failureKind({ ...base, type: "agent.failed" })).toBe("agent_failed");
    expect(failureKind({ ...base, payload: { reason_code: "ROLE_UNMAPPED" } })).toBe(
      "role_unmapped",
    );
  });

  it("extracts correction metadata, including the missing-reason fallback", () => {
    const corrected = {
      ...baseEvent(),
      type: "event.corrected",
      refs: { corrects_event_id: CONTRACT_EVENT_SAMPLES[0]!.event_id },
      payload: {
        corrects_event_id: CONTRACT_EVENT_SAMPLES[0]!.event_id,
        reason: "Fix source version",
      },
    };
    expect(extractEventCorrection(corrected)).toEqual({
      correctsEventId: CONTRACT_EVENT_SAMPLES[0]!.event_id,
      reason: "Fix source version",
      reasonMissing: false,
    });
    expect(extractEventChanges(corrected)).toEqual(
      expect.arrayContaining([
        { field: "corrects_event_id", before: "", after: CONTRACT_EVENT_SAMPLES[0]!.event_id },
        { field: "reason", before: "", after: "Fix source version" },
      ]),
    );

    const missingReason = {
      ...corrected,
      payload: { corrects_event_id: CONTRACT_EVENT_SAMPLES[0]!.event_id },
    };
    expect(extractEventCorrection(missingReason)).toEqual({
      correctsEventId: CONTRACT_EVENT_SAMPLES[0]!.event_id,
      reason: "",
      reasonMissing: true,
    });
    const refsOnly = {
      ...missingReason,
      refs: { corrects_event_id: CONTRACT_EVENT_SAMPLES[0]!.event_id },
      payload: {},
    };
    expect(extractEventCorrection(refsOnly)?.correctsEventId).toBe(
      CONTRACT_EVENT_SAMPLES[0]!.event_id,
    );
    expect(extractEventCorrection(CONTRACT_EVENT_SAMPLES[0]!)).toBeNull();
  });

  it("extracts before/after changes for each event family", () => {
    const byType = new Map(CONTRACT_EVENT_SAMPLES.map((event) => [event.type, event]));
    const baseline = extractEventChanges(byType.get("demand.baseline.confirmed")!);
    expect(baseline).toEqual(
      expect.arrayContaining([
        { field: "baseline_id", before: "", after: CONTRACT_BASELINE_ID },
        { field: "no", before: "", after: "3" },
        { field: "snapshot.title", before: "", after: "Add audit export" },
      ]),
    );

    const handover = extractEventChanges(byType.get("handover.accepted")!);
    expect(handover).toEqual(
      expect.arrayContaining([
        { field: "state", before: "handing_over", after: "in_development" },
        { field: "status", before: "", after: "accepted" },
      ]),
    );

    const iteration = extractEventChanges(byType.get("planning.iteration.changed")!);
    expect(iteration).toEqual(
      expect.arrayContaining([
        { field: "action", before: "", after: "state_changed" },
        { field: "master.name", before: "", after: "Sprint 12" },
      ]),
    );

    const release = extractEventChanges(byType.get("planning.release.changed")!);
    expect(release).toEqual(
      expect.arrayContaining([{ field: "master.number", before: "", after: "1.2.0" }]),
    );

    const progress = extractEventChanges(byType.get("delivery.progress.changed")!);
    expect(progress).toEqual(
      expect.arrayContaining([
        { field: "state", before: "", after: "in_progress" },
        { field: "progress", before: "", after: "50" },
      ]),
    );

    const acceptance = extractEventChanges(byType.get("delivery.acceptance.changed")!);
    expect(acceptance).toEqual(
      expect.arrayContaining([
        { field: "acceptance_kind", before: "", after: "final_acceptance" },
        { field: "result", before: "", after: "passed" },
      ]),
    );

    const merge = extractEventChanges(byType.get("delivery.merge.changed")!);
    expect(merge).toEqual(
      expect.arrayContaining([{ field: "status", before: "", after: "merged" }]),
    );

    const explicit = extractEventChanges({
      ...baseEvent(),
      payload: { before: { state: "plan" }, after: { state: "in_progress" } },
    });
    expect(explicit).toEqual([{ field: "state", before: "plan", after: "in_progress" }]);

    const failure = extractEventChanges(CONTRACT_FAILURE_EVENT_SAMPLES[1]!);
    expect(failure).toEqual(
      expect.arrayContaining([
        { field: "state", before: "", after: "blocked" },
        { field: "blocked_reason", before: "", after: "ROLE_UNMAPPED" },
      ]),
    );
    const canonicalFailure = extractEventChanges({
      ...baseEvent(),
      type: "agent.failed",
      payload: {
        failure_kind: "agent_failed",
        reason: "agent run exited with code 1",
        error_code: "AGENT_ERROR",
        retryable: false,
      },
    });
    expect(canonicalFailure).toEqual(
      expect.arrayContaining([
        { field: "failure_kind", before: "", after: "agent_failed" },
        { field: "reason", before: "", after: "agent run exited with code 1" },
        { field: "error_code", before: "", after: "AGENT_ERROR" },
        { field: "retryable", before: "", after: "false" },
      ]),
    );
  });

  it("extracts references and evidence from fixtures", () => {
    const baseline = CONTRACT_EVENT_SAMPLES[0]!;
    expect(extractEventRefs(baseline)).toEqual([
      { key: "requirement_id", values: [CONTRACT_REQUIREMENT_ID] },
      { key: "baseline_id", values: [CONTRACT_BASELINE_ID] },
    ]);
    const evidence = extractEventEvidence(baseline);
    expect(evidence).toEqual(
      expect.arrayContaining([
        {
          kind: "proof",
          type: "file",
          ref: CONTRACT_FILE_ID,
          note: "Signed baseline record",
        },
        {
          kind: "acceptance",
          type: "stage_acceptance",
          criteria: "Stage output passes review",
          assignee: CONTRACT_USER_ID,
        },
      ]),
    );

    const progress = CONTRACT_EVENT_SAMPLES[4]!;
    expect(extractEventEvidence(progress)).toEqual(
      expect.arrayContaining([
        { kind: "test", type: "test", ref: "test-run-1", note: "Unit tests passed" },
      ]),
    );
    const merge = CONTRACT_EVENT_SAMPLES[6]!;
    expect(extractEventEvidence(merge)).toEqual(
      expect.arrayContaining([
        { kind: "proof", type: "pr", ref: "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1", note: null },
        { kind: "evidence", type: "commit", ref: "4b825dc642cb6eb9a060e54bf8d69288fbee4904" },
      ]),
    );
    expect(extractEventRefs({ ...baseEvent(), refs: { tags: ["a", "", null] } })).toEqual([
      { key: "tags", values: ["a"] },
    ]);
  });

  it("formats values and derives stable event keys", () => {
    expect(formatValue(null)).toBe("");
    expect(formatValue(3)).toBe("3");
    expect(formatValue(["a", "b"])).toBe("a, b");
    expect(formatValue({ a: 1 })).toBe('{"a":1}');
    expect(eventKey(CONTRACT_EVENT_SAMPLES[0]!)).toBe("66666666-6666-4666-8666-666666666666");
    const noId = { ...baseEvent(), event_id: "" };
    expect(eventKey(noId)).toContain("story:");
    expect(eventKey(noId)).toContain("execution:");
    expect(eventKey({ ...noId, source: "demand" })).not.toBe(eventKey(noId));
    expect(sortEventsDescending(CONTRACT_EVENT_SAMPLES).map((event) => event.type)).toEqual([
      "delivery.merge.changed",
      "delivery.acceptance.changed",
      "delivery.progress.changed",
      "planning.release.changed",
      "planning.iteration.changed",
      "handover.accepted",
      "demand.baseline.confirmed",
    ]);

    // Ordering is (occurred_at, event_id), never `seq`; demand and execution
    // may each carry seq=1 for the same stream.
    const sameTimeDemand = {
      ...baseEvent(),
      event_id: "aaaaaaaa-0000-4000-8000-000000000001",
      source: "demand",
      stream_id: `story:${CONTRACT_STORY_ID}`,
      seq: 1,
      occurred_at: "2027-01-10T00:00:00Z",
    };
    const sameTimeExecution = {
      ...baseEvent(),
      event_id: "aaaaaaaa-0000-4000-8000-000000000002",
      source: "execution",
      stream_id: `story:${CONTRACT_STORY_ID}`,
      seq: 1,
      occurred_at: "2027-01-10T00:00:00Z",
    };
    const laterLowSeq = {
      ...baseEvent(),
      event_id: "aaaaaaaa-0000-4000-8000-000000000003",
      source: "demand",
      stream_id: `story:${CONTRACT_STORY_ID}`,
      seq: 1,
      occurred_at: "2027-01-10T00:00:00.500Z",
    };
    expect(
      sortEventsDescending([sameTimeDemand, sameTimeExecution, laterLowSeq]).map(
        (event) => event.event_id,
      ),
    ).toEqual([
      "aaaaaaaa-0000-4000-8000-000000000003",
      "aaaaaaaa-0000-4000-8000-000000000002",
      "aaaaaaaa-0000-4000-8000-000000000001",
    ]);
  });
});

function baseEvent(): CollabEvent {
  return {
    event_id: "event-1",
    tenant_id: CONTRACT_TENANT_ID,
    scope: { kind: "project", tenant_id: CONTRACT_TENANT_ID, workspace_id: CONTRACT_WORKSPACE_ID, project_id: CONTRACT_PROJECT_ID },
    source: "execution",
    stream_id: `story:${CONTRACT_STORY_ID}`,
    seq: 1,
    schema_version: "v0.1",
    type: "delivery.progress.changed",
    actor: { type: "user", id: CONTRACT_USER_ID, task_id: null },
    occurred_at: "2027-01-10T00:00:00Z",
    trace_id: "trace-1",
    refs: {},
    payload: {},
  };
}

describe("history filters (T-13-C02)", () => {
  it("normalizes date-only boundaries and RFC3339 inputs", () => {
    expect(sinceIso({ since: "" })).toBeUndefined();
    expect(sinceIso({ since: "2027-01-05" })).toBe("2027-01-05T00:00:00.000Z");
    expect(untilIso({ until: "2027-01-05" })).toBe("2027-01-05T23:59:59.999Z");
    expect(sinceIso({ since: "2027-01-05T10:30:00Z" })).toBe("2027-01-05T10:30:00.000Z");
    expect(sinceIso({ since: "not-a-date" })).toBeUndefined();
    expect(untilIso({ until: "bad" })).toBeUndefined();
  });

  it("only builds an entity server filter when both type and id are set", () => {
    expect(entityFilterValue({ entityType: "requirement", entityId: CONTRACT_REQUIREMENT_ID })).toBe(
      `requirement:${CONTRACT_REQUIREMENT_ID}`,
    );
    expect(entityFilterValue({ entityType: "requirement", entityId: " " })).toBeUndefined();
    expect(entityFilterValue({ entityType: "requirement", entityId: "partial-id" })).toBeUndefined();
    expect(entityFilterValue({ entityType: "", entityId: CONTRACT_REQUIREMENT_ID })).toBeUndefined();
    expect(isUuid(CONTRACT_REQUIREMENT_ID)).toBe(true);
    expect(isUuid("not-a-uuid")).toBe(false);
    expect(hasActiveHistoryFilters(EMPTY_HISTORY_FILTERS)).toBe(false);
    expect(activeHistoryFilterCount(EMPTY_HISTORY_FILTERS)).toBe(0);
    expect(
      activeHistoryFilterCount({
        ...EMPTY_HISTORY_FILTERS,
        entityType: "story",
        source: "execution",
        failuresOnly: true,
      }),
    ).toBe(3);
  });

  it("shares server filters with export and blocks local-only filter mismatches", () => {
    expect(historyExportBlocker(EMPTY_HISTORY_FILTERS)).toBeNull();
    expect(
      historyServerFilters({
        ...EMPTY_HISTORY_FILTERS,
        entityType: "requirement",
        entityId: CONTRACT_REQUIREMENT_ID,
        eventType: "handover.accepted",
        source: "demand",
        actorType: "user",
        actorId: CONTRACT_USER_ID,
        since: "2027-01-08",
        until: "2027-01-12",
      }),
    ).toEqual({
      entity: `requirement:${CONTRACT_REQUIREMENT_ID}`,
      type: "handover.accepted",
      source: "demand",
      actorType: "user",
      actorId: CONTRACT_USER_ID,
      since: "2027-01-08T00:00:00.000Z",
      until: "2027-01-12T23:59:59.999Z",
    });

    // Incomplete entity filters are local-only, so export must be blocked.
    expect(
      historyExportBlocker({ ...EMPTY_HISTORY_FILTERS, entityType: "requirement" }),
    ).toBe("incomplete_entity");
    expect(
      historyServerFilters({ ...EMPTY_HISTORY_FILTERS, entityType: "requirement" }).entity,
    ).toBeUndefined();
    expect(
      historyExportBlocker({ ...EMPTY_HISTORY_FILTERS, entityId: CONTRACT_REQUIREMENT_ID }),
    ).toBe("incomplete_entity");
    expect(
      historyExportBlocker({
        ...EMPTY_HISTORY_FILTERS,
        entityType: "requirement",
        entityId: "partial-id",
      }),
    ).toBe("incomplete_entity");

    // Actor IDs that are not UUIDs are local-only too.
    expect(
      historyExportBlocker({ ...EMPTY_HISTORY_FILTERS, actorId: "partial-actor" }),
    ).toBe("invalid_actor_id");
    expect(historyServerFilters({ ...EMPTY_HISTORY_FILTERS, actorId: "partial-actor" }).actorId).toBeUndefined();

    // A non-failure type combined with failures-only has an empty intersection.
    expect(
      historyExportBlocker({
        ...EMPTY_HISTORY_FILTERS,
        eventType: "delivery.merge.changed",
        failuresOnly: true,
      }),
    ).toBe("empty_failure_intersection");
    expect(
      historyExportBlocker({
        ...EMPTY_HISTORY_FILTERS,
        eventType: "sync.failed",
        failuresOnly: true,
      }),
    ).toBeNull();
    expect(
      historyServerFilters({ ...EMPTY_HISTORY_FILTERS, failuresOnly: true }).type,
    ).toBe(COLLAB_FAILURE_EVENT_TYPES.join(","));
  });

  it("handles comma-separated event type lists consistently across filtering and export", () => {
    expect(eventTypeList(" sync.failed, agent.failed ,, sync.failed ")).toEqual([
      "sync.failed",
      "agent.failed",
    ]);
    const multi = {
      ...EMPTY_HISTORY_FILTERS,
      eventType: "sync.failed, agent.failed",
    };
    expect(historyServerFilters(multi).type).toBe("sync.failed,agent.failed");
    expect(historyExportBlocker({ ...multi, failuresOnly: true })).toBeNull();
    expect(
      historyExportBlocker({
        ...EMPTY_HISTORY_FILTERS,
        eventType: "sync.failed, delivery.merge.changed",
        failuresOnly: true,
      }),
    ).toBe("empty_failure_intersection");

    const all = [...CONTRACT_EVENT_SAMPLES, ...CONTRACT_FAILURE_EVENT_SAMPLES];
    expect(
      filterCollabEvents(all, {
        ...EMPTY_HISTORY_FILTERS,
        eventType: "handover.accepted,sync.failed",
      }).map((event) => event.type),
    ).toEqual(["handover.accepted", "sync.failed"]);
    expect(
      filterCollabEvents(all, {
        ...EMPTY_HISTORY_FILTERS,
        eventType: "handover.accepted,sync.failed",
        failuresOnly: true,
      }).map((event) => event.type),
    ).toEqual(["sync.failed"]);
  });

  it("filters events by entity, source, actor, type, date range and failure flag", () => {
    const all = [...CONTRACT_EVENT_SAMPLES, ...CONTRACT_FAILURE_EVENT_SAMPLES];
    expect(filterCollabEvents(all, EMPTY_HISTORY_FILTERS)).toHaveLength(all.length);

    const requirementOnly = filterCollabEvents(all, {
      ...EMPTY_HISTORY_FILTERS,
      entityType: "requirement",
      entityId: CONTRACT_REQUIREMENT_ID,
    });
    expect(requirementOnly.map((event) => event.type)).toEqual([
      "demand.baseline.confirmed",
      "handover.accepted",
      "delivery.progress.changed",
      "delivery.acceptance.changed",
      "delivery.progress.changed",
      "delivery.progress.changed",
    ]);

    expect(
      filterCollabEvents(all, { ...EMPTY_HISTORY_FILTERS, source: "execution" }).every(
        (event) => event.source === "execution",
      ),
    ).toBe(true);
    expect(
      filterCollabEvents(all, { ...EMPTY_HISTORY_FILTERS, actorType: "agent" }).every(
        (event) => event.actor.type === "agent",
      ),
    ).toBe(true);
    expect(
      filterCollabEvents(all, { ...EMPTY_HISTORY_FILTERS, actorType: "user", actorId: CONTRACT_USER_ID }),
    ).toHaveLength(5);
    expect(
      filterCollabEvents(all, { ...EMPTY_HISTORY_FILTERS, eventType: "handover.accepted" }),
    ).toHaveLength(1);
    expect(
      filterCollabEvents(all, { ...EMPTY_HISTORY_FILTERS, since: "2027-01-08", until: "2027-01-12" }),
    ).toHaveLength(4);
    expect(
      filterCollabEvents(all, { ...EMPTY_HISTORY_FILTERS, entityType: "story" }).map(
        (event) => event.actor.type,
      ),
    ).toEqual(["agent", "agent", "agent"]);
    // Entity matches also come from refs (server `eventMatchesEntity`), even
    // when the event stream belongs to another entity type.
    const refHit = {
      ...baseEvent(),
      event_id: "ref-hit",
      stream_id: `handover:${CONTRACT_HANDOVER_ID}`,
      refs: { requirement_id: CONTRACT_REQUIREMENT_ID },
      occurred_at: "2027-02-01T00:00:00Z",
    };
    expect(
      filterCollabEvents([refHit], {
        ...EMPTY_HISTORY_FILTERS,
        entityType: "requirement",
        entityId: CONTRACT_REQUIREMENT_ID,
      }),
    ).toEqual([refHit]);
    expect(
      filterCollabEvents(all, { ...EMPTY_HISTORY_FILTERS, failuresOnly: true }).map((event) =>
        failureKind(event),
      ),
    ).toEqual(["sync_failed", "role_unmapped", "agent_failed"]);
  });

  it("derives unique event types and actors for filter options", () => {
    const all = [...CONTRACT_EVENT_SAMPLES, ...CONTRACT_FAILURE_EVENT_SAMPLES];
    expect(uniqueEventTypes(all, "agent.blocked")).toContain("agent.blocked");
    expect(uniqueEventTypes(all)).toEqual(expect.arrayContaining(["sync.failed", "handover.accepted"]));
    expect(uniqueActors(all)).toEqual([
      { type: "user", id: CONTRACT_USER_ID },
      { type: "agent", id: CONTRACT_AGENT_ID },
      { type: "system", id: "" },
    ]);
  });
});

describe("context pack helpers (T-13-C03)", () => {
  it("maps ref kinds to semantic sections", () => {
    expect(contextSectionFor("requirement")).toBe("requirement");
    expect(contextSectionFor("baseline")).toBe("requirement");
    expect(contextSectionFor("solutions")).toBe("solution");
    expect(contextSectionFor("acceptance_criteria")).toBe("acceptance");
    expect(contextSectionFor("decisions")).toBe("decision");
    expect(contextSectionFor("handovers")).toBe("handover");
    expect(contextSectionFor("evidence")).toBe("evidence");
    expect(contextSectionFor("test_evidence")).toBe("evidence");
    expect(contextSectionFor("custom")).toBe("other");
  });

  it("normalizes contract refs, relations and principal fields", () => {
    const refs = normalizeContextRefs(CONTRACT_CONTEXT_SAMPLE.refs);
    expect(refs).toHaveLength(6);
    expect(refs.find((row) => row.section === "requirement")).toMatchObject({
      kind: "requirement_background",
      label: "Add audit export",
      id: CONTRACT_REQUIREMENT_ID,
    });
    expect(refs.find((row) => row.section === "solution")).toMatchObject({
      kind: "solution_version",
      id: CONTRACT_FILE_ID,
      label: "Export pipeline",
    });
    expect(refs.find((row) => row.section === "acceptance")).toMatchObject({
      label: "Stage output passes review",
      id: CONTRACT_ACCEPTANCE_ID,
    });
    expect(refs.find((row) => row.section === "decision")?.id).toBe(
      "88888888-8888-4888-8888-888888888888",
    );
    expect(refs.find((row) => row.section === "handover")?.id).toBe(CONTRACT_HANDOVER_ID);
    expect(refs.find((row) => row.section === "evidence")?.id).toBe(CONTRACT_FILE_ID);

    const relations = normalizeContextRelations(CONTRACT_CONTEXT_SAMPLE.relations);
    expect(relations).toHaveLength(2);
    expect(relations[0]).toMatchObject({
      type: "implemented_by",
      source: CONTRACT_REQUIREMENT_ID,
      sourceKind: "requirement",
      target: CONTRACT_FILE_ID,
      targetKind: "solution",
      validFrom: "2027-01-01T00:00:00Z",
      validTo: "",
    });
    expect(relations[1]).toMatchObject({
      type: "verified_by",
      source: CONTRACT_REQUIREMENT_ID,
      target: CONTRACT_ACCEPTANCE_ID,
    });
    expect(relations[0]?.fields).toEqual(
      expect.arrayContaining([
        { key: "rev", value: "1" },
        { key: "created_by", value: CONTRACT_USER_ID },
      ]),
    );
    expect(relations[0]?.fields.some((field) => field.key === "src_id")).toBe(false);

    const principal = contextPrincipalFields(CONTRACT_CONTEXT_SAMPLE.principal);
    expect(principal).toEqual(
      expect.arrayContaining([
        { key: "actor_type", value: "agent" },
        { key: "actor_id", value: CONTRACT_AGENT_ID },
        { key: "task_id", value: CONTRACT_TASK_ID },
      ]),
    );
  });

  it("normalizes array refs and map relations, and tolerates empty input", () => {
    const arrayRefs = normalizeContextRefs([
      { kind: "solution", id: "s1", title: "Solution A", version: 2 },
      "plain-ref",
      null,
    ]);
    expect(arrayRefs).toHaveLength(2);
    expect(arrayRefs[0]).toMatchObject({
      section: "solution",
      kind: "solution",
      id: "s1",
      label: "Solution A",
    });
    expect(arrayRefs[1]).toMatchObject({ section: "other", label: "plain-ref" });

    const mapRelations = normalizeContextRelations({
      blocks: [
        { source_id: "a", target_id: "b", valid_from: "2027-01-01T00:00:00Z" },
        "raw-target",
      ],
      depends_on: { from: "b", to: "c", label: "dep" },
    });
    expect(mapRelations.map((row) => row.type)).toEqual(["blocks", "blocks", "depends_on"]);
    expect(mapRelations[0]).toMatchObject({ source: "a", target: "b" });
    expect(mapRelations[2]).toMatchObject({ source: "b", target: "c" });
    expect(mapRelations[2]?.fields).toEqual(expect.arrayContaining([{ key: "label", value: "dep" }]));

    expect(normalizeContextRefs(null)).toEqual([]);
    expect(normalizeContextRefs(undefined)).toEqual([]);
    expect(normalizeContextRelations(null)).toEqual([]);
    expect(normalizeContextRefs("")).toEqual([]);
  });

  it("normalizes as_of values to UTC RFC3339", () => {
    expect(asOfIso("")).toBeUndefined();
    expect(asOfIso("  ")).toBeUndefined();
    expect(asOfIso("2027-01-08")).toBe("2027-01-08T23:59:59.999Z");
    // RFC3339 instants on the same day stay distinct (only pure dates expand).
    expect(asOfIso("2027-01-08T09:00:00Z")).toBe("2027-01-08T09:00:00.000Z");
    expect(asOfIso("2027-01-08T17:00:00Z")).toBe("2027-01-08T17:00:00.000Z");
    expect(asOfIso("2027-01-08T17:00:00+08:00")).toBe("2027-01-08T09:00:00.000Z");
    // Sub-millisecond precision is preserved (RFC3339Nano).
    expect(asOfIso("2027-01-08T09:00:00.123100Z")).toBe("2027-01-08T09:00:00.123100Z");
    expect(asOfIso("2027-01-08T09:00:00.123900Z")).toBe("2027-01-08T09:00:00.123900Z");
    expect(asOfIso("2027-01-08T17:00:00.123100+08:00")).toBe(
      "2027-01-08T09:00:00.123100Z",
    );
    expect(asOfIso("not-a-date")).toBe("not-a-date");
  });
});

describe("collab API contract (v0.1)", () => {
  it("builds scope and documented server filter query params for /events", () => {
    const params = buildEventsParams({
      tenantId: CONTRACT_TENANT_ID,
      workspaceId: CONTRACT_WORKSPACE_ID,
      projectId: CONTRACT_PROJECT_ID,
      entity: `requirement:${CONTRACT_REQUIREMENT_ID}`,
      type: "delivery.progress.changed",
      source: "execution",
      actorType: "agent",
      actorId: CONTRACT_AGENT_ID,
      taskId: CONTRACT_TASK_ID,
      failureKind: "sync_failed",
      since: "2027-01-01T00:00:00.000Z",
      until: "2027-01-31T23:59:59.999Z",
      cursor: "cursor-1",
      limit: 50,
      format: "json",
    });
    expect(params.get("scope_kind")).toBe("project");
    expect(params.get("tenant_id")).toBe(CONTRACT_TENANT_ID);
    expect(params.get("workspace_id")).toBe(CONTRACT_WORKSPACE_ID);
    expect(params.get("project_id")).toBe(CONTRACT_PROJECT_ID);
    expect(params.get("entity")).toBe(`requirement:${CONTRACT_REQUIREMENT_ID}`);
    expect(params.get("type")).toBe("delivery.progress.changed");
    expect(params.get("source")).toBe("execution");
    expect(params.get("actor_type")).toBe("agent");
    expect(params.get("actor_id")).toBe(CONTRACT_AGENT_ID);
    expect(params.get("task_id")).toBe(CONTRACT_TASK_ID);
    expect(params.get("failure_kind")).toBe("sync_failed");
    expect(params.get("since")).toBe("2027-01-01T00:00:00.000Z");
    expect(params.get("until")).toBe("2027-01-31T23:59:59.999Z");
    expect(params.get("cursor")).toBe("cursor-1");
    expect(params.get("limit")).toBe("50");
    expect(params.get("format")).toBe("json");
    expect(params.get("actorType")).toBeNull();

    expect(buildEventsParams({ workspaceId: CONTRACT_WORKSPACE_ID }).get("scope_kind")).toBe(
      "workspace",
    );
    expect(buildEventsParams({ tenantId: CONTRACT_TENANT_ID }).get("scope_kind")).toBe("tenant");
    expect(buildEventsParams({ workspaceId: "  ", tenantId: "" }).toString()).toBe("");
    expect(buildEventsParams({ workspaceId: CONTRACT_WORKSPACE_ID, projectId: CONTRACT_PROJECT_ID }).get("scope_kind")).toBe(
      "project",
    );
  });

  it("builds audit and context query params", () => {
    const audit = buildAuditParams({
      workspaceId: CONTRACT_WORKSPACE_ID,
      category: "collab",
      action: "sync.retry",
      actionPrefix: "sync.",
      actorType: "agent",
      actorId: CONTRACT_AGENT_ID,
      targetType: "sync",
      targetId: CONTRACT_ITERATION_ID,
      result: "failure",
      reasonCode: "SYNC_UNAVAILABLE",
      from: "2027-01-01T00:00:00.000Z",
      to: "2027-01-31T23:59:59.999Z",
      cursor: "c2",
      limit: 20,
    });
    expect(Object.fromEntries(audit.entries())).toEqual({
      scope_kind: "workspace",
      workspace_id: CONTRACT_WORKSPACE_ID,
      category: "collab",
      action: "sync.retry",
      action_prefix: "sync.",
      actor_type: "agent",
      actor_id: CONTRACT_AGENT_ID,
      target_type: "sync",
      target_id: CONTRACT_ITERATION_ID,
      result: "failure",
      reason_code: "SYNC_UNAVAILABLE",
      from: "2027-01-01T00:00:00.000Z",
      to: "2027-01-31T23:59:59.999Z",
      cursor: "c2",
      limit: "20",
    });

    const context = buildContextParams({
      workspaceId: CONTRACT_WORKSPACE_ID,
      taskId: CONTRACT_TASK_ID,
      asOf: "2027-01-08T23:59:59.999Z",
    });
    expect(Object.fromEntries(context.entries())).toEqual({
      scope_kind: "workspace",
      workspace_id: CONTRACT_WORKSPACE_ID,
      task_id: CONTRACT_TASK_ID,
      as_of: "2027-01-08T23:59:59.999Z",
    });
  });

  it("lists events from the contract wire sample and forwards cursor + signal", async () => {
    const fetchMock = vi.fn(async () => Response.json(CONTRACT_EVENT_LIST_WIRE));
    vi.stubGlobal("fetch", fetchMock);
    setApiInstance(new ApiClient("https://api.example.test"));
    const controller = new AbortController();

    const result = await collabApi.listEvents(
      {
        ...API_SCOPE,
        entity: `requirement:${CONTRACT_REQUIREMENT_ID}`,
        since: "2027-01-01T00:00:00.000Z",
        cursor: "cursor-1",
        limit: 50,
      },
      { signal: controller.signal },
    );

    expect(result.items).toHaveLength(7);
    expect(result.items[0]?.event_id).toBe("66666666-6666-4666-8666-666666666666");
    expect(result.next_cursor).toBe(CONTRACT_EVENT_LIST_WIRE.next_cursor);
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    const parsed = new URL(url);
    expect(parsed.pathname).toBe("/api/collab/v1/events");
    expect(parsed.searchParams.get("scope_kind")).toBe("project");
    expect(parsed.searchParams.get("workspace_id")).toBe(CONTRACT_WORKSPACE_ID);
    expect(parsed.searchParams.get("project_id")).toBe(CONTRACT_PROJECT_ID);
    expect(parsed.searchParams.get("entity")).toBe(`requirement:${CONTRACT_REQUIREMENT_ID}`);
    expect(parsed.searchParams.get("cursor")).toBe("cursor-1");
    expect(parsed.searchParams.get("limit")).toBe("50");
    expect(init.signal).toBe(controller.signal);
  });

  it("normalizes wrapped and bare list responses, and falls back on malformed payloads", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        Response.json({ data: { items: CONTRACT_EVENT_SAMPLES.slice(0, 1), next_cursor: "n1" }, trace_id: "outer-trace" }),
      )
      .mockResolvedValueOnce(Response.json(CONTRACT_EVENT_SAMPLES.slice(0, 2)))
      .mockResolvedValueOnce(Response.json(null));
    vi.stubGlobal("fetch", fetchMock);
    setApiInstance(new ApiClient("https://api.example.test"));

    const wrapped = await collabApi.listEvents(SCOPE);
    expect(wrapped.items).toHaveLength(1);
    expect(wrapped.next_cursor).toBe("n1");
    expect(wrapped.trace_id).toBe("outer-trace");

    const bare = await collabApi.listEvents(SCOPE);
    expect(bare.items).toHaveLength(2);
    expect(bare.next_cursor).toBeNull();

    const malformed = await collabApi.listEvents(SCOPE);
    expect(malformed).toEqual(EMPTY_EVENT_LIST);
  });

  it("requests CSV exports and exposes X-Export-Truncated and trace metadata", async () => {
    const blob = new Blob(["event_id,type\n"], { type: "text/csv" });
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(blob, {
          status: 200,
          headers: {
            "content-type": "text/csv",
            "X-Export-Truncated": "true",
            "X-Trace-ID": "trace-export-1",
          },
        }),
      )
      .mockResolvedValueOnce(
        new Response(blob, {
          status: 200,
          headers: { "content-type": "text/csv", "X-Trace-ID": "trace-export-2" },
        }),
      );
    vi.stubGlobal("fetch", fetchMock);
    setApiInstance(new ApiClient("https://api.example.test"));

    const eventsResult = await collabApi.exportEventsCsv({
      ...API_SCOPE,
      entity: `release:${"11111111-1111-4111-8111-111111111111"}`,
      since: "2027-01-01T00:00:00.000Z",
    });
    expect(await eventsResult.blob.text()).toContain("event_id,type");
    expect(eventsResult.truncated).toBe(true);
    expect(eventsResult.traceId).toBe("trace-export-1");
    const eventsUrl = new URL((fetchMock.mock.calls[0] as unknown as [string])[0]);
    expect(eventsUrl.pathname).toBe("/api/collab/v1/events");
    expect(eventsUrl.searchParams.get("format")).toBe("csv");
    expect(eventsUrl.searchParams.get("scope_kind")).toBe("project");
    expect(eventsUrl.searchParams.get("entity")).toContain("release:");

    const auditResult = await collabApi.exportAuditCsv({
      ...API_SCOPE,
      category: "collab",
      result: "denied",
    });
    expect(await auditResult.blob.text()).toContain("event_id,type");
    expect(auditResult.truncated).toBe(false);
    expect(auditResult.traceId).toBe("trace-export-2");
    const auditUrl = new URL((fetchMock.mock.calls[1] as unknown as [string])[0]);
    expect(auditUrl.pathname).toBe("/api/collab/v1/audit/export");
    expect(auditUrl.searchParams.get("category")).toBe("collab");
    expect(auditUrl.searchParams.get("result")).toBe("denied");
  });

  it("lists audit records and unwraps the context pack response", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(Response.json(CONTRACT_AUDIT_LIST_WIRE))
      .mockResolvedValueOnce(Response.json(CONTRACT_CONTEXT_WIRE))
      .mockResolvedValueOnce(Response.json(CONTRACT_CONTEXT_SAMPLE))
      .mockResolvedValueOnce(Response.json(null));
    vi.stubGlobal("fetch", fetchMock);
    setApiInstance(new ApiClient("https://api.example.test"));

    const audit = await collabApi.listAudit({
      ...API_SCOPE,
      category: "collab",
      actionPrefix: "sync.",
      actorType: "agent",
      result: "failure",
      from: "2027-01-01T00:00:00.000Z",
      to: "2027-01-31T23:59:59.999Z",
    });
    expect(audit.items).toHaveLength(6);
    const auditUrl = new URL((fetchMock.mock.calls[0] as unknown as [string])[0]);
    expect(auditUrl.pathname).toBe("/api/collab/v1/audit");
    expect(auditUrl.searchParams.get("scope_kind")).toBe("project");
    expect(auditUrl.searchParams.get("action_prefix")).toBe("sync.");
    expect(auditUrl.searchParams.get("actor_type")).toBe("agent");
    expect(auditUrl.searchParams.get("result")).toBe("failure");

    const wrappedContext = await collabApi.getContext({
      ...API_SCOPE,
      taskId: CONTRACT_TASK_ID,
      asOf: "2027-01-08T23:59:59.999Z",
    });
    expect(wrappedContext.valid_at).toBe("2027-01-08T09:00:00Z");
    expect(wrappedContext.task_id).toBeNull();
    expect(wrappedContext.principal.actor_id).toBe(CONTRACT_AGENT_ID);
    const contextUrl = new URL((fetchMock.mock.calls[1] as unknown as [string])[0]);
    expect(contextUrl.pathname).toBe("/api/collab/v1/context");
    expect(contextUrl.searchParams.get("task_id")).toBe(CONTRACT_TASK_ID);
    expect(contextUrl.searchParams.get("as_of")).toBe("2027-01-08T23:59:59.999Z");

    const bareContext = await collabApi.getContext({ ...API_SCOPE, taskId: CONTRACT_TASK_ID });
    expect(bareContext.principal.actor_id).toBe(CONTRACT_AGENT_ID);

    const malformed = await collabApi.getContext(SCOPE);
    expect(malformed).toEqual(EMPTY_CONTEXT_PACK);
  });
});

describe("collab query keys and options", () => {
  it("scopes cache keys by workspace, tenant and project, and normalizes inputs", () => {
    expect(collabKeys.events(SCOPE, { entity: "  requirement:r1  ", since: " 2027-01-01 " })).toEqual([
      "collab",
      CONTRACT_WORKSPACE_ID,
      "events",
      CONTRACT_WORKSPACE_ID,
      CONTRACT_TENANT_ID,
      CONTRACT_PROJECT_ID,
      {
        entity: "requirement:r1",
        type: undefined,
        source: undefined,
        actorType: undefined,
        actorId: undefined,
        taskId: undefined,
        failureKind: undefined,
        since: "2027-01-01",
        until: undefined,
        limit: undefined,
      },
    ]);
    expect(collabKeys.events(SCOPE)[3]).toBe(CONTRACT_WORKSPACE_ID);
    expect(collabKeys.events({ wsId: "ws-other" })).toContain("__none__");
    expect(collabKeys.audit(SCOPE, { action: " sync.retry ", limit: 20 })).toContainEqual({
      category: undefined,
      action: "sync.retry",
      actionPrefix: undefined,
      actorType: undefined,
      actorId: undefined,
      targetType: undefined,
      targetId: undefined,
      result: undefined,
      reasonCode: undefined,
      from: undefined,
      to: undefined,
      limit: 20,
    });
    expect(collabKeys.context(SCOPE, { taskId: " t1 ", asOf: " 2027-01-01 " })).toContainEqual({
      taskId: "t1",
      asOf: "2027-01-01",
    });
  });

  it("derives infinite query options with cursor pagination and no retry", () => {
    const events = collabEventsInfiniteOptions(SCOPE, { entity: "story:s1", limit: 50 });
    expect(events.initialPageParam).toBeNull();
    expect(events.retry).toBe(false);
    expect(events.getNextPageParam?.({ items: [], next_cursor: "cursor-2", trace_id: null }, [], null, [])).toBe(
      "cursor-2",
    );
    expect(events.getNextPageParam?.({ items: [], next_cursor: null, trace_id: null }, [], null, [])).toBeUndefined();

    const audit = collabAuditInfiniteOptions(SCOPE, { category: "collab" });
    expect(audit.retry).toBe(false);
    expect(audit.getNextPageParam?.({ items: [], next_cursor: "", trace_id: null }, [], null, [])).toBeUndefined();

    const context = collabContextOptions(SCOPE, { taskId: CONTRACT_TASK_ID });
    expect(context.retry).toBe(false);
  });

  it("translates view inputs into API queries", () => {
    expect(
      collabEventsQueryFromServerFilters(SCOPE, {
        entity: " requirement:r1 ",
        type: " delivery.progress.changed ",
        source: " execution ",
        actorType: " agent ",
        actorId: ` ${CONTRACT_AGENT_ID} `,
        since: "2027-01-01T00:00:00.000Z",
        until: "2027-01-31T23:59:59.999Z",
        limit: 50,
      }),
    ).toEqual({
      ...API_SCOPE,
      entity: "requirement:r1",
      type: "delivery.progress.changed",
      source: "execution",
      actorType: "agent",
      actorId: CONTRACT_AGENT_ID,
      taskId: undefined,
      failureKind: undefined,
      since: "2027-01-01T00:00:00.000Z",
      until: "2027-01-31T23:59:59.999Z",
      limit: 50,
    });
    expect(
      collabAuditQueryFromInput(SCOPE, {
        actionPrefix: " audit.export ",
        actorId: CONTRACT_AGENT_ID,
        from: "2027-01-01T00:00:00.000Z",
      }),
    ).toMatchObject({
      ...API_SCOPE,
      actionPrefix: "audit.export",
      actorId: CONTRACT_AGENT_ID,
      from: "2027-01-01T00:00:00.000Z",
    });
  });
});
