import { useMutation, useQueryClient } from "@tanstack/react-query";
import { collabNoticesApi } from "./notices-api";
import { collabNoticesKeys, type CollabNoticesCacheContext } from "./notices-queries";
import type { NoticeReadEnvelope } from "./notices-schema";

export interface MarkNoticeReadVariables {
  noticeId: string;
  /** Current notice rev, sent as If-Match. */
  rev: number;
  idempotencyKey: string;
  /**
   * Cache context captured when the request started. Settle invalidation must
   * target the originating context so a late response from a previous user,
   * tenant, workspace, or permission version cannot refetch the new page.
   */
  cacheContext?: CollabNoticesCacheContext;
}

/** Opaque Idempotency-Key (1–255 chars) for notice contract writes. */
export function createNoticeIdempotencyKey(): string {
  const cryptoObj = globalThis.crypto as Crypto | undefined;
  if (cryptoObj && typeof cryptoObj.randomUUID === "function") {
    return `collab-notice-${cryptoObj.randomUUID()}`;
  }
  return `collab-notice-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

/**
 * Marks a notice read. Callers keep the same idempotency key when retrying an
 * uncertain attempt for the same notice rev, so a replay returns the original
 * 2xx result. The list and unread summary are invalidated on settle so the
 * cache always reflects server-confirmed state (no optimistic entity change).
 */
export function useMarkNoticeReadMutation(ctx: CollabNoticesCacheContext) {
  const queryClient = useQueryClient();
  return useMutation<NoticeReadEnvelope, unknown, MarkNoticeReadVariables>({
    mutationFn: ({ noticeId, rev, idempotencyKey }) =>
      collabNoticesApi.markNoticeRead(noticeId, { rev, idempotencyKey }),
    onSettled: (_data, _error, variables) =>
      queryClient.invalidateQueries({
        queryKey: collabNoticesKeys.all(variables?.cacheContext ?? ctx),
      }),
  });
}
