import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query";
import { collabApi, collabExecutionApi, collabStoriesApi } from "./api";
import { scopeKey, validateScope } from "./scope";
import type { StoryListParams } from "./schema";
import type { CollabListPage, CollabScope } from "./types";

/**
 * Collab cache scope: tenant, workspace, and project ids are part of every
 * query key so switching tenant/workspace never shows another context's
 * stories and late responses land under the context that requested them.
 */
export interface CollabQueryContext {
  tenantId?: string | null;
  workspaceId?: string | null;
  projectId?: string | null;
}

export function collabContextKey(ctx: CollabQueryContext = {}): string {
  return [ctx.tenantId ?? "", ctx.workspaceId ?? "", ctx.projectId ?? ""].join(":");
}

export const collabKeys = {
  all: (input: string | CollabQueryContext = {}) =>
    typeof input === "string"
      ? (["collab", input] as const)
      : (["collab", collabContextKey(input)] as const),
  iterations: (tenantId: string) => ["collab", tenantId, "iterations"] as const,
  iterationList: (tenantId: string, scope: CollabScope | null, state?: string) =>
    [...collabKeys.iterations(tenantId), "list", scopeKey(scope), state ?? ""] as const,
  iterationDetail: (tenantId: string, id: string) =>
    [...collabKeys.iterations(tenantId), "detail", id] as const,
  releases: (tenantId: string) => ["collab", tenantId, "releases"] as const,
  releaseList: (tenantId: string, scope: CollabScope | null, state?: string) =>
    [...collabKeys.releases(tenantId), "list", scopeKey(scope), state ?? ""] as const,
  releaseDetail: (tenantId: string, id: string) =>
    [...collabKeys.releases(tenantId), "detail", id] as const,
  releaseParents: (tenantId: string, scope: CollabScope | null) =>
    [...collabKeys.releases(tenantId), "parents", scopeKey(scope)] as const,
  executionIterations: (tenantId: string) =>
    ["collab", tenantId, "execution", "iterations"] as const,
  executionIterationList: (
    tenantId: string,
    scope: CollabScope | null,
    state?: string,
    includeArchived?: boolean,
  ) =>
    [
      ...collabKeys.executionIterations(tenantId),
      "list",
      scopeKey(scope),
      state ?? "",
      includeArchived ? "archived" : "active",
    ] as const,
  executionReleases: (tenantId: string) =>
    ["collab", tenantId, "execution", "releases"] as const,
  executionReleaseList: (
    tenantId: string,
    scope: CollabScope | null,
    state?: string,
    includeArchived?: boolean,
  ) =>
    [
      ...collabKeys.executionReleases(tenantId),
      "list",
      scopeKey(scope),
      state ?? "",
      includeArchived ? "archived" : "active",
    ] as const,
  stories: (ctx: CollabQueryContext = {}, params: StoryListParams = {}) =>
    ["collab", collabContextKey(ctx), "stories", params] as const,
  story: (ctx: CollabQueryContext = {}, id = "") =>
    ["collab", collabContextKey(ctx), "story", id] as const,
};

