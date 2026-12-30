// @vitest-environment node
import { afterAll, describe, expect, it } from "vitest";
import { ApiClient, setApiInstance } from "../../api";
import type { ApiError } from "../../api/errors";
import {
  collabApi,
  collabEventsQueryFromServerFilters,
  collabAuditQueryFromInput,
  buildEventsParams,
  extractEventCorrection,
  normalizeContextRefs,
  normalizeContextRelations,
  type CollabExportResult,
  type CollabScope,
} from "./index";

/**
 * Real-HTTP integration coverage for T-13b against a running T-13a server.
 *
 * Skipped unless all required env vars are set. Run against an isolated local
 * backend seeded with synthetic data; never point this at production.
 *
 *   COLLAB_INTEGRATION_BASE_URL=http://127.0.0.1:18080 \
 *   COLLAB_INTEGRATION_ADMIN_TOKEN=... \
 *   COLLAB_INTEGRATION_MEMBER_TOKEN=... \
 *   COLLAB_INTEGRATION_TENANT_ID=... \
 *   COLLAB_INTEGRATION_WORKSPACE_ID=... \
 *   pnpm --filter @multica/core exec vitest run collab/collab.integration.test.ts
 */

const BASE_URL = process.env.COLLAB_INTEGRATION_BASE_URL?.trim() ?? "";
const ADMIN_TOKEN = process.env.COLLAB_INTEGRATION_ADMIN_TOKEN?.trim() ?? "";
const MEMBER_TOKEN = process.env.COLLAB_INTEGRATION_MEMBER_TOKEN?.trim() ?? "";
const TENANT_ID = process.env.COLLAB_INTEGRATION_TENANT_ID?.trim() ?? "";
const WORKSPACE_ID = process.env.COLLAB_INTEGRATION_WORKSPACE_ID?.trim() ?? "";
const TASK_ID = process.env.COLLAB_INTEGRATION_TASK_ID?.trim() || "ffffffff-ffff-4fff-8fff-ffffffffffff";
const REQUIREMENT_ID =
  process.env.COLLAB_INTEGRATION_REQUIREMENT_ID?.trim() || "11111111-1111-4111-8111-111111111111";
const PRIVATE_REQUIREMENT_ID =
  process.env.COLLAB_INTEGRATION_PRIVATE_REQUIREMENT_ID?.trim() || "10101010-1010-4010-8010-101010101010";
const PRIVATE_EVIDENCE_ID =
  process.env.COLLAB_INTEGRATION_PRIVATE_EVIDENCE_ID?.trim() || "70707070-7070-4070-8070-707070707070";
const EVIDENCE_T1 = "77777777-7777-4777-8777-777777777771";
const EVIDENCE_T2 = "77777777-7777-4777-8777-777777777772";
const DECISION_ID = "88888888-8888-4888-8888-888888888888";
const STORY_ID = "99999999-9999-4999-8999-999999999999";
const CORRECTION_IDS = ["e13b0001-0000-4000-8000-000000000005", "e13b0001-0000-4000-8000-000000000006"];
const PRIVATE_EVENT_ID = "e13b0001-0000-4000-8000-000000000023";
const T1 = "2026-12-27T23:59:59Z";
const T2 = "2026-12-28T23:59:59Z";
const SAME_DAY_MORNING = "2026-12-28T09:00:00Z";
const SAME_DAY_AFTERNOON = "2026-12-28T17:00:00Z";
const SUB_MS_BEFORE = "2026-12-28T09:00:00.123100Z";
const SUB_MS_AFTER = "2026-12-28T09:00:00.123900Z";

const hasEnv = Boolean(BASE_URL && ADMIN_TOKEN && MEMBER_TOKEN && TENANT_ID && WORKSPACE_ID);
const integration = hasEnv ? describe : describe.skip;

const SCOPE: CollabScope = {
  wsId: WORKSPACE_ID,
  tenantId: TENANT_ID,
};
/** Direct API queries use the wire field name `workspaceId`. */
const API_SCOPE = { tenantId: TENANT_ID, workspaceId: WORKSPACE_ID };

function makeClient(token: string): ApiClient {
  const client = new ApiClient(BASE_URL);
  client.setToken(token);
  return client;
}

const adminClient = hasEnv ? makeClient(ADMIN_TOKEN) : null;
const memberClient = hasEnv ? makeClient(MEMBER_TOKEN) : null;

