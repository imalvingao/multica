// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "../api/client";
import { ApiError } from "../api/errors";
import { setApiInstance } from "../api";
import { parseWithFallback } from "../api/schema";
import {
  COLLAB_NOTICES_API_PREFIX,
  buildNoticeListPath,
  collabNoticesApi,
  fetchNoticeUnreadSummary,
  type NoticeScope,
} from "./notices-api";
import {
  EMPTY_NOTICE_LIST,
  NoticeListSchema,
  NoticeSchema,
  isActionableNoticeKind,
  isCollabNoticeKind,
  isFailureNoticeKind,
  isPendingNoticeKind,
  normalizeNoticeKind,
  noticeKindLabelKey,
  resolveNoticeLink,
  sanitizeNoticePath,
} from "./notices-schema";
import {
  CollabNoticesContractMock,
  createNoticesMockFetch,
  MOCK_NOTICE_IDS,
  MOCK_NOTICE_OTHER_USER_ID,
  MOCK_NOTICE_PRINCIPAL_ID,
  MOCK_NOTICE_PROJECT_A,
  MOCK_NOTICE_TENANT_A,
  MOCK_NOTICE_TENANT_B,
  MOCK_NOTICE_WORKSPACE_A,
  MOCK_NOTICE_WORKSPACE_B,
  parseIfMatchRev,
  type MockNoticeRecord,
} from "./notices-mock";
import { collabNoticesKeys, flattenNoticePages } from "./notices-queries";
import {
  collabNoticeErrorKey,
  isNoticeConflictError,
  isNoticeForbiddenError,
  isNoticeRetryableError,
} from "./notices-errors";

const WORKSPACE_A_SCOPE: NoticeScope = {
  kind: "workspace",
  tenant_id: MOCK_NOTICE_TENANT_A,
  workspace_id: MOCK_NOTICE_WORKSPACE_A,
};
const TENANT_A_SCOPE: NoticeScope = { kind: "tenant", tenant_id: MOCK_NOTICE_TENANT_A };
const PROJECT_A_SCOPE: NoticeScope = {
  kind: "project",
  tenant_id: MOCK_NOTICE_TENANT_A,
  workspace_id: MOCK_NOTICE_WORKSPACE_A,
  project_id: MOCK_NOTICE_PROJECT_A,
};

