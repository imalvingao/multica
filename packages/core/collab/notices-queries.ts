import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query";
import {
  collabNoticesApi,
  fetchNoticeUnreadSummary,
  type ListNoticesParams,
  type NoticeScope,
  type NoticeUnreadSummary,
} from "./notices-api";
import type { NoticeList } from "./notices-schema";

/**
 * Cache context per ARCH-MUL-002 §3.5: keys carry user, tenant, workspace,
 * project and permission version so switching context never reads another
 * context's cached notices, and late responses land in their old key only.
 */
export interface CollabNoticesCacheContext {
  userId: string;
  tenantId: string;
  workspaceId: string;
  projectId?: string;
  permissionVersion?: string | number;
}

export interface NoticeListFilters {
  state?: "unread" | "read" | "";
  type?: string;
  limit?: number;
}

export const collabNoticesKeys = {
  all: (ctx: CollabNoticesCacheContext) =>
    [
      "collab",
      "notices",
      ctx.userId,
      ctx.tenantId,
      ctx.workspaceId,
      ctx.projectId ?? "",
      String(ctx.permissionVersion ?? 0),
    ] as const,
  list: (ctx: CollabNoticesCacheContext, filters: NoticeListFilters) =>
    [
      ...collabNoticesKeys.all(ctx),
      "list",
      filters.state ?? "",
      filters.type ?? "",
      filters.limit ?? 50,
    ] as const,
  unreadSummary: (ctx: CollabNoticesCacheContext, limit: number) =>
    [...collabNoticesKeys.all(ctx), "unread-summary", limit] as const,
};

export interface NoticeListQueryInput {
  scope: NoticeScope;
  filters: NoticeListFilters;
}

export function noticeListInfiniteOptions(
  ctx: CollabNoticesCacheContext,
  input: NoticeListQueryInput,
) {
  return infiniteQueryOptions<
    NoticeList,
    Error,
    { pages: NoticeList[] },
    readonly unknown[],
    string
  >({
    queryKey: collabNoticesKeys.list(ctx, input.filters),
    queryFn: ({ signal, pageParam }) => {
      const params: ListNoticesParams = {
        scope: input.scope,
        ...input.filters,
        cursor: pageParam || undefined,
      };
      return collabNoticesApi.listNotices(params, { signal });
    },
    initialPageParam: "",
    getNextPageParam: (lastPage) => (lastPage.next_cursor ? lastPage.next_cursor : undefined),
  });
}

export function noticeUnreadSummaryOptions(
  ctx: CollabNoticesCacheContext,
  input: { scope: NoticeScope; limit?: number },
) {
  const limit = input.limit ?? 500;
  return queryOptions<NoticeUnreadSummary>({
    queryKey: collabNoticesKeys.unreadSummary(ctx, limit),
    queryFn: ({ signal }) =>
      fetchNoticeUnreadSummary(input.scope, { limit, maxPages: 10, signal }),
  });
}

/** Flattens loaded pages, dropping duplicate ids that shifted across pages. */
export function flattenNoticePages(pages: NoticeList[] | undefined): NoticeList["items"] {
  if (!pages) return [];
  const seen = new Set<string>();
  const out: NoticeList["items"] = [];
  for (const page of pages) {
    for (const item of page.items) {
      if (item.id) {
        if (seen.has(item.id)) continue;
        seen.add(item.id);
      }
      out.push(item);
    }
  }
  return out;
}
