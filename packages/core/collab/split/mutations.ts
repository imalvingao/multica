import { useMutation, useQueryClient } from "@tanstack/react-query";
import { collabSplitApi, newSplitIdempotencyKey } from "./api";
import type { SplitQueryContext } from "./context";
import { isSplitOfflineError, isSplitRetryableError } from "./errors";
import { clearSplitOfflineDraft, saveSplitOfflineDraft } from "./offline";
import { invalidateSplitSuccess, splitKeys } from "./queries";
import { withSplitRetry, type SplitRetryOptions } from "./retry";
import type {
  SplitBatch,
  SplitBatchCreateInput,
  SplitBindingInput,
  SplitExecutor,
  SplitKind,
  SplitStep,
} from "./schema";
import { toWireNodes, type SplitEditableNode } from "./tree";

function storeBatch(
  queryClient: ReturnType<typeof useQueryClient>,
  ctx: SplitQueryContext,
  batch: SplitBatch,
  fallbackId?: string,
): void {
  const id = batch.id || fallbackId || "";
  if (id) queryClient.setQueryData(splitKeys.batch(ctx, id), batch);
}

export interface CreateSplitBatchVars {
  input: SplitBatchCreateInput;
  idempotencyKey?: string;
}

export function useCreateSplitBatch(ctx: SplitQueryContext, retry?: SplitRetryOptions) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (vars: CreateSplitBatchVars) => {
      const idempotencyKey = vars.idempotencyKey ?? newSplitIdempotencyKey();
      return withSplitRetry(
        () =>
          collabSplitApi.createBatch(vars.input, {
            tenantId: ctx.tenantId,
            idempotencyKey,
          }),
        retry,
      );
    },
    onSuccess: (batch) => storeBatch(queryClient, ctx, batch),
  });
}

export interface SaveSplitTreeVars {
  rev: number;
  nodes: SplitEditableNode[];
  steps: SplitStep[];
  includeChildren: boolean;
  executor?: SplitExecutor;
  treeHash?: string;
  idempotencyKey?: string;
}

/**
 * Save the editable tree. A network failure persists a per-batch offline
 * draft (with the same Idempotency-Key) so the user can resume and retry by
 * batch; a successful save clears that draft and updates the batch cache.
 */
export function useSaveSplitTree(
  ctx: SplitQueryContext,
  batchId: string,
  retry?: SplitRetryOptions,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (vars: SaveSplitTreeVars): Promise<SplitBatch> => {
      const idempotencyKey = vars.idempotencyKey ?? newSplitIdempotencyKey();
      const wireNodes = toWireNodes(vars.nodes);
      const treeHash = vars.treeHash ?? "";
      try {
        return await withSplitRetry(
          () =>
            collabSplitApi.putTree(
              batchId,
              {
                nodes: wireNodes,
                steps: vars.steps,
                include_children: vars.includeChildren,
                executor: vars.executor,
              },
              { rev: vars.rev, tenantId: ctx.tenantId, idempotencyKey },
            ),
          retry,
        );
      } catch (error) {
        if (isSplitOfflineError(error) || isSplitRetryableError(error)) {
          saveSplitOfflineDraft(ctx, {
            batchId,
            rev: vars.rev,
            treeHash,
            nodes: vars.nodes,
            steps: vars.steps,
            includeChildren: vars.includeChildren,
            idempotencyKey,
          });
        }
        throw error;
      }
    },
    onSuccess: (batch) => {
      storeBatch(queryClient, ctx, batch, batchId);
      clearSplitOfflineDraft(ctx, batchId);
    },
  });
}

export interface GenerateSplitVars {
  rev: number;
  step: SplitKind;
  retry_of?: number;
  binding?: SplitBindingInput;
  idempotencyKey?: string;
}

export function useGenerateSplit(
  ctx: SplitQueryContext,
  batchId: string,
  retry?: SplitRetryOptions,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (vars: GenerateSplitVars) => {
      const idempotencyKey = vars.idempotencyKey ?? newSplitIdempotencyKey();
      return withSplitRetry(
        () =>
          collabSplitApi.generate(
            batchId,
            {
              step: vars.step,
              ...(vars.retry_of !== undefined ? { retry_of: vars.retry_of } : {}),
              ...(vars.binding ? { binding: vars.binding } : {}),
            },
            { tenantId: ctx.tenantId, idempotencyKey, ifMatch: vars.rev },
          ),
        retry,
      );
    },
    onSuccess: (batch) => storeBatch(queryClient, ctx, batch, batchId),
  });
}

export interface CancelSplitVars {
  rev: number;
  idempotencyKey?: string;
}

export function useCancelSplit(
  ctx: SplitQueryContext,
  batchId: string,
  retry?: SplitRetryOptions,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (vars: CancelSplitVars) => {
      const idempotencyKey = vars.idempotencyKey ?? newSplitIdempotencyKey();
      return withSplitRetry(
        () =>
          collabSplitApi.cancel(batchId, {
            tenantId: ctx.tenantId,
            idempotencyKey,
            ifMatch: vars.rev,
          }),
        retry,
      );
    },
    onSuccess: (batch) => storeBatch(queryClient, ctx, batch, batchId),
  });
}

export interface ConfirmSplitVars {
  rev: number;
  tree_hash: string;
  snapshot_hash: string;
  idempotencyKey?: string;
}

/**
 * Confirm the previewed tree. The request carries only hashes — never object
 * fields — and on success clears the offline draft, stores the committed batch
 * and refreshes both the collaboration and issue caches.
 */
export function useConfirmSplit(
  ctx: SplitQueryContext,
  batchId: string,
  retry?: SplitRetryOptions,
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (vars: ConfirmSplitVars) => {
      const idempotencyKey = vars.idempotencyKey ?? newSplitIdempotencyKey();
      return withSplitRetry(
        () =>
          collabSplitApi.confirm(
            batchId,
            { tree_hash: vars.tree_hash, snapshot_hash: vars.snapshot_hash },
            { tenantId: ctx.tenantId, idempotencyKey, ifMatch: vars.rev },
          ),
        retry,
      );
    },
    onSuccess: async (batch) => {
      storeBatch(queryClient, ctx, batch, batchId);
      clearSplitOfflineDraft(ctx, batchId);
      await invalidateSplitSuccess(queryClient, ctx, { batchId });
    },
  });
}
