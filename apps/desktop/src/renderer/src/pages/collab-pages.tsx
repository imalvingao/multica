import { Outlet, useLocation } from "react-router-dom";
import { parseCollabProjectId } from "@multica/core/collab/nav";
import { CollabShell, CollabSyncRouteView } from "@multica/views/collab";

/** Layout route for every collab subroute in Desktop. */
export function CollabLayoutRoute() {
  return (
    <CollabShell>
      <Outlet />
    </CollabShell>
  );
}

/** Sync route: forwards a valid `project_id` query parameter to the slice page. */
export function CollabSyncRoute() {
  const { search } = useLocation();
  const projectId = parseCollabProjectId(new URLSearchParams(search));
  return <CollabSyncRouteView projectId={projectId} />;
}
