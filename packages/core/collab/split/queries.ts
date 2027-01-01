import { queryOptions, useQuery, type QueryClient } from "@tanstack/react-query";
import { collabSplitApi } from "./api";
import type { SplitClient } from "./client";
import { splitContextKey, type SplitQueryContext } from "./context";
import {
  isSplitTerminalStatus,
  type SplitBatch,
  type SplitKind,
  type SplitSourceKind,
  type SplitTraceKind,
} from "./schema";
import { clearSplitOfflineDrafts } from "./offline";
import { splitProjectionShouldPoll, splitTracePollDelay } from "./recovery";

export { splitContextKey };
export type { SplitQueryContext };

export const splitKeys = {
  /** Root for every split query; used to wipe all contexts on session exit. */
  root: ["collab-split"] as const,
  all: () => [...splitKeys.root] as const,
  context: (ctx: SplitQueryContext = {}) =>
    [...splitKeys.root, splitContextKey(ctx)] as const,
  options: (
    ctx: SplitQueryContext,
    kind: SplitSourceKind,
    id: string,
    existingPrimaryId?: string | null,
  ) =>
    [...splitKeys.context(ctx), "options", kind, id, existingPrimaryId ?? ""] as const,
  batch: (ctx: SplitQueryContext, batchId: string) =>
    [...splitKeys.context(ctx), "batch", batchId] as const,
  calls: (ctx: SplitQueryContext, batchId: string) =>
    [...splitKeys.context(ctx), "calls", batchId] as const,
  call: (ctx: SplitQueryContext, batchId: string, callRef: string) =>
    [...splitKeys.context(ctx), "calls", batchId, callRef] as const,
  trace: (ctx: SplitQueryContext, kind: SplitTraceKind, id: string) =>
    [...splitKeys.context(ctx), "trace", kind, id] as const,
  policy: (ctx: SplitQueryContext, templateId: string) =>
    [...splitKeys.context(ctx), "policy", templateId] as const,
};

export const SPLIT_POLL_BASE_MS = 2_000;
export const SPLIT_POLL_MAX_MS = 10_000;

/**
 * Poll a generating batch starting at 2s, backing off exponentially to 10s
 * (2s → 4s → 8s → 10s) as polls complete or fail, and stop as soon as the
 * batch reaches a terminal status (review, failed or committed). Contract
 * §3.4: "客户端每 2 秒轮询，退避到 10 秒，终态停止".
 */
export function splitPollInterval(
  batch: Pick<SplitBatch, "status"> | null | undefined,
  failureCount = 0,
  pollCount = 0,
): number | false {
  if (!batch) return false;
  if (isSplitTerminalStatus(batch.status)) return false;
  if (batch.status !== "generating") return false;
  const steps = Math.max(0, Math.min(3, Math.max(failureCount, pollCount)));
  return Math.min(SPLIT_POLL_BASE_MS * Math.pow(2, steps), SPLIT_POLL_MAX_MS);
}

export function splitOptionsQueryOptions(
  ctx: SplitQueryContext,
  kind: SplitSourceKind,
  id: string,
  options: { existingPrimaryId?: string | null } = {},
) {
  return queryOptions({
    queryKey: splitKeys.options(ctx, kind, id, options.existingPrimaryId),
    queryFn: () =>
      collabSplitApi.getOptions(kind, id, {
        tenantId: ctx.tenantId,
        existingPrimaryId: options.existingPrimaryId ?? undefined,
        scope: {
          scope_kind: ctx.projectId ? "project" : ctx.workspaceId ? "workspace" : "tenant",
          tenant_id: ctx.tenantId ?? undefined,
          workspace_id: ctx.workspaceId ?? undefined,
          project_id: ctx.projectId ?? undefined,
        },
      }),
    enabled: !!kind && !!id,
    retry: false,
  });
}

export function splitBatchQueryOptions(
  ctx: SplitQueryContext,
  batchId: string,
  options: { enabled?: boolean } = {},
) {
  return queryOptions({
    queryKey: splitKeys.batch(ctx, batchId),
    queryFn: () => collabSplitApi.getBatch(batchId, { tenantId: ctx.tenantId }),
    enabled: (options.enabled ?? true) && !!batchId,
    retry: false,
    refetchInterval: (query) => {
      // `dataUpdateCount` includes the initial fetch, so completed polls are
      // one less; failures also advance the backoff step.
      const polls = Math.max(0, (query.state.dataUpdateCount ?? 1) - 1);
      return splitPollInterval(query.state.data, query.state.fetchFailureCount, polls);
    },
  });
}

