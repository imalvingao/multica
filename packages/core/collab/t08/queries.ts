import { queryOptions } from "@tanstack/react-query";
import type { CollabClient } from "./api";
import type { CollabScopeQuery, ListSolutionsParams, SolutionType } from "./types";

/**
 * Stable cache scope for collab queries: workspace/project/tenant identity is
 * part of every key so switching scope or workspace never reuses another
 * scope's server state.
 */
export function collabScopeKey(scope?: CollabScopeQuery | null): string {
  return [
    scope?.scope_kind ?? "workspace",
    scope?.tenant_id ?? "",
    scope?.workspace_id ?? "",
    scope?.project_id ?? "",
  ].join(":");
}

export function collabKeys(scopeKey: string) {
  return {
    all: () => ["collab", scopeKey] as const,
    epics: () => ["collab", scopeKey, "epics"] as const,
    epic: (id: string) => ["collab", scopeKey, "epics", id] as const,
    epicSolutions: (epicId: string, type?: SolutionType | null) =>
      ["collab", scopeKey, "epics", epicId, "solutions", type ?? "all"] as const,
    epicStories: (epicId: string) =>
      ["collab", scopeKey, "epics", epicId, "stories"] as const,
    baselines: () => ["collab", scopeKey, "baselines"] as const,
  };
}

export function epicListOptions(
  client: CollabClient,
  scope: CollabScopeQuery,
  q?: string | null,
) {
  const search = q?.trim() || undefined;
  return queryOptions({
    queryKey: [...collabKeys(collabScopeKey(scope)).epics(), search ?? ""] as const,
    queryFn: () => client.listEpics(search ? { ...scope, q: search } : scope),
  });
}

export function epicDetailOptions(client: CollabClient, scope: CollabScopeQuery, id: string) {
  return queryOptions({
    queryKey: collabKeys(collabScopeKey(scope)).epic(id),
    queryFn: () => client.getEpic(id),
    enabled: !!id,
  });
}

export function epicSolutionsOptions(
  client: CollabClient,
  scope: CollabScopeQuery,
  epicId: string,
  type?: SolutionType | null,
) {
  const params: ListSolutionsParams = { ...scope, epic: epicId, ...(type ? { type } : {}) };
  return queryOptions({
    queryKey: collabKeys(collabScopeKey(scope)).epicSolutions(epicId, type),
    queryFn: () => client.listSolutions(params),
    enabled: !!epicId,
  });
}

export function epicStoriesOptions(client: CollabClient, scope: CollabScopeQuery, epicId: string) {
  return queryOptions({
    queryKey: collabKeys(collabScopeKey(scope)).epicStories(epicId),
    queryFn: () => client.listStories({ ...scope, epic: epicId }),
    enabled: !!epicId,
  });
}

export function baselineListOptions(client: CollabClient, scope: CollabScopeQuery) {
  return queryOptions({
    queryKey: collabKeys(collabScopeKey(scope)).baselines(),
    queryFn: () => client.listBaselines(scope),
    retry: false,
  });
}