async function as<T>(client: ApiClient | null, fn: () => Promise<T>): Promise<T> {
  if (!client) throw new Error("integration client is not configured");
  setApiInstance(client);
  return fn();
}

function eventIds(items: Array<{ event_id: string }>): string[] {
  return items.map((item) => item.event_id);
}

integration("T-13-C01@13b-J event timeline, immutable trace, per-source seq and ordering", () => {
  it("returns authorized events from the real server with complete envelopes and (occurred_at, event_id) ordering", async () => {
    const admin = await as(adminClient, () => collabApi.listEvents({ ...API_SCOPE, limit: 500 }));
    expect(admin.items.length).toBeGreaterThanOrEqual(20);
    expect(admin.next_cursor || "").toBe("");

    for (const event of admin.items) {
      expect(event.event_id).toMatch(/^[0-9a-f-]{36}$/);
      expect(event.tenant_id).toBe(TENANT_ID);
      expect(event.schema_version).toBe("v0.1");
      expect(event.scope.kind).toBe("project");
      expect(event.source === "demand" || event.source === "execution").toBe(true);
      expect(event.stream_id).toContain(":");
      expect(event.seq).toBeGreaterThan(0);
      expect(event.actor.type).toMatch(/^(user|agent|system)$/);
      expect(event.occurred_at).toBeTruthy();
      expect(event.trace_id).toBeTruthy();
      expect(event.refs).toHaveProperty("entity_id");
      expect(event.payload).toBeTypeOf("object");
    }

    // Server ordering is (occurred_at, event_id) ascending, independent of seq.
    const sorted = [...admin.items].sort((a, b) => {
      if (a.occurred_at !== b.occurred_at) return a.occurred_at < b.occurred_at ? -1 : 1;
      return a.event_id < b.event_id ? -1 : a.event_id > b.event_id ? 1 : 0;
    });
    expect(eventIds(admin.items)).toEqual(eventIds(sorted));

    // Per-source numbering: demand and execution share stream story:<id> with seq=1.
    const traceForStory = admin.items.filter((event) => event.stream_id === `story:${STORY_ID}`);
    const demandStory = traceForStory.filter((event) => event.source === "demand");
    const executionStory = traceForStory.filter((event) => event.source === "execution");
    expect(demandStory.map((event) => event.seq)).toEqual([1, 2]);
    expect(executionStory.map((event) => event.seq)).toEqual([1, 2, 3, 4, 5, 6]);
    const sameSeq = traceForStory.filter((event) => event.seq === 1);
    expect(sameSeq).toHaveLength(2);
    expect(new Set(sameSeq.map((event) => event.source))).toEqual(new Set(["demand", "execution"]));

    // Same occurred_at tie-break by event_id: two 2026-12-28T10:00:00Z events.
    const tied = admin.items.filter((event) => event.occurred_at === "2026-12-28T10:00:00Z");
    expect(tied).toHaveLength(2);
    expect(tied[0]!.event_id < tied[1]!.event_id).toBe(true);

    // Correction events are appended and carry reason / missing-reason semantics.
    const corrections = await as(adminClient, () =>
      collabApi.listEvents({ ...API_SCOPE, type: "event.corrected", limit: 50 }),
    );
    expect(eventIds(corrections.items).sort()).toEqual([...CORRECTION_IDS].sort());
    const parsedCorrections = corrections.items.map((event) => extractEventCorrection(event));
    expect(parsedCorrections.some((c) => c?.reason === "Corrected source version metadata")).toBe(true);
    expect(parsedCorrections.some((c) => c?.reasonMissing && c.correctsEventId.length > 0)).toBe(true);

    // No update/delete routes exist for immutable events.
    const deleteRes = await fetch(`${BASE_URL}/api/collab/v1/events/${admin.items[0]!.event_id}`, {
      method: "DELETE",
      headers: { Authorization: `Bearer ${ADMIN_TOKEN}` },
    });
    expect([404, 405]).toContain(deleteRes.status);
    const patchRes = await fetch(`${BASE_URL}/api/collab/v1/events/${admin.items[0]!.event_id}`, {
      method: "PATCH",
      headers: {
        Authorization: `Bearer ${ADMIN_TOKEN}`,
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ payload: { mutated: true } }),
    });
    expect([404, 405]).toContain(patchRes.status);
  });

  it("filters unauthorized private-project events for members while keeping them for admins", async () => {
    const admin = await as(adminClient, () => collabApi.listEvents({ ...API_SCOPE, limit: 500 }));
    const member = await as(memberClient, () => collabApi.listEvents({ ...API_SCOPE, limit: 500 }));
    expect(eventIds(admin.items)).toContain(PRIVATE_EVENT_ID);
    expect(eventIds(member.items)).not.toContain(PRIVATE_EVENT_ID);
    expect(member.items.length).toBe(admin.items.length - 1);
    expect(
      member.items.every((event) => event.scope.project_id !== "d2d2d2d2-d2d2-4d2d-8d2d-d2d2d2d2d2d2"),
    ).toBe(true);

    // Tenant scope must not widen visibility for a member.
    const memberTenant = await as(memberClient, () =>
      collabApi.listEvents({ tenantId: TENANT_ID, limit: 500 }),
    );
    expect(eventIds(memberTenant.items)).not.toContain(PRIVATE_EVENT_ID);
    expect(memberTenant.items.length).toBe(member.items.length);
  });
});