export function splitTraceQueryOptions(
  ctx: SplitQueryContext,
  kind: SplitTraceKind,
  id: string,
  cursor?: string,
) {
  return queryOptions({
    queryKey: [...splitKeys.trace(ctx, kind, id), cursor ?? ""] as const,
    queryFn: () => collabSplitApi.getTrace({ kind, id, cursor }, { tenantId: ctx.tenantId }),
    enabled: !!kind && !!id,
    retry: false,
  });
}

export function useSplitOptions(
  ctx: SplitQueryContext,
  kind: SplitSourceKind,
  id: string,
  options: { existingPrimaryId?: string | null; enabled?: boolean } = {},
) {
  return useQuery({
    ...splitOptionsQueryOptions(ctx, kind, id, options),
    enabled: (options.enabled ?? true) && !!kind && !!id,
  });
}

/** Options query backed by an injected {@link SplitClient} (provider fallback or mock). */
export function splitClientOptionsQueryOptions(
  client: SplitClient,
  ctx: SplitQueryContext,
  kind: SplitSourceKind,
  id: string,
  options: { existingPrimaryId?: string | null; enabled?: boolean } = {},
) {
  return queryOptions({
    queryKey: splitKeys.options(ctx, kind, id, options.existingPrimaryId),
    queryFn: () =>
      client.getOptions({
        sourceKind: kind,
        sourceId: id,
        existingPrimaryId: options.existingPrimaryId ?? undefined,
        scope: {
          scope_kind: ctx.projectId ? "project" : ctx.workspaceId ? "workspace" : "tenant",
          tenant_id: ctx.tenantId ?? undefined,
          workspace_id: ctx.workspaceId ?? undefined,
          project_id: ctx.projectId ?? undefined,
        },
      }),
    enabled: (options.enabled ?? true) && !!kind && !!id,
    retry: false,
  });
}

export function useSplitBatch(
  ctx: SplitQueryContext,
  batchId: string,
  options?: { enabled?: boolean },
) {
  return useQuery(splitBatchQueryOptions(ctx, batchId, options));
}

/** In-batch call details for every attempt (C-S3 `GET /batches/{b}/calls`). */
export function splitBatchCallsQueryOptions(
  ctx: SplitQueryContext,
  batchId: string,
  options: { enabled?: boolean } = {},
) {
  return queryOptions({
    queryKey: splitKeys.calls(ctx, batchId),
    queryFn: () => collabSplitApi.listBatchCalls(batchId, { tenantId: ctx.tenantId }),
    enabled: (options.enabled ?? true) && !!batchId,
    retry: false,
    refetchOnWindowFocus: false,
  });
}

export function useSplitBatchCalls(
  ctx: SplitQueryContext,
  batchId: string,
  options: { enabled?: boolean } = {},
) {
  return useQuery(splitBatchCallsQueryOptions(ctx, batchId, options));
}

export function useSplitTrace(
  ctx: SplitQueryContext,
  kind: SplitSourceKind,
  id: string,
  options: { enabled?: boolean } = {},
) {
  return useQuery({
    ...splitTraceQueryOptions(ctx, kind, id),
    enabled: (options.enabled ?? true) && !!kind && !!id,
  });
}

/**
 * After a successful commit, refresh both sides of the split: the collaboration
 * views (requirements, epics, stories, trace) and the issue side (lists and
 * details). The split batch cache is refreshed too so result ids render from
 * server state. Split keys live under `collab-split`, outside `collab`, so the
 * collab invalidation never drops a generating batch being polled.
 */
export async function invalidateSplitSuccess(
  queryClient: QueryClient,
  ctx: SplitQueryContext,
  options: { batchId?: string; sourceKind?: SplitSourceKind; sourceId?: string } = {},
): Promise<void> {
  const tasks: Array<Promise<unknown>> = [
    queryClient.invalidateQueries({ queryKey: ["collab"] }),
    queryClient.invalidateQueries({ queryKey: splitKeys.context(ctx) }),
  ];
  if (ctx.workspaceId) {
    tasks.push(queryClient.invalidateQueries({ queryKey: ["issues", ctx.workspaceId] }));
  }
  if (options.batchId) {
    tasks.push(
      queryClient.invalidateQueries({ queryKey: splitKeys.batch(ctx, options.batchId) }),
    );
  }
  if (options.sourceKind && options.sourceId) {
    tasks.push(
      queryClient.invalidateQueries({
        queryKey: splitKeys.trace(ctx, options.sourceKind, options.sourceId),
      }),
    );
  }
  await Promise.all(tasks);
}

