"use client";

import { useWorkspaceId } from "@multica/core/hooks";
import { CollabAuditView } from "./audit-view";
import { CollabContextView } from "./context-view";
import { CollabHistoryView } from "./history-view";

/** Workspace route entry points: resolve the current workspace from the URL slug. */
export function CollabHistoryPage() {
  const workspaceId = useWorkspaceId();
  return <CollabHistoryView workspaceId={workspaceId} />;
}

export function CollabAuditPage() {
  const workspaceId = useWorkspaceId();
  return <CollabAuditView workspaceId={workspaceId} />;
}

export function CollabContextPage() {
  const workspaceId = useWorkspaceId();
  return <CollabContextView workspaceId={workspaceId} />;
}
