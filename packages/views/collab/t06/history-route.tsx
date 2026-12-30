"use client";

import { useCurrentWorkspace } from "@multica/core/paths";
import { CollabHistoryView } from "./history-view";

/**
 * Platform-neutral history route body. Web and Desktop resolve their URL
 * search state into `projectId` and render this view inside their route shell.
 */
export function CollabHistoryRouteView({
  projectId,
  eventId,
}: {
  projectId?: string;
  eventId?: string;
}) {
  const workspace = useCurrentWorkspace();

  if (!workspace) {
    return <div className="h-full bg-background" />;
  }

  return (
    <CollabHistoryView
      workspaceId={workspace.id}
      projectId={projectId}
      initialEventId={eventId}
    />
  );
}