export function iterationListInfiniteOptions(
  tenantId: string,
  scope: CollabScope | null,
  state?: string,
) {
  const validScope = scope && validateScope(scope) === null;
  return infiniteQueryOptions({
    queryKey: collabKeys.iterationList(tenantId, scope, state),
    queryFn: ({ pageParam }) =>
      collabApi.listIterations({
        scope: scope!,
        state: state || undefined,
        cursor: pageParam ?? undefined,
        limit: 50,
      }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (lastPage) => lastPage.next_cursor || undefined,
    enabled: !!tenantId && !!validScope,
  });
}

export function iterationDetailOptions(tenantId: string, id: string) {
  return queryOptions({
    queryKey: collabKeys.iterationDetail(tenantId, id),
    queryFn: () => collabApi.getIteration(id),
    enabled: !!tenantId && !!id,
  });
}

export function releaseListInfiniteOptions(
  tenantId: string,
  scope: CollabScope | null,
  state?: string,
) {
  const validScope = scope && validateScope(scope) === null;
  return infiniteQueryOptions({
    queryKey: collabKeys.releaseList(tenantId, scope, state),
    queryFn: ({ pageParam }) =>
      collabApi.listReleases({
        scope: scope!,
        state: state || undefined,
        cursor: pageParam ?? undefined,
        limit: 50,
      }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (lastPage) => lastPage.next_cursor || undefined,
    enabled: !!tenantId && !!validScope,
  });
}

export function releaseDetailOptions(tenantId: string, id: string) {
  return queryOptions({
    queryKey: collabKeys.releaseDetail(tenantId, id),
    queryFn: () => collabApi.getRelease(id),
    enabled: !!tenantId && !!id,
  });
}

/**
 * Releases in the exact scope of the release being created or edited, used to
 * populate the parent-release picker. The release list endpoint filters by
 * exact scope, so a tenant-wide query would never return workspace/project
 * parents.
 */
export function releaseParentOptionsOptions(tenantId: string, scope: CollabScope | null) {
  const validScope = !!scope && validateScope(scope) === null;
  return queryOptions({
    queryKey: collabKeys.releaseParents(tenantId, scope),
    queryFn: () => collabApi.listReleases({ scope: scope!, limit: 200 }),
    enabled: !!tenantId && validScope,
  });
}

export function collabStoriesOptions(ctx: CollabQueryContext, params: StoryListParams) {
  return queryOptions({
    queryKey: collabKeys.stories(ctx, params),
    queryFn: () => collabStoriesApi.list(params),
    retry: false,
  });
}

export function collabStoryOptions(ctx: CollabQueryContext, id: string) {
  return queryOptions({
    queryKey: collabKeys.story(ctx, id),
    queryFn: () => collabStoriesApi.get(id),
    enabled: id.length > 0,
    retry: false,
  });
}

/**
 * Consumes every page of an execution projection list using the same scope,
 * state and include_archived filters. The server caps `limit` at 500 and
 * returns `next_cursor` for the remainder (review R-1); stopping at the first
 * page hides targets and relations beyond item 500. If a later page fails the
 * query rejects so the page-level Retry can restart from the first page.
 */
async function listAllExecutionPages<T>(
  fetchPage: (cursor?: string) => Promise<CollabListPage<T>>,
): Promise<CollabListPage<T>> {
  const items: T[] = [];
  const seenCursors = new Set<string>();
  let cursor: string | undefined;
  let traceId: string | undefined;
  for (;;) {
    const page = await fetchPage(cursor);
    items.push(...page.items);
    if (page.trace_id) traceId = page.trace_id;
    const next = page.next_cursor?.trim();
    if (!next) break;
    if (seenCursors.has(next)) {
      throw new Error("Execution list pagination cursor did not advance");
    }
    seenCursors.add(next);
    cursor = next;
  }
  return {
    items,
    next_cursor: null,
    ...(traceId ? { trace_id: traceId } : {}),
  };
}

/**
 * Read-only execution-side iteration projection in the exact scope of the
 * iteration being viewed (the endpoint filters by exact scope).
 */
export function executionIterationListOptions(
  tenantId: string,
  scope: CollabScope | null,
  options: { state?: string; includeArchived?: boolean; limit?: number } = {},
) {
  const validScope = !!scope && validateScope(scope) === null;
  return queryOptions({
    queryKey: collabKeys.executionIterationList(
      tenantId,
      scope,
      options.state,
      options.includeArchived,
    ),
    queryFn: () =>
      listAllExecutionPages((cursor) =>
        collabExecutionApi.listIterations({
          scope: scope!,
          state: options.state || undefined,
          include_archived: options.includeArchived,
          limit: options.limit ?? 500,
          cursor,
        }),
      ),
    enabled: !!tenantId && validScope,
    retry: false,
  });
}

/** Read-only execution-side release projection for parent/child and content resolution. */
export function executionReleaseListOptions(
  tenantId: string,
  scope: CollabScope | null,
  options: { state?: string; includeArchived?: boolean; limit?: number } = {},
) {
  const validScope = !!scope && validateScope(scope) === null;
  return queryOptions({
    queryKey: collabKeys.executionReleaseList(
      tenantId,
      scope,
      options.state,
      options.includeArchived,
    ),
    queryFn: () =>
      listAllExecutionPages((cursor) =>
        collabExecutionApi.listReleases({
          scope: scope!,
          state: options.state || undefined,
          include_archived: options.includeArchived,
          limit: options.limit ?? 500,
          cursor,
        }),
      ),
    enabled: !!tenantId && validScope,
    retry: false,
  });
}
