import { useMutation, useQueryClient } from "@tanstack/react-query";
import { collabSyncApi } from "./api";
import { collabSyncKeys, type CollabSyncCacheContext } from "./queries";
import type { SyncRetryEnvelope } from "./schema";

export interface RetrySyncVariables {
  eventId: string;
  reason: string;
  rev: number;
  idempotencyKey: string;
}

/** Opaque Idempotency-Key (1–255 chars) for collab contract writes. */
export function createIdempotencyKey(): string {
  const cryptoObj = globalThis.crypto as Crypto | undefined;
  if (cryptoObj && typeof cryptoObj.randomUUID === "function") {
    return `collab-sync-${cryptoObj.randomUUID()}`;
  }
  return `collab-sync-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

export function useRetrySyncMutation(ctx: CollabSyncCacheContext) {
  const queryClient = useQueryClient();
  return useMutation<SyncRetryEnvelope, unknown, RetrySyncVariables>({
    mutationFn: ({ eventId, reason, rev, idempotencyKey }) =>
      collabSyncApi.retrySync(eventId, { reason, rev }, idempotencyKey),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: collabSyncKeys.all(ctx) }),
  });
}
