export type TenantOverlayRoute =
  | { kind: "apply" }
  | { kind: "tenants" }
  | { kind: "tenant"; tenantId: string; section: string };

/** Parse the path stored on a tenant/apply desktop overlay. */
export function parseTenantOverlayPath(path: string): TenantOverlayRoute {
  const pathname = path.split("?")[0].split("#")[0];
  if (pathname === "/apply") return { kind: "apply" };
  const segments = pathname.split("/").filter(Boolean);
  if (segments[0] !== "tenants") return { kind: "tenants" };
  if (segments.length === 1) return { kind: "tenants" };
  let tenantId = segments[1];
  try {
    tenantId = decodeURIComponent(tenantId);
  } catch {
    // Use the raw segment so a malformed id still renders the shell's
    // permission/error state instead of crashing the overlay.
  }
  return {
    kind: "tenant",
    tenantId,
    section: segments.slice(2).join("/") || "overview",
  };
}
