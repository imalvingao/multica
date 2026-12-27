import { queryOptions } from "@tanstack/react-query";
import { collabApi } from "./api";
import type { CollabListParams, CollabScope } from "./schema";

export interface CollabQueryContext {
  tenantId?: string | null;
  workspaceId?: string | null;
}

export function collabScopeCacheKey(scope?: Partial<CollabScope> | null): string {
  if (!scope || !scope.kind) return "none";
  return [
    scope.kind,
    scope.tenant_id ?? "",
    scope.workspace_id ?? "",
    scope.project_id ?? "",
  ].join(":");
}

export const collabKeys = {
  root: (tenantId?: string | null, workspaceId?: string | null) =>
    ["collab", tenantId ?? "no-tenant", workspaceId ?? "no-workspace"] as const,
  all: (ctx: CollabQueryContext) => collabKeys.root(ctx.tenantId, ctx.workspaceId),
  orgs: (ctx: CollabQueryContext, params?: CollabListParams) =>
    [
      ...collabKeys.all(ctx),
      "orgs",
      "list",
      collabScopeCacheKey(params?.scope),
      params?.cursor ?? "",
      params?.limit ?? 0,
    ] as const,
  org: (ctx: CollabQueryContext, orgId: string) => [...collabKeys.all(ctx), "orgs", "detail", orgId] as const,
  orgMembers: (ctx: CollabQueryContext, orgId: string, params?: CollabListParams) =>
    [
      ...collabKeys.all(ctx),
      "orgs",
      orgId,
      "members",
      params?.cursor ?? "",
      params?.limit ?? 0,
    ] as const,
  bindings: (ctx: CollabQueryContext, params?: CollabListParams) =>
    [
      ...collabKeys.all(ctx),
      "bindings",
      "list",
      collabScopeCacheKey(params?.scope),
      params?.cursor ?? "",
      params?.limit ?? 0,
    ] as const,
  binding: (ctx: CollabQueryContext, bindingId: string) =>
    [...collabKeys.all(ctx), "bindings", "detail", bindingId] as const,
  requirement: (ctx: CollabQueryContext, requirementId: string) =>
    [...collabKeys.all(ctx), "requirements", "detail", requirementId] as const,
  requirementNominations: (ctx: CollabQueryContext, requirementId: string, roles: string[]) =>
    [
      ...collabKeys.all(ctx),
      "requirements",
      requirementId,
      "nominations",
      roles.join("\u0000"),
    ] as const,
};

export function orgListQueryOptions(
  ctx: CollabQueryContext,
  params?: CollabListParams,
  enabled = true,
) {
  return queryOptions({
    queryKey: collabKeys.orgs(ctx, params),
    queryFn: () => collabApi.listOrgs(params),
    enabled: enabled && Boolean(ctx.tenantId),
  });
}

export function orgQueryOptions(ctx: CollabQueryContext, orgId: string, enabled = true) {
  return queryOptions({
    queryKey: collabKeys.org(ctx, orgId),
    queryFn: () => collabApi.getOrg(orgId),
    enabled: enabled && Boolean(ctx.tenantId) && Boolean(orgId),
  });
}

export function orgMembersQueryOptions(
  ctx: CollabQueryContext,
  orgId: string,
  params?: CollabListParams,
  enabled = true,
) {
  return queryOptions({
    queryKey: collabKeys.orgMembers(ctx, orgId, params),
    queryFn: () => collabApi.listMembers(orgId, params),
    enabled: enabled && Boolean(ctx.tenantId) && Boolean(orgId),
  });
}

export function bindingListQueryOptions(
  ctx: CollabQueryContext,
  params?: CollabListParams,
  enabled = true,
) {
  return queryOptions({
    queryKey: collabKeys.bindings(ctx, params),
    queryFn: () => collabApi.listBindings(params),
    enabled: enabled && Boolean(ctx.tenantId),
  });
}

export function bindingQueryOptions(ctx: CollabQueryContext, bindingId: string, enabled = true) {
  return queryOptions({
    queryKey: collabKeys.binding(ctx, bindingId),
    queryFn: () => collabApi.getBinding(bindingId),
    enabled: enabled && Boolean(ctx.tenantId) && Boolean(bindingId),
  });
}

export function requirementQueryOptions(
  ctx: CollabQueryContext,
  requirementId: string,
  enabled = true,
) {
  return queryOptions({
    queryKey: collabKeys.requirement(ctx, requirementId),
    queryFn: () => collabApi.getRequirement(requirementId),
    enabled: enabled && Boolean(ctx.tenantId) && Boolean(requirementId),
  });
}

export function requirementNominationsQueryOptions(
  ctx: CollabQueryContext,
  requirementId: string,
  roles: string[],
  enabled = true,
) {
  const normalizedRoles = [...new Set(roles.map((role) => role.trim()).filter(Boolean))];
  return queryOptions({
    queryKey: collabKeys.requirementNominations(ctx, requirementId, normalizedRoles),
    queryFn: async () => {
      const responses = await Promise.all(
        normalizedRoles.map((role) => collabApi.getNomination(requirementId, role)),
      );
      return Object.fromEntries(responses.map((response) => [response.data.role || "", response.data]));
    },
    enabled: enabled && Boolean(ctx.tenantId) && Boolean(requirementId) && normalizedRoles.length > 0,
  });
}
