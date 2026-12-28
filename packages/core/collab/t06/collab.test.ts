// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "../../api/client";
import { ApiError } from "../../api/errors";
import { setApiInstance } from "../../api";
import { parseWithFallback } from "../../api/schema";
import {
  collabSyncApi,
  buildSyncListPath,
  COLLAB_API_PREFIX,
} from "./api";
import {
  CollabContractMock,
  createCollabMockFetch,
  defaultMockPrincipal,
  MOCK_EVENT_ITERATION_CREATE,
  MOCK_EVENT_TENANT_B,
  MOCK_PROJECT_A,
  MOCK_PROJECT_B,
  MOCK_TENANT_A,
  MOCK_TENANT_B,
  MOCK_WORKSPACE_A,
  MOCK_WORKSPACE_B,
  syncMockFixture,
  type MockSyncRecord,
} from "./mock";
import {
  EMPTY_SYNC_PERMISSIONS,
  EMPTY_SYNC_RECORD_LIST,
  normalizeSyncAction,
  normalizeSyncPermissions,
  SyncPermissionsSchema,
  SyncRecordListSchema,
  syncRetryActionKind,
  type CollabSyncScope,
} from "./schema";
import { collabSyncKeys, syncListOptions } from "./queries";
import { COLLAB_ERROR_KEYS, collabErrorKey } from "./errors";

const WORKSPACE_A_SCOPE: CollabSyncScope = {
  kind: "workspace",
  tenant_id: MOCK_TENANT_A,
  workspace_id: MOCK_WORKSPACE_A,
};
const TENANT_A_SCOPE: CollabSyncScope = { kind: "tenant", tenant_id: MOCK_TENANT_A };
const PROJECT_A_SCOPE: CollabSyncScope = {
  kind: "project",
  tenant_id: MOCK_TENANT_A,
  workspace_id: MOCK_WORKSPACE_A,
  project_id: MOCK_PROJECT_A,
};

function installMock(mock: CollabContractMock) {
  vi.stubGlobal("fetch", createCollabMockFetch(mock));
  setApiInstance(new ApiClient("https://api.example.test"));
}

async function expectApiError(promise: Promise<unknown>): Promise<ApiError> {
  try {
    await promise;
  } catch (error) {
    expect(error).toBeInstanceOf(ApiError);
    return error as ApiError;
  }
  throw new Error("expected request to fail");
}

