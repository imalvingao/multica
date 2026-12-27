import { queryOptions, useQuery } from "@tanstack/react-query";
import {
  getHandover,
  getHandoverConfig,
  listHandovers,
  type HandoverEnvelope,
  type HandoverListResult,
  type HandoverScope,
} from "./api";
import { partitionHandovers } from "./logic";
import { EMPTY_HANDOVER_LIST, type SubjectKind } from "./schema";

export const handoverKeys = {
  all: (
    scope: Pick<HandoverScope, "tenantId" | "workspaceId" | "projectId" | "kind">,
  ) =>
    [
      "collab",
      "handovers",
      scope.tenantId ?? "__none__",
      scope.workspaceId,
      scope.projectId ?? "__none__",
      scope.kind ?? "workspace",
    ] as const,
  listPrefix: (scope: HandoverScope) => [...handoverKeys.all(scope), "list"] as const,
  list: (
    scope: HandoverScope,
    params: { limit?: number; cursor?: string } = {},
  ) =>
    [
      ...handoverKeys.listPrefix(scope),
      params.limit ?? 50,
      params.cursor ?? "",
    ] as const,
  detail: (scope: HandoverScope, id: string) =>
    [...handoverKeys.all(scope), "detail", id] as const,
  config: (scope: HandoverScope, subjectKind: SubjectKind) =>
    [...handoverKeys.all(scope), "config", subjectKind] as const,
};

export function handoverListQueryOptions(
  scope: HandoverScope,
  params: { limit?: number; cursor?: string } = {},
) {
  return queryOptions({
    queryKey: handoverKeys.list(scope, params),
    queryFn: ({ signal }) =>
      listHandovers(scope, {
        limit: params.limit,
        cursor: params.cursor,
        signal,
      }),
  });
}

export function handoverDetailQueryOptions(
  scope: HandoverScope,
  handoverId: string,
) {
  return queryOptions({
    queryKey: handoverKeys.detail(scope, handoverId),
    queryFn: ({ signal }) => getHandover(handoverId, { signal }),
  });
}

export function handoverConfigQueryOptions(
  scope: HandoverScope,
  subjectKind: SubjectKind,
) {
  return queryOptions({
    queryKey: handoverKeys.config(scope, subjectKind),
    queryFn: ({ signal }) => getHandoverConfig(scope, subjectKind, { signal }),
  });
}

/**
 * Pending-for-me count for the navigation badge. Contract v0.1 has no
 * server-side pending view filter, so the count is derived from the first page
 * (up to 100 records — the contract's `limit` maximum is 500).
 */
export function usePendingHandoverCount(
  scope: HandoverScope | null | undefined,
  actorId: string | null | undefined,
  options: { enabled?: boolean } = {},
): number {
  const enabled = Boolean(scope && actorId && (options.enabled ?? true));
  const fallbackScope: HandoverScope = {
    tenantId: scope?.tenantId ?? null,
    workspaceId: scope?.workspaceId ?? "__none__",
    projectId: scope?.projectId ?? null,
    kind: scope?.kind ?? "workspace",
  };
  const { data } = useQuery({
    ...handoverListQueryOptions(scope ?? fallbackScope, { limit: 100 }),
    enabled,
  });
  if (!scope || !actorId) return 0;
  return partitionHandovers(data?.items ?? [], actorId).pendingForMe.length;
}

export type { HandoverEnvelope, HandoverListResult };
export { EMPTY_HANDOVER_LIST };
