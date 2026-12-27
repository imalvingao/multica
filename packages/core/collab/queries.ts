import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query";
import { collabApi } from "./api";
import { scopeKey, validateScope } from "./scope";
import type { CollabScope } from "./types";

export const collabKeys = {
  all: (tenantId: string) => ["collab", tenantId] as const,
  iterations: (tenantId: string) => [...collabKeys.all(tenantId), "iterations"] as const,
  iterationList: (tenantId: string, scope: CollabScope | null, state?: string) =>
    [...collabKeys.iterations(tenantId), "list", scopeKey(scope), state ?? ""] as const,
  iterationDetail: (tenantId: string, id: string) =>
    [...collabKeys.iterations(tenantId), "detail", id] as const,
  releases: (tenantId: string) => [...collabKeys.all(tenantId), "releases"] as const,
  releaseList: (tenantId: string, scope: CollabScope | null, state?: string) =>
    [...collabKeys.releases(tenantId), "list", scopeKey(scope), state ?? ""] as const,
  releaseDetail: (tenantId: string, id: string) =>
    [...collabKeys.releases(tenantId), "detail", id] as const,
  releaseParents: (tenantId: string, scope: CollabScope | null) =>
    [...collabKeys.releases(tenantId), "parents", scopeKey(scope)] as const,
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
