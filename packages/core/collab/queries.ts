import { queryOptions, useQuery } from "@tanstack/react-query";
import {
  getHandover,
  getHandoverConfig,
  getRequirementRoles,
  listHandovers,
  type HandoverConfigOptions,
  type HandoverEnvelope,
  type HandoverListParams,
  type HandoverListResult,
  type HandoverScope,
} from "./api";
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
    params: HandoverListParams = {},
  ) =>
    [
      ...handoverKeys.listPrefix(scope),
      params.view ?? "all",
      params.status ?? "",
      params.subjectKind ?? "",
      params.subjectId ?? "",
      params.requirementId ?? "",
      params.active === undefined ? "" : String(params.active),
      params.limit ?? 50,
      params.cursor ?? "",
    ] as const,
  detail: (scope: HandoverScope, id: string) =>
    [...handoverKeys.all(scope), "detail", id] as const,
  config: (
    scope: HandoverScope,
    subjectKind: SubjectKind,
    options: { templateType?: string | null; currentState?: string | null } = {},
  ) =>
    [
      ...handoverKeys.all(scope),
      "config",
      subjectKind,
      options.templateType ?? "",
      options.currentState ?? "",
    ] as const,
  requirementRoles: (scope: HandoverScope, requirementId: string) =>
    [...handoverKeys.all(scope), "requirement-roles", requirementId] as const,
};

export function handoverListQueryOptions(
  scope: HandoverScope,
  params: HandoverListParams = {},
) {
  return queryOptions({
    queryKey: handoverKeys.list(scope, params),
    queryFn: ({ signal }) =>
      listHandovers(scope, {
        ...params,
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
  options: HandoverConfigOptions = {},
) {
  return queryOptions({
    queryKey: handoverKeys.config(scope, subjectKind, options),
    queryFn: ({ signal }) =>
      getHandoverConfig(scope, subjectKind, { ...options, signal }),
  });
}

export function handoverRequirementRolesQueryOptions(
  scope: HandoverScope,
  requirementId: string,
  enabled: boolean,
) {
  return queryOptions({
    queryKey: handoverKeys.requirementRoles(scope, requirementId),
    queryFn: ({ signal }) => getRequirementRoles(requirementId, { signal }),
    enabled: enabled && requirementId.length > 0,
  });
}

/**
 * Pending-for-me count for the navigation badge. Uses the server-side
 * `view=pending` filter (matching the caller's actor kind and ID) and reports
 * the count from the first page (limit 100; the contract's maximum is 500).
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
    ...handoverListQueryOptions(scope ?? fallbackScope, {
      limit: 100,
      view: "pending",
    }),
    enabled,
  });
  if (!scope || !actorId) return 0;
  return data?.items.length ?? 0;
}

export type { HandoverEnvelope, HandoverListResult };
export { EMPTY_HANDOVER_LIST };