function installMock(mock: CollabNoticesContractMock) {
  vi.stubGlobal("fetch", createNoticesMockFetch(mock));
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

function errorBody(error: ApiError): { code?: string; field?: string; retryable?: boolean } {
  return (error.body ?? {}) as { code?: string; field?: string; retryable?: boolean };
}

beforeEach(() => {
  setApiInstance(new ApiClient("https://api.example.test"));
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("T-14-C01@14b-M notice schema normalization and jump links", () => {
  it("accepts server field aliases and degrades unknown kinds instead of failing", () => {
    const notice = NoticeSchema.parse({
      id: "11111111-1111-4111-8111-111111111111",
      rev: "3",
      recipient_id: MOCK_NOTICE_PRINCIPAL_ID,
      type: "待评审",
      state: "未读",
      subject: "Review requested",
      message: "Requirement REQ-101 is waiting for review.",
      object_type: "review",
      object_id: "44444444-4444-4444-8444-444444444401",
      href: "/collab/reviews/44444444-4444-4444-8444-444444444401",
      created_at: "2026-12-27T10:00:00Z",
      read_at: null,
      unknown_future_field: { nested: true },
    });
    expect(notice.id).toBe("11111111-1111-4111-8111-111111111111");
    expect(notice.rev).toBe(3);
    expect(notice.kind).toBe("review_pending");
    expect(notice.state).toBe("unread");
    expect(notice.title).toBe("Review requested");
    expect(notice.body).toBe("Requirement REQ-101 is waiting for review.");
    expect(notice.target_kind).toBe("review");
    expect(notice.target_id).toBe("44444444-4444-4444-8444-444444444401");
    expect(notice.link).toBe("/collab/reviews/44444444-4444-4444-8444-444444444401");

    const unknown = NoticeSchema.parse({
      id: "n-2",
      type: "future_kind",
      state: "read",
      read_at: null,
    });
    expect(unknown.kind).toBe("future_kind");
    expect(unknown.state).toBe("read");
    expect(isCollabNoticeKind(unknown.kind)).toBe(false);
    expect(noticeKindLabelKey(unknown.kind)).toBeNull();
  });

  it("parses the T-14a NoticeView wire shape: jump_link, business_object and scope", () => {
    const notice = NoticeSchema.parse({
      id: "11111111-1111-4111-8111-111111111112",
      rev: 2,
      scope: {
        kind: "workspace",
        tenant_id: MOCK_NOTICE_TENANT_A,
        workspace_id: MOCK_NOTICE_WORKSPACE_A,
      },
      event_id: "88888888-8888-4888-8888-888888888899",
      event_type: "gate.created",
      user_id: MOCK_NOTICE_PRINCIPAL_ID,
      type: "gate_pending",
      state: "unread",
      read_at: null,
      business_object: {
        kind: "gate",
        id: "44444444-4444-4444-8444-444444444499",
      },
      jump_link: "/collab/reviews/44444444-4444-4444-8444-444444444499",
      source: "gate",
      occurred_at: "2026-12-27T10:30:00Z",
      created_at: "2026-12-27T10:30:01Z",
      updated_at: "2026-12-27T10:30:01Z",
    });
    expect(notice.kind).toBe("gate_pending");
    expect(notice.link).toBe("/collab/reviews/44444444-4444-4444-8444-444444444499");
    expect(notice.target_kind).toBe("gate");
    expect(notice.target_id).toBe("44444444-4444-4444-8444-444444444499");
    expect(notice.recipient_id).toBe(MOCK_NOTICE_PRINCIPAL_ID);
    expect(notice.event_type).toBe("gate.created");
    expect(notice.source).toBe("gate");
    expect(notice.occurred_at).toBe("2026-12-27T10:30:00Z");
    expect(notice.tenant_id).toBe(MOCK_NOTICE_TENANT_A);
    expect(notice.workspace_id).toBe(MOCK_NOTICE_WORKSPACE_A);
    expect(notice.title).toBe("");
    expect(notice.body).toBe("");
  });

  it("derives read state from read_at when the server omits state", () => {
    const fromReadAt = NoticeSchema.parse({ id: "n-1", type: "returned", read_at: "2026-12-27T09:00:00Z" });
    expect(fromReadAt.state).toBe("read");
    const unread = NoticeSchema.parse({ id: "n-2", type: "returned", read_at: null });
    expect(unread.state).toBe("unread");
  });

  it("normalizes kind synonyms and groups them by pending/failure/actionable", () => {
    expect(normalizeNoticeKind("pending_baseline_confirmation")).toBe("baseline_pending");
    expect(normalizeNoticeKind("gate_pending")).toBe("gate_pending");
    expect(normalizeNoticeKind("agent.blocked")).toBe("agent_blocked");
    expect(normalizeNoticeKind("待交接")).toBe("handover_pending");
    expect(normalizeNoticeKind("同步失败")).toBe("sync_failed");
    expect(normalizeNoticeKind("role_unmapped")).toBe("role_unmapped");
    expect(normalizeNoticeKind("status_changed")).toBe("status_changed");
    expect(isPendingNoticeKind("gate_pending")).toBe(true);
    expect(isPendingNoticeKind("returned")).toBe(false);
    expect(isFailureNoticeKind("sync_failed")).toBe(true);
    expect(isFailureNoticeKind("agent_blocked")).toBe(true);
    expect(isFailureNoticeKind("agent_failed")).toBe(true);
    expect(isFailureNoticeKind("role_unmapped")).toBe(true);
    expect(isActionableNoticeKind("returned")).toBe(true);
    expect(isActionableNoticeKind("status_changed")).toBe(true);
    expect(isActionableNoticeKind("future_kind")).toBe(false);
  });

  it("resolves safe in-app jump links and rejects unsafe or missing targets", () => {
    const base = {
      kind: "review_pending",
      link: null,
      target_kind: "review",
      target_id: "44444444-4444-4444-8444-444444444401",
    };
    expect(resolveNoticeLink(base, { workspaceSlug: "acme" })).toBe(
      "/acme/collab/reviews?gate_id=44444444-4444-4444-8444-444444444401",
    );
    expect(resolveNoticeLink(base)).toBe(
      "/collab/reviews?gate_id=44444444-4444-4444-8444-444444444401",
    );
    expect(
      resolveNoticeLink({ ...base, link: "/collab/sync" }, { workspaceSlug: "acme" }),
    ).toBe("/acme/collab/sync");
    expect(
      resolveNoticeLink({ ...base, link: "/acme/collab/sync?tab=failed" }, { workspaceSlug: "acme" }),
    ).toBe("/acme/collab/sync?tab=failed");
    expect(
      resolveNoticeLink({ ...base, link: "collab/handovers/h-9" }, { workspaceSlug: "acme" }),
    ).toBe("/acme/handovers/h-9");

    for (const unsafe of [
      "javascript:alert(1)",
      "JAVASCRIPT:alert(1)",
      "https://evil.example/collab",
      "//evil.example/collab",
      "/collab\\evil",
      "/collab\n/evil",
      "",
    ]) {
      expect(sanitizeNoticePath(unsafe)).toBeNull();
    }
    expect(resolveNoticeLink({ ...base, link: "javascript:alert(1)" })).toBeNull();
    expect(
      resolveNoticeLink({ kind: "handover_pending", link: "//evil.example", target_kind: "handover", target_id: "" }),
    ).toBeNull();
    // Explicit invalid links never fall back to a generated internal target.
    expect(
      resolveNoticeLink(
        {
          kind: "review_pending",
          link: "https://evil.example/collab",
          target_kind: "review",
          target_id: "44444444-4444-4444-8444-444444444401",
        },
        { workspaceSlug: "acme" },
      ),
    ).toBeNull();
    expect(
      resolveNoticeLink(
        {
          kind: "review_pending",
          link: "/other/collab/history",
          target_kind: "review",
          target_id: "44444444-4444-4444-8444-444444444401",
        },
        { workspaceSlug: "acme" },
      ),
    ).toBeNull();
    expect(
      resolveNoticeLink(
        {
          kind: "review_pending",
          link: "/acme/collab/history",
          target_kind: "review",
          target_id: "44444444-4444-4444-8444-444444444401",
        },
        { workspaceSlug: "other" },
      ),
    ).toBeNull();
    expect(
      resolveNoticeLink(
        {
          kind: "review_pending",
          link: "/other/collab/history",
          target_kind: "review",
          target_id: "44444444-4444-4444-8444-444444444401",
        },
        { workspaceSlug: "acme" },
      ),
    ).toBeNull();
    expect(
      resolveNoticeLink({ ...base, link: "/collab/sync?event=123" }, { workspaceSlug: "acme" }),
    ).toBe("/acme/collab/sync?event=123");
    expect(
      resolveNoticeLink({ ...base, link: "/acme/collab/sync?event=123" }, { workspaceSlug: "acme" }),
    ).toBe("/acme/collab/sync?event=123");
    expect(
      resolveNoticeLink({ ...base, link: "/%2e%2e/collab/history" }, { workspaceSlug: "acme" }),
    ).toBeNull();
    expect(
      resolveNoticeLink({ kind: "sync_failed", link: null, target_kind: "", target_id: "" }),
    ).toBe("/collab/sync");
    expect(
      resolveNoticeLink({ kind: "agent_failed", link: null, target_kind: "", target_id: "" }),
    ).toBe("/collab/history");
    expect(
      resolveNoticeLink({
        kind: "review_pending",
        link: "/collab/requirements/req-1",
        target_kind: "requirement",
        target_id: "req-1",
      }, { workspaceSlug: "acme" }),
    ).toBe("/acme/collab/requirements/req-1");
    expect(
      resolveNoticeLink({
        kind: "sync_failed",
        link: "/collab/sync?event=evt-1",
        target_kind: "",
        target_id: "",
      }, { workspaceSlug: "acme" }),
    ).toBe("/acme/collab/sync?event=evt-1");
    expect(
      resolveNoticeLink({ kind: "future_kind", link: null, target_kind: "event", target_id: "evt-2" }, { workspaceSlug: "acme" }),
    ).toBe("/acme/collab/history?event=evt-2");
    expect(
      resolveNoticeLink({ kind: "future_kind", link: null, target_kind: "", target_id: "" }),
    ).toBeNull();
    expect(
      resolveNoticeLink({ kind: "review_pending", link: null, target_kind: "unknown_object", target_id: "x" }),
    ).toBeNull();
  });

  it("maps server JumpLinkFor object routes to the integrated frontend routes", () => {
    const base = {
      kind: "review_pending",
      link: null,
      target_kind: "",
      target_id: "",
    };
    expect(
      resolveNoticeLink(
        { ...base, kind: "handover_pending", link: "/collab/handovers/h-1", target_kind: "handover", target_id: "h-1" },
        { workspaceSlug: "acme" },
      ),
    ).toBe("/acme/handovers/h-1");
    expect(
      resolveNoticeLink(
        { ...base, kind: "gate_pending", link: "/collab/reviews/g-1", target_kind: "gate", target_id: "g-1" },
        { workspaceSlug: "acme" },
      ),
    ).toBe("/acme/collab/reviews?gate_id=g-1");
    expect(
      resolveNoticeLink(
        { ...base, kind: "acceptance_pending", link: "/collab/acceptances/a-1", target_kind: "acceptance", target_id: "a-1" },
        { workspaceSlug: "acme" },
      ),
    ).toBe("/acme/collab/acceptances?acceptance_id=a-1");
    expect(
      resolveNoticeLink(
        { ...base, kind: "gate_pending", link: "/collab/reviews/g-2?from=notice", target_kind: "gate", target_id: "g-2" },
        { workspaceSlug: "acme" },
      ),
    ).toBe("/acme/collab/reviews?from=notice&gate_id=g-2");
    expect(
      resolveNoticeLink(
        { ...base, kind: "handover_pending", link: "/acme/collab/handovers/h-2", target_kind: "handover", target_id: "h-2" },
        { workspaceSlug: "acme" },
      ),
    ).toBe("/acme/handovers/h-2");
    expect(
      resolveNoticeLink(
        { ...base, kind: "handover_pending", link: null, target_kind: "handover", target_id: "" },
        { workspaceSlug: "acme" },
      ),
    ).toBe("/acme/handovers");
  });

  it("falls back to an empty list when a malformed payload cannot be parsed", () => {
    const parsed = parseWithFallback("not-an-object", NoticeListSchema, EMPTY_NOTICE_LIST, {
      endpoint: "GET /api/collab/v1/notices",
    });
    expect(parsed).toEqual(EMPTY_NOTICE_LIST);
    const withData = parseWithFallback(
      { data: { items: [{ id: "n-1", type: "returned", state: "unread" }], next_cursor: "" } },
      NoticeListSchema,
      EMPTY_NOTICE_LIST,
      { endpoint: "GET /api/collab/v1/notices" },
    );
    expect(withData.items).toHaveLength(1);
  });

  it("builds scoped list paths and maps contract errors", () => {
    const path = buildNoticeListPath({
      scope: PROJECT_A_SCOPE,
      state: "unread",
      type: "review_pending",
      cursor: "abc",
      limit: 25,
    });
    expect(path.startsWith(`${COLLAB_NOTICES_API_PREFIX}/notices?`)).toBe(true);
    const params = new URL(`https://api.example.test${path}`).searchParams;
    expect(params.get("scope_kind")).toBe("project");
    expect(params.get("tenant_id")).toBe(MOCK_NOTICE_TENANT_A);
    expect(params.get("workspace_id")).toBe(MOCK_NOTICE_WORKSPACE_A);
    expect(params.get("project_id")).toBe(MOCK_NOTICE_PROJECT_A);
    expect(params.get("state")).toBe("unread");
    expect(params.get("type")).toBe("review_pending");
    expect(params.get("cursor")).toBe("abc");
    expect(params.get("limit")).toBe("25");

    expect(collabNoticeErrorKey("DENIED")).toBe("errors.DENIED");
    expect(collabNoticeErrorKey("REV_CONFLICT")).toBe("errors.REV_CONFLICT");
    expect(collabNoticeErrorKey("UNKNOWN")).toBeUndefined();

    const denied = new ApiError("denied", 403, "Forbidden", { code: "DENIED" });
    const conflict = new ApiError("conflict", 409, "Conflict", { code: "REV_CONFLICT" });
    const unavailable = new ApiError("unavailable", 503, "Unavailable", {
      code: "SYNC_UNAVAILABLE",
      retryable: true,
    });
    expect(isNoticeForbiddenError(denied)).toBe(true);
    expect(isNoticeConflictError(conflict)).toBe(true);
    expect(isNoticeRetryableError(unavailable)).toBe(true);
    expect(isNoticeRetryableError(new TypeError("Failed to fetch"))).toBe(true);
    expect(isNoticeRetryableError(conflict)).toBe(false);
  });

  it("parses If-Match revs strictly", () => {
    expect(parseIfMatchRev("1")).toBe(1);
    expect(parseIfMatchRev('"3"')).toBe(3);
    expect(parseIfMatchRev(" 12 ")).toBe(12);
    expect(parseIfMatchRev("W/1")).toBeNull();
    expect(parseIfMatchRev('W/"1"')).toBeNull();
    expect(parseIfMatchRev("")).toBeNull();
    expect(parseIfMatchRev(undefined)).toBeNull();
    expect(parseIfMatchRev("abc")).toBeNull();
    expect(parseIfMatchRev("-1")).toBeNull();
  });
});

describe("T-14-C01@14b-M contract simulation: GET /notices", () => {
  it("lists only the caller's own notices inside the requested scope", async () => {
    const mock = new CollabNoticesContractMock();
    installMock(mock);

    const list = await collabNoticesApi.listNotices({ scope: WORKSPACE_A_SCOPE });
    expect(list.items).toHaveLength(11);
    expect(list.next_cursor).toBe("");
    expect(list.items.map((item) => item.id)).not.toContain(MOCK_NOTICE_IDS.other_recipient);
    expect(list.items.map((item) => item.id)).not.toContain(MOCK_NOTICE_IDS.tenant_b);
    expect(new Set(list.items.map((item) => item.kind))).toEqual(
      new Set([
        "review_pending",
        "baseline_pending",
        "handover_pending",
        "gate_pending",
        "acceptance_pending",
        "returned",
        "status_changed",
        "sync_failed",
        "agent_blocked",
        "agent_failed",
        "role_unmapped",
      ]),
    );
    expect(list.items.every((item) => item.recipient_id === MOCK_NOTICE_PRINCIPAL_ID)).toBe(true);

    const tenantList = await collabNoticesApi.listNotices({ scope: TENANT_A_SCOPE });
    expect(tenantList.items).toHaveLength(11);
    const projectList = await collabNoticesApi.listNotices({ scope: PROJECT_A_SCOPE });
    expect(projectList.items).toHaveLength(11);
  });

  it("filters by read state and notice type and paginates with filter-bound cursors", async () => {
    const mock = new CollabNoticesContractMock();
    installMock(mock);

    const unread = await collabNoticesApi.listNotices({ scope: WORKSPACE_A_SCOPE, state: "unread" });
    expect(unread.items).toHaveLength(10);
    expect(unread.items.every((item) => item.state === "unread")).toBe(true);
    const read = await collabNoticesApi.listNotices({ scope: WORKSPACE_A_SCOPE, state: "read" });
    expect(read.items.map((item) => item.id)).toEqual([MOCK_NOTICE_IDS.acceptance_pending]);
    const review = await collabNoticesApi.listNotices({
      scope: WORKSPACE_A_SCOPE,
      type: "review_pending",
    });
    expect(review.items.map((item) => item.id)).toEqual([MOCK_NOTICE_IDS.review_pending]);

    const page1 = await collabNoticesApi.listNotices({ scope: WORKSPACE_A_SCOPE, limit: 3 });
    expect(page1.items).toHaveLength(3);
    expect(page1.next_cursor).not.toBe("");
    const page2 = await collabNoticesApi.listNotices({
      scope: WORKSPACE_A_SCOPE,
      limit: 3,
      cursor: page1.next_cursor,
    });
    expect(page2.items).toHaveLength(3);
    const page3 = await collabNoticesApi.listNotices({
      scope: WORKSPACE_A_SCOPE,
      limit: 3,
      cursor: page2.next_cursor,
    });
    expect(page3.items).toHaveLength(3);
    const page4 = await collabNoticesApi.listNotices({
      scope: WORKSPACE_A_SCOPE,
      limit: 3,
      cursor: page3.next_cursor,
    });
    expect(page4.items).toHaveLength(2);
    expect(page4.next_cursor).toBe("");
    const allIds = [...page1.items, ...page2.items, ...page3.items, ...page4.items].map((item) => item.id);
    expect(new Set(allIds).size).toBe(11);

    const mismatchError = await expectApiError(
      collabNoticesApi.listNotices({
        scope: WORKSPACE_A_SCOPE,
        state: "unread",
        cursor: page1.next_cursor,
      }),
    );
    expect(mismatchError.status).toBe(400);
    expect(errorBody(mismatchError)).toMatchObject({ code: "INVALID_FIELD", field: "cursor" });

    const invalidLimit = await expectApiError(
      collabNoticesApi.listNotices({ scope: WORKSPACE_A_SCOPE, limit: 501 }),
    );
    expect(errorBody(invalidLimit).field).toBe("limit");
    const invalidState = await expectApiError(
      collabNoticesApi.listNotices({ scope: WORKSPACE_A_SCOPE, state: "bogus" as "unread" }),
    );
    expect(errorBody(invalidState).field).toBe("state");
    const legacyType = await expectApiError(
      collabNoticesApi.listNotices({ scope: WORKSPACE_A_SCOPE, type: "pending_review" }),
    );
    expect(legacyType.status).toBe(400);
    expect(errorBody(legacyType)).toMatchObject({ code: "INVALID_FIELD", field: "type" });
  });

  it("denies without notice.read and hides other tenants", async () => {
    const mock = new CollabNoticesContractMock();
    mock.principal.canReadNotices = false;
    installMock(mock);
    const denied = await expectApiError(
      collabNoticesApi.listNotices({ scope: WORKSPACE_A_SCOPE }),
    );
    expect(denied.status).toBe(403);
    expect(errorBody(denied).code).toBe("DENIED");
    expect(mock.audit.some((entry) => entry.result === "denied" && entry.action === "notice.read")).toBe(true);

    const otherTenantMock = new CollabNoticesContractMock();
    installMock(otherTenantMock);
    const hidden = await expectApiError(
      collabNoticesApi.listNotices({
        scope: {
          kind: "workspace",
          tenant_id: MOCK_NOTICE_TENANT_B,
          workspace_id: MOCK_NOTICE_WORKSPACE_B,
        },
      }),
    );
    expect(hidden.status).toBe(404);
    expect(errorBody(hidden).code).toBe("NOT_FOUND");
  });

  it("summarizes unread totals across pages without double counting", async () => {
    const mock = new CollabNoticesContractMock();
    installMock(mock);

    const summary = await fetchNoticeUnreadSummary(WORKSPACE_A_SCOPE, { limit: 2 });
    expect(summary.total).toBe(10);
    expect(summary.byKind).toEqual({
      review_pending: 1,
      baseline_pending: 1,
      handover_pending: 1,
      gate_pending: 1,
      returned: 1,
      status_changed: 1,
      sync_failed: 1,
      agent_blocked: 1,
      agent_failed: 1,
      role_unmapped: 1,
    });
  });

  it("walks past the first 10 pages and counts kinds that only appear on the last page", async () => {
    const pageSize = 500;
    const pages = 11;
    const seenCursors: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = new URL(typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url);
        const cursor = url.searchParams.get("cursor") ?? "";
        seenCursors.push(cursor);
        const pageIndex = cursor ? Number(cursor.slice(1)) : 1;
        const items =
          pageIndex < pages
            ? Array.from({ length: pageSize }, (_, index) => ({
                id: `notice-${pageIndex}-${index}`,
                type: "review_pending",
                state: "unread",
              }))
            : [{ id: "notice-last-page", type: "baseline_pending", state: "unread" }];
        return new Response(
          JSON.stringify({
            items,
            next_cursor: pageIndex < pages ? `c${pageIndex + 1}` : "",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }),
    );

    const summary = await fetchNoticeUnreadSummary(WORKSPACE_A_SCOPE, { limit: 500 });
    expect(seenCursors).toEqual(["", "c2", "c3", "c4", "c5", "c6", "c7", "c8", "c9", "c10", "c11"]);
    expect(summary.total).toBe(5001);
    expect(summary.byKind).toEqual({ review_pending: 5000, baseline_pending: 1 });
  });

  it("rejects a repeated cursor instead of returning a truncated summary", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = new URL(typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url);
        const cursor = url.searchParams.get("cursor") ?? "";
        return new Response(
          JSON.stringify({
            items: cursor
              ? [{ id: "notice-2", type: "sync_failed", state: "unread" }]
              : [{ id: "notice-1", type: "review_pending", state: "unread" }],
            next_cursor: "loop-cursor",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }),
    );

    await expect(fetchNoticeUnreadSummary(WORKSPACE_A_SCOPE)).rejects.toThrow(/repeated a cursor/);
  });

  it("rejects when a later page fails instead of showing partial counts", async () => {
    let calls = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = new URL(typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url);
        calls += 1;
        if (url.searchParams.get("cursor")) {
          return new Response(
            JSON.stringify({ error: { code: "INTERNAL", message: "page failed" } }),
            { status: 500, headers: { "Content-Type": "application/json" } },
          );
        }
        return new Response(
          JSON.stringify({
            items: [{ id: "notice-1", type: "review_pending", state: "unread" }],
            next_cursor: "c2",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }),
    );

    await expect(fetchNoticeUnreadSummary(WORKSPACE_A_SCOPE)).rejects.toBeInstanceOf(ApiError);
    expect(calls).toBe(2);
  });

  it("cancels the unread summary walk when the signal aborts", async () => {
    const controller = new AbortController();
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        controller.abort();
        return new Response(
          JSON.stringify({
            items: [{ id: "notice-1", type: "review_pending", state: "unread" }],
            next_cursor: "c2",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }),
    );

    await expect(
      fetchNoticeUnreadSummary(WORKSPACE_A_SCOPE, { signal: controller.signal }),
    ).rejects.toMatchObject({ name: "AbortError" });
  });
});

describe("T-14-C01@14b-M contract simulation: POST /notices/{id}/read", () => {
  it("marks an unread notice read with Idempotency-Key and If-Match and updates list state", async () => {
    const mock = new CollabNoticesContractMock();
    installMock(mock);

    const result = await collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.review_pending, {
      rev: 1,
      idempotencyKey: "key-read-1",
    });
    expect(result.data?.id).toBe(MOCK_NOTICE_IDS.review_pending);
    expect(result.data?.state).toBe("read");
    expect(result.data?.rev).toBe(2);
    expect(result.data?.read_at).not.toBeNull();

    const stored = mock.notices.find((item) => item.id === MOCK_NOTICE_IDS.review_pending);
    expect(stored?.state).toBe("read");
    expect(stored?.rev).toBe(2);

    const unread = await collabNoticesApi.listNotices({ scope: WORKSPACE_A_SCOPE, state: "unread" });
    expect(unread.items).toHaveLength(9);
    const summary = await fetchNoticeUnreadSummary(WORKSPACE_A_SCOPE);
    expect(summary.total).toBe(9);
    expect(summary.byKind.review_pending).toBeUndefined();
    expect(mock.audit.some((entry) => entry.result === "applied" && entry.action === "notice.read")).toBe(true);
  });

  it("replays the same Idempotency-Key request and rejects reuse for another notice", async () => {
    const mock = new CollabNoticesContractMock();
    installMock(mock);

    const first = await collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.review_pending, {
      rev: 1,
      idempotencyKey: "key-read-replay",
    });
    expect(first.data?.rev).toBe(2);

    // Replay after rev advanced: same key, same request replays the stored
    // result without re-checking If-Match.
    const replay = await collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.review_pending, {
      rev: 1,
      idempotencyKey: "key-read-replay",
    });
    expect(replay.data?.rev).toBe(2);
    expect(replay.data?.state).toBe("read");
    expect(replay.trace_id).toBe(first.trace_id);
    expect(mock.audit.some((entry) => entry.result === "replayed")).toBe(true);

    const direct = mock.handle({
      method: "POST",
      path: `${COLLAB_NOTICES_API_PREFIX}/notices/${MOCK_NOTICE_IDS.review_pending}/read`,
      headers: { "Idempotency-Key": "key-read-replay", "If-Match": "99" },
    });
    expect(direct.status).toBe(200);
    expect(direct.headers["Idempotent-Replayed"]).toBe("true");

    const reused = await expectApiError(
      collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.handover_pending, {
        rev: 1,
        idempotencyKey: "key-read-replay",
      }),
    );
    expect(reused.status).toBe(409);
    expect(errorBody(reused)).toMatchObject({ code: "KEY_REUSED", field: "Idempotency-Key" });
  });

  it("requires Idempotency-Key and a strong integer If-Match, releasing the key on failure", async () => {
    const mock = new CollabNoticesContractMock();
    installMock(mock);

    const missingKey = await expectApiError(
      collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.review_pending, {
        rev: 1,
        idempotencyKey: "",
      }),
    );
    expect(missingKey.status).toBe(400);
    expect(errorBody(missingKey)).toMatchObject({ code: "INVALID_FIELD", field: "Idempotency-Key" });

    const weak = mock.handle({
      method: "POST",
      path: `${COLLAB_NOTICES_API_PREFIX}/notices/${MOCK_NOTICE_IDS.review_pending}/read`,
      headers: { "Idempotency-Key": "key-weak", "If-Match": "W/1" },
    });
    expect(weak.status).toBe(400);
    expect(weak.body).toMatchObject({ code: "INVALID_FIELD", field: "If-Match" });

    const missingPrecondition = mock.handle({
      method: "POST",
      path: `${COLLAB_NOTICES_API_PREFIX}/notices/${MOCK_NOTICE_IDS.review_pending}/read`,
      headers: { "Idempotency-Key": "key-no-ifmatch" },
    });
    expect(missingPrecondition.status).toBe(400);
    expect(missingPrecondition.body).toMatchObject({ code: "INVALID_FIELD", field: "If-Match" });

    // Failed If-Match released key-weak, so the corrected retry with the same key succeeds.
    const retry = mock.handle({
      method: "POST",
      path: `${COLLAB_NOTICES_API_PREFIX}/notices/${MOCK_NOTICE_IDS.review_pending}/read`,
      headers: { "Idempotency-Key": "key-weak", "If-Match": "1" },
    });
    expect(retry.status).toBe(200);
    expect(mock.notices.find((item) => item.id === MOCK_NOTICE_IDS.review_pending)?.state).toBe("read");
  });

  it("returns REV_CONFLICT for a stale rev and allows retry with the fresh rev", async () => {
    const mock = new CollabNoticesContractMock();
    installMock(mock);

    const conflict = await expectApiError(
      collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.handover_pending, {
        rev: 99,
        idempotencyKey: "key-conflict",
      }),
    );
    expect(conflict.status).toBe(409);
    expect(errorBody(conflict).code).toBe("REV_CONFLICT");
    expect(mock.notices.find((item) => item.id === MOCK_NOTICE_IDS.handover_pending)?.state).toBe("unread");

    // The failed precondition released the key, so the same key retries cleanly.
    const retry = await collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.handover_pending, {
      rev: 1,
      idempotencyKey: "key-conflict",
    });
    expect(retry.data?.id).toBe(MOCK_NOTICE_IDS.handover_pending);
    expect(retry.data?.state).toBe("read");
  });

  it("hides other-recipient and other-tenant notices with 404 and denies without permission", async () => {
    const mock = new CollabNoticesContractMock();
    installMock(mock);

    const otherRecipient = await expectApiError(
      collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.other_recipient, {
        rev: 1,
        idempotencyKey: "key-other-user",
      }),
    );
    expect(otherRecipient.status).toBe(404);
    expect(errorBody(otherRecipient).code).toBe("NOT_FOUND");

    const otherTenant = await expectApiError(
      collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.tenant_b, {
        rev: 1,
        idempotencyKey: "key-other-tenant",
      }),
    );
    expect(otherTenant.status).toBe(404);

    mock.principal.canReadNotices = false;
    const denied = await expectApiError(
      collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.review_pending, {
        rev: 1,
        idempotencyKey: "key-denied",
      }),
    );
    expect(denied.status).toBe(403);
    expect(errorBody(denied).code).toBe("DENIED");
    expect(mock.notices.find((item) => item.id === MOCK_NOTICE_IDS.review_pending)?.state).toBe("unread");
  });

  it("checks authorization before replaying a stored idempotent response", async () => {
    const mock = new CollabNoticesContractMock();
    installMock(mock);

    const first = await collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.review_pending, {
      rev: 1,
      idempotencyKey: "key-auth-before-replay",
    });
    expect(first.data?.state).toBe("read");

    mock.principal.canReadNotices = false;
    const denied = await expectApiError(
      collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.review_pending, {
        rev: 1,
        idempotencyKey: "key-auth-before-replay",
      }),
    );
    expect(denied.status).toBe(403);
    expect(errorBody(denied).code).toBe("DENIED");
  });

  it("keeps marking an already-read notice idempotent without bumping rev", async () => {
    const mock = new CollabNoticesContractMock();
    installMock(mock);

    const before = mock.notices.find((item) => item.id === MOCK_NOTICE_IDS.acceptance_pending);
    expect(before?.state).toBe("read");
    const result = await collabNoticesApi.markNoticeRead(MOCK_NOTICE_IDS.acceptance_pending, {
      rev: before?.rev ?? 1,
      idempotencyKey: "key-already-read",
    });
    expect(result.data?.state).toBe("read");
    expect(result.data?.rev).toBe(before?.rev);
  });
});

