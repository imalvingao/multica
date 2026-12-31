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

function init(signal?: AbortSignal): RequestInit {
  return signal ? { method: "GET", signal } : { method: "GET" };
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
};
