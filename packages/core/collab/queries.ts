import { queryOptions } from "@tanstack/react-query";
import { collabTemplateApi } from "./api";
import type { CollabScope, CollabTemplateRecord } from "./schema";
import { scopeKey } from "./inheritance";

/**
 * Query keys include user, tenant, workspace, project and permission version
 * per ARCH-MUL-002 §3.5, so switching identity/scope or refreshing permissions
 * cannot reuse another actor's cached template list.
 */
export interface CollabIdentity {
  userId: string;
  tenantId: string;
  workspaceId?: string | null;
  projectId?: string | null;
  permissionVersion?: string | number | null;
}

export const collabKeys = {
  all: () => ["collab"] as const,
  templatesBase: (identity: CollabIdentity, scope: CollabScope) =>
    [
      "collab",
      identity.userId || "anonymous",
      identity.tenantId,
      identity.workspaceId ?? "",
      identity.projectId ?? "",
      String(identity.permissionVersion ?? ""),
      "templates",
      scopeKey(scope),
    ] as const,
  templates: (identity: CollabIdentity, scope: CollabScope, type?: string) =>
    [...collabKeys.templatesBase(identity, scope), type ?? "all"] as const,
  template: (identity: CollabIdentity, scope: CollabScope, id: string) =>
    [...collabKeys.templatesBase(identity, scope), "detail", id] as const,
};

export function collabTemplateListOptions(
  identity: CollabIdentity,
  scope: CollabScope,
  params?: { type?: string; enabled?: boolean },
) {
  return queryOptions<CollabTemplateRecord[]>({
    queryKey: collabKeys.templates(identity, scope, params?.type),
    queryFn: async ({ signal }) => {
      const list = await collabTemplateApi.listTemplates(
        { scope, type: params?.type },
        signal,
      );
      return list.items;
    },
    enabled: params?.enabled ?? true,
  });
}