integration("T-13-C02@13b-J change history filters, pagination, CSV export and audit query", () => {
  it("supports documented server filters, entity refs matching and cursor pagination", async () => {
    const requirementQuery = { ...API_SCOPE, entity: `requirement:${REQUIREMENT_ID}`, limit: 500 };
    const requirement = await as(memberClient, () => collabApi.listEvents(requirementQuery));
    expect(requirement.items.length).toBeGreaterThanOrEqual(10);
    expect(requirement.items.some((event) => event.stream_id !== `requirement:${REQUIREMENT_ID}`)).toBe(
      true,
    );
    expect(requirement.items.every((event) => event.stream_id === `requirement:${REQUIREMENT_ID}` || JSON.stringify(event.refs).includes(REQUIREMENT_ID))).toBe(
      true,
    );

    const hiddenMember = await as(memberClient, () =>
      collabApi.listEvents({ ...API_SCOPE, entity: `requirement:${PRIVATE_REQUIREMENT_ID}`, limit: 50 }),
    );
    expect(hiddenMember.items).toHaveLength(0);
    const hiddenAdmin = await as(adminClient, () =>
      collabApi.listEvents({ ...API_SCOPE, entity: `requirement:${PRIVATE_REQUIREMENT_ID}`, limit: 50 }),
    );
    expect(eventIds(hiddenAdmin.items)).toContain(PRIVATE_EVENT_ID);

    const executionAgent = await as(memberClient, () =>
      collabApi.listEvents({
        ...API_SCOPE,
        source: "execution",
        actorType: "agent",
        type: "delivery.progress.changed",
        limit: 100,
      }),
    );
    expect(executionAgent.items.length).toBeGreaterThan(0);
    expect(
      executionAgent.items.every(
        (event) =>
          event.source === "execution" &&
          event.actor.type === "agent" &&
          event.type === "delivery.progress.changed",
      ),
    ).toBe(true);

    const windowed = await as(memberClient, () =>
      collabApi.listEvents({
        ...API_SCOPE,
        since: "2026-12-28T00:00:00Z",
        until: "2026-12-28T23:59:59Z",
        limit: 100,
      }),
    );
    expect(windowed.items.length).toBeGreaterThanOrEqual(2);
    expect(
      windowed.items.every(
        (event) =>
          event.occurred_at >= "2026-12-28T00:00:00Z" &&
          event.occurred_at <= "2026-12-28T23:59:59Z",
      ),
    ).toBe(true);

    const page1 = await as(memberClient, () => collabApi.listEvents({ ...API_SCOPE, limit: 5 }));
    expect(page1.items).toHaveLength(5);
    expect(page1.next_cursor).toBeTruthy();
    const page2 = await as(memberClient, () =>
      collabApi.listEvents({ ...API_SCOPE, cursor: page1.next_cursor ?? undefined, limit: 5 }),
    );
    expect(page2.items).toHaveLength(5);
    expect(eventIds(page2.items).some((id) => eventIds(page1.items).includes(id))).toBe(false);

    const allViaPages: string[] = [...eventIds(page1.items), ...eventIds(page2.items)];
    expect(new Set(allViaPages).size).toBe(allViaPages.length);
  });

  it("exports a complete entity filter with matching params and CSV event IDs", async () => {
    const entity = `requirement:${REQUIREMENT_ID}`;
    const query = collabEventsQueryFromServerFilters(SCOPE, { entity, limit: 50 });
    const params = buildEventsParams({ ...query, format: "csv" });
    expect(params.get("entity")).toBe(entity);
    expect(params.get("format")).toBe("csv");
    expect(params.has("entity_type")).toBe(false);
    expect(params.has("entity_id")).toBe(false);

    const list = await as(memberClient, () =>
      collabApi.listEvents({ ...API_SCOPE, entity, limit: 500 }),
    );
    expect(list.items.length).toBeGreaterThanOrEqual(10);
    expect(
      list.items.every(
        (event) =>
          event.stream_id === entity || JSON.stringify(event.refs).includes(REQUIREMENT_ID),
      ),
    ).toBe(true);

    const result = await as(memberClient, () => collabApi.exportEventsCsv(query));
    const csv = await result.blob.text();
    const exportedIds = csv
      .split(/\r?\n/)
      .slice(1)
      .filter(Boolean)
      .map((line) => line.split(",")[0] ?? "");
    expect(result.truncated).toBe(false);
    expect(exportedIds.length).toBe(list.items.length);
    expect(new Set(exportedIds)).toEqual(new Set(eventIds(list.items)));
  });

  it("exports comma-separated multi-type filters with CSV ids matching the filtered list", async () => {
    const type = "sync.failed,agent.failed";
    const list = await as(memberClient, () =>
      collabApi.listEvents({ ...API_SCOPE, type, limit: 500 }),
    );
    const types = new Set(list.items.map((event) => event.type));
    expect(types.has("sync.failed")).toBe(true);
    expect(types.has("agent.failed")).toBe(true);
    expect([...types].every((item) => item === "sync.failed" || item === "agent.failed")).toBe(true);

    const result = await as(memberClient, () =>
      collabApi.exportEventsCsv(collabEventsQueryFromServerFilters(SCOPE, { type, limit: 50 })),
    );
    const csv = await result.blob.text();
    const exportedIds = csv
      .split(/\r?\n/)
      .slice(1)
      .filter(Boolean)
      .map((line) => line.split(",")[0] ?? "");
    expect(result.truncated).toBe(false);
    expect(exportedIds.length).toBe(list.items.length);
    expect(new Set(exportedIds)).toEqual(new Set(eventIds(list.items)));
  });

  it("exports authorized CSV with server headers and caps at 2000 rows when required", async () => {
    const result = await as(memberClient, () =>
      collabApi.exportEventsCsv(collabEventsQueryFromServerFilters(SCOPE, { limit: 50 })),
    );
    const csv = await result.blob.text();
    expect(csv.split("\n")[0]).toBe(
      "event_id,tenant_id,scope_kind,workspace_id,project_id,source,stream_id,seq,schema_version,type,actor_type,actor_id,actor_task_id,occurred_at,trace_id,refs,payload",
    );
    expect(csv).not.toContain(PRIVATE_EVENT_ID);
    expect(csv).not.toContain("hidden-private-marker");
    expect(result.truncated).toBe(false);
    expect(result.traceId).toBeTruthy();

    const bulkWorkspaceId = process.env.COLLAB_INTEGRATION_TRUNCATION_WORKSPACE_ID?.trim();
    if (bulkWorkspaceId) {
      const bulkQuery = { tenantId: TENANT_ID, workspaceId: bulkWorkspaceId, limit: 500 };
      const firstPage = await as(adminClient, () => collabApi.listEvents(bulkQuery));
      expect(firstPage.items).toHaveLength(500);

      const truncated = await as(adminClient, () =>
        collabApi.exportEventsCsv({ tenantId: TENANT_ID, workspaceId: bulkWorkspaceId, limit: 50 }),
      );
      const truncatedCsv = await truncated.blob.text();
      const truncatedIds = truncatedCsv
        .split(/\r?\n/)
        .slice(1)
        .filter(Boolean)
        .map((line) => line.split(",")[0] ?? "");
      expect(truncated.truncated).toBe(true);
      expect(truncatedIds).toHaveLength(2000);
      expect(truncatedIds.slice(0, firstPage.items.length)).toEqual(eventIds(firstPage.items));

      // Exactly 2000 rows (filtered by the fixture cutoff) must not set the header.
      const exact = await as(adminClient, () =>
        collabApi.exportEventsCsv({
          tenantId: TENANT_ID,
          workspaceId: bulkWorkspaceId,
          until: "2026-12-01T00:33:20Z",
        }),
      );
      const exactIds = (await exact.blob.text())
        .split(/\r?\n/)
        .slice(1)
        .filter(Boolean)
        .map((line) => line.split(",")[0] ?? "");
      expect(exact.truncated).toBe(false);
      expect(exactIds).toHaveLength(2000);
      expect(exactIds).toEqual(truncatedIds.slice(0, 2000));
    }
  });

  it("denies member audit access and serves real audit filters/export to admins", async () => {
    let memberError: unknown = null;
    try {
      await as(memberClient, () => collabApi.listAudit({ ...API_SCOPE, limit: 50 }));
    } catch (error) {
      memberError = error;
    }
    expect((memberError as ApiError | null)?.status).toBe(403);
    expect((memberError as ApiError | null)?.body).toMatchObject({ code: "DENIED" });

    const allAudit = await as(adminClient, () => collabApi.listAudit({ ...API_SCOPE, limit: 100 }));
    expect(allAudit.items.length).toBeGreaterThanOrEqual(8);
    const actions = allAudit.items.map((record) => record.action);
    expect(actions).toEqual(
      expect.arrayContaining([
        "requirement.transition",
        "template.update",
        "policy.manage",
        "sync.failed",
        "audit.read",
      ]),
    );
    expect(allAudit.items.every((record) => record.tenant_id === TENANT_ID)).toBe(true);

    const prefix = await as(adminClient, () =>
      collabApi.listAudit({ ...API_SCOPE, actionPrefix: "sync.", limit: 100 }),
    );
    expect(prefix.items.map((record) => record.action).sort()).toEqual(["sync.failed", "sync.retry"]);

    const failure = await as(adminClient, () =>
      collabApi.listAudit({ ...API_SCOPE, result: "failure", limit: 100 }),
    );
    expect(failure.items).toHaveLength(1);
    expect(failure.items[0]).toMatchObject({
      action: "sync.failed",
      result: "failure",
      reason_code: "SYNC_UNAVAILABLE",
    });

    const exportResult: CollabExportResult = await as(adminClient, () =>
      collabApi.exportAuditCsv(collabAuditQueryFromInput(SCOPE, { limit: 50 })),
    );
    const csv = await exportResult.blob.text();
    expect(csv.split("\n")[0]).toBe(
      "id,occurred_at,tenant_id,workspace_id,project_id,category,action,actor_type,actor_id,target_type,target_id,result,reason_code,metadata,request_id,ip",
    );
    expect(exportResult.traceId).toBeTruthy();
    expect(exportResult.truncated).toBe(false);

    const exportAudit = await as(adminClient, () =>
      collabApi.listAudit({ ...API_SCOPE, action: "audit.export", limit: 50 }),
    );
    expect(
      exportAudit.items.some(
        (record) => record.action === "audit.export" && record.result === "success" && record.request_id === exportResult.traceId,
      ),
    ).toBe(true);
  });
});

