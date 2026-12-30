import { useEffect } from "react";
import { useLocation, useParams } from "react-router-dom";
import { paths } from "@multica/core/paths";
import { useOptionalNavigation } from "@multica/views/navigation";

/**
 * Legacy desktop `/collab/notices` URL forwards to the top-level notices
 * entry, keeping the query string. Navigation goes through the desktop
 * navigation adapter, never an in-router <Navigate>.
 */
export function CollabNoticesLegacyRoute() {
  const { workspaceSlug } = useParams<{ workspaceSlug?: string }>();
  const { search } = useLocation();
  const navigation = useOptionalNavigation();
  const target = workspaceSlug ? `${paths.workspace(workspaceSlug).notices()}${search}` : "";
  const replace = navigation?.replace;

  useEffect(() => {
    if (target) replace?.(target);
  }, [replace, target]);

  return <div className="h-full bg-background" />;
}
