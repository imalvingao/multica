import { api } from "../../api";
import { parseWithFallback } from "../../api/schema";
import {
  EMPTY_SYNC_RECORD_LIST,
  SyncRetryEnvelopeSchema,
  SyncRecordListSchema,
  type CollabSyncScope,
  type SyncRecordList,
  type SyncRetryEnvelope,
} from "./schema";

export const COLLAB_API_PREFIX = "/api/collab/v1";

export interface ListSyncParams {
  scope: CollabSyncScope;
  /** Sync status filter, sent as the contract list `status` query parameter. */
  status?: string;
  object_type?: string;
  cursor?: string;
  limit?: number;
}

/**
 * Builds the `GET /sync` query string. The contract resolves list scope from
 * `scope_kind` plus the scope identifiers, and paginates with `cursor`/`limit`.
 */
export function buildSyncListPath(params: ListSyncParams): string {
  const search = new URLSearchParams();
  search.set("scope_kind", params.scope.kind);
  if (params.scope.tenant_id) search.set("tenant_id", params.scope.tenant_id);
  if (params.scope.workspace_id) search.set("workspace_id", params.scope.workspace_id);
  if (params.scope.project_id) search.set("project_id", params.scope.project_id);
  if (params.status) search.set("status", params.status);
  if (params.object_type) search.set("object_type", params.object_type);
  if (params.cursor) search.set("cursor", params.cursor);
  if (params.limit !== undefined) search.set("limit", String(params.limit));
  return `${COLLAB_API_PREFIX}/sync?${search.toString()}`;
}

export const collabSyncApi = {
  /** GET /sync — read-only sync records for the authorized scope. */
  async listSync(
    params: ListSyncParams,
    options?: { signal?: AbortSignal },
  ): Promise<SyncRecordList> {
    const raw = await api.request(
      buildSyncListPath(params),
      options?.signal ? { signal: options.signal } : undefined,
    );
    return parseWithFallback<SyncRecordList>(raw, SyncRecordListSchema, EMPTY_SYNC_RECORD_LIST, {
      endpoint: "GET /api/collab/v1/sync",
    });
  },

  /**
   * POST /sync/{event}/retry — resend the original event ID. Writes require an
   * Idempotency-Key and an If-Match header carrying the current sync-record
   * `rev`; the caller keeps the same key when retrying an uncertain attempt so
   * a replay returns the original 202 result.
   */
  async retrySync(
    eventId: string,
    input: { reason: string; rev: number },
    idempotencyKey: string,
  ): Promise<SyncRetryEnvelope> {
    const raw = await api.request(
      `${COLLAB_API_PREFIX}/sync/${encodeURIComponent(eventId)}/retry`,
      {
        method: "POST",
        headers: {
          "Idempotency-Key": idempotencyKey,
          "If-Match": String(input.rev),
        },
        body: JSON.stringify({ reason: input.reason }),
      },
    );
    const parsed = SyncRetryEnvelopeSchema.safeParse(raw);
    if (!parsed.success) {
      throw new Error("Malformed response from POST /api/collab/v1/sync/{event}/retry");
    }
    return parsed.data;
  },
};

export * from "./trace-api";
