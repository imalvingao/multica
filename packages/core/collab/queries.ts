import { queryOptions } from "@tanstack/react-query";
import { collabTemplateApi } from "./api";
import { collabGateApi } from "./gates-api";
import type {
  CollabGateListParams,
  GateListView,
  GateRecord,
  GateRecordResult,
  GateSubjectKind,
} from "./gates";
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
  gatesBase: (identity: CollabIdentity, scope: CollabScope) =>
    [
      "collab",
      identity.userId || "anonymous",
      identity.tenantId,
      identity.workspaceId ?? "",
      identity.projectId ?? "",
      String(identity.permissionVersion ?? ""),
      "gates",
      scopeKey(scope),
    ] as const,
  gates: (
    identity: CollabIdentity,
    scope: CollabScope,
    params?: Pick<
      CollabGateListQueryParams,
      "view" | "status" | "stage" | "subjectKind" | "subjectId"
    >,
  ) =>
    [
      ...collabKeys.gatesBase(identity, scope),
      params?.view ?? "to_me",
      Array.isArray(params?.status)
        ? params.status.join(",")
        : (params?.status ?? "all"),
      params?.stage ?? "all",
      params?.subjectKind ?? "all",
      params?.subjectId ?? "all",
    ] as const,
  gate: (identity: CollabIdentity, scope: CollabScope, id: string) =>
    [...collabKeys.gatesBase(identity, scope), "detail", id] as const,
};

export interface CollabGateListQueryParams {
  view?: GateListView;
  status?: GateRecordResult | GateRecordResult[];
  stage?: string;
  subjectKind?: GateSubjectKind;
  subjectId?: string;
  enabled?: boolean;
}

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

export function collabGateListOptions(
  identity: CollabIdentity,
  scope: CollabScope,
  params?: CollabGateListQueryParams,
) {
  const view = params?.view ?? "to_me";
  return queryOptions<GateRecord[]>({
    queryKey: collabKeys.gates(identity, scope, {
      view,
      status: params?.status,
      stage: params?.stage,
      subjectKind: params?.subjectKind,
      subjectId: params?.subjectId,
    }),
    queryFn: async ({ signal }) => {
      const items: GateRecord[] = [];
      let cursor: string | undefined;
      for (let page = 0; page < MAX_LIST_PAGES; page += 1) {
        const list = await collabGateApi.listGates(
          {
            scope,
            view,
            status: params?.status,
            stage: params?.stage,
            subjectKind: params?.subjectKind,
            subjectId: params?.subjectId,
            limit: LIST_PAGE_LIMIT,
            cursor,
          } as CollabGateListParams,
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

export function collabGateOptions(
  identity: CollabIdentity,
  scope: CollabScope,
  id: string,
  enabled = true,
) {
  return queryOptions<GateRecord>({
    queryKey: collabKeys.gate(identity, scope, id),
    queryFn: () => collabGateApi.getGate(id),
    enabled: enabled && !!id,
  });
}
