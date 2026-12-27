import { registerTenantSessionCleanup } from "@multica/core/tenant/session-cleanup";
import { registerTenantMenuExtension } from "../extensions";
import { tenantMenuExtension } from "./menu";

/**
 * Registers tenant navigation and session-cleanup contributions. Both Web
 * (`apps/web/components/web-providers.tsx`) and Desktop
 * (`apps/desktop/src/renderer/src/main.tsx`) call this once at startup before
 * the first render.
 */
export function registerTenantViews(): void {
  registerTenantMenuExtension(tenantMenuExtension);
  registerTenantSessionCleanup();
}