beforeEach(() => {
  setApiInstance(new ApiClient("https://api.example.test"));
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("T-06-C01@06b-M contract simulation: no execution-side create entry", () => {
  it("rejects execution-side iteration/release creation and exposes no sync create route", async () => {
    const mock = new CollabContractMock();
    installMock(mock);

    const iterationError = await expectApiError(
      collabSyncApiRawPost("/iterations", { name: "Sprint 99" }, "key-iteration"),
    );
    expect(iterationError.status).toBe(403);
    expect((iterationError.body as { code?: string }).code).toBe("DENIED");

    const releaseError = await expectApiError(
      collabSyncApiRawPost("/releases", { number: "9.9.9" }, "key-release"),
    );
    expect(releaseError.status).toBe(403);
    expect((releaseError.body as { code?: string }).code).toBe("DENIED");

    const syncCreate = mock.handle({
      method: "POST",
      path: `${COLLAB_API_PREFIX}/sync`,
      headers: { "Idempotency-Key": "key-sync-create" },
      body: JSON.stringify({ event_id: MOCK_EVENT_ITERATION_CREATE }),
    });
    expect(syncCreate.status).toBe(405);

    const denied = mock.audit.filter((entry) => entry.result === "denied");
    expect(denied.map((entry) => entry.action).sort()).toEqual([
      "iteration.create",
      "release.create",
    ]);
  });

  it("keeps only sync-projected records in the list and returns authoritative permissions metadata", async () => {
    const mock = new CollabContractMock();
    installMock(mock);
    const list = await collabSyncApi.listSync({ scope: TENANT_A_SCOPE });
    expect(list.items.map((item) => item.event_id)).toContain(MOCK_EVENT_ITERATION_CREATE);
    expect(list.items.every((item) => !("tenant_id" in item))).toBe(true);
    expect(list.permissions).toEqual({ "sync.read": true, "sync.retry": true });
  });
});

async function collabSyncApiRawPost(path: string, body: unknown, key: string) {
  const { api } = await import("../../api");
  return api.request(`${COLLAB_API_PREFIX}${path}`, {
    method: "POST",
    headers: { "Idempotency-Key": key },
    body: JSON.stringify(body),
  });
}

describe("T-06-C02@06b-M contract simulation: stable ID idempotent upsert", () => {
  it("ignores duplicate delivery of the same event and keeps fields aligned with the source", async () => {
    const mock = new CollabContractMock();
    installMock(mock);
    const before = mock.records.length;
    const fixture = syncMockFixture();
    const duplicate = fixture[0]!;

    const result = mock.deliver(duplicate);
    expect(result.outcome).toBe("duplicate");
    expect(mock.records.length).toBe(before);

    const list = await collabSyncApi.listSync({ scope: TENANT_A_SCOPE });
    const matching = list.items.filter((item) => item.event_id === duplicate.event_id);
    expect(matching).toHaveLength(1);
    expect(matching[0]).toMatchObject({
      object_type: "iteration",
      object_id: duplicate.object_id,
      event_type: "planning.iteration.changed",
      action: "create",
      source_version: 1,
      status: "failed",
      attempt: 3,
      last_error: duplicate.last_error,
    });
  });

  it("applies a newer source_version for the same stable object ID without creating a duplicate object", async () => {
    const mock = new CollabContractMock();
    installMock(mock);
    const base = syncMockFixture()[1]!; // applied version 3 for the iteration
    const newer: MockSyncRecord = {
      ...base,
      event_id: "66666666-6666-4666-8666-666666666690",
      event_type: "planning.iteration.changed",
      action: "change",
      source_version: 5,
      status: "success",
      attempt: 1,
      updated_at: "2026-12-27T10:50:00Z",
    };
    expect(mock.deliver(newer).outcome).toBe("created");

    const list = await collabSyncApi.listSync({ scope: TENANT_A_SCOPE });
    const forObject = list.items.filter((item) => item.object_id === base.object_id);
    expect(forObject.map((item) => item.source_version).sort()).toEqual([1, 3, 4, 5]);
    expect(new Set(forObject.map((item) => item.object_id)).size).toBe(1);
    expect(forObject.find((item) => item.event_id === newer.event_id)?.status).toBe("success");
  });
});

describe("T-06-C03@06b-M contract simulation: stale ordering and lifecycle events", () => {
  it("records an out-of-order lower source_version as skipped_stale without overwriting newer data", () => {
    const mock = new CollabContractMock();
    const base = syncMockFixture()[1]!; // applied version 3
    const stale: MockSyncRecord = {
      ...base,
      event_id: "66666666-6666-4666-8666-666666666691",
      event_type: "planning.iteration.changed",
      action: "change",
      source_version: 2,
      status: "success",
      attempt: 1,
      updated_at: "2026-12-27T10:51:00Z",
    };
    const result = mock.deliver(stale);
    expect(result.outcome).toBe("skipped_stale");
    const stored = mock.records.find((item) => item.event_id === stale.event_id);
    expect(stored?.status).toBe("skipped_stale");
    expect(stored?.last_error).toContain("stale source_version 2");
    expect(mock.audit.some((entry) => entry.result === "ignored_stale")).toBe(true);
    // The newer record for the object remains untouched.
    expect(mock.records.find((item) => item.event_id === base.event_id)?.source_version).toBe(3);
  });

  it("keeps same-object history with distinct normalized actions and real event types", async () => {
    const mock = new CollabContractMock();
    installMock(mock);
    const list = await collabSyncApi.listSync({ scope: TENANT_A_SCOPE });
    expect(new Set(list.items.map((item) => item.event_type))).toEqual(
      new Set(["planning.iteration.changed", "planning.release.changed"]),
    );
    expect(new Set(list.items.map((item) => item.action))).toEqual(
      new Set(["create", "change", "cancel", "archive"]),
    );

    const iterationHistory = list.items
      .filter((item) => item.object_id === "44444444-4444-4444-8444-444444444444")
      .sort((a, b) => a.source_version - b.source_version);
    expect(iterationHistory.map((item) => [item.source_version, item.action])).toEqual([
      [1, "create"],
      [3, "change"],
      [4, "cancel"],
    ]);
    expect(iterationHistory[2]?.target_state).toBe("cancelled");
    const releaseHistory = list.items
      .filter((item) => item.object_id === "55555555-5555-4555-8555-555555555555")
      .sort((a, b) => a.source_version - b.source_version);
    expect(releaseHistory.map((item) => [item.source_version, item.action])).toEqual([
      [1, "create"],
      [5, "archive"],
    ]);
    expect(releaseHistory[0]?.target_state).toBe("plan");
    // Newer lifecycle records do not rewrite earlier history rows.
    expect(iterationHistory[0]?.action).toBe("create");
    expect(iterationHistory[1]?.action).toBe("change");
    expect(list.items.some((item) => item.status === "skipped_stale")).toBe(true);

    const staleOnly = await collabSyncApi.listSync({
      scope: TENANT_A_SCOPE,
      status: "skipped_stale",
    });
    expect(staleOnly.items).toHaveLength(1);
    expect(staleOnly.items[0]?.last_error).toContain("stale source_version");
  });

  it("normalizes action labels without guessing from event names or target state alone", () => {
    expect(normalizeSyncAction("create")).toBe("create");
    expect(normalizeSyncAction("updated")).toBe("change");
    expect(normalizeSyncAction("cancel")).toBe("cancel");
    expect(normalizeSyncAction("archived")).toBe("archive");
    expect(normalizeSyncAction("state_changed", "cancelled")).toBe("cancel");
    expect(normalizeSyncAction("state_changed", "completed")).toBe("complete");
    expect(normalizeSyncAction("state_changed")).toBe("unknown");
    expect(normalizeSyncAction(undefined, "cancelled")).toBe("unknown");
    expect(normalizeSyncAction("")).toBe("unknown");
    expect(normalizeSyncAction("something_else")).toBe("unknown");
  });

  it("maps retryable statuses to the retry/resend entry and leaves success and stale without an action", () => {
    expect(syncRetryActionKind("failed")).toBe("retry");
    expect(syncRetryActionKind("pending")).toBe("resend");
    expect(syncRetryActionKind("skipped_stale")).toBeNull();
    expect(syncRetryActionKind("success")).toBeNull();
  });
});

describe("T-06-C04@06b-M contract simulation: sync records, retry and audit", () => {
  it("lists failed records with error and attempts, then retries idempotently with the original event ID", async () => {
    const mock = new CollabContractMock();
    installMock(mock);

    const failed = await collabSyncApi.listSync({ scope: TENANT_A_SCOPE, status: "failed" });
    expect(failed.items).toHaveLength(1);
    expect(failed.items[0]).toMatchObject({
      event_id: MOCK_EVENT_ITERATION_CREATE,
      status: "failed",
      attempt: 3,
    });
    expect(failed.items[0]?.last_error).toBeTruthy();

    const reason = "Retry after consumer outage";
    const first = await collabSyncApi.retrySync(
      MOCK_EVENT_ITERATION_CREATE,
      { reason, rev: 1 },
      "retry-key-1",
    );
    expect(first.data).toMatchObject({
      event_id: MOCK_EVENT_ITERATION_CREATE,
      original_event_id: MOCK_EVENT_ITERATION_CREATE,
      status: "pending",
      attempt: 4,
      reason,
    });
    expect(first.data.scheduled_at).toMatch(/^2026-12-27T/);

    // Same key + same body replays the 202 body without a second attempt.
    const replay = await collabSyncApi.retrySync(
      MOCK_EVENT_ITERATION_CREATE,
      { reason, rev: 1 },
      "retry-key-1",
    );
    expect(replay.data).toEqual(first.data);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.attempt).toBe(4);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.status).toBe("pending");
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.rev).toBe(2);
    expect(mock.retryHistory).toHaveLength(1);
    expect(mock.audit.filter((entry) => entry.action === "sync.retry" && entry.result === "applied")).toHaveLength(1);
    expect(mock.audit.some((entry) => entry.action === "sync.retry" && entry.result === "replayed")).toBe(true);
    expect(mock.audit.find((entry) => entry.result === "applied")).toMatchObject({
      actor: defaultMockPrincipal().id,
      target_id: MOCK_EVENT_ITERATION_CREATE,
      reason,
      attempt: 4,
    });

    // Same key with a different body is rejected with KEY_REUSED.
    const reused = await expectApiError(
      collabSyncApi.retrySync(MOCK_EVENT_ITERATION_CREATE, { reason: "different", rev: 1 }, "retry-key-1"),
    );
    expect(reused.status).toBe(409);
    expect((reused.body as { code?: string }).code).toBe("KEY_REUSED");
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.attempt).toBe(4);

    // A fresh key queues another attempt of the same event ID.
    const second = await collabSyncApi.retrySync(
      MOCK_EVENT_ITERATION_CREATE,
      { reason: "Second manual resend", rev: 2 },
      "retry-key-2",
    );
    expect(second.data.original_event_id).toBe(MOCK_EVENT_ITERATION_CREATE);
    expect(second.data.attempt).toBe(5);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.rev).toBe(3);
    expect(mock.retryHistory).toHaveLength(2);
  });

  it("enforces If-Match on retry: required, integer-only, and matching the current rev", async () => {
    const mock = new CollabContractMock();
    installMock(mock);
    const path = `${COLLAB_API_PREFIX}/sync/${MOCK_EVENT_ITERATION_CREATE}/retry`;

    const missing = mock.handle({
      method: "POST",
      path,
      headers: { "Idempotency-Key": "match-missing" },
      body: JSON.stringify({ reason: "no precondition" }),
    });
    expect(missing.status).toBe(400);
    expect(missing.body).toMatchObject({ code: "INVALID_FIELD", field: "If-Match" });

    const weak = mock.handle({
      method: "POST",
      path,
      headers: { "Idempotency-Key": "match-weak", "If-Match": 'W/"1"' },
      body: JSON.stringify({ reason: "weak precondition" }),
    });
    expect(weak.status).toBe(400);
    expect(weak.body).toMatchObject({ code: "INVALID_FIELD", field: "If-Match" });

    const nonInteger = mock.handle({
      method: "POST",
      path,
      headers: { "Idempotency-Key": "match-bad", "If-Match": "abc" },
      body: JSON.stringify({ reason: "bad precondition" }),
    });
    expect(nonInteger.status).toBe(400);
    expect(nonInteger.body).toMatchObject({ code: "INVALID_FIELD", field: "If-Match" });

    const stale = await expectApiError(
      collabSyncApi.retrySync(MOCK_EVENT_ITERATION_CREATE, { reason: "old rev", rev: 9 }, "key-stale"),
    );
    expect(stale.status).toBe(409);
    expect((stale.body as { code?: string }).code).toBe("REV_CONFLICT");
    expect(mock.retryHistory).toHaveLength(0);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.attempt).toBe(3);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.rev).toBe(1);

    const quoted = mock.handle({
      method: "POST",
      path,
      headers: { "Idempotency-Key": "match-quoted", "If-Match": '"1"' },
      body: JSON.stringify({ reason: "quoted precondition" }),
    });
    expect(quoted.status).toBe(202);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.rev).toBe(2);

    const staleAfterApply = await expectApiError(
      collabSyncApi.retrySync(MOCK_EVENT_ITERATION_CREATE, { reason: "stale again", rev: 1 }, "key-stale-2"),
    );
    expect(staleAfterApply.status).toBe(409);
    expect((staleAfterApply.body as { code?: string }).code).toBe("REV_CONFLICT");

    const fresh = await collabSyncApi.retrySync(
      MOCK_EVENT_ITERATION_CREATE,
      { reason: "fresh rev", rev: 2 },
      "key-fresh",
    );
    expect(fresh.data.attempt).toBe(5);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.rev).toBe(3);
  });

  it("validates the retry request strictly against the contract", async () => {
    const mock = new CollabContractMock();
    installMock(mock);

    const emptyReason = await expectApiError(
      collabSyncApi.retrySync(MOCK_EVENT_ITERATION_CREATE, { reason: "", rev: 1 }, "key-empty"),
    );
    expect(emptyReason.status).toBe(400);
    expect((emptyReason.body as { code?: string; field?: string }).code).toBe("INVALID_FIELD");
    expect((emptyReason.body as { field?: string }).field).toBe("reason");

    const longReason = await expectApiError(
      collabSyncApi.retrySync(MOCK_EVENT_ITERATION_CREATE, { reason: "x".repeat(501), rev: 1 }, "key-long"),
    );
    expect(longReason.status).toBe(400);
    expect((longReason.body as { field?: string }).field).toBe("reason");

    const unknownField = mock.handle({
      method: "POST",
      path: `${COLLAB_API_PREFIX}/sync/${MOCK_EVENT_ITERATION_CREATE}/retry`,
      headers: { "Idempotency-Key": "key-unknown" },
      body: JSON.stringify({ reason: "ok", extra: true }),
    });
    expect(unknownField.status).toBe(400);
    expect((unknownField.body as { field?: string }).field).toBe("extra");

    const missingKey = mock.handle({
      method: "POST",
      path: `${COLLAB_API_PREFIX}/sync/${MOCK_EVENT_ITERATION_CREATE}/retry`,
      body: JSON.stringify({ reason: "ok" }),
    });
    expect(missingKey.status).toBe(400);
    expect((missingKey.body as { field?: string }).field).toBe("Idempotency-Key");

    const badEvent = await expectApiError(
      collabSyncApi.retrySync("not-a-uuid", { reason: "ok", rev: 1 }, "key-bad-event"),
    );
    expect(badEvent.status).toBe(400);
    expect((badEvent.body as { field?: string }).field).toBe("event");

    // Validation failures never increment attempts or create retry history.
    expect(mock.retryHistory).toHaveLength(0);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.attempt).toBe(3);
  });

  it("counts the trimmed retry reason in Unicode code points", async () => {
    const mock = new CollabContractMock();
    installMock(mock);

    const tooLongEmoji = await expectApiError(
      collabSyncApi.retrySync(
        MOCK_EVENT_ITERATION_CREATE,
        { reason: `  ${"😀".repeat(501)}  `, rev: 1 },
        "key-emoji-long",
      ),
    );
    expect(tooLongEmoji.status).toBe(400);
    expect((tooLongEmoji.body as { code?: string; field?: string }).code).toBe("INVALID_FIELD");
    expect((tooLongEmoji.body as { field?: string }).field).toBe("reason");
    expect(mock.retryHistory).toHaveLength(0);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.attempt).toBe(3);

    const trimmed = "😀".repeat(500);
    const accepted = await collabSyncApi.retrySync(
      MOCK_EVENT_ITERATION_CREATE,
      { reason: `  ${trimmed}  `, rev: 1 },
      "key-emoji-ok",
    );
    expect(accepted.data.attempt).toBe(4);
    expect(accepted.data.reason).toBe(trimmed);
    expect(mock.retryHistory).toHaveLength(1);
    expect(mock.retryHistory[0]?.reason).toBe(trimmed);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.attempt).toBe(4);
  });

  it("paginates with filter-bound cursors and rejects tampered or mismatched cursors", async () => {
    const mock = new CollabContractMock();
    installMock(mock);

    const page1 = await collabSyncApi.listSync({ scope: TENANT_A_SCOPE, limit: 2 });
    expect(page1.items).toHaveLength(2);
    expect(page1.next_cursor).not.toBe("");
    const page2 = await collabSyncApi.listSync({
      scope: TENANT_A_SCOPE,
      limit: 2,
      cursor: page1.next_cursor,
    });
    expect(page2.items).toHaveLength(2);
    expect(page2.items[0]?.event_id).not.toBe(page1.items[0]?.event_id);

    const cursorReuse = await expectApiError(
      collabSyncApi.listSync({
        scope: TENANT_A_SCOPE,
        limit: 2,
        status: "failed",
        cursor: page1.next_cursor,
      }),
    );
    expect(cursorReuse.status).toBe(400);
    expect((cursorReuse.body as { field?: string }).field).toBe("cursor");

    const tampered = await expectApiError(
      collabSyncApi.listSync({ scope: TENANT_A_SCOPE, cursor: "not-base64" }),
    );
    expect(tampered.status).toBe(400);
    expect((tampered.body as { field?: string }).field).toBe("cursor");

    const badLimit = mock.handle({
      method: "GET",
      path: `${COLLAB_API_PREFIX}/sync?scope_kind=tenant&tenant_id=${MOCK_TENANT_A}&limit=501`,
    });
    expect(badLimit.status).toBe(400);
    expect((badLimit.body as { field?: string }).field).toBe("limit");

    const workspacePage = await collabSyncApi.listSync({ scope: WORKSPACE_A_SCOPE, limit: 500 });
    expect(workspacePage.items.length).toBeGreaterThan(0);
    const projectPage = await collabSyncApi.listSync({ scope: PROJECT_A_SCOPE });
    expect(projectPage.items.length).toBe(workspacePage.items.length);

    const releaseOnly = await collabSyncApi.listSync({ scope: TENANT_A_SCOPE, object_type: "release" });
    expect(releaseOnly.items.every((item) => item.object_type === "release")).toBe(true);
    expect(buildSyncListPath({ scope: PROJECT_A_SCOPE, status: "failed", limit: 10 })).toBe(
      `${COLLAB_API_PREFIX}/sync?scope_kind=project&tenant_id=${MOCK_TENANT_A}&workspace_id=${MOCK_WORKSPACE_A}&project_id=${MOCK_PROJECT_A}&status=failed&limit=10`,
    );
  });
});

