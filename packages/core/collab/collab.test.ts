// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "../api";
import {
  COLLAB_ENTITY_TYPES,
  EMPTY_CONTEXT_PACK,
  EMPTY_EVENT_LIST,
  CONTRACT_ACCEPTANCE_ID,
  CONTRACT_AGENT_ID,
  CONTRACT_AUDIT_LIST_WIRE,
  CONTRACT_AUDIT_SAMPLES,
  CONTRACT_BASELINE_ID,
  CONTRACT_CONTEXT_SAMPLE,
  CONTRACT_CONTEXT_WIRE,
  CONTRACT_EPIC_ID,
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
  contextPrincipalFields,
  contextSectionFor,
  entityFilterValue,
  eventActorTypeKey,
  eventCategory,
  eventKey,
  eventSourceKey,
  eventTypeKey,
  extractEventChanges,
  extractEventEvidence,
  extractEventRefs,
  failureKind,
  filterCollabEvents,
  formatValue,
  hasActiveHistoryFilters,
  activeHistoryFilterCount,
  isFailureEvent,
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
    expect(pack.task_id).toBe(CONTRACT_TASK_ID);
    expect(pack.principal.id).toBe(CONTRACT_AGENT_ID);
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
    expect(eventTypeKey("sync.failed")).toBe("syncFailed");
    expect(eventTypeKey("future.event")).toBeNull();
    expect(eventCategory("demand.baseline.confirmed")).toBe("baseline");
    expect(eventCategory("handover.accepted")).toBe("handover");
    expect(eventCategory("planning.iteration.changed")).toBe("planning");
    expect(eventCategory("delivery.merge.changed")).toBe("delivery");
    expect(eventCategory("sync.failed")).toBe("failure");
    expect(eventCategory("future.event")).toBe("other");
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
    expect(failureKind({ ...base, payload: { reason_code: "ROLE_UNMAPPED" } })).toBe(
      "role_unmapped",
    );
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
    expect(sortEventsDescending(CONTRACT_EVENT_SAMPLES).map((event) => event.type)).toEqual([
      "delivery.merge.changed",
      "delivery.acceptance.changed",
      "delivery.progress.changed",
      "planning.release.changed",
      "planning.iteration.changed",
      "handover.accepted",
      "demand.baseline.confirmed",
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
    expect(entityFilterValue({ entityType: "", entityId: CONTRACT_REQUIREMENT_ID })).toBeUndefined();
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
    expect(refs.find((row) => row.section === "requirement")).toMatchObject({
      kind: "requirement",
      label: "Add audit export",
      id: CONTRACT_REQUIREMENT_ID,
    });
    expect(refs.find((row) => row.section === "solution")).toMatchObject({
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
      type: "story_in_epic",
      source: CONTRACT_STORY_ID,
      target: CONTRACT_EPIC_ID,
      validFrom: "2027-01-01T00:00:00Z",
      validTo: "",
    });
    expect(relations[0]?.fields).toEqual(
      expect.arrayContaining([{ key: "source_version", value: "1" }]),
    );

    const principal = contextPrincipalFields(CONTRACT_CONTEXT_SAMPLE.principal);
    expect(principal).toEqual(
      expect.arrayContaining([
        { key: "type", value: "agent" },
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
    expect(asOfIso("2027-01-08T09:00:00Z")).toBe("2027-01-08T09:00:00.000Z");
    expect(asOfIso("not-a-date")).toBe("not-a-date");
  });
});

describe("collab API contract (v0.1)", () => {
  it("builds scope and filter query params for /events without undocumented filters", () => {
    const params = buildEventsParams({
      tenantId: CONTRACT_TENANT_ID,
      workspaceId: CONTRACT_WORKSPACE_ID,
      projectId: CONTRACT_PROJECT_ID,
      entity: `requirement:${CONTRACT_REQUIREMENT_ID}`,
      since: "2027-01-01T00:00:00.000Z",
      cursor: "cursor-1",
      limit: 50,
      format: "json",
      // Extra UI-only filters must not leak into the contract query.
      ...({ actorType: "agent", source: "execution" } as object),
    });
    expect(params.get("scope_kind")).toBe("project");
    expect(params.get("tenant_id")).toBe(CONTRACT_TENANT_ID);
    expect(params.get("workspace_id")).toBe(CONTRACT_WORKSPACE_ID);
    expect(params.get("project_id")).toBe(CONTRACT_PROJECT_ID);
    expect(params.get("entity")).toBe(`requirement:${CONTRACT_REQUIREMENT_ID}`);
    expect(params.get("since")).toBe("2027-01-01T00:00:00.000Z");
    expect(params.get("cursor")).toBe("cursor-1");
    expect(params.get("limit")).toBe("50");
    expect(params.get("format")).toBe("json");
    expect(params.get("actorType")).toBeNull();
    expect(params.get("actor_type")).toBeNull();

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
      actorType: "agent",
      actorId: CONTRACT_AGENT_ID,
      targetType: "sync",
      targetId: CONTRACT_ITERATION_ID,
      result: "failed",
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
      actor_type: "agent",
      actor_id: CONTRACT_AGENT_ID,
      target_type: "sync",
      target_id: CONTRACT_ITERATION_ID,
      result: "failed",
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

  it("requests CSV exports from the documented endpoints and returns blobs", async () => {
    const blob = new Blob(["event_id,type\n"], { type: "text/csv" });
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(blob, { status: 200, headers: { "content-type": "text/csv" } }))
      .mockResolvedValueOnce(new Response(blob, { status: 200, headers: { "content-type": "text/csv" } }));
    vi.stubGlobal("fetch", fetchMock);
    setApiInstance(new ApiClient("https://api.example.test"));

    const eventsBlob = await collabApi.exportEventsCsv({
      ...API_SCOPE,
      entity: `release:${"11111111-1111-4111-8111-111111111111"}`,
      since: "2027-01-01T00:00:00.000Z",
    });
    expect(await eventsBlob.text()).toContain("event_id,type");
    const eventsUrl = new URL((fetchMock.mock.calls[0] as unknown as [string])[0]);
    expect(eventsUrl.pathname).toBe("/api/collab/v1/events");
    expect(eventsUrl.searchParams.get("format")).toBe("csv");
    expect(eventsUrl.searchParams.get("scope_kind")).toBe("project");
    expect(eventsUrl.searchParams.get("entity")).toContain("release:");

    const auditBlob = await collabApi.exportAuditCsv({
      ...API_SCOPE,
      category: "collab",
      result: "denied",
    });
    expect(await auditBlob.text()).toContain("event_id,type");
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
      actorType: "agent",
      result: "failed",
      from: "2027-01-01T00:00:00.000Z",
      to: "2027-01-31T23:59:59.999Z",
    });
    expect(audit.items).toHaveLength(6);
    const auditUrl = new URL((fetchMock.mock.calls[0] as unknown as [string])[0]);
    expect(auditUrl.pathname).toBe("/api/collab/v1/audit");
    expect(auditUrl.searchParams.get("scope_kind")).toBe("project");
    expect(auditUrl.searchParams.get("actor_type")).toBe("agent");
    expect(auditUrl.searchParams.get("result")).toBe("failed");

    const wrappedContext = await collabApi.getContext({
      ...API_SCOPE,
      taskId: CONTRACT_TASK_ID,
      asOf: "2027-01-08T23:59:59.999Z",
    });
    expect(wrappedContext.valid_at).toBe("2027-01-08T09:00:00Z");
    expect(wrappedContext.task_id).toBe(CONTRACT_TASK_ID);
    const contextUrl = new URL((fetchMock.mock.calls[1] as unknown as [string])[0]);
    expect(contextUrl.pathname).toBe("/api/collab/v1/context");
    expect(contextUrl.searchParams.get("task_id")).toBe(CONTRACT_TASK_ID);
    expect(contextUrl.searchParams.get("as_of")).toBe("2027-01-08T23:59:59.999Z");

    const bareContext = await collabApi.getContext({ ...API_SCOPE, taskId: CONTRACT_TASK_ID });
    expect(bareContext.principal.id).toBe(CONTRACT_AGENT_ID);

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
      { entity: "requirement:r1", since: "2027-01-01", limit: undefined },
    ]);
    expect(collabKeys.events(SCOPE)[3]).toBe(CONTRACT_WORKSPACE_ID);
    expect(collabKeys.events({ wsId: "ws-other" })).toContain("__none__");
    expect(collabKeys.audit(SCOPE, { action: " sync.retry ", limit: 20 })).toContainEqual({
      category: undefined,
      action: "sync.retry",
      actorType: undefined,
      actorId: undefined,
      targetType: undefined,
      targetId: undefined,
      result: undefined,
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
        since: "2027-01-01T00:00:00.000Z",
        limit: 50,
      }),
    ).toEqual({
      ...API_SCOPE,
      entity: "requirement:r1",
      since: "2027-01-01T00:00:00.000Z",
      limit: 50,
    });
    expect(
      collabAuditQueryFromInput(SCOPE, {
        action: " audit.export ",
        actorId: CONTRACT_AGENT_ID,
        from: "2027-01-01T00:00:00.000Z",
      }),
    ).toMatchObject({
      ...API_SCOPE,
      action: "audit.export",
      actorId: CONTRACT_AGENT_ID,
      from: "2027-01-01T00:00:00.000Z",
    });
  });
});
