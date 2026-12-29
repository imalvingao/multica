export type TenantOverlayRoute =
  | { kind: "apply" }
  | { kind: "tenants" }
  | { kind: "tenant"; tenantId: string; section: string }
  | { kind: "platform-tenants" }
  | { kind: "platform-tenant"; tenantId: string }
  | { kind: "platform-applications" }
  | { kind: "platform-application"; applicationId: string }
  | { kind: "platform-audit" }
  | { kind: "platform-content"; tenantId: string }
  | { kind: "platform-content-workspace"; tenantId: string; workspaceId: string }
  | { kind: "platform-content-agent"; tenantId: string; agentId: string }
  | { kind: "platform-content-personal-agent"; tenantId: string; agentId: string };

function decodeSegment(segment: string): string {
  try {
    return decodeURIComponent(segment);
  } catch {
    // Use the raw segment so a malformed id still renders the shell's
    // permission/error state instead of crashing the overlay.
    return segment;
  }
}

/** Parse the path stored on a tenant/apply desktop overlay. */
export function parseTenantOverlayPath(path: string): TenantOverlayRoute {
  const pathname = path.split("?")[0].split("#")[0];
  if (pathname === "/apply") return { kind: "apply" };
  const segments = pathname.split("/").filter(Boolean);
  if (segments[0] === "tenants") {
    if (segments.length === 1) return { kind: "tenants" };
    const tenantId = decodeSegment(segments[1]);
    const section = segments[2] ? decodeSegment(segments[2]) : "overview";
    return { kind: "tenant", tenantId, section };
  }
  if (segments[0] !== "platform") return { kind: "tenants" };
  if (segments.length === 1) return { kind: "platform-tenants" };
  switch (segments[1]) {
    case "tenants":
      if (segments.length === 2) return { kind: "platform-tenants" };
      return { kind: "platform-tenant", tenantId: decodeSegment(segments[2]) };
    case "applications":
      if (segments.length === 2) return { kind: "platform-applications" };
      return { kind: "platform-application", applicationId: decodeSegment(segments[2]) };
    case "audit":
      if (segments.length === 2) return { kind: "platform-audit" };
      break;
    case "content": {
      if (segments.length < 3) break;
      const tenantId = decodeSegment(segments[2]);
      if (segments.length === 3) return { kind: "platform-content", tenantId };
      if (segments.length < 5) break;
      const targetId = decodeSegment(segments[4]);
      if (segments[3] === "workspaces") {
        return { kind: "platform-content-workspace", tenantId, workspaceId: targetId };
      }
      if (segments[3] === "agents") {
        return { kind: "platform-content-agent", tenantId, agentId: targetId };
      }
      if (segments[3] === "personal-agents") {
        return { kind: "platform-content-personal-agent", tenantId, agentId: targetId };
      }
      break;
    }
  }
  return { kind: "tenants" };
}