describe("T-06-C05@06b-M contract simulation: tenant/scope/permission isolation", () => {
  it("denies cross-tenant reads and retries without leaking records, and audits the denials", async () => {
    const mock = new CollabContractMock();
    installMock(mock);

    const crossTenantRead = await expectApiError(
      collabSyncApi.listSync({ scope: { kind: "tenant", tenant_id: MOCK_TENANT_B } }),
    );
    expect(crossTenantRead.status).toBe(404);
    expect((crossTenantRead.body as { code?: string }).code).toBe("NOT_FOUND");

    const crossTenantRetry = await expectApiError(
      collabSyncApi.retrySync(MOCK_EVENT_TENANT_B, { reason: "cross tenant", rev: 1 }, "key-cross"),
    );
    expect(crossTenantRetry.status).toBe(404);
    expect((crossTenantRetry.body as { code?: string }).code).toBe("NOT_FOUND");
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_TENANT_B)?.attempt).toBe(1);
    expect(mock.retryHistory).toHaveLength(0);

    const hiddenWorkspace = await expectApiError(
      collabSyncApi.listSync({
        scope: {
          kind: "workspace",
          tenant_id: MOCK_TENANT_A,
          workspace_id: MOCK_WORKSPACE_B,
        },
      }),
    );
    expect(hiddenWorkspace.status).toBe(404);

    const mismatch = await expectApiError(
      collabSyncApi.listSync({
        scope: {
          kind: "project",
          tenant_id: MOCK_TENANT_A,
          workspace_id: MOCK_WORKSPACE_A,
          project_id: MOCK_PROJECT_B,
        },
      }),
    );
    expect(mismatch.status).toBe(422);
    expect((mismatch.body as { code?: string }).code).toBe("SCOPE_MISMATCH");

    const denials = mock.audit.filter((entry) => entry.result === "denied");
    expect(denials.some((entry) => entry.reason_code === "NOT_FOUND")).toBe(true);
    expect(denials.some((entry) => entry.reason_code === "DENIED")).toBe(false);
  });

  it("requires sync.read and sync.retry permissions and audits denied retries", async () => {
    const noRead = new CollabContractMock({
      principal: { ...defaultMockPrincipal(), canReadSync: false },
    });
    installMock(noRead);
    const readDenied = await expectApiError(collabSyncApi.listSync({ scope: TENANT_A_SCOPE }));
    expect(readDenied.status).toBe(403);
    expect((readDenied.body as { code?: string }).code).toBe("DENIED");
    expect(noRead.audit.some((entry) => entry.action === "sync.read" && entry.result === "denied")).toBe(true);

    const noRetry = new CollabContractMock({
      principal: { ...defaultMockPrincipal(), canRetrySync: false },
    });
    installMock(noRetry);
    // Read still works with synced metadata; retry is denied, audited, and never auto-retried.
    const readable = await collabSyncApi.listSync({ scope: TENANT_A_SCOPE });
    expect(readable.items.length).toBeGreaterThan(0);
    expect(readable.permissions).toEqual({ "sync.read": true, "sync.retry": false });

    const retryDenied = await expectApiError(
      collabSyncApi.retrySync(MOCK_EVENT_ITERATION_CREATE, { reason: "no permission", rev: 1 }, "key-denied"),
    );
    expect(retryDenied.status).toBe(403);
    expect((retryDenied.body as { code?: string }).code).toBe("DENIED");
    expect(noRetry.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.attempt).toBe(3);
    expect(noRetry.retryHistory).toHaveLength(0);
    expect(noRetry.audit).toContainEqual(
      expect.objectContaining({
        action: "sync.retry",
        result: "denied",
        target_id: MOCK_EVENT_ITERATION_CREATE,
        reason_code: "DENIED",
      }),
    );
  });
});

