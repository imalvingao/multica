"use client";

import * as React from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  refreshSplitProjectionCaches,
  splitProjectionPhase,
  splitProjectionRecovered,
  splitClientTraceQueryOptions,
  type SplitProjectionPhase,
  type SplitTraceKind,
} from "@multica/core/collab/split";
import { useSplitCacheContext, useSplitClient, useSplitScope } from "./context";

export interface UseSplitProjectionSyncOptions {
  /** Trace node kind: `requirement`, `epic`, `story`, `issue` or `run`. */
  kind: string;
  id: string;
  projectId?: string | null;
  enabled?: boolean;
  /** Poll while the projection is pending (2s→10s backoff, AC8 recovery). */
  poll?: boolean;
}

/**
 * Shared projection sync hook for the requirement list/detail and post-commit
 * hosts. It polls a pending trace until the server reports a terminal state,
 * and when a pending projection turns visible it refreshes the collab caches
 * so the newly projected rollup is visible without a manual reload.
 */
export function useSplitProjectionSync({
  kind,
  id,
  projectId = null,
  enabled = true,
  poll = true,
}: UseSplitProjectionSyncOptions) {
  const client = useSplitClient();
  const queryClient = useQueryClient();
  const scope = useSplitScope(projectId);
  const cacheCtx = useSplitCacheContext(projectId);
  const traceQueryOptions = splitClientTraceQueryOptions(client, cacheCtx, {
    kind,
    id,
    scope,
    poll,
    enabled: enabled && !!id,
  });
  const query = useQuery(traceQueryOptions);

  const phase = splitProjectionPhase(query.data?.progress);
  const contextKey = React.useMemo(
    () =>
      [
        cacheCtx.tenantId ?? "",
        cacheCtx.workspaceId ?? "",
        cacheCtx.projectId ?? "",
        cacheCtx.userId ?? "",
        kind,
        id,
      ].join(":"),
    [cacheCtx.tenantId, cacheCtx.workspaceId, cacheCtx.projectId, cacheCtx.userId, kind, id],
  );
  const activeKeyRef = React.useRef(contextKey);
  const previousPhaseRef = React.useRef<SplitProjectionPhase | null>(null);
  const [recovered, setRecovered] = React.useState(false);

  React.useEffect(() => {
    if (activeKeyRef.current !== contextKey) {
      activeKeyRef.current = contextKey;
      previousPhaseRef.current = null;
      setRecovered(false);
    }
  }, [contextKey]);

  React.useEffect(() => {
    if (!query.data) return;
    const previous = previousPhaseRef.current;
    previousPhaseRef.current = phase;
    if (splitProjectionRecovered(previous, phase)) {
      setRecovered(true);
      void refreshSplitProjectionCaches(queryClient, cacheCtx, kind as SplitTraceKind, id);
      return;
    }
    if (phase !== "visible") setRecovered(false);
  }, [phase, query.data, queryClient, cacheCtx, kind, id]);

  const refresh = React.useCallback(async () => {
    await query.refetch();
  }, [query]);

  return {
    query,
    phase,
    recovered,
    refresh,
  };
}
