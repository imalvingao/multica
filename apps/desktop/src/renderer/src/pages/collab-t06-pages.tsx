import { useEffect } from "react";
import { Outlet, useLocation, useParams } from "react-router-dom";
import { collabEntryHref, parseCollabProjectId } from "@multica/core/collab/nav";
import {
  CollabHistoryRouteView,
  CollabShell,
  CollabSyncRouteView,
} from "@multica/views/collab";
import { useOptionalNavigation } from "@multica/views/navigation";

/** Layout route for every collab subroute in Desktop. */
export function CollabLayoutRoute() {
  return (
    <CollabShell>
      <Outlet />
    </CollabShell>
  );
}

/**
 * Bare `/collab` lands on the shared entry destination (sync). Navigation goes
 * through the desktop navigation adapter, never an in-router <Navigate>
 * (MUL-4741 invariant 1: the router never self-navigates).
 */
export function CollabIndexRoute() {
  const { workspaceSlug } = useParams<{ workspaceSlug?: string }>();
  const navigation = useOptionalNavigation();
  const target = collabEntryHref(workspaceSlug ?? "");
  const replace = navigation?.replace;

  useEffect(() => {
    if (target) replace?.(target);
  }, [replace, target]);

  return <div className="h-full bg-background" />;
}

/** Sync route: forwards a valid `project_id` query parameter to the slice page. */
export function CollabSyncRoute() {
  const { search } = useLocation();
  const params = new URLSearchParams(search);
  const projectId = parseCollabProjectId(params);
  const eventId = params.get("event") ?? undefined;
  return <CollabSyncRouteView projectId={projectId} eventId={eventId} />;
}

/** History route: forwards a valid `project_id` query parameter to the slice page. */
export function CollabHistoryRoute() {
  const { search } = useLocation();
  const params = new URLSearchParams(search);
  const projectId = parseCollabProjectId(params);
  const eventId = params.get("event") ?? undefined;
  return <CollabHistoryRouteView projectId={projectId} eventId={eventId} />;
}