integration("T-13-C03@13b-J task context pack at two timepoints and permission-prefiltered hidden content", () => {
  it("returns the six reference types at t2 and excludes future refs/relations at t1 for a member", async () => {
    const early = await as(memberClient, () =>
      collabApi.getContext({ ...API_SCOPE, taskId: TASK_ID, asOf: T1 }),
    );
    expect(early.valid_at).toBe(T1);
    expect(early.principal.actor_type).toBe("user");
    expect(early.principal.tenant_id).toBe(TENANT_ID);

    const earlyRefs = normalizeContextRefs(early.refs);
    const earlySections = new Set(earlyRefs.map((row) => row.section));
    expect(earlySections.has("requirement")).toBe(true);
    expect(earlySections.has("solution")).toBe(true);
    expect(earlySections.has("acceptance")).toBe(true);
    expect(earlySections.has("handover")).toBe(true);
    expect(earlySections.has("evidence")).toBe(true);
    expect(earlySections.has("decision")).toBe(false);
    expect(earlyRefs.some((row) => row.id === EVIDENCE_T1)).toBe(true);
    expect(earlyRefs.some((row) => row.id === EVIDENCE_T2)).toBe(false);
    expect(earlyRefs.some((row) => row.id === PRIVATE_REQUIREMENT_ID || row.id === PRIVATE_EVIDENCE_ID)).toBe(
      false,
    );

    const earlyRelations = normalizeContextRelations(early.relations);
    expect(earlyRelations.map((row) => row.type)).toEqual(["implemented_by"]);
    expect(earlyRelations[0]).toMatchObject({
      sourceKind: "requirement",
      source: REQUIREMENT_ID,
      targetKind: "solution",
    });

    const late = await as(memberClient, () =>
      collabApi.getContext({ ...API_SCOPE, taskId: TASK_ID, asOf: T2 }),
    );
    expect(late.valid_at).toBe(T2);
    const lateRefs = normalizeContextRefs(late.refs);
    const lateSections = new Set(lateRefs.map((row) => row.section));
    for (const section of ["requirement", "solution", "acceptance", "decision", "handover", "evidence"]) {
      expect(lateSections.has(section as never)).toBe(true);
    }
    expect(lateRefs.some((row) => row.id === DECISION_ID)).toBe(true);
    expect(lateRefs.some((row) => row.id === EVIDENCE_T1)).toBe(true);
    expect(lateRefs.some((row) => row.id === EVIDENCE_T2)).toBe(true);
    expect(lateRefs.some((row) => row.id === PRIVATE_REQUIREMENT_ID || row.id === PRIVATE_EVIDENCE_ID)).toBe(
      false,
    );
    expect(lateRefs.some((row) => row.id === STORY_ID)).toBe(true);

    const lateRelations = normalizeContextRelations(late.relations);
    expect(lateRelations.map((row) => row.type).sort()).toEqual(["affected_by", "implemented_by"]);
    expect(lateRelations.some((row) => row.type === "verified_by")).toBe(false);
    expect(lateRelations.some((row) => row.type === "depends_on")).toBe(false);
    const affectedBy = lateRelations.find((row) => row.type === "affected_by");
    expect(affectedBy).toMatchObject({
      sourceKind: "requirement",
      source: REQUIREMENT_ID,
      targetKind: "change",
      target: DECISION_ID,
    });
    const implementedBy = lateRelations.find((row) => row.type === "implemented_by");
    expect(implementedBy?.validFrom).toBe("2026-12-27T00:00:00Z");
    expect(implementedBy?.fields).toEqual(expect.arrayContaining([{ key: "rev", value: "1" }]));
  });

  it("keeps same-day morning and afternoon instants distinct for a sub-millisecond relation cutoff", async () => {
    const morning = await as(memberClient, () =>
      collabApi.getContext({ ...API_SCOPE, taskId: TASK_ID, asOf: SAME_DAY_MORNING }),
    );
    expect(morning.valid_at).toBe(SAME_DAY_MORNING);
    const morningRelations = normalizeContextRelations(morning.relations);
    expect(morningRelations.map((row) => row.type)).toEqual(["implemented_by"]);
    expect(morningRelations.some((row) => row.type === "affected_by")).toBe(false);
    const morningRefs = normalizeContextRefs(morning.refs);
    expect(
      morningRefs.some(
        (row) => row.id === PRIVATE_REQUIREMENT_ID || row.id === PRIVATE_EVIDENCE_ID,
      ),
    ).toBe(false);

    const afternoon = await as(memberClient, () =>
      collabApi.getContext({ ...API_SCOPE, taskId: TASK_ID, asOf: SAME_DAY_AFTERNOON }),
    );
    expect(afternoon.valid_at).toBe(SAME_DAY_AFTERNOON);
    const afternoonRelations = normalizeContextRelations(afternoon.relations);
    const affectedBy = afternoonRelations.find((row) => row.type === "affected_by");
    expect(affectedBy?.validFrom).toBe("2026-12-28T09:00:00.1235Z");
    expect(afternoonRelations.some((row) => row.type === "depends_on")).toBe(false);
    const afternoonRefs = normalizeContextRefs(afternoon.refs);
    expect(
      afternoonRefs.some(
        (row) => row.id === PRIVATE_REQUIREMENT_ID || row.id === PRIVATE_EVIDENCE_ID,
      ),
    ).toBe(false);

    const adminAfternoon = await as(adminClient, () =>
      collabApi.getContext({ ...API_SCOPE, taskId: TASK_ID, asOf: SAME_DAY_AFTERNOON }),
    );
    expect(adminAfternoon.valid_at).toBe(SAME_DAY_AFTERNOON);
    const adminRelations = normalizeContextRelations(adminAfternoon.relations);
    expect(adminRelations.some((row) => row.type === "affected_by")).toBe(true);
    expect(adminRelations.some((row) => row.type === "depends_on")).toBe(true);
    const adminRefs = normalizeContextRefs(adminAfternoon.refs);
    expect(adminRefs.some((row) => row.id === PRIVATE_REQUIREMENT_ID)).toBe(true);
    expect(adminRefs.some((row) => row.id === PRIVATE_EVIDENCE_ID)).toBe(true);
  });

  it("preserves sub-millisecond as_of instants across a relation effective at .123500Z", async () => {
    const before = await as(memberClient, () =>
      collabApi.getContext({ ...API_SCOPE, taskId: TASK_ID, asOf: SUB_MS_BEFORE }),
    );
    expect(before.valid_at).toBe("2026-12-28T09:00:00.1231Z");
    const beforeRelations = normalizeContextRelations(before.relations);
    expect(beforeRelations.some((row) => row.type === "reviewed_by")).toBe(false);
    const beforeRefs = normalizeContextRefs(before.refs);
    expect(
      beforeRefs.some(
        (row) => row.id === PRIVATE_REQUIREMENT_ID || row.id === PRIVATE_EVIDENCE_ID,
      ),
    ).toBe(false);

    const after = await as(memberClient, () =>
      collabApi.getContext({ ...API_SCOPE, taskId: TASK_ID, asOf: SUB_MS_AFTER }),
    );
    expect(after.valid_at).toBe("2026-12-28T09:00:00.1239Z");
    const afterRelations = normalizeContextRelations(after.relations);
    const reviewedBy = afterRelations.find((row) => row.type === "reviewed_by");
    expect(reviewedBy?.validFrom).toBe("2026-12-28T09:00:00.1235Z");
    expect(reviewedBy?.validTo).toBe("2026-12-28T09:00:00.1249Z");
    const afterRefs = normalizeContextRefs(after.refs);
    expect(
      afterRefs.some(
        (row) => row.id === PRIVATE_REQUIREMENT_ID || row.id === PRIVATE_EVIDENCE_ID,
      ),
    ).toBe(false);

    // The narrow relation window closes before the next whole second.
    const later = await as(memberClient, () =>
      collabApi.getContext({ ...API_SCOPE, taskId: TASK_ID, asOf: "2026-12-28T09:00:01Z" }),
    );
    expect(later.valid_at).toBe("2026-12-28T09:00:01Z");
    expect(normalizeContextRelations(later.relations).some((row) => row.type === "reviewed_by")).toBe(
      false,
    );
  });

  it("shows additional private-project refs and relations to an admin while members never receive them", async () => {
    const admin = await as(adminClient, () =>
      collabApi.getContext({ ...API_SCOPE, taskId: TASK_ID, asOf: T2 }),
    );
    const adminRefs = normalizeContextRefs(admin.refs);
    const adminRelations = normalizeContextRelations(admin.relations);
    expect(adminRefs.some((row) => row.id === PRIVATE_REQUIREMENT_ID)).toBe(true);
    expect(adminRefs.some((row) => row.id === PRIVATE_EVIDENCE_ID)).toBe(true);
    const privateRelation = adminRelations.find((row) => row.type === "depends_on");
    expect(privateRelation).toMatchObject({
      sourceKind: "requirement",
      source: REQUIREMENT_ID,
      targetKind: "requirement",
      target: PRIVATE_REQUIREMENT_ID,
    });

    const member = await as(memberClient, () =>
      collabApi.getContext({ ...API_SCOPE, taskId: TASK_ID, asOf: T2 }),
    );
    const memberRefs = normalizeContextRefs(member.refs);
    const memberRelations = normalizeContextRelations(member.relations);
    expect(memberRefs.some((row) => row.id === PRIVATE_REQUIREMENT_ID || row.id === PRIVATE_EVIDENCE_ID)).toBe(
      false,
    );
    expect(memberRelations.some((row) => row.type === "depends_on")).toBe(false);
  });
});

