"use client";

import * as React from "react";
import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { AlertCircle, Check, ExternalLink, RefreshCw } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import { Badge } from "@multica/ui/components/ui/badge";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import { ApiError } from "@multica/core/api/errors";
import type { NoticeScope } from "@multica/core/collab/notices-api";
import {
  isNoticeConflictError,
  isNoticeForbiddenError,
  isNoticeRetryableError,
} from "@multica/core/collab/notices-errors";
import {
  createNoticeIdempotencyKey,
  useMarkNoticeReadMutation,
} from "@multica/core/collab/notices-mutations";
import {
  collabNoticesKeys,
  flattenNoticePages,
  noticeListInfiniteOptions,
  noticeUnreadSummaryOptions,
  type CollabNoticesCacheContext,
} from "@multica/core/collab/notices-queries";
import {
  COLLAB_NOTICE_KINDS,
  resolveNoticeLink,
  type Notice,
} from "@multica/core/collab/notices-schema";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import {
  EmptyBlock,
  ErrorNotice,
  InlineSpinner,
  LoadingBlock,
  NoticeKindBadge,
  NoticeStateBadge,
  PageHeader,
  formatDateTime,
  noticeObjectSummary,
  shortId,
  useNoticeErrorText,
  useNoticeLabel,
} from "./notices-shared";

export interface CollabNoticePermissions {
  readNotices?: boolean;
  markRead?: boolean;
}

export interface CollabNoticesPageProps {
  workspaceId: string;
  tenantId: string;
  /** Workspace slug used to prefix in-app notification jump links. */
  workspaceSlug?: string;
  userId?: string;
  projectId?: string;
  /** Bumped by the host when the caller's permissions change. */
  permissionVersion?: string | number;
  permissions?: CollabNoticePermissions;
  /** Called after a 403 denial so the host can refresh permission state. */
  onPermissionRefresh?: () => void;
  /** Page size for GET /notices (contract default 50, max 500). */
  pageSize?: number;
}

const STATE_FILTERS = ["", "unread", "read"] as const;
type StateFilter = (typeof STATE_FILTERS)[number];

