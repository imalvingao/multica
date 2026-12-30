/**
 * Shared Web/Desktop navigation registration for the collaboration area
 * (ARCH-MUL-002 §3.5).
 *
 * Both platforms render the same top-level entry from this registry and the
 * same subroute navigation container. Entries are never gated by user role:
 * each destination names the permission key its page evaluates from the
 * authoritative API response (`GET /sync` -> `permissions`), so the shared nav
 * only routes and the slice owns the allow/deny state.
 */
import { paths } from "../../paths/paths";

/** Route segment of the workspace-scoped collaboration area. */
export const COLLAB_ROUTE_SEGMENT = "collab";

export interface CollabNavDestination {
  /** Stable key used by nav rows and tests. */
  key: string;
  /** Segment below `/{slug}/collab/`. */
  segment: string;
  /** Localized label key in the `collab` i18n namespace. */
  labelKey: string;
  /**
   * Collab v0.1 permission key the destination page evaluates from its
   * authoritative response. It is metadata for the entry, not a client-side
   * role check.
   */
  permissionKey: string;
  /** Workspace-scoped destination address. */
  href: (slug: string) => string;
}

/**
 * Destinations delivered on this branch, in navigation order. Slice routes
 * delivered later register their entry here so Web and Desktop get it from one
 * place.
 */
export const COLLAB_NAV_DESTINATIONS: readonly CollabNavDestination[] = [
  {
    key: "sync",
    segment: "sync",
    labelKey: "nav.sync",
    permissionKey: "sync.read",
    href: (slug) => paths.workspace(slug).collabSync(),
  },
  {
    key: "history",
    segment: "history",
    labelKey: "nav.history",
    permissionKey: "event.read",
    href: (slug) => paths.workspace(slug).collabHistory(),
  },
];

/** Base path of the collaboration area for a workspace slug. */
export function collabBasePath(slug: string): string {
  if (!slug) return "";
  return paths.workspace(slug).collab();
}

/** Target of the top-level collaboration entry (the first registered destination). */
export function collabEntryHref(slug: string): string {
  if (!slug) return "";
  const first = COLLAB_NAV_DESTINATIONS[0];
  return first ? first.href(slug) : collabBasePath(slug);
}

/** Whether a path or URL is inside the workspace collaboration area. */
export function isCollabPath(path: string): boolean {
  const pathname = path.split(/[?#]/)[0] ?? "";
  return (pathname.split("/").filter(Boolean)[1] ?? "") === COLLAB_ROUTE_SEGMENT;
}

/** The registered destination matching the current path, or null. */
export function activeCollabDestination(path: string): CollabNavDestination | null {
  const pathname = path.split(/[?#]/)[0] ?? "";
  const segments = pathname.split("/").filter(Boolean);
  if (segments[1] !== COLLAB_ROUTE_SEGMENT) return null;
  const segment = segments[2] ?? "";
  return COLLAB_NAV_DESTINATIONS.find((destination) => destination.segment === segment) ?? null;
}

const UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

/**
 * Project scope carried by `?project_id=`. Only a complete UUID is forwarded;
 * anything else falls back to the workspace scope.
 */
export function parseCollabProjectId(
  search: { get(name: string): string | null } | null | undefined,
): string | undefined {
  const projectId = search?.get("project_id")?.trim();
  return projectId && UUID_RE.test(projectId) ? projectId : undefined;
}
