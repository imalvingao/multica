import { api } from "../api";
import { parseWithFallback } from "../api/schema";
import {
  emptyModelApiTestResult,
  emptyTenantModelApiView,
  emptyWorkspaceModelApiView,
  isTenantModelApiProjection,
  ModelApiTestResultSchema,
  TenantModelApiViewSchema,
  WorkspaceModelApiViewSchema,
  type TenantModelApiSavePayload,
  type TenantModelApiSecretPayload,
  type TenantModelApiStatePayload,
  type TenantModelApiTestPayload,
  type TenantModelApiView,
  type ModelApiTestResult,
  type WorkspaceModelApiView,
} from "./schema";

const TENANT_ENDPOINT = "GET /api/tenants/{tid}/model-api";
const TENANT_SAVE_ENDPOINT = "PUT /api/tenants/{tid}/model-api";
const TENANT_STATE_ENDPOINT = "PUT /api/tenants/{tid}/model-api/state";
const TENANT_SECRET_ENDPOINT = "PUT /api/tenants/{tid}/model-api/secret";
const TENANT_TEST_ENDPOINT = "POST /api/tenants/{tid}/model-api/test";
const WORKSPACE_ENDPOINT = "GET /api/workspaces/{wid}/model-api";
const WORKSPACE_CHOICES_ENDPOINT = "PUT /api/workspaces/{wid}/model-api/choices";

function init(signal?: AbortSignal): RequestInit {
  return signal ? { method: "GET", signal } : { method: "GET" };
}

const UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

/** Whether `value` is a canonical UUID accepted by the §3.2 write contract. */
export function isModelApiUuid(value: string): boolean {
  return UUID_RE.test(value.trim());
}

/** Quote the revision for `If-Match` exactly as §3.2 requires (`"3"`). */
export function formatModelApiIfMatch(rev: number): string {
  return `"${rev}"`;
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

export interface ModelApiWriteOptions {
  /** Quoted revision the write is based on (`formatModelApiIfMatch(rev)`). */
  ifMatch: string;
  /** UUID reused verbatim when retrying the exact same request. */
  idempotencyKey: string;
  signal?: AbortSignal;
}

function writeInit(
  method: "PUT" | "POST",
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

  /**
   * Bind a new immutable credential version (`PUT T/secret`, §3.2/§3.3).
   * The server only accepts this in the disabled state and returns the latest
   * tenant projection; the browser never handles the provider secret.
   */
  async bindTenantSecret(
    tenantId: string,
    payload: TenantModelApiSecretPayload,
    options: ModelApiWriteOptions,
  ): Promise<TenantModelApiView> {
    const raw = await api.request(
      `/api/tenants/${encodeURIComponent(tenantId)}/model-api/secret`,
      writeInit("PUT", { version_id: payload.version_id }, options),
    );
    if (!isTenantModelApiProjection(raw)) {
      return emptyTenantModelApiView();
    }
    return parseWithFallback(
      raw,
      TenantModelApiViewSchema,
      emptyTenantModelApiView(),
      { endpoint: TENANT_SECRET_ENDPOINT },
    );
  },

  /**
   * Test the saved, enabled configuration with a fixed server-side probe
   * (`POST T/test`, §3.2). The server performs a single call with its own
   * 5s timeout; callers must not retry automatically.
   */
  async testTenantProfile(
    tenantId: string,
    payload: TenantModelApiTestPayload,
    options: ModelApiWriteOptions,
  ): Promise<ModelApiTestResult> {
    const raw = await api.request(
      `/api/tenants/${encodeURIComponent(tenantId)}/model-api/test`,
      writeInit("POST", { profile_id: payload.profile_id }, options),
    );
    return parseWithFallback(
      raw,
      ModelApiTestResultSchema,
      emptyModelApiTestResult(),
      { endpoint: TENANT_TEST_ENDPOINT },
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