describe("T-14-C01@14b-M contract simulation: duplicate events stay idempotent", () => {
  it("does not create a second notice or bump unread counts for a repeated event", async () => {
    const mock = new CollabNoticesContractMock();
    installMock(mock);
    expect(mock.notices).toHaveLength(13);

    const duplicateEvent: MockNoticeRecord = {
      id: "77000000-0000-4000-8000-000000000099",
      rev: 1,
      kind: "review_pending",
      state: "unread",
      link: "/collab/requirements/44444444-4444-4444-8444-444444444401",
      target_kind: "requirement",
      target_id: "44444444-4444-4444-8444-444444444401",
      recipient_id: MOCK_NOTICE_PRINCIPAL_ID,
      event_id: "88888888-8888-4888-8888-888888888801",
      event_type: "review.requested",
      source: "review",
      created_at: "2026-12-27T12:30:00Z",
      read_at: null,
      tenant_id: MOCK_NOTICE_TENANT_A,
      workspace_id: MOCK_NOTICE_WORKSPACE_A,
      project_id: MOCK_NOTICE_PROJECT_A,
    };
    const duplicate = mock.deliver(duplicateEvent);
    expect(duplicate.outcome).toBe("duplicate");
    expect(mock.notices).toHaveLength(13);
    expect(await fetchNoticeUnreadSummary(WORKSPACE_A_SCOPE)).toMatchObject({ total: 10 });

    const fresh: MockNoticeRecord = {
      ...duplicateEvent,
      id: "77000000-0000-4000-8000-000000000100",
      event_id: "88888888-8888-4888-8888-888888888899",
    };
    const created = mock.deliver(fresh);
    expect(created.outcome).toBe("created");
    expect(mock.notices).toHaveLength(14);
    expect(await fetchNoticeUnreadSummary(WORKSPACE_A_SCOPE)).toMatchObject({ total: 11 });
  });
});

