import { api } from "../api";
import { parseWithFallback } from "../api/schema";
import {
  emptyTenantModelApiView,
  emptyWorkspaceModelApiView,
  TenantModelApiViewSchema,
  WorkspaceModelApiViewSchema,
  type TenantModelApiView,
  type WorkspaceModelApiView,
} from "./schema";

const TENANT_ENDPOINT = "GET /api/tenants/{tid}/model-api";
const WORKSPACE_ENDPOINT = "GET /api/workspaces/{wid}/model-api";
const WORKSPACE_CHOICES_ENDPOINT = "PUT /api/workspaces/{wid}/model-api/choices";

function init(signal?: AbortSignal): RequestInit {
  return signal ? { method: "GET", signal } : { method: "GET" };
}

/**
 * Quoted `ETag` for the workspace projection (`rev-choice_rev`, §3.2). The
 * same value is sent back as `If-Match` on the choices write.
 */
export function workspaceChoicesIfMatch(
  view: Pick<WorkspaceModelApiView, "rev" | "choice_rev">,
): string {
  return `"${view.rev}-${view.choice_rev}"`;
}

/** UUID idempotency key for a model API write (§3.2). */
export function createModelApiIdempotencyKey(): string {
  const cryptoApi = globalThis.crypto as
    | { randomUUID?: () => string; getRandomValues?: (array: Uint8Array) => Uint8Array }
    | undefined;
  if (cryptoApi?.randomUUID) return cryptoApi.randomUUID();
  const bytes = new Uint8Array(16);
  if (cryptoApi?.getRandomValues) {
    cryptoApi.getRandomValues(bytes);
  } else {
    for (let i = 0; i < bytes.length; i += 1) {
      bytes[i] = Math.floor(Math.random() * 256);
    }
  }
  bytes[6] = ((bytes[6] ?? 0) & 0x0f) | 0x40;
  bytes[8] = ((bytes[8] ?? 0) & 0x3f) | 0x80;
  const hex = Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

export interface WorkspaceChoicesUpdate {
  /** Complete replacement map: `step -> profile_id`; `{}` restores inheritance. */
  choices: Record<string, string>;
  /** Quoted workspace ETag the write is conditional on. */
  ifMatch: string;
  idempotencyKey?: string;
}

export const modelApiApi = {
  /** Read the tenant-scoped enterprise configuration (tenant admin only). */
  async getTenant(tenantId: string, signal?: AbortSignal): Promise<TenantModelApiView> {
    const raw = await api.request(
      `/api/tenants/${encodeURIComponent(tenantId)}/model-api`,
      init(signal),
    );
    return parseWithFallback(
      raw,
      TenantModelApiViewSchema,
      emptyTenantModelApiView(),
      { endpoint: TENANT_ENDPOINT },
    );
  },

  /** Read the workspace-scoped projection (workspace owner/admin only). */
  async getWorkspace(
    workspaceId: string,
    signal?: AbortSignal,
  ): Promise<WorkspaceModelApiView> {
    const raw = await api.request(
      `/api/workspaces/${encodeURIComponent(workspaceId)}/model-api`,
      init(signal),
    );
    return parseWithFallback(
      raw,
      WorkspaceModelApiViewSchema,
      emptyWorkspaceModelApiView(),
      { endpoint: WORKSPACE_ENDPOINT },
    );
  },

  /**
   * Replace this workspace's per-step profile choices (workspace owner/admin).
   * The body carries only `choices`: workspace-level overrides of enterprise
   * fields are not part of the contract (MAP-11).
   */
  async updateWorkspaceChoices(
    workspaceId: string,
    update: WorkspaceChoicesUpdate,
    signal?: AbortSignal,
  ): Promise<WorkspaceModelApiView> {
    const init: RequestInit = {
      method: "PUT",
      headers: {
        "Content-Type": "application/json",
        "If-Match": update.ifMatch,
        "Idempotency-Key": update.idempotencyKey ?? createModelApiIdempotencyKey(),
      },
      body: JSON.stringify({ choices: update.choices }),
    };
    if (signal) init.signal = signal;
    const raw = await api.request(
      `/api/workspaces/${encodeURIComponent(workspaceId)}/model-api/choices`,
      init,
    );
    return parseWithFallback(
      raw,
      WorkspaceModelApiViewSchema,
      emptyWorkspaceModelApiView(),
      { endpoint: WORKSPACE_CHOICES_ENDPOINT },
    );
  },
};