export function CollabNoticesPage({
  workspaceId,
  tenantId,
  workspaceSlug,
  userId,
  projectId,
  permissionVersion,
  permissions,
  onPermissionRefresh,
  pageSize,
}: CollabNoticesPageProps) {
  const { t } = useT("collab");
  const label = useNoticeLabel();
  const errorText = useNoticeErrorText();
  const queryClient = useQueryClient();

  const canRead = permissions?.readNotices ?? true;
  const canMarkFromProps = permissions?.markRead ?? canRead;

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

  const [stateFilter, setStateFilter] = React.useState<StateFilter>("");
  const [kindFilter, setKindFilter] = React.useState("");
  const [selectedId, setSelectedId] = React.useState<string | null>(null);
  const [markDenied, setMarkDenied] = React.useState(false);
  const [markError, setMarkError] = React.useState<{ noticeId: string; error: unknown } | null>(
    null,
  );

  // Reuse one Idempotency-Key for an uncertain attempt of the same notice rev.
  const idempotencyKeysRef = React.useRef(new Map<string, string>());
  const mountedRef = React.useRef(true);
  React.useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  // A permission refresh (or context switch) clears a runtime 403 denial.
  React.useEffect(() => {
    setMarkDenied(false);
  }, [canMarkFromProps, canRead, userId, tenantId, workspaceId, projectId, permissionVersion]);

  // Switching user/tenant/workspace/project clears transient selection and
  // retry keys; cache keys already carry the context so late responses land
  // only in the old context.
  React.useEffect(() => {
    setSelectedId(null);
    setMarkError(null);
    idempotencyKeysRef.current.clear();
  }, [userId, tenantId, workspaceId, projectId]);

  // Switching context cancels in-flight requests for the previous context.
  const cacheKey = collabNoticesKeys.all(cacheCtx);
  const cacheKeyId = JSON.stringify(cacheKey);
  const previousKeyRef = React.useRef<readonly unknown[]>(cacheKey);
  React.useEffect(() => {
    if (JSON.stringify(previousKeyRef.current) !== cacheKeyId) {
      void queryClient.cancelQueries({ queryKey: previousKeyRef.current });
      previousKeyRef.current = cacheKey;
    }
    return () => {
      void queryClient.cancelQueries({ queryKey: cacheKey });
    };
    // cacheKeyId captures the key contents; cacheKey is a fresh array each render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cacheKeyId, queryClient]);

  const filters = React.useMemo(
    () => ({
      state: stateFilter || undefined,
      type: kindFilter || undefined,
      limit: pageSize,
    }),
    [stateFilter, kindFilter, pageSize],
  );

  const listQuery = useInfiniteQuery({
    ...noticeListInfiniteOptions(cacheCtx, { scope, filters }),
    enabled: canRead,
  });
  const summaryQuery = useQuery({
    ...noticeUnreadSummaryOptions(cacheCtx, { scope }),
    enabled: canRead,
  });

  const notices = flattenNoticePages(listQuery.data?.pages);
  const summary = summaryQuery.data;
  const selectedNotice = selectedId
    ? notices.find((notice) => notice.id === selectedId) ?? null
    : null;

  const markReadMutation = useMarkNoticeReadMutation(cacheCtx);
  const pendingNoticeId = markReadMutation.isPending
    ? (markReadMutation.variables?.noticeId ?? null)
    : null;
  const canMark = canMarkFromProps && !markDenied;

  function resetSelection() {
    setSelectedId(null);
  }

  function applyStateFilter(next: StateFilter) {
    setStateFilter(next);
    setMarkError(null);
    resetSelection();
  }

  function applyKindFilter(next: string) {
    setKindFilter(next);
    setMarkError(null);
    resetSelection();
  }

  function selectTodoKind(kind: string | null) {
    setStateFilter(kind ? "unread" : "");
    setKindFilter(kind ?? "");
    setMarkError(null);
    resetSelection();
  }

  function markNoticeRead(notice: Notice) {
    if (!canMark || notice.state === "read" || markReadMutation.isPending) return;
    const keyId = `${notice.id}:${notice.rev}`;
    let idempotencyKey = idempotencyKeysRef.current.get(keyId);
    if (!idempotencyKey) {
      idempotencyKey = createNoticeIdempotencyKey();
      idempotencyKeysRef.current.set(keyId, idempotencyKey);
    }
    setMarkError(null);
    void markReadMutation
      .mutateAsync({ noticeId: notice.id, rev: notice.rev, idempotencyKey })
      .then(
        () => {
          idempotencyKeysRef.current.delete(keyId);
          if (!mountedRef.current) return;
          setMarkError((current) => (current?.noticeId === notice.id ? null : current));
        },
        (error: unknown) => {
          if (isNoticeForbiddenError(error)) {
            idempotencyKeysRef.current.delete(keyId);
            if (mountedRef.current) {
              setMarkDenied(true);
              setMarkError(null);
            }
            onPermissionRefresh?.();
            return;
          }
          if (!isNoticeRetryableError(error)) {
            idempotencyKeysRef.current.delete(keyId);
          }
          if (!mountedRef.current) return;
          setMarkError({ noticeId: notice.id, error });
        },
      );
  }

  function handleJump(notice: Notice) {
    if (notice.state === "unread" && canMark) {
      markNoticeRead(notice);
    }
  }

  function reloadAfterConflict() {
    setMarkError(null);
    void listQuery.refetch();
    void summaryQuery.refetch();
  }

  if (!canRead) {
    return (
      <div className="flex flex-col gap-4" data-testid="collab-notices-page">
        <PageHeader
          title={t(($) => $.notices.page.title)}
          subtitle={t(($) => $.notices.page.subtitle)}
        />
        <EmptyBlock
          title={t(($) => $.notices.forbidden.title)}
          description={t(($) => $.notices.forbidden.description)}
        />
      </div>
    );
  }

  const unreadTotal = summary?.total ?? 0;
  const markErrorIsConflict = markError ? isNoticeConflictError(markError.error) : false;
  const markErrorMessage = markError
    ? markErrorIsConflict
      ? t(($) => $.notices.conflict)
      : errorText(markError.error)
    : "";
  const markErrorIsForbiddenHint =
    markError?.error instanceof ApiError && markError.error.status === 403;

  return (
    <div className="flex flex-col gap-4" data-testid="collab-notices-page">
      <PageHeader
        title={t(($) => $.notices.page.title)}
        subtitle={t(($) => $.notices.page.subtitle)}
        actions={
          <>
            <Badge
              variant={unreadTotal > 0 ? "default" : "neutral"}
              data-testid="notices-unread-total"
            >
              {t(($) => $.notices.summary.unreadTotal, { count: unreadTotal })}
            </Badge>
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                void listQuery.refetch();
                void summaryQuery.refetch();
              }}
              disabled={listQuery.isFetching}
            >
              {listQuery.isFetching ? <InlineSpinner /> : <RefreshCw className="size-4" />}
              {listQuery.isFetching
                ? t(($) => $.notices.filters.refreshing)
                : t(($) => $.notices.filters.refresh)}
            </Button>
          </>
        }
      />

      <section
        className="flex flex-col gap-3 rounded-lg border border-border p-3"
        data-testid="notices-todo"
        aria-label={t(($) => $.notices.todo.title)}
      >
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div className="flex flex-col gap-0.5">
            <h2 className="text-subheading font-medium">{t(($) => $.notices.todo.title)}</h2>
            <p className="text-caption text-muted-foreground">
              {t(($) => $.notices.todo.description)}
            </p>
          </div>
          <Button
            variant={!stateFilter && !kindFilter ? "brand" : "outline"}
            size="xs"
            data-testid="todo-entry-all"
            aria-pressed={!stateFilter && !kindFilter}
            onClick={() => selectTodoKind(null)}
          >
            {t(($) => $.notices.todo.all)}
          </Button>
        </div>
        <div className="flex flex-wrap gap-2">
          {COLLAB_NOTICE_KINDS.map((kind) => {
            const count = summary?.byKind[kind] ?? 0;
            const active = stateFilter === "unread" && kindFilter === kind;
            return (
              <Button
                key={kind}
                variant={active ? "brand" : "outline"}
                size="sm"
                data-testid={`todo-entry-${kind}`}
                aria-pressed={active}
                onClick={() => selectTodoKind(kind)}
              >
                <span>{label(`notices.kind.${kind}`, kind)}</span>
                <Badge variant={count > 0 ? "default" : "neutral"} size="sm" count={count} />
              </Button>
            );
          })}
        </div>
        {summary && unreadTotal === 0 ? (
          <p className="text-caption text-muted-foreground" data-testid="notices-todo-empty">
            {t(($) => $.notices.todo.empty)}
          </p>
        ) : null}
      </section>

      <div className="flex flex-wrap items-center gap-2">
        <div className="flex items-center gap-1" role="group" aria-label={t(($) => $.notices.filters.state)}>
          {STATE_FILTERS.map((value) => {
            const active = stateFilter === value;
            const testId =
              value === ""
                ? "notice-filter-all"
                : value === "unread"
                  ? "notice-filter-unread"
                  : "notice-filter-read";
            const text =
              value === ""
                ? t(($) => $.notices.filters.all)
                : value === "unread"
                  ? t(($) => $.notices.filters.unread)
                  : t(($) => $.notices.filters.read);
            return (
              <Button
                key={value || "all"}
                variant={active ? "brand" : "outline"}
                size="sm"
                data-testid={testId}
                aria-pressed={active}
                onClick={() => applyStateFilter(value)}
              >
                {text}
              </Button>
            );
          })}
        </div>
        <label className="flex items-center gap-2 text-caption text-muted-foreground">
          <span>{t(($) => $.notices.filters.type)}</span>
          <select
            data-testid="notice-type-filter"
            aria-label={t(($) => $.notices.filters.type)}
            className="h-8 rounded-md border border-input bg-background px-2 text-body text-foreground outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
            value={kindFilter}
            onChange={(event) => applyKindFilter(event.target.value)}
          >
            <option value="">{t(($) => $.notices.filters.all)}</option>
            {COLLAB_NOTICE_KINDS.map((kind) => (
              <option key={kind} value={kind}>
                {label(`notices.kind.${kind}`, kind)}
              </option>
            ))}
          </select>
        </label>
        {!canMarkFromProps || markDenied ? (
          <span
            className="text-caption text-muted-foreground"
            data-testid="notices-permission-note"
          >
            {markDenied
              ? t(($) => $.notices.detail.denied)
              : t(($) => $.notices.detail.noPermission)}
          </span>
        ) : null}
      </div>

      {markError ? (
        <Alert
          variant={markErrorIsConflict || markErrorIsForbiddenHint ? "default" : "destructive"}
          data-testid="notices-mark-error"
        >
          <AlertCircle />
          <AlertTitle>{t(($) => $.notices.markError)}</AlertTitle>
          <AlertDescription>
            <span>{markErrorMessage}</span>
            {markErrorIsConflict ? (
              <button
                type="button"
                data-testid="notices-reload"
                onClick={reloadAfterConflict}
                className="ml-2 underline underline-offset-4"
              >
                {t(($) => $.notices.actions.reload)}
              </button>
            ) : null}
          </AlertDescription>
        </Alert>
      ) : null}

      {listQuery.isLoading ? (
        <LoadingBlock />
      ) : listQuery.isError && notices.length === 0 ? (
        <div data-testid="notices-load-error">
          <ErrorNotice error={listQuery.error} onRetry={() => void listQuery.refetch()} />
        </div>
      ) : (
        <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_360px]">
          <div className="flex min-w-0 flex-col gap-3">
            {listQuery.isError ? (
              <ErrorNotice error={listQuery.error} onRetry={() => void listQuery.refetch()} />
            ) : null}
            {notices.length === 0 ? (
              <div data-testid="notices-empty">
                <EmptyBlock
                  title={t(($) => $.notices.empty.title)}
                  description={t(($) => $.notices.empty.description)}
                />
              </div>
            ) : (
              <div className="overflow-x-auto">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t(($) => $.notices.columns.notice)}</TableHead>
                      <TableHead>{t(($) => $.notices.columns.kind)}</TableHead>
                      <TableHead>{t(($) => $.notices.columns.state)}</TableHead>
                      <TableHead>{t(($) => $.notices.columns.createdAt)}</TableHead>
                      <TableHead>{t(($) => $.notices.columns.actions)}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {notices.map((notice) => {
                      const pending = pendingNoticeId === notice.id;
                      const selected = notice.id === selectedId;
                      const kindLabel = label(`notices.kind.${notice.kind}`, notice.kind);
                      const objectSummary = noticeObjectSummary(notice);
                      const rowTitle = notice.title || objectSummary || kindLabel;
                      const rowSummary = notice.body || "";
                      return (
                        <TableRow
                          key={notice.id}
                          data-testid={`notice-row-${notice.id}`}
                          data-state={selected ? "selected" : undefined}
                        >
                          <TableCell>
                            <div className="flex flex-col gap-0.5">
                              <button
                                type="button"
                                data-testid={`notice-select-${notice.id}`}
                                className="text-left font-medium hover:underline"
                                onClick={() => setSelectedId(notice.id)}
                              >
                                {rowTitle}
                              </button>
                              {rowSummary ? (
                                <span className="line-clamp-2 text-caption text-muted-foreground">
                                  {rowSummary}
                                </span>
                              ) : null}
                            </div>
                          </TableCell>
                          <TableCell>
                            <NoticeKindBadge kind={notice.kind} />
                          </TableCell>
                          <TableCell>
                            <NoticeStateBadge state={notice.state} />
                          </TableCell>
                          <TableCell className="text-caption text-muted-foreground">
                            {formatDateTime(notice.created_at)}
                          </TableCell>
                          <TableCell>
                            <div className="flex items-center gap-2">
                              <Button
                                variant="outline"
                                size="xs"
                                onClick={() => setSelectedId(notice.id)}
                              >
                                {t(($) => $.notices.actions.detail)}
                              </Button>
                              {notice.state === "unread" ? (
                                <Button
                                  variant="ghost"
                                  size="xs"
                                  data-testid={`notice-mark-${notice.id}`}
                                  disabled={!canMark || pending || markReadMutation.isPending}
                                  onClick={() => markNoticeRead(notice)}
                                >
                                  {pending ? <InlineSpinner /> : <Check />}
                                  {pending
                                    ? t(($) => $.notices.actions.markingRead)
                                    : t(($) => $.notices.actions.markRead)}
                                </Button>
                              ) : null}
                            </div>
                          </TableCell>
                        </TableRow>
                      );
                    })}
                  </TableBody>
                </Table>
              </div>
            )}
            {listQuery.hasNextPage ? (
              <div className="flex items-center gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  data-testid="notices-load-more"
                  onClick={() => void listQuery.fetchNextPage()}
                  disabled={listQuery.isFetchingNextPage}
                >
                  {listQuery.isFetchingNextPage ? <InlineSpinner /> : null}
                  {listQuery.isFetchingNextPage
                    ? t(($) => $.notices.actions.loadingMore)
                    : t(($) => $.notices.actions.loadMore)}
                </Button>
                {listQuery.isFetchNextPageError ? (
                  <span className="text-caption text-destructive">
                    {t(($) => $.notices.loadMoreError)}
                  </span>
                ) : null}
              </div>
            ) : null}
          </div>

          <NoticeDetail
            notice={selectedNotice}
            workspaceSlug={workspaceSlug}
            canMark={canMark}
            pending={selectedNotice ? pendingNoticeId === selectedNotice.id : false}
            pendingAny={markReadMutation.isPending}
            onMarkRead={markNoticeRead}
            onJump={handleJump}
          />
        </div>
      )}
    </div>
  );
}