describe("schema, cache keys and error mapping", () => {
  it("degrades malformed or unknown payloads without throwing", () => {
    const parsed = SyncRecordListSchema.parse({
      items: [
        {
          event_id: "e1",
          rev: "bad",
          object_type: "iteration",
          object_id: "o1",
          event_type: "planning.iteration.changed",
          action: "cancel",
          target_state: "cancelled",
          source_version: "bad",
          status: "new-server-status",
          attempt: -3,
          last_error: undefined,
          updated_at: 42,
          unknown_field: "ignored",
        },
      ],
      next_cursor: null,
    });
    expect(parsed.items).toHaveLength(1);
    expect(parsed.items[0]).toMatchObject({
      rev: 1,
      event_type: "planning.iteration.changed",
      action: "cancel",
      target_state: "cancelled",
      source_version: 0,
      status: "new-server-status",
      attempt: 0,
      last_error: null,
      updated_at: "42",
    });
    expect(parsed.next_cursor).toBe("");
    expect(parsed.permissions).toEqual(EMPTY_SYNC_PERMISSIONS);

    const permissive = SyncRecordListSchema.parse({
      items: [],
      next_cursor: "",
      permissions: { "sync.read": true, "sync.retry": true, extra: "ignored" },
    });
    expect(permissive.permissions).toEqual({ "sync.read": true, "sync.retry": true });

    const brokenPermissions = SyncRecordListSchema.parse({
      items: [],
      next_cursor: "",
      permissions: { "sync.read": "yes", "sync.retry": true },
    });
    expect(brokenPermissions.permissions).toEqual({
      "sync.read": false,
      "sync.retry": false,
    });
    expect(
      SyncPermissionsSchema.parse({ "sync.read": false, "sync.retry": true }),
    ).toEqual({ "sync.read": false, "sync.retry": false });
    expect(normalizeSyncPermissions(null)).toEqual(EMPTY_SYNC_PERMISSIONS);

    const fallback = parseWithFallback("not-json-shape", SyncRecordListSchema, EMPTY_SYNC_RECORD_LIST, {
      endpoint: "GET /api/collab/v1/sync",
    });
    expect(fallback).toEqual(EMPTY_SYNC_RECORD_LIST);
  });

  it("scopes cache keys by user, tenant, workspace, project and permission version", () => {
    const base = { userId: "u1", tenantId: "t1", workspaceId: "w1" };
    const key = collabSyncKeys.list(base, { status: "failed" });
    expect(key).toEqual(["collab", "sync", "u1", "t1", "w1", "", "0", "list", "failed", "", 50]);
    expect(collabSyncKeys.list({ ...base, userId: "u2" }, { status: "failed" })).not.toEqual(key);
    expect(collabSyncKeys.list({ ...base, tenantId: "t2" }, { status: "failed" })).not.toEqual(key);
    expect(collabSyncKeys.list({ ...base, workspaceId: "w2" }, { status: "failed" })).not.toEqual(key);
    expect(collabSyncKeys.list({ ...base, projectId: "p1" }, { status: "failed" })).not.toEqual(key);
    expect(
      collabSyncKeys.list({ ...base, permissionVersion: 2 }, { status: "failed" }),
    ).not.toEqual(key);
    expect(syncListOptions(base, { scope: TENANT_A_SCOPE, filters: {} }).queryKey).toEqual(
      collabSyncKeys.list(base, {}),
    );
  });

  it("maps contract error codes to collab locale keys", () => {
    expect(collabErrorKey("DENIED")).toBe("errors.DENIED");
    expect(collabErrorKey("HUMAN_REQUIRED")).toBe("errors.DENIED");
    expect(collabErrorKey("KEY_REUSED")).toBe("errors.KEY_REUSED");
    expect(collabErrorKey("UNKNOWN_CODE")).toBeUndefined();
    expect(Object.keys(COLLAB_ERROR_KEYS)).toContain("SYNC_UNAVAILABLE");
  });
});