/** Drop cached split queries for one context (or all contexts when omitted). */
export function clearSplitCache(queryClient: QueryClient, ctx?: SplitQueryContext): void {
  queryClient.removeQueries({
    queryKey: ctx ? splitKeys.context(ctx) : splitKeys.all(),
  });
}

/**
 * Drop cached candidate batches for one context (or all contexts when
 * omitted) while keeping host-page reads (options, trace, policy). Closing a
 * sidebar must not evict the query data its host still renders.
 */
export function clearSplitBatches(queryClient: QueryClient, ctx?: SplitQueryContext): void {
  if (ctx) {
    queryClient.removeQueries({ queryKey: [...splitKeys.context(ctx), "batch"] });
    queryClient.removeQueries({ queryKey: [...splitKeys.context(ctx), "calls"] });
    return;
  }
  queryClient.removeQueries({
    predicate: (query) =>
      query.queryKey[0] === splitKeys.root[0] &&
      (query.queryKey[2] === "batch" || query.queryKey[2] === "calls"),
  });
}

/**
 * Session teardown wipes every split query (options, batches, traces and
 * policies) across all tenants, workspaces, projects and users, so the next
 * person on this device cannot read the previous user's candidate trees.
 */
/** F7-style trace query over an injected SplitClient (used by summary surfaces). */
export function splitClientTraceQueryOptions(
  client: Pick<SplitClient, "getTrace">,
  ctx: SplitQueryContext,
  input: {
    kind: string;
    id: string;
    cursor?: string | null;
    limit?: number | null;
    scope?: import("./schema").SplitScopeQuery | null;
    enabled?: boolean;
    poll?: boolean;
  },
) {
  return queryOptions({
    queryKey: [...splitKeys.trace(ctx, input.kind as SplitTraceKind, input.id), input.cursor ?? ""] as const,
    queryFn: () =>
      client.getTrace({
        kind: input.kind,
        id: input.id,
        cursor: input.cursor,
        limit: input.limit,
        scope: input.scope,
      }),
    enabled: (input.enabled ?? true) && !!input.kind && !!input.id,
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval: (query) => {
      if (!input.poll) return false;
      if (!splitProjectionShouldPoll(query.state.data?.progress)) return false;
      return splitTracePollDelay(query.state.dataUpdateCount);
    },
  });
}

/** Template split-policy query (ARC-MUL-372 §3.6). */
export function splitPolicyQueryOptions(
  client: Pick<SplitClient, "getPolicy">,
  ctx: SplitQueryContext,
  templateId: string,
  options: { enabled?: boolean } = {},
) {
  return queryOptions({
    queryKey: splitKeys.policy(ctx, templateId),
    queryFn: () => client.getPolicy(templateId),
    enabled: (options.enabled ?? true) && !!templateId,
    retry: false,
    refetchOnWindowFocus: false,
  });
}

/**
 * After a pending projection becomes visible (AC8 恢复可见), refresh the
 * trace alongside the collab entity caches and issues so the requirement
 * detail and list show the recovered rollup without a manual reload.
 */
export async function refreshSplitProjectionCaches(
  queryClient: QueryClient,
  ctx: SplitQueryContext,
  kind: SplitTraceKind,
  id: string,
): Promise<void> {
  await Promise.all([
    queryClient.invalidateQueries({ queryKey: splitKeys.trace(ctx, kind, id) }),
    queryClient.invalidateQueries({
      predicate: (query) => {
        const [root] = query.queryKey;
        if (root === "issues") return true;
        // Collab entity caches live under `collab`; skip the split namespace
        // so other candidates and traces survive.
        return root === "collab";
      },
    }),
  ]);
}

export function clearAllSplitCaches(queryClient: QueryClient): void {
  queryClient.removeQueries({ queryKey: splitKeys.root });
}

/**
 * Full session exit: drop cached split queries and persistable offline drafts
 * for the context. Closing a sidebar should call `clearSplitCache` instead so
 * per-batch offline drafts survive for recovery.
 */
export function clearSplitSession(queryClient: QueryClient, ctx: SplitQueryContext): void {
  clearSplitCache(queryClient, ctx);
  clearSplitOfflineDrafts(ctx);
}

/** Refresh helper for retryable failures: revalidate the batch and its trace. */
export async function refreshSplitBatch(
  queryClient: QueryClient,
  ctx: SplitQueryContext,
  batchId: string,
): Promise<void> {
  await queryClient.invalidateQueries({ queryKey: splitKeys.batch(ctx, batchId) });
}

export type { SplitKind };
