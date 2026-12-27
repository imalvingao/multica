"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { Bell } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import type { NoticeScope } from "@multica/core/collab/notices-api";
import {
  noticeUnreadSummaryOptions,
  type CollabNoticesCacheContext,
} from "@multica/core/collab/notices-queries";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../navigation";
import { useT } from "../i18n";

export interface CollabNoticeBadgeProps {
  workspaceId: string;
  tenantId: string;
  /** Workspace slug used to build the inbox link. */
  workspaceSlug?: string;
  userId?: string;
  projectId?: string;
  permissionVersion?: string | number;
  /** Hide the query (e.g. when the surface is not allowed to read notices). */
  enabled?: boolean;
  /** Whether the caller has `notice.read`; defaults to true. */
  canRead?: boolean;
  className?: string;
}

/**
 * Unread badge for the in-app notices inbox. It reuses the unread summary
 * query (same cache key as the inbox page), links to the notices route, and
 * renders nothing when there are no unread notices.
 */
export function CollabNoticeBadge({
  workspaceId,
  tenantId,
  workspaceSlug,
  userId,
  projectId,
  permissionVersion,
  enabled = true,
  canRead = true,
  className,
}: CollabNoticeBadgeProps) {
  const { t } = useT("collab");

  const cacheCtx = React.useMemo<CollabNoticesCacheContext>(
    () => ({ userId: userId ?? "anonymous", tenantId, workspaceId, projectId, permissionVersion }),
    [userId, tenantId, workspaceId, projectId, permissionVersion],
  );
  const scope = React.useMemo<NoticeScope>(
    () =>
      projectId
        ? { kind: "project", tenant_id: tenantId, workspace_id: workspaceId, project_id: projectId }
        : { kind: "workspace", tenant_id: tenantId, workspace_id: workspaceId },
    [tenantId, workspaceId, projectId],
  );

  const summaryQuery = useQuery({
    ...noticeUnreadSummaryOptions(cacheCtx, { scope }),
    enabled: enabled && canRead,
  });

  const total = summaryQuery.data?.total ?? 0;
  if (!enabled || !canRead || total <= 0) return null;

  const slug = workspaceSlug?.trim().replace(/^\/+|\/+$/g, "");
  const href = slug ? `/${slug}/collab/notices` : "/collab/notices";

  return (
    <AppLink
      href={href}
      data-testid="collab-notice-badge"
      aria-label={t(($) => $.notices.badge.label, { count: total })}
      title={t(($) => $.notices.badge.label, { count: total })}
      className={cn(
        "inline-flex w-fit items-center gap-1 rounded-button px-1.5 py-0.5 text-caption text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring",
        className,
      )}
    >
      <Bell className="size-4" aria-hidden="true" />
      <Badge variant="default" count={total} max={99} />
    </AppLink>
  );
}
