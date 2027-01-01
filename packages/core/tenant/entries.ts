import { paths } from "../paths";

/**
 * Tenant surface route registry shared by Web routes and the Desktop window
 * overlay. Keeping the URL grammar and the console section list here means a
 * new console section is added once and both entries resolve it identically.
 */

export const TENANT_CONSOLE_SECTIONS = [
  "overview",
  "directory",
  "members",
  "invitations",
  "workspaces",
  "collabTemplates",
  "collabChecks",
  "collabAcceptances",
  "agents",
  "audit",
  "migration",
  "settings",
  "init",
] as const;

export type TenantConsoleSection = (typeof TENANT_CONSOLE_SECTIONS)[number];

const SECTION_PATHS: Record<TenantConsoleSection, (tenantId: string) => string> = {
  overview: (tenantId) => paths.tenant(tenantId),
  directory: (tenantId) => paths.tenantDirectory(tenantId),
  members: (tenantId) => paths.tenantMembers(tenantId),
  invitations: (tenantId) => paths.tenantInvitations(tenantId),
  workspaces: (tenantId) => paths.tenantWorkspaces(tenantId),
  collabTemplates: (tenantId) => paths.tenantCollabTemplates(tenantId),
  collabChecks: (tenantId) => paths.tenantCollabChecks(tenantId),
  collabAcceptances: (tenantId) => paths.tenantCollabAcceptances(tenantId),
  agents: (tenantId) => paths.tenantAgents(tenantId),
  audit: (tenantId) => paths.tenantAudit(tenantId),
  migration: (tenantId) => paths.tenantMigration(tenantId),
  settings: (tenantId) => paths.tenantSettings(tenantId),
  init: (tenantId) => paths.tenantInit(tenantId),
};

export function isTenantConsoleSection(value: string): value is TenantConsoleSection {
  return (TENANT_CONSOLE_SECTIONS as readonly string[]).includes(value);
}

export function tenantSectionPath(tenantId: string, section: TenantConsoleSection): string {
  return SECTION_PATHS[section](tenantId);
}

/** Routes owned by the tenant surfaces (self-service apply, tenant and platform consoles). */
export type TenantSurfaceRoute =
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
    // Keep the raw segment so a malformed id still renders the shell's
    // permission/error state instead of crashing the route host.
    return segment;
  }
}

function pathSegments(path: string): string[] {
  const pathname = path.split("?")[0]?.split("#")[0] ?? "";
  return pathname.split("/").filter(Boolean);
}

/**
 * Resolves a tenant surface URL to a route descriptor, or null when the path
 * is not one of the tenant surfaces. Query strings and hashes are ignored here;
 * callers that need them parse them from the original path.
 */
export function resolveTenantSurfacePath(path: string): TenantSurfaceRoute | null {
  const segments = pathSegments(path);
  if (segments.length === 0) return null;

  if (segments[0] === "apply") {
    return segments.length === 1 ? { kind: "apply" } : null;
  }

  if (segments[0] === "tenants") {
    if (segments.length === 1) return { kind: "tenants" };
    const tenantId = decodeSegment(segments[1]!);
    const section =
      segments[2] === "collab"
        ? segments.slice(2).map(decodeSegment).join("/")
        : segments.length > 2
          ? decodeSegment(segments[2]!)
          : "overview";
    return { kind: "tenant", tenantId, section };
  }

  if (segments[0] !== "platform") return null;
  if (segments.length === 1) return { kind: "platform-tenants" };

  switch (segments[1]) {
    case "tenants":
      if (segments.length === 2) return { kind: "platform-tenants" };
      return { kind: "platform-tenant", tenantId: decodeSegment(segments[2]!) };
    case "applications":
      if (segments.length === 2) return { kind: "platform-applications" };
      return { kind: "platform-application", applicationId: decodeSegment(segments[2]!) };
    case "audit":
      return segments.length === 2 ? { kind: "platform-audit" } : null;
    case "content": {
      if (segments.length < 3) return null;
      const tenantId = decodeSegment(segments[2]!);
      if (segments.length === 3) return { kind: "platform-content", tenantId };
      if (segments.length < 5) return null;
      const sub = segments[3];
      const targetId = decodeSegment(segments[4]!);
      if (sub === "workspaces") {
        return { kind: "platform-content-workspace", tenantId, workspaceId: targetId };
      }
      if (sub === "agents") {
        return { kind: "platform-content-agent", tenantId, agentId: targetId };
      }
      if (sub === "personal-agents") {
        return { kind: "platform-content-personal-agent", tenantId, agentId: targetId };
      }
      return null;
    }
    default:
      return null;
  }
}

/** Whether `path` belongs to the tenant surface that Web/Desktop route as a full-window view. */
export function isTenantSurfacePath(path: string): boolean {
  return resolveTenantSurfacePath(path) !== null;
}
