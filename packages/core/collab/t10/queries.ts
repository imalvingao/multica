import { queryOptions, useQuery } from "@tanstack/react-query";
import { collabApi } from "./api";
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
import { normalizeScope } from "./schema";
import type { CollabScope, CollabView } from "./types";

/**
 * Session/permission context folded into every collab query key so switching
 * user, tenant, workspace, project or permission version never serves a
 * previous actor's cached rows.
 */
export interface CollabCacheContext {
  userId?: string | null;
  permissionVersion?: string | number | null;
  tenantId?: string | null;
  workspaceId?: string | null;
  projectId?: string | null;
}

export function collabCacheContext(ctx?: CollabCacheContext) {
  return [
    ctx?.userId ?? "anonymous",
    ctx?.permissionVersion ?? 0,
    ctx?.tenantId ?? "auto",
    ctx?.workspaceId ?? "auto",
    ctx?.projectId ?? "auto",
  ] as const;
}

export interface RequirementListFilters {
  view?: CollabView;
  state?: string;
  type?: string;
  q?: string;
  handoverPending?: boolean;
  cursor?: string | null;
  limit?: number;
}

export const collabKeys = {
  all: () => ["collab"] as const,
  requirements: (
    scope: CollabScope,
    ctx: CollabCacheContext | undefined,
    filters?: RequirementListFilters,
  ) =>
    [
      "collab",
      "requirements",
      normalizeScope(scope),
      collabCacheContext(ctx),
      {
        view: filters?.view ?? "all",
        state: filters?.state ?? "",
        type: filters?.type ?? "",
        q: filters?.q?.trim() ?? "",
        handoverPending: filters?.handoverPending === true,
        cursor: filters?.cursor ?? null,
        limit: filters?.limit ?? null,
      },
    ] as const,
  requirement: (id: string, ctx?: CollabCacheContext) =>
    ["collab", "requirement", id, collabCacheContext(ctx)] as const,
  notes: (id: string, ctx?: CollabCacheContext) =>
    ["collab", "requirement", id, collabCacheContext(ctx), "notes"] as const,
  attachments: (
    scope: CollabScope,
    requirementId: string | undefined,
    ctx?: CollabCacheContext,
  ) =>
    [
      "collab",
      "attachments",
      normalizeScope(scope),
      requirementId ?? "all",
      collabCacheContext(ctx),
    ] as const,
  reviews: (id: string, ctx?: CollabCacheContext) =>
    ["collab", "requirement", id, collabCacheContext(ctx), "reviews"] as const,
  templates: (
    scope: CollabScope,
    ctx?: CollabCacheContext,
    filters?: { type?: string },
  ) =>
    [
      "collab",
      "templates",
      normalizeScope(scope),
      collabCacheContext(ctx),
      { type: filters?.type ?? "" },
    ] as const,
  template: (id: string, ctx?: CollabCacheContext) =>
    ["collab", "template", id, collabCacheContext(ctx)] as const,
  events: (entity: string, ctx?: CollabCacheContext) =>
    ["collab", "events", entity, collabCacheContext(ctx)] as const,
};

export function collabRequirementListOptions(params: {
  scope: CollabScope;
  ctx?: CollabCacheContext;
  view?: CollabView;
  state?: string;
  type?: string;
  q?: string;
  handoverPending?: boolean;
  cursor?: string | null;
  limit?: number;
}) {
  const filters: RequirementListFilters = {
    view: params.view,
    state: params.state,
    type: params.type,
    q: params.q,
    handoverPending: params.handoverPending,
    cursor: params.cursor,
    limit: params.limit,
  };
  return queryOptions({
    queryKey: collabKeys.requirements(params.scope, params.ctx, filters),
    queryFn: ({ signal }) =>
      collabApi.listRequirements(
        {
          scope: params.scope,
          view: params.view,
          state: params.state,
          type: params.type,
          q: params.q,
          handoverPending: params.handoverPending,
          cursor: params.cursor,
          limit: params.limit,
        },
        { signal, tenantId: params.ctx?.tenantId ?? null },
      ),
    retry: false,
  });
}

export function collabRequirementDetailOptions(
  id: string,
  ctx?: CollabCacheContext,
) {
  return queryOptions({
    queryKey: collabKeys.requirement(id, ctx),
    queryFn: ({ signal }) =>
      collabApi.getRequirement(id, { signal, tenantId: ctx?.tenantId ?? null }),
    enabled: !!id,
    retry: false,
  });
}

export function collabNotesOptions(id: string, ctx?: CollabCacheContext) {
  return queryOptions({
    queryKey: collabKeys.notes(id, ctx),
    queryFn: ({ signal }) =>
      collabApi.listNotes(id, undefined, {
        signal,
        tenantId: ctx?.tenantId ?? null,
      }),
    enabled: !!id,
    retry: false,
  });
}

export function collabAttachmentsOptions(params: {
  scope: CollabScope;
  requirementId?: string;
  ctx?: CollabCacheContext;
}) {
  return queryOptions({
    queryKey: collabKeys.attachments(
      params.scope,
      params.requirementId,
      params.ctx,
    ),
    queryFn: ({ signal }) =>
      collabApi.listAttachments(
        { scope: params.scope, requirement_id: params.requirementId },
        undefined,
        { signal, tenantId: params.ctx?.tenantId ?? null },
      ),
    enabled: !!normalizeScope(params.scope).tenant_id,
    retry: false,
  });
}

export function collabReviewsOptions(id: string, ctx?: CollabCacheContext) {
  return queryOptions({
    queryKey: collabKeys.reviews(id, ctx),
    queryFn: ({ signal }) =>
      collabApi.listReviews(id, undefined, {
        signal,
        tenantId: ctx?.tenantId ?? null,
      }),
    enabled: !!id,
    retry: false,
  });
}

export function collabTemplatesOptions(params: {
  scope: CollabScope;
  ctx?: CollabCacheContext;
  type?: string;
}) {
  return queryOptions({
    queryKey: collabKeys.templates(params.scope, params.ctx, {
      type: params.type,
    }),
    queryFn: ({ signal }) =>
      collabApi.listTemplates(
        { scope: params.scope, type: params.type },
        { signal, tenantId: params.ctx?.tenantId ?? null },
      ),
    enabled: !!normalizeScope(params.scope).tenant_id,
    retry: false,
  });
}

export function collabTemplateOptions(id: string, ctx?: CollabCacheContext) {
  return queryOptions({
    queryKey: collabKeys.template(id, ctx),
    queryFn: ({ signal }) =>
      collabApi.getTemplate(id, { signal, tenantId: ctx?.tenantId ?? null }),
    enabled: !!id,
    retry: false,
  });
}

export function collabEventsOptions(params: {
  requirementId: string;
  ctx?: CollabCacheContext;
  enabled?: boolean;
}) {
  const entity = `requirement:${params.requirementId}`;
  return queryOptions({
    queryKey: collabKeys.events(entity, params.ctx),
    queryFn: ({ signal }) =>
      collabApi.listEvents(
        { entity },
        { signal, tenantId: params.ctx?.tenantId ?? null },
      ),
    enabled: !!params.requirementId && params.enabled !== false,
    retry: false,
  });
}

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