function NoticeDetail({
  notice,
  workspaceSlug,
  canMark,
  pending,
  pendingAny,
  onMarkRead,
  onJump,
}: {
  notice: Notice | null;
  workspaceSlug?: string;
  canMark: boolean;
  pending: boolean;
  pendingAny: boolean;
  onMarkRead: (notice: Notice) => void;
  onJump: (notice: Notice) => void;
}) {
  const { t } = useT("collab");
  const label = useNoticeLabel();

  if (!notice) {
    return (
      <Card data-testid="notice-detail">
        <CardHeader>
          <CardTitle>{t(($) => $.notices.detail.title)}</CardTitle>
        </CardHeader>
        <CardContent>
          <p className="text-body text-muted-foreground">
            {t(($) => $.notices.detail.selectPrompt)}
          </p>
        </CardContent>
      </Card>
    );
  }

  const href = resolveNoticeLink(notice, { workspaceSlug });
  const kindLabel = label(`notices.kind.${notice.kind}`, notice.kind);
  const businessObject = notice.target_id
    ? `${notice.target_kind || "—"} · ${notice.target_id}`
    : notice.target_kind || "—";

  return (
    <Card data-testid="notice-detail">
      <CardHeader className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <NoticeKindBadge kind={notice.kind} />
          <NoticeStateBadge state={notice.state} />
        </div>
        <CardTitle className="break-words">{notice.title || kindLabel}</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {notice.body ? (
          <div className="flex flex-col gap-1">
            <span className="text-caption font-medium text-muted-foreground">
              {t(($) => $.notices.detail.body)}
            </span>
            <p className="whitespace-pre-wrap break-words text-body">{notice.body}</p>
          </div>
        ) : null}

        <dl className="grid grid-cols-[minmax(0,auto)_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-caption">
          <dt className="text-muted-foreground">{t(($) => $.notices.detail.businessObject)}</dt>
          <dd className="break-all">{businessObject}</dd>
          <dt className="text-muted-foreground">{t(($) => $.notices.detail.recipient)}</dt>
          <dd className="break-all font-mono" title={notice.recipient_id ?? undefined}>
            {shortId(notice.recipient_id, 12)}
          </dd>
          <dt className="text-muted-foreground">{t(($) => $.notices.detail.eventId)}</dt>
          <dd className="break-all font-mono" title={notice.event_id ?? undefined}>
            {shortId(notice.event_id, 12)}
          </dd>
          <dt className="text-muted-foreground">{t(($) => $.notices.detail.eventType)}</dt>
          <dd className="break-all font-mono">{notice.event_type || "—"}</dd>
          <dt className="text-muted-foreground">{t(($) => $.notices.detail.source)}</dt>
          <dd className="break-all">{notice.source || "—"}</dd>
          <dt className="text-muted-foreground">{t(($) => $.notices.detail.occurredAt)}</dt>
          <dd>{formatDateTime(notice.occurred_at || notice.created_at)}</dd>
          <dt className="text-muted-foreground">{t(($) => $.notices.detail.receivedAt)}</dt>
          <dd>{formatDateTime(notice.created_at)}</dd>
          <dt className="text-muted-foreground">{t(($) => $.notices.detail.readAt)}</dt>
          <dd>
            {notice.read_at
              ? formatDateTime(notice.read_at)
              : t(($) => $.notices.detail.notRead)}
          </dd>
        </dl>

        <div className="flex flex-wrap items-center gap-2">
          {notice.state === "unread" ? (
            <Button
              variant="outline"
              size="sm"
              data-testid="notice-mark-read"
              disabled={!canMark || pending || pendingAny}
              onClick={() => onMarkRead(notice)}
            >
              {pending ? <InlineSpinner /> : <Check />}
              {pending
                ? t(($) => $.notices.actions.markingRead)
                : t(($) => $.notices.actions.markRead)}
            </Button>
          ) : null}
          {href ? (
            <AppLink
              href={href}
              data-testid="notice-jump"
              className={cn(buttonVariants({ variant: "brand", size: "sm" }))}
              onClick={() => onJump(notice)}
            >
              <ExternalLink />
              {t(($) => $.notices.actions.jump)}
            </AppLink>
          ) : (
            <span
              className="text-caption text-muted-foreground"
              data-testid="notice-no-link"
            >
              {t(($) => $.notices.detail.noLink)}
            </span>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
