import { queryOptions } from "@tanstack/react-query";
import { collabApi } from "./api";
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
  handoverPending?: boolean;
  cursor?: string | null;
  limit?: number;
}) {
  const filters: RequirementListFilters = {
    view: params.view,
    state: params.state,
    type: params.type,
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
