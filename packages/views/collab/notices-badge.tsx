"use client";

import * as React from "react";
import { useSyncExternalStore } from "react";
import { useQuery } from "@tanstack/react-query";
import { Bell } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { useAuthStore } from "@multica/core/auth";
import type { NoticeScope } from "@multica/core/collab/notices-api";
import {
  noticeUnreadSummaryOptions,
  type CollabNoticesCacheContext,
} from "@multica/core/collab/notices-queries";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentTenantId } from "@multica/core/tenant/store";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../navigation";
import { useT } from "../i18n";

export interface NoticeUnreadSummaryParams {
  workspaceId: string;
  tenantId: string;
  userId?: string;
  projectId?: string;
  permissionVersion?: string | number;
  /** Hide the query (e.g. when the surface is not allowed to read notices). */
  enabled?: boolean;
  /** Whether the caller has `notice.read`; defaults to true. */
  canRead?: boolean;
}

/**
 * Shared unread-summary query used by the notices page's own badge and the
 * top-level notices entry. It reuses the page cache key so marking a notice
 * read updates every surface together.
 */
export function useNoticeUnreadTotal({
  workspaceId,
  tenantId,
  userId,
  projectId,
  permissionVersion,
  enabled = true,
  canRead = true,
}: NoticeUnreadSummaryParams): number {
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
    enabled: enabled && canRead && Boolean(workspaceId) && Boolean(tenantId),
  });

  if (!enabled || !canRead) return 0;
  return summaryQuery.data?.total ?? 0;
}

const noopSubscribe = () => () => {};

/**
 * Auth store is registered by the app root after boot; surfaces that mount
 * without one (standalone tests, pre-auth shells) read no user rather than
 * throwing from the proxy.
 */
function useOptionalAuthUserId(): string | undefined {
  const subscribe =
    typeof useAuthStore.subscribe === "function" ? useAuthStore.subscribe : noopSubscribe;
  return useSyncExternalStore(
    subscribe,
    () =>
      typeof useAuthStore.getState === "function"
        ? (useAuthStore.getState().user?.id ?? undefined)
        : undefined,
    () => undefined,
  );
}

/** Unread total for the active workspace/tenant/user context. */
export function useWorkspaceNoticeUnreadTotal(enabled = true): number {
  const workspace = useCurrentWorkspace();
  const currentTenantId = useCurrentTenantId();
  const userId = useOptionalAuthUserId();
  const tenantId = currentTenantId ?? workspace?.tenant_id ?? "";
  return useNoticeUnreadTotal({
    workspaceId: workspace?.id ?? "",
    tenantId,
    userId,
    enabled: enabled && Boolean(workspace?.id) && Boolean(tenantId),
  });
}

/** Presentational unread count shared by the app rail and V1 sidebar entries. */
export function NoticeUnreadBadge({
  total,
  className,
  testId,
}: {
  total: number;
  className?: string;
  testId?: string;
}) {
  if (total <= 0) return null;
  return (
    <span
      data-slot="notices-badge"
      data-testid={testId}
      className={cn(
        "inline-flex min-w-4 shrink-0 items-center justify-center rounded-full bg-brand px-1 text-[10px] leading-4 font-medium tabular-nums text-brand-foreground",
        className,
      )}
    >
      {total > 99 ? "99+" : total}
    </span>
  );
}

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
 * query (same cache key as the inbox page), links to the top-level notices
 * route, and renders nothing when there are no unread notices.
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
  const total = useNoticeUnreadTotal({
    workspaceId,
    tenantId,
    userId,
    projectId,
    permissionVersion,
    enabled,
    canRead,
  });

  if (!enabled || !canRead || total <= 0) return null;

  const slug = workspaceSlug?.trim().replace(/^\/+|\/+$/g, "");
  const href = slug ? `/${slug}/notices` : "/notices";

  return (
    <AppLink
      href={href}
      data-testid="collab-notice-badge"
      data-slot="notices-badge-link"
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
