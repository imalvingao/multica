/**
 * Shared Web/Desktop navigation registration for the collaboration area
 * (ARCH-MUL-002 §3.5).
 *
 * Both platforms render the same top-level entry from this registry and the
 * same subroute navigation container. Entries are never gated by user role:
 * each destination names the permission key its page evaluates from the
 * authoritative API response, so the shared nav only routes and the slice owns
 * the allow/deny state.
 */
import { paths } from "../paths/paths";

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
 * Destinations integrated across the T-01b..T-14b frontend slices, in
 * navigation order. Web and Desktop read this single registry so both
 * platforms expose the same entries.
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
  {
    key: "overview",
    segment: "overview",
    labelKey: "nav.overview",
    permissionKey: "requirement.read",
    href: (slug) => paths.workspace(slug).collabOverview(),
  },
  {
    key: "requirements",
    segment: "requirements",
    labelKey: "nav.requirements",
    permissionKey: "requirement.read",
    href: (slug) => paths.workspace(slug).collabRequirements(),
  },
  {
    key: "stories",
    segment: "stories",
    labelKey: "nav.stories",
    permissionKey: "story.read",
    href: (slug) => paths.workspace(slug).collabStories(),
  },
  {
    key: "iterations",
    segment: "iterations",
    labelKey: "nav.iterations",
    permissionKey: "iteration.read",
    href: (slug) => paths.workspace(slug).collabIterations(),
  },
  {
    key: "releases",
    segment: "releases",
    labelKey: "nav.releases",
    permissionKey: "release.read",
    href: (slug) => paths.workspace(slug).collabReleases(),
  },
  {
    key: "epics",
    segment: "epics",
    labelKey: "nav.epics",
    permissionKey: "epic.read",
    href: (slug) => paths.workspace(slug).collabEpics(),
  },
  {
    key: "templates",
    segment: "templates",
    labelKey: "nav.templates",
    permissionKey: "template.read",
    href: (slug) => paths.workspace(slug).collabTemplates(),
  },
  {
    key: "checks",
    segment: "checks",
    labelKey: "nav.checks",
    permissionKey: "gate.read",
    href: (slug) => paths.workspace(slug).collabChecks(),
  },
  {
    key: "acceptances",
    segment: "acceptances",
    labelKey: "nav.acceptances",
    permissionKey: "acceptance.read",
    href: (slug) => paths.workspace(slug).collabAcceptances(),
  },
  {
    key: "reviews",
    segment: "reviews",
    labelKey: "nav.reviews",
    permissionKey: "review.read",
    href: (slug) => paths.workspace(slug).collabReviews(),
  },
  {
    key: "baselines",
    segment: "baselines",
    labelKey: "nav.baselines",
    permissionKey: "baseline.read",
    href: (slug) => paths.workspace(slug).collabBaselines(),
  },
  {
    key: "changes",
    segment: "changes",
    labelKey: "nav.changes",
    permissionKey: "change.read",
    href: (slug) => paths.workspace(slug).collabChanges(),
  },
  {
    key: "orgs",
    segment: "orgs",
    labelKey: "nav.orgs",
    permissionKey: "org.read",
    href: (slug) => paths.workspace(slug).collabOrgs(),
  },
  {
    key: "bindings",
    segment: "bindings",
    labelKey: "nav.bindings",
    permissionKey: "policy.read",
    href: (slug) => paths.workspace(slug).collabBindings(),
  },
  {
    key: "audit",
    segment: "audit",
    labelKey: "nav.audit",
    permissionKey: "audit.read",
    href: (slug) => paths.workspace(slug).collabAudit(),
  },
  {
    key: "context",
    segment: "context",
    labelKey: "nav.context",
    permissionKey: "context.read",
    href: (slug) => paths.workspace(slug).collabContext(),
  },
  {
    key: "notices",
    segment: "notices",
    labelKey: "nav.notices",
    permissionKey: "notice.read",
    href: (slug) => paths.workspace(slug).collabNotices(),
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
