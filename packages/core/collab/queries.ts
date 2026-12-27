import { queryOptions } from "@tanstack/react-query";
import { collabTemplateApi } from "./api";
import type {
  CollabScope,
  CollabTemplateRecord,
  TemplateLifecycle,
  TemplateView,
} from "./schema";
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

export interface CollabTemplateListQueryParams {
  view?: TemplateView;
  type?: string;
  state?: TemplateLifecycle;
  enabled?: boolean;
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
  templates: (
    identity: CollabIdentity,
    scope: CollabScope,
    params?: Pick<CollabTemplateListQueryParams, "view" | "type" | "state">,
  ) =>
    [
      ...collabKeys.templatesBase(identity, scope),
      params?.view ?? "effective",
      params?.state ?? "all",
      params?.type ?? "all",
    ] as const,
  template: (identity: CollabIdentity, scope: CollabScope, id: string) =>
    [...collabKeys.templatesBase(identity, scope), "detail", id] as const,
};

const MAX_LIST_PAGES = 20;
const LIST_PAGE_LIMIT = 500;

export function collabTemplateListOptions(
  identity: CollabIdentity,
  scope: CollabScope,
  params?: CollabTemplateListQueryParams,
) {
  const view = params?.view ?? "effective";
  return queryOptions<CollabTemplateRecord[]>({
    queryKey: collabKeys.templates(identity, scope, {
      view,
      type: params?.type,
      state: params?.state,
    }),
    queryFn: async ({ signal }) => {
      const items: CollabTemplateRecord[] = [];
      let cursor: string | undefined;
      for (let page = 0; page < MAX_LIST_PAGES; page += 1) {
        const list = await collabTemplateApi.listTemplates(
          {
            scope,
            view,
            type: params?.type,
            state: params?.state,
            limit: LIST_PAGE_LIMIT,
            cursor,
          },
          signal,
        );
        items.push(...list.items);
        if (!list.next_cursor) break;
        cursor = list.next_cursor;
      }
      return items;
    },
    enabled: params?.enabled ?? true,
  });
}