integration("T-13-C04@13b-J FDM read sample reuses tenant permissions without widening", () => {
  it("reads demand and execution events under the same caller permissions", async () => {
    const member = await as(memberClient, () =>
      collabApi.listEvents({ tenantId: TENANT_ID, limit: 500 }),
    );
    expect(member.items.some((event) => event.source === "demand")).toBe(true);
    expect(member.items.some((event) => event.source === "execution")).toBe(true);
    expect(eventIds(member.items)).not.toContain(PRIVATE_EVENT_ID);

    const admin = await as(adminClient, () =>
      collabApi.listEvents({
        tenantId: TENANT_ID,
        since: "2026-12-27T00:00:00Z",
        until: "2026-12-28T23:59:59Z",
        limit: 500,
      }),
    );
    expect(eventIds(admin.items)).toContain(PRIVATE_EVENT_ID);
    expect(admin.items.length).toBe(member.items.length + 1);
  });
});

integration("T-13-C05@13b-J audit coverage query", () => {
  it("exposes transition, config, permission, sync and denial audit records to admins", async () => {
    const audit = await as(adminClient, () => collabApi.listAudit({ ...API_SCOPE, limit: 100 }));
    const actions = new Set(audit.items.map((record) => record.action));
    for (const action of [
      "requirement.transition",
      "template.update",
      "policy.manage",
      "sync.failed",
      "sync.retry",
      "audit.read",
    ]) {
      expect(actions.has(action)).toBe(true);
    }
    const denial = audit.items.find((record) => record.action === "audit.read" && record.result === "denied");
    expect(denial).toBeTruthy();
    expect(denial?.category).toBe("collab");
    expect(typeof denial?.request_id).toBe("string");
    expect(audit.items.some((record) => record.category === "collab")).toBe(true);
  });
});

