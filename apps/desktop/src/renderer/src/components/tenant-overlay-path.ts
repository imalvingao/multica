import {
  resolveTenantSurfacePath,
  type TenantSurfaceRoute,
} from "@multica/core/tenant/entries";

export type TenantOverlayRoute = TenantSurfaceRoute;

/**
 * Parse the path stored on a tenant/apply desktop overlay. Delegates to the
 * shared tenant surface registry so Desktop and Web resolve `/apply`,
 * `/tenants/*` and `/platform/*` identically. Non-tenant paths fall back to
 * the tenant home to preserve the overlay's previous tolerant behavior.
 */
export function parseTenantOverlayPath(path: string): TenantOverlayRoute {
  return resolveTenantSurfacePath(path) ?? { kind: "tenants" };
}
