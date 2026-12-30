import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query";
import { collabSyncApi, type ListSyncParams } from "./api";
import type { CollabSyncScope, SyncRecordList } from "./schema";

/**
 * Cache context for collab views. Per ARCH-MUL-002 §3.5 the cache key carries
 * user, tenant, workspace, project and permission version so a scope, account
 * or permission change never reads another context's cached records.
 */
export interface CollabSyncCacheContext {
  userId: string;
  tenantId: string;
  workspaceId: string;
  projectId?: string;
  permissionVersion?: string | number;
}

export interface SyncListFilters {
  status?: string;
  object_type?: string;
  limit?: number;
}

export const collabSyncKeys = {
  all: (ctx: CollabSyncCacheContext) =>
    [
      "collab",
      "sync",
      ctx.userId,
      ctx.tenantId,
      ctx.workspaceId,
      ctx.projectId ?? "",
      String(ctx.permissionVersion ?? 0),
    ] as const,
  list: (ctx: CollabSyncCacheContext, filters: SyncListFilters) =>
    [
      ...collabSyncKeys.all(ctx),
      "list",
      filters.status ?? "",
      filters.object_type ?? "",
      filters.limit ?? 50,
    ] as const,
};

export interface SyncListQueryInput {
  scope: CollabSyncScope;
  filters: SyncListFilters;
}

export function syncListOptions(
  ctx: CollabSyncCacheContext,
  input: SyncListQueryInput,
) {
  const params: ListSyncParams = { scope: input.scope, ...input.filters };
  return queryOptions({
    queryKey: collabSyncKeys.list(ctx, input.filters),
    queryFn: ({ signal }) => collabSyncApi.listSync(params, { signal }),
  });
}

export function syncListInfiniteOptions(
  ctx: CollabSyncCacheContext,
  input: SyncListQueryInput,
) {
  return infiniteQueryOptions<SyncRecordList, Error, { pages: SyncRecordList[] }, readonly unknown[], string>({
    queryKey: collabSyncKeys.list(ctx, input.filters),
    queryFn: ({ signal, pageParam }) =>
      collabSyncApi.listSync({ scope: input.scope, ...input.filters, cursor: pageParam || undefined }, { signal }),
    initialPageParam: "",
    getNextPageParam: (lastPage) => (lastPage.next_cursor ? lastPage.next_cursor : undefined),
  });
}

/** Flattens loaded pages for rendering. */
export function flattenSyncPages(pages: SyncRecordList[] | undefined): SyncRecordList["items"] {
  if (!pages) return [];
  return pages.flatMap((page) => page.items);
}

export * from "./trace-queries";