integration("T-13-C06@13b-J failure observability query", () => {
  it("queries all four failure kinds and returns their canonical process-event types", async () => {
    const expectations: Array<[string, string]> = [
      ["sync_failed", "sync.failed"],
      ["role_unmapped", "blocking.role_unmapped"],
      ["agent_blocked", "agent.blocked"],
      ["agent_failed", "agent.failed"],
    ];
    for (const [kind, type] of expectations) {
      const result = await as(memberClient, () =>
        collabApi.listEvents({ ...API_SCOPE, failureKind: kind, limit: 50 }),
      );
      expect(result.items.length).toBeGreaterThan(0);
      expect(result.items.some((event) => event.type === type)).toBe(true);
      expect(result.items.every((event) => event.type === type || event.payload.failure_kind === kind)).toBe(
        true,
      );
    }
  });
});

integration("T-13 joint scenario: cross-domain actions -> timeline/history/context with permission filtering", () => {
  it("keeps timeline, audit, export and context consistent across admin and member identities", async () => {
    // Sequential calls: collabApi reads the process-wide ApiClient instance.
    const adminEvents = await as(adminClient, () => collabApi.listEvents({ ...API_SCOPE, limit: 500 }));
    const memberEvents = await as(memberClient, () => collabApi.listEvents({ ...API_SCOPE, limit: 500 }));
    const memberAudit = await as(memberClient, () =>
      collabApi
        .listAudit({ ...API_SCOPE, limit: 10 })
        .then(() => null)
        .catch((error: unknown) => error as ApiError),
    );
    const memberContext = await as(memberClient, () =>
      collabApi.getContext({ ...API_SCOPE, taskId: TASK_ID, asOf: T2 }),
    );
    const adminContext = await as(adminClient, () =>
      collabApi.getContext({ ...API_SCOPE, taskId: TASK_ID, asOf: T2 }),
    );

    expect(memberAudit?.status).toBe(403);
    expect(eventIds(adminEvents.items)).toContain(PRIVATE_EVENT_ID);
    expect(eventIds(memberEvents.items)).not.toContain(PRIVATE_EVENT_ID);

    const memberRefs = normalizeContextRefs(memberContext.refs).map((row) => row.id);
    const adminRefs = normalizeContextRefs(adminContext.refs).map((row) => row.id);
    expect(memberRefs).toContain(REQUIREMENT_ID);
    expect(memberRefs).toContain(STORY_ID);
    expect(adminRefs).toContain(PRIVATE_REQUIREMENT_ID);
    expect(memberRefs).not.toContain(PRIVATE_REQUIREMENT_ID);

    const exported = await as(memberClient, () =>
      collabApi.exportEventsCsv(collabEventsQueryFromServerFilters(SCOPE, { limit: 50 })),
    );
    const csv = await exported.blob.text();
    expect(csv).not.toContain("hidden-private-marker");
    expect(csv).toContain(REQUIREMENT_ID);
    expect(exported.traceId).toBeTruthy();
  });
});

afterAll(() => {
  // Leave the global API client untouched for other test files in the same run.
  setApiInstance(new ApiClient(BASE_URL || "http://127.0.0.1"));
});
