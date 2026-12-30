import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query";
import {
  collabApi,
  type CollabAuditQuery,
  type CollabEventQuery,
  type CollabListScope,
} from "./api";

/** Workspace/project/tenant scope shared by collab cache keys and requests. */
export interface CollabScope extends CollabListScope {
  wsId: string;
}

export interface CollabEventsInput {
  entity?: string;
  type?: string;
  source?: string;
  actorType?: string;
  actorId?: string;
  taskId?: string;
  failureKind?: string;
  since?: string;
  until?: string;
  limit?: number;
}

export interface CollabAuditInput {
  category?: string;
  action?: string;
  actionPrefix?: string;
  actorType?: string;
  actorId?: string;
  targetType?: string;
  targetId?: string;
  result?: string;
  reasonCode?: string;
  from?: string;
  to?: string;
  limit?: number;
}

export interface CollabContextInput {
  taskId?: string;
  asOf?: string;
}

function normalizeEventsInput(input: CollabEventsInput = {}): CollabEventsInput {
  return {
    entity: input.entity?.trim() || undefined,
    type: input.type?.trim() || undefined,
    source: input.source?.trim() || undefined,
    actorType: input.actorType?.trim() || undefined,
    actorId: input.actorId?.trim() || undefined,
    taskId: input.taskId?.trim() || undefined,
    failureKind: input.failureKind?.trim() || undefined,
    since: input.since?.trim() || undefined,
    until: input.until?.trim() || undefined,
    limit: input.limit,
  };
}

function normalizeAuditInput(input: CollabAuditInput = {}): CollabAuditInput {
  return {
    category: input.category?.trim() || undefined,
    action: input.action?.trim() || undefined,
    actionPrefix: input.actionPrefix?.trim() || undefined,
    actorType: input.actorType?.trim() || undefined,
    actorId: input.actorId?.trim() || undefined,
    targetType: input.targetType?.trim() || undefined,
    targetId: input.targetId?.trim() || undefined,
    result: input.result?.trim() || undefined,
    reasonCode: input.reasonCode?.trim() || undefined,
    from: input.from?.trim() || undefined,
    to: input.to?.trim() || undefined,
    limit: input.limit,
  };
}

function normalizeContextInput(input: CollabContextInput = {}): CollabContextInput {
  return {
    taskId: input.taskId?.trim() || undefined,
    asOf: input.asOf?.trim() || undefined,
  };
}

function scopeParts(scope: CollabScope) {
  return [scope.wsId, scope.tenantId ?? "__none__", scope.projectId ?? ""] as const;
}

/** Map the workspace-scoped cache scope onto the contract's query scope. */
function apiScope(scope: CollabScope): CollabListScope {
  return {
    tenantId: scope.tenantId,
    workspaceId: scope.wsId,
    projectId: scope.projectId,
  };
}

export const collabKeys = {
  all: (wsId: string) => ["collab", wsId] as const,
  events: (scope: CollabScope, input: CollabEventsInput = {}) =>
    [...collabKeys.all(scope.wsId), "events", ...scopeParts(scope), normalizeEventsInput(input)] as const,
  audit: (scope: CollabScope, input: CollabAuditInput = {}) =>
    [...collabKeys.all(scope.wsId), "audit", ...scopeParts(scope), normalizeAuditInput(input)] as const,
  context: (scope: CollabScope, input: CollabContextInput = {}) =>
    [...collabKeys.all(scope.wsId), "context", ...scopeParts(scope), normalizeContextInput(input)] as const,
};

export function collabEventsInfiniteOptions(scope: CollabScope, input: CollabEventsInput = {}) {
  const normalized = normalizeEventsInput(input);
  return infiniteQueryOptions({
    queryKey: collabKeys.events(scope, normalized),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) =>
      collabApi.listEvents(
        {
          ...apiScope(scope),
          ...normalized,
          cursor: pageParam ?? undefined,
        },
        { signal },
      ),
    getNextPageParam: (last) => last.next_cursor || undefined,
    retry: false,
  });
}

export function collabAuditInfiniteOptions(scope: CollabScope, input: CollabAuditInput = {}) {
  const normalized = normalizeAuditInput(input);
  return infiniteQueryOptions({
    queryKey: collabKeys.audit(scope, normalized),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) =>
      collabApi.listAudit(
        {
          ...apiScope(scope),
          ...normalized,
          cursor: pageParam ?? undefined,
        },
        { signal },
      ),
    getNextPageParam: (last) => last.next_cursor || undefined,
    retry: false,
  });
}

export function collabContextOptions(scope: CollabScope, input: CollabContextInput = {}) {
  const normalized = normalizeContextInput(input);
  return queryOptions({
    queryKey: collabKeys.context(scope, normalized),
    queryFn: ({ signal }) => collabApi.getContext({ ...apiScope(scope), ...normalized }, { signal }),
    retry: false,
  });
}

/** Build API query objects from the history view's server-visible filters. */
export function collabEventsQueryFromServerFilters(
  scope: CollabScope,
  filters: CollabEventsInput,
): CollabEventQuery {
  return { ...apiScope(scope), ...normalizeEventsInput(filters) };
}

export function collabAuditQueryFromInput(scope: CollabScope, input: CollabAuditInput): CollabAuditQuery {
  return { ...apiScope(scope), ...normalizeAuditInput(input) };
}
