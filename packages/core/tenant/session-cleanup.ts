import { registerSessionCleanup } from "../platform/session-cleanup-registry";
import { clearTenantContext, TENANT_CONTEXT_STORAGE_KEY } from "./store";

export const TENANT_SESSION_CLEANUP_NAME = "tenant";

/**
 * Registers the tenant-owned half of session cleanup: clearing the in-memory
 * and persisted tenant context so the next session/device user does not send
 * the previous user's X-Tenant-ID. Called at app start by both Web and Desktop.
 */
export function registerTenantSessionCleanup(): void {
  registerSessionCleanup(TENANT_SESSION_CLEANUP_NAME, ({ storage }) => {
    clearTenantContext();
    // clearTenantContext clears the default adapter; also clear the adapter the
    // caller passed in (tests and custom embeddings).
    storage.removeItem(TENANT_CONTEXT_STORAGE_KEY);
  });
}
