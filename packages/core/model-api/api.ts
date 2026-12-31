import { api } from "../api";
import { parseWithFallback } from "../api/schema";
import { createSafeId } from "../utils";
import {
  emptyTenantModelApiView,
  emptyWorkspaceModelApiView,
  TenantModelApiViewSchema,
  WorkspaceModelApiViewSchema,
  type TenantModelApiSavePayload,
  type TenantModelApiStatePayload,
  type TenantModelApiView,
  type WorkspaceModelApiView,
} from "./schema";

const TENANT_ENDPOINT = "GET /api/tenants/{tid}/model-api";
const TENANT_SAVE_ENDPOINT = "PUT /api/tenants/{tid}/model-api";
const TENANT_STATE_ENDPOINT = "PUT /api/tenants/{tid}/model-api/state";
const WORKSPACE_ENDPOINT = "GET /api/workspaces/{wid}/model-api";

function init(signal?: AbortSignal): RequestInit {
  return signal ? { method: "GET", signal } : { method: "GET" };
}

/** Quote the revision for `If-Match` exactly as §3.2 requires (`"3"`). */
export function formatModelApiIfMatch(rev: number): string {
  return `"${rev}"`;
}

/** Server-recognized UUID request key for `Idempotency-Key` (§3.2). */
export function createModelApiIdempotencyKey(): string {
  return createSafeId();
}

export interface ModelApiWriteOptions {
  /** Quoted revision the write is based on (`formatModelApiIfMatch(rev)`). */
  ifMatch: string;
  /** UUID reused verbatim when retrying the exact same request. */
  idempotencyKey: string;
  signal?: AbortSignal;
}

function writeInit(
  method: "PUT",
  body: unknown,
  options: ModelApiWriteOptions,
): RequestInit {
  const headers: Record<string, string> = {
    "If-Match": options.ifMatch,
    "Idempotency-Key": options.idempotencyKey,
  };
  return {
    method,
    headers,
    body: JSON.stringify(body),
    ...(options.signal ? { signal: options.signal } : {}),
  };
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

  /**
   * Full save of the tenant model API configuration (`PUT T`, §3.2). Returns
   * the latest tenant projection the server persisted.
   */
  async saveTenant(
    tenantId: string,
    payload: TenantModelApiSavePayload,
    options: ModelApiWriteOptions,
  ): Promise<TenantModelApiView> {
    const raw = await api.request(
      `/api/tenants/${encodeURIComponent(tenantId)}/model-api`,
      writeInit("PUT", payload, options),
    );
    return parseWithFallback(
      raw,
      TenantModelApiViewSchema,
      emptyTenantModelApiView(),
      { endpoint: TENANT_SAVE_ENDPOINT },
    );
  },

  /**
   * Enable or disable the tenant model API (`PUT T/state`, §3.2). Returns the
   * latest tenant projection after the transition.
   */
  async setTenantState(
    tenantId: string,
    payload: TenantModelApiStatePayload,
    options: ModelApiWriteOptions,
  ): Promise<TenantModelApiView> {
    const raw = await api.request(
      `/api/tenants/${encodeURIComponent(tenantId)}/model-api/state`,
      writeInit("PUT", payload, options),
    );
    return parseWithFallback(
      raw,
      TenantModelApiViewSchema,
      emptyTenantModelApiView(),
      { endpoint: TENANT_STATE_ENDPOINT },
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
};
