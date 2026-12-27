import { api } from "../api";
import { parseWithFallback } from "../api/schema";
import {
  EMPTY_NOTICE_LIST,
  EMPTY_NOTICE_READ_ENVELOPE,
  NoticeListSchema,
  NoticeReadEnvelopeSchema,
  type Notice,
  type NoticeList,
  type NoticeReadEnvelope,
} from "./notices-schema";

export const COLLAB_NOTICES_API_PREFIX = "/api/collab/v1";

export interface NoticeScope {
  kind: "tenant" | "workspace" | "project";
  tenant_id: string;
  workspace_id?: string;
  project_id?: string;
}

export interface ListNoticesParams {
  scope: NoticeScope;
  /** Notice state filter: `unread` or `read`. Omit for all notices. */
  state?: "unread" | "read" | "";
  /** Notice kind filter, e.g. `review_pending` (server rejects unknown types). */
  type?: string;
  cursor?: string;
  /** Contract list page size: default 50, max 500. */
  limit?: number;
}

/**
 * Builds `GET /notices`. The contract resolves the list scope from
 * `scope_kind` plus the scope identifiers and paginates with cursor/limit.
 */
export function buildNoticeListPath(params: ListNoticesParams): string {
  const search = new URLSearchParams();
  search.set("scope_kind", params.scope.kind);
  if (params.scope.tenant_id) search.set("tenant_id", params.scope.tenant_id);
  if (params.scope.workspace_id) search.set("workspace_id", params.scope.workspace_id);
  if (params.scope.project_id) search.set("project_id", params.scope.project_id);
  if (params.state) search.set("state", params.state);
  if (params.type) search.set("type", params.type);
  if (params.cursor) search.set("cursor", params.cursor);
  if (params.limit !== undefined) search.set("limit", String(params.limit));
  return `${COLLAB_NOTICES_API_PREFIX}/notices?${search.toString()}`;
}

export const collabNoticesApi = {
  /** GET /notices — in-app notices addressed to the caller (own only). */
  async listNotices(
    params: ListNoticesParams,
    options?: { signal?: AbortSignal },
  ): Promise<NoticeList> {
    const raw = await api.request(
      buildNoticeListPath(params),
      options?.signal ? { signal: options.signal } : undefined,
    );
    return parseWithFallback<NoticeList>(raw, NoticeListSchema, EMPTY_NOTICE_LIST, {
      endpoint: "GET /api/collab/v1/notices",
    });
  },

  /**
   * POST /notices/{id}/read — mark one of the caller's own notices as read.
   * Contract writes require an Idempotency-Key; this resource route also
   * requires `If-Match` carrying the notice `rev` read from the list.
   */
  async markNoticeRead(
    noticeId: string,
    input: { rev: number; idempotencyKey: string },
  ): Promise<NoticeReadEnvelope> {
    const raw = await api.request(
      `${COLLAB_NOTICES_API_PREFIX}/notices/${encodeURIComponent(noticeId)}/read`,
      {
        method: "POST",
        headers: {
          "Idempotency-Key": input.idempotencyKey,
          "If-Match": String(input.rev),
        },
      },
    );
    return parseWithFallback<NoticeReadEnvelope>(
      raw,
      NoticeReadEnvelopeSchema,
      EMPTY_NOTICE_READ_ENVELOPE,
      { endpoint: "POST /api/collab/v1/notices/{id}/read" },
    );
  },
};

export interface NoticeUnreadSummary {
  total: number;
  byKind: Record<string, number>;
}

/**
 * Derives the unread total and per-kind counts. There is no dedicated unread
 * count endpoint in contract v0.1, so this walks every unread list page until
 * `next_cursor` is empty and deduplicates by notice id. A repeated cursor or a
 * failed page rejects instead of returning a silently truncated summary; the
 * caller must not present an incomplete walk as a complete unread count. A
 * server-provided `unread_count` overrides the walked total when present.
 */
export async function fetchNoticeUnreadSummary(
  scope: NoticeScope,
  options?: { limit?: number; signal?: AbortSignal },
): Promise<NoticeUnreadSummary> {
  const limit = Math.min(500, Math.max(1, options?.limit ?? 500));
  const seen = new Set<string>();
  const seenCursors = new Set<string>();
  const byKind: Record<string, number> = {};
  let total: number | undefined;
  let cursor = "";
  let page = 0;

  while (true) {
    if (options?.signal?.aborted) {
      throw new DOMException("Aborted", "AbortError");
    }
    const list = await collabNoticesApi.listNotices(
      { scope, state: "unread", cursor: cursor || undefined, limit },
      { signal: options?.signal },
    );
    page += 1;
    if (total === undefined && typeof list.unread_count === "number") {
      total = list.unread_count;
    }
    for (const item of list.items) {
      const key = item.id || `anon-${page}-${seen.size}`;
      if (seen.has(key)) continue;
      seen.add(key);
      byKind[item.kind] = (byKind[item.kind] ?? 0) + 1;
    }
    const nextCursor = list.next_cursor;
    if (!nextCursor) break;
    if (nextCursor === cursor || seenCursors.has(nextCursor)) {
      throw new Error("notice unread summary pagination repeated a cursor");
    }
    seenCursors.add(cursor);
    cursor = nextCursor;
  }

  const walked = seen.size;
  return {
    total: total ?? walked,
    byKind,
  };
}

export type { Notice };
