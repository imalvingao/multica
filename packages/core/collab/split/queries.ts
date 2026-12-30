import { queryOptions, type QueryClient } from "@tanstack/react-query";
import type { SplitClient, SplitOptions, SplitScopeQuery } from "./types";
import { nextPollDelay, isPollingStatus } from "./logic";
import { splitProjectionShouldPoll, splitTracePollDelay } from "./recovery";

/**
 * Cache context per the split contract: keys carry user, tenant, workspace,
 * project, batch and version so switching context never reads another
 * context's candidate tree and late responses land under their old key.
 */
export interface SplitCacheContext {
  userId?: string | null;
  tenantId?: string | null;
  workspaceId?: string | null;
  projectId?: string | null;
  version?: string | number | null;
}

export function splitContextKey(ctx: SplitCacheContext = {}): string {
  return [
    ctx.tenantId ?? "",
    ctx.workspaceId ?? "",
    ctx.projectId ?? "",
    ctx.userId ?? "anonymous",
    String(ctx.version ?? 1),
  ].join(":");
}

export const splitKeys = {
  root: ["collab", "split"] as const,
  all: (ctx: SplitCacheContext = {}) =>
    [...splitKeys.root, splitContextKey(ctx)] as const,
  options: (
    ctx: SplitCacheContext,
    sourceKind: string,
    sourceId: string,
    existingPrimaryId?: string | null,
  ) =>
    [
      ...splitKeys.all(ctx),
      "options",
      sourceKind,
      sourceId,
      existingPrimaryId ?? "",
    ] as const,
  batch: (ctx: SplitCacheContext, batchId: string) =>
    [...splitKeys.all(ctx), "batch", batchId] as const,
  trace: (
    ctx: SplitCacheContext,
    kind: string,
    id: string,
    cursor?: string | null,
  ) => [...splitKeys.all(ctx), "trace", kind, id, cursor ?? ""] as const,
  policy: (ctx: SplitCacheContext, templateId: string) =>
    [...splitKeys.all(ctx), "policy", templateId] as const,
};

export interface SplitOptionsQueryInput {
  sourceKind: "requirement" | "epic" | "story";
  sourceId: string;
  existingPrimaryId?: string | null;
  scope?: SplitScopeQuery | null;
}

export function splitOptionsQueryOptions(
  client: SplitClient,
  ctx: SplitCacheContext,
  input: SplitOptionsQueryInput,
) {
  return queryOptions<SplitOptions>({
    queryKey: splitKeys.options(ctx, input.sourceKind, input.sourceId, input.existingPrimaryId),
    queryFn: () =>
      client.getOptions({
        sourceKind: input.sourceKind,
        sourceId: input.sourceId,
        existingPrimaryId: input.existingPrimaryId ?? undefined,
        scope: input.scope,
      }),
    enabled: input.sourceKind.length > 0 && input.sourceId.length > 0,
    retry: false,
    refetchOnWindowFocus: false,
  });
}

export function splitBatchQueryOptions(
  client: SplitClient,
  ctx: SplitCacheContext,
  batchId: string,
  options: {
    poll?: boolean;
    scope?: SplitScopeQuery | null;
    enabled?: boolean;
  } = {},
) {
  return queryOptions({
    queryKey: splitKeys.batch(ctx, batchId),
    queryFn: () => client.getBatch(batchId, { scope: options.scope }),
    enabled: (options.enabled ?? true) && batchId.length > 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval: (query) => {
      if (!options.poll) return false;
      const data = query.state.data;
      if (!data || !isPollingStatus(data.status)) return false;
      return nextPollDelay(query.state.dataUpdateCount);
    },
  });
}

export function splitTraceQueryOptions(
  client: SplitClient,
  ctx: SplitCacheContext,
  input: {
    kind: string;
    id: string;
    cursor?: string | null;
    limit?: number | null;
    scope?: SplitScopeQuery | null;
    enabled?: boolean;
    poll?: boolean;
  },
) {
  return queryOptions({
    queryKey: splitKeys.trace(ctx, input.kind, input.id, input.cursor),
    queryFn: () =>
      client.getTrace({
        kind: input.kind,
        id: input.id,
        cursor: input.cursor,
        limit: input.limit,
        scope: input.scope,
      }),
    enabled: (input.enabled ?? true) && input.kind.length > 0 && input.id.length > 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval: (query) => {
      if (!input.poll) return false;
      if (!splitProjectionShouldPoll(query.state.data?.progress)) return false;
      return splitTracePollDelay(query.state.dataUpdateCount);
    },
  });
}

export function splitPolicyQueryOptions(
  client: SplitClient,
  ctx: SplitCacheContext,
  templateId: string,
  options: { enabled?: boolean } = {},
) {
  return queryOptions({
    queryKey: splitKeys.policy(ctx, templateId),
    queryFn: () => client.getPolicy(templateId),
    enabled: (options.enabled ?? true) && templateId.length > 0,
    retry: false,
    refetchOnWindowFocus: false,
  });
}

/**
 * After a committed batch refresh both sides: split queries and the collab
 * entity caches (requirement / epic / story lists and details) plus issues.
 */
export async function invalidateSplitAfterCommit(
  queryClient: QueryClient,
  ctx: SplitCacheContext,
): Promise<void> {
  await Promise.all([
    queryClient.invalidateQueries({ queryKey: splitKeys.all(ctx) }),
    queryClient.invalidateQueries({ queryKey: ["collab"] }),
    queryClient.invalidateQueries({ queryKey: ["issues"] }),
  ]);
}

/**
 * After a pending projection becomes visible (AC8 恢复可见), refresh the
 * trace alongside the collab entity caches and issues so the requirement
 * detail and list show the recovered rollup without a manual reload.
 */
export async function refreshSplitProjectionCaches(
  queryClient: QueryClient,
  ctx: SplitCacheContext,
  kind: string,
  id: string,
): Promise<void> {
  await Promise.all([
    queryClient.invalidateQueries({ queryKey: splitKeys.trace(ctx, kind, id) }),
    queryClient.invalidateQueries({
      predicate: (query) => {
        const [root, second] = query.queryKey;
        if (root === "issues") return true;
        // Collab entity caches live beside the split keys under `collab`;
        // skip the split namespace so other candidates and traces survive.
        return root === "collab" && second !== "split";
      },
    }),
  ]);
}

/** Leaving the panel clears its candidate and trace cache for this context. */
export function clearSplitCache(queryClient: QueryClient, ctx: SplitCacheContext): void {
  queryClient.removeQueries({ queryKey: splitKeys.all(ctx) });
}

/**
 * Session teardown wipes every split query (options, batches, traces and
 * policies) across all tenants, workspaces, projects and users, so the next
 * person on this device cannot read the previous user's candidate trees.
 */
export function clearAllSplitCaches(queryClient: QueryClient): void {
  queryClient.removeQueries({ queryKey: splitKeys.root });
}
