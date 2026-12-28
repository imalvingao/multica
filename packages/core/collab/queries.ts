import { queryOptions } from "@tanstack/react-query";
import { collabTemplateApi } from "./api";
import { collabAcceptanceApi } from "./acceptances-api";
import type { AcceptanceKind } from "./schema";
import type {
  AcceptanceListView,
  AcceptanceRecord,
  AcceptanceResult,
  CollabAcceptanceListParams,
} from "./acceptances";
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
  acceptancesBase: (identity: CollabIdentity, scope: CollabScope) =>
    [
      "collab",
      identity.userId || "anonymous",
      identity.tenantId,
      identity.workspaceId ?? "",
      identity.projectId ?? "",
      String(identity.permissionVersion ?? ""),
      "acceptances",
      scopeKey(scope),
    ] as const,
  acceptances: (
    identity: CollabIdentity,
    scope: CollabScope,
    params?: CollabAcceptanceListQueryParams,
  ) =>
    [
      ...collabKeys.acceptancesBase(identity, scope),
      params?.view ?? "to_me",
      Array.isArray(params?.status)
        ? params.status.join(",")
        : (params?.status ?? "all"),
      Array.isArray(params?.kind)
        ? params.kind.join(",")
        : (params?.kind ?? "all"),
      params?.subjectKind ?? "all",
      params?.subjectId ?? "all",
      params?.key ?? "all",
    ] as const,
  acceptance: (identity: CollabIdentity, scope: CollabScope, id: string) =>
    [...collabKeys.acceptancesBase(identity, scope), "detail", id] as const,
};

export interface CollabAcceptanceListQueryParams {
  view?: AcceptanceListView;
  status?: AcceptanceResult | AcceptanceResult[];
  kind?: AcceptanceKind | AcceptanceKind[];
  subjectKind?: CollabAcceptanceListParams["subjectKind"];
  subjectId?: string;
  key?: string;
  enabled?: boolean;
}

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

export function collabAcceptanceListOptions(
  identity: CollabIdentity,
  scope: CollabScope,
  params?: CollabAcceptanceListQueryParams,
) {
  const view = params?.view ?? "to_me";
  return queryOptions<AcceptanceRecord[]>({
    queryKey: collabKeys.acceptances(identity, scope, {
      view,
      status: params?.status,
      kind: params?.kind,
      subjectKind: params?.subjectKind,
      subjectId: params?.subjectId,
      key: params?.key,
    }),
    queryFn: async ({ signal }) => {
      const items: AcceptanceRecord[] = [];
      let cursor: string | undefined;
      for (let page = 0; page < MAX_LIST_PAGES; page += 1) {
        const list = await collabAcceptanceApi.listAcceptances(
          {
            scope,
            view,
            status: params?.status,
            kind: params?.kind,
            subjectKind: params?.subjectKind,
            subjectId: params?.subjectId,
            key: params?.key,
            limit: LIST_PAGE_LIMIT,
            cursor,
          } as CollabAcceptanceListParams,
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

export function collabAcceptanceOptions(
  identity: CollabIdentity,
  scope: CollabScope,
  id: string,
  enabled = true,
) {
  return queryOptions<AcceptanceRecord>({
    queryKey: collabKeys.acceptance(identity, scope, id),
    queryFn: () => collabAcceptanceApi.getAcceptance(id),
    enabled: enabled && !!id,
  });
}