describe("T-14-C01@14b-M query cache keys and page flattening", () => {
  it("scopes cache keys by user, tenant, workspace, project and permission version", () => {
    const baseCtx = {
      userId: "user-1",
      tenantId: MOCK_NOTICE_TENANT_A,
      workspaceId: MOCK_NOTICE_WORKSPACE_A,
      projectId: MOCK_NOTICE_PROJECT_A,
      permissionVersion: 1,
    };
    const filters = { state: "unread" as const, type: "review_pending", limit: 20 };
    const key = collabNoticesKeys.list(baseCtx, filters);
    expect(collabNoticesKeys.list({ ...baseCtx, userId: "user-2" }, filters)).not.toEqual(key);
    expect(collabNoticesKeys.list({ ...baseCtx, tenantId: MOCK_NOTICE_TENANT_B }, filters)).not.toEqual(key);
    expect(collabNoticesKeys.list({ ...baseCtx, workspaceId: MOCK_NOTICE_WORKSPACE_B }, filters)).not.toEqual(key);
    expect(collabNoticesKeys.list({ ...baseCtx, projectId: undefined }, filters)).not.toEqual(key);
    expect(collabNoticesKeys.list({ ...baseCtx, permissionVersion: 2 }, filters)).not.toEqual(key);
    expect(collabNoticesKeys.all(baseCtx).slice(0, 2)).toEqual(["collab", "notices"]);
    expect(collabNoticesKeys.unreadSummary(baseCtx, 500).slice(0, 2)).toEqual(["collab", "notices"]);
  });

  it("flattens pages and drops duplicate ids across page boundaries", () => {
    const make = (id: string) => ({
      id,
      rev: 1,
      kind: "returned",
      state: "unread" as const,
      title: id,
      body: "",
      link: null,
      target_kind: "",
      target_id: "",
      recipient_id: MOCK_NOTICE_PRINCIPAL_ID,
      event_id: null,
      event_type: "review.requested",
      occurred_at: null,
      source: null,
      created_at: null,
      updated_at: null,
      read_at: null,
      tenant_id: null,
      workspace_id: null,
      project_id: null,
    });
    const flattened = flattenNoticePages([
      { items: [make("a"), make("b")], next_cursor: "c1" },
      { items: [make("b"), make("c")], next_cursor: "" },
    ]);
    expect(flattened.map((item) => item.id)).toEqual(["a", "b", "c"]);
    expect(flattenNoticePages(undefined)).toEqual([]);
    expect(MOCK_NOTICE_OTHER_USER_ID).not.toBe(MOCK_NOTICE_PRINCIPAL_ID);
  });
});
