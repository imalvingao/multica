"use client";

import * as React from "react";
import {
  useInfiniteQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { RefreshCw, XIcon } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import {
  collabSyncKeys,
  flattenSyncPages,
  syncListInfiniteOptions,
  type CollabSyncCacheContext,
} from "@multica/core/collab/t06/queries";
import {
  EMPTY_SYNC_PERMISSIONS,
  SYNC_STATUSES,
  normalizeSyncAction,
  syncRetryActionKind,
  type CollabSyncScope,
  type SyncPermissions,
  type SyncRecord,
  type SyncRecordList,
  type SyncRetryEnvelope,
} from "@multica/core/collab/t06/schema";
import { useT } from "../../i18n";
import { SyncRetryDialog } from "./retry-dialog";
import {
  EmptyBlock,
  ErrorNotice,
  InlineSpinner,
  LoadingBlock,
  PageHeader,
  ReadOnlySourceBadge,
  SyncStatusBadge,
  formatDateTime,
  shortId,
  useCollabLabel,
} from "./shared";

const OBJECT_TYPE_FILTERS = ["iteration", "release"] as const;

export interface CollabSyncPageProps {
  workspaceId: string;
  tenantId: string;
  userId?: string;
  projectId?: string;
  /** Event ID from a notice deep link (`?event=`): preselect that sync row. */
  eventId?: string;
  /** Page size for GET /sync (contract default 50, max 500). */
  pageSize?: number;
}

function latestSyncPermissions(pages: SyncRecordList[] | undefined): SyncPermissions {
  const latest = pages && pages.length > 0 ? pages[pages.length - 1] : undefined;
  return latest?.permissions ?? EMPTY_SYNC_PERMISSIONS;
}

export function CollabSyncPage({
  workspaceId,
  tenantId,
  userId,
  projectId,
  eventId,
  pageSize,
}: CollabSyncPageProps) {
  const { t } = useT("collab_t06");
  const label = useCollabLabel();
  const queryClient = useQueryClient();

  // The permission version advances whenever the identity/scope changes or a
  // 403 forces a fresh permission read. It is part of the query cache key, so
  // a late response from an older scope/permission version never populates the
  // current context.
  const permissionScopeKey = JSON.stringify([
    userId ?? "anonymous",
    tenantId,
    workspaceId,
    projectId ?? "",
  ]);
  const [permissionEpoch, setPermissionEpoch] = React.useState(0);
  const permissionVersion = `${permissionScopeKey}#${permissionEpoch}`;

  const cacheCtx = React.useMemo<CollabSyncCacheContext>(
    () => ({ userId: userId ?? "anonymous", tenantId, workspaceId, projectId, permissionVersion }),
    [userId, tenantId, workspaceId, projectId, permissionVersion],
  );
  const scope = React.useMemo<CollabSyncScope>(
    () =>
      projectId
        ? { kind: "project", tenant_id: tenantId, workspace_id: workspaceId, project_id: projectId }
        : { kind: "workspace", tenant_id: tenantId, workspace_id: workspaceId },
    [tenantId, workspaceId, projectId],
  );

  const resolvedEventId = eventId?.trim() || null;
  const [statusFilter, setStatusFilter] = React.useState("");
  const [objectTypeFilter, setObjectTypeFilter] = React.useState("");
  const [selectedEventId, setSelectedEventId] = React.useState<string | null>(resolvedEventId);
  const [selectedSnapshot, setSelectedSnapshot] = React.useState<SyncRecord | null>(null);
  const [retryTarget, setRetryTarget] = React.useState<SyncRecord | null>(null);
  const [retryResults, setRetryResults] = React.useState<Record<string, SyncRetryEnvelope>>({});

  // Switching user/tenant/workspace/project clears every operational state
  // synchronously (selection, dialog, filters and retry results) instead of
  // carrying it into the new context. A 403 permission refresh keeps the
  // dialog open so the denial stays visible while writes are disabled.
  const stateResetKey = JSON.stringify([
    cacheCtx.userId,
    cacheCtx.tenantId,
    cacheCtx.workspaceId,
    cacheCtx.projectId,
  ]);
  const [prevStateResetKey, setPrevStateResetKey] = React.useState(stateResetKey);
  if (prevStateResetKey !== stateResetKey) {
    setPrevStateResetKey(stateResetKey);
    setStatusFilter("");
    setObjectTypeFilter("");
    setSelectedEventId(resolvedEventId);
    setSelectedSnapshot(null);
    setRetryTarget(null);
    setRetryResults({});
  }
  const stateResetKeyRef = React.useRef(stateResetKey);
  stateResetKeyRef.current = stateResetKey;

  React.useEffect(() => {
    if (!resolvedEventId) return;
    setSelectedEventId(resolvedEventId);
    setSelectedSnapshot(null);
    setStatusFilter("");
    setObjectTypeFilter("");
  }, [resolvedEventId]);

  // Switching user/tenant/workspace/project/permission context cancels any
  // in-flight request for the previous context; late responses are discarded
  // because the cache key also changed.
  const cacheKey = collabSyncKeys.all(cacheCtx);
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
      status: statusFilter || undefined,
      object_type: objectTypeFilter || undefined,
      limit: pageSize,
    }),
    [statusFilter, objectTypeFilter, pageSize],
  );

  const listQuery = useInfiniteQuery({
    ...syncListInfiniteOptions(cacheCtx, { scope, filters }),
  });

  // Effective permissions come only from the authoritative `permissions`
  // metadata on GET /sync (contract v0.1.2 §6.4). Missing/error responses
  // default both decisions to false; read denials hide all records and never
  // leave writes enabled.
  const permissions: SyncPermissions = listQuery.isError
    ? EMPTY_SYNC_PERMISSIONS
    : latestSyncPermissions(listQuery.data?.pages);
  const canRead = permissions["sync.read"] === true;
  const canRetry = canRead && permissions["sync.retry"] === true;
  // An error response or a successful response that denies read access is an
  // authoritative read denial. A transient refetch (for example after a POST
  // 403 bumps the permission version) is not a denial by itself.
  const readDenied = !canRead && (listQuery.isError || listQuery.isSuccess);

  const records = canRead ? flattenSyncPages(listQuery.data?.pages) : [];
  const selectedRecord =
    !readDenied && selectedEventId
      ? records.find((record) => record.event_id === selectedEventId) ??
        (selectedSnapshot?.event_id === selectedEventId ? selectedSnapshot : null)
      : null;
  // The retry dialog keeps the record snapshot captured when the user opened
  // it, so a filtered list refresh cannot unmount the result panel. A read
  // denial drops that snapshot so the dialog cannot reappear if access returns.
  const retryRecord = readDenied ? null : retryTarget;

  // Losing read access clears the detail and retry snapshots, including any
  // retained result from an earlier permission version.
  const [prevReadDenied, setPrevReadDenied] = React.useState(readDenied);
  if (prevReadDenied !== readDenied) {
    setPrevReadDenied(readDenied);
    if (readDenied) {
      setSelectedEventId(null);
      setSelectedSnapshot(null);
      setRetryTarget(null);
      setRetryResults({});
    }
  }

  // A readable GET /sync response marks the current permission version as
  // having served data. If that same version later reports a read denial,
  // drop the other cached filter queries under this context so switching
  // filters cannot resurface rows from before the revocation.
  const readableVersionRef = React.useRef<string | null>(null);
  React.useEffect(() => {
    if (listQuery.isSuccess && canRead) {
      readableVersionRef.current = permissionVersion;
    }
  }, [listQuery.isSuccess, canRead, permissionVersion]);

  const activeListKey = JSON.stringify(collabSyncKeys.list(cacheCtx, filters));
  React.useEffect(() => {
    if (!readDenied) return;
    if (readableVersionRef.current !== permissionVersion) return;
    readableVersionRef.current = null;
    queryClient.removeQueries({
      queryKey: collabSyncKeys.all(cacheCtx),
      predicate: (query) => JSON.stringify(query.queryKey) !== activeListKey,
    });
  }, [readDenied, readableVersionRef, permissionVersion, cacheCtx, activeListKey, queryClient]);

  function resetSelectionOnFilterChange() {
    setSelectedEventId(null);
    setSelectedSnapshot(null);
    setRetryTarget(null);
  }

  function handleDenied() {
    // Ignore late responses from a previous user/tenant/scope context.
    if (stateResetKeyRef.current !== stateResetKey) return;
    // Advance the permission version and re-request GET /sync so the retry
    // entry follows fresh authoritative permissions instead of stale state.
    setPermissionEpoch((current) => current + 1);
    void queryClient.cancelQueries({ queryKey: cacheKey });
  }

  function handleRetryApplied(eventId: string, envelope: SyncRetryEnvelope) {
    if (stateResetKeyRef.current !== stateResetKey) return;
    setRetryResults((current) => ({ ...current, [eventId]: envelope }));
    const snapshot =
      retryTarget?.event_id === eventId
        ? retryTarget
        : selectedSnapshot?.event_id === eventId
          ? selectedSnapshot
          : records.find((record) => record.event_id === eventId) ?? null;
    setSelectedEventId(eventId);
    if (snapshot) {
      setSelectedSnapshot({
        ...snapshot,
        rev: snapshot.rev + 1,
        status: envelope.data.status,
        attempt: envelope.data.attempt,
        last_error: null,
        updated_at: envelope.data.scheduled_at,
      });
    }
  }

  return (
    <div className="flex flex-col gap-4" data-testid="collab-sync-page">
      <PageHeader
        title={t(($) => $.syncTitle)}
        subtitle={t(($) => $.syncSubtitle)}
        actions={
          <>
            <ReadOnlySourceBadge />
            <Button
              variant="outline"
              size="sm"
              onClick={() => void listQuery.refetch()}
              disabled={listQuery.isFetching}
            >
              {listQuery.isFetching ? <InlineSpinner /> : <RefreshCw className="size-4" />}
              {listQuery.isFetching
                ? t(($) => $.filters.refreshing)
                : t(($) => $.filters.refresh)}
            </Button>
          </>
        }
      />

      <Alert data-testid="read-only-notice">
        <AlertTitle>{t(($) => $.readOnly.badge)}</AlertTitle>
        <AlertDescription>{t(($) => $.readOnly.noCreate)}</AlertDescription>
      </Alert>

      <div className="flex flex-wrap items-center gap-2">
        <Select
          items={[
            { value: "all", label: t(($) => $.filters.all) },
            ...SYNC_STATUSES.map((status) => ({
              value: status,
              label: label(`status.${status}`, status),
            })),
          ]}
          value={statusFilter || "all"}
          onValueChange={(value) => {
            const next = String(value ?? "all");
            setStatusFilter(next === "all" ? "" : next);
            resetSelectionOnFilterChange();
          }}
        >
          <SelectTrigger className="w-48" aria-label={t(($) => $.filters.status)}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{t(($) => $.filters.all)}</SelectItem>
            {SYNC_STATUSES.map((status) => (
              <SelectItem key={status} value={status}>
                {label(`status.${status}`, status)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        <Select
          items={[
            { value: "all", label: t(($) => $.filters.all) },
            ...OBJECT_TYPE_FILTERS.map((type) => ({
              value: type,
              label: label(`objectType.${type}`, type),
            })),
          ]}
          value={objectTypeFilter || "all"}
          onValueChange={(value) => {
            const next = String(value ?? "all");
            setObjectTypeFilter(next === "all" ? "" : next);
            resetSelectionOnFilterChange();
          }}
        >
          <SelectTrigger className="w-48" aria-label={t(($) => $.filters.objectType)}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{t(($) => $.filters.all)}</SelectItem>
            {OBJECT_TYPE_FILTERS.map((type) => (
              <SelectItem key={type} value={type}>
                {label(`objectType.${type}`, type)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        {canRead && !canRetry ? (
          <span className="text-caption text-muted-foreground">
            {t(($) => $.retry.noPermission)}
          </span>
        ) : null}
      </div>

      {listQuery.isLoading ? (
        <LoadingBlock />
      ) : !canRead ? (
        listQuery.isError ? (
          <ErrorNotice error={listQuery.error} onRetry={() => void listQuery.refetch()} />
        ) : (
          <EmptyBlock
            title={t(($) => $.forbidden.title)}
            description={t(($) => $.forbidden.description)}
          />
        )
      ) : (
        <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_360px]">
          <div className="flex min-w-0 flex-col gap-3">
            {listQuery.isError ? (
              <ErrorNotice error={listQuery.error} onRetry={() => void listQuery.refetch()} />
            ) : null}
            {records.length === 0 ? (
              <EmptyBlock
                title={t(($) => $.empty.title)}
                description={t(($) => $.empty.description)}
              />
            ) : (
              <div className="overflow-x-auto">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t(($) => $.columns.object)}</TableHead>
                      <TableHead>{t(($) => $.columns.action)}</TableHead>
                      <TableHead>{t(($) => $.columns.sourceVersion)}</TableHead>
                      <TableHead>{t(($) => $.columns.status)}</TableHead>
                      <TableHead>{t(($) => $.columns.attempts)}</TableHead>
                      <TableHead>{t(($) => $.columns.lastError)}</TableHead>
                      <TableHead>{t(($) => $.columns.updatedAt)}</TableHead>
                      <TableHead>{t(($) => $.columns.actions)}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {records.map((record) => (
                      <SyncRecordRow
                        key={record.event_id}
                        record={record}
                        selected={record.event_id === selectedEventId}
                        canRetry={canRetry}
                        onSelect={() => {
                          setSelectedEventId(record.event_id);
                          setSelectedSnapshot(record);
                        }}
                        onRetry={() => setRetryTarget(record)}
                      />
                    ))}
                  </TableBody>
                </Table>
              </div>
            )}
            {listQuery.hasNextPage ? (
              <div className="flex items-center gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => void listQuery.fetchNextPage()}
                  disabled={listQuery.isFetchingNextPage}
                >
                  {listQuery.isFetchingNextPage ? <InlineSpinner /> : null}
                  {listQuery.isFetchingNextPage
                    ? t(($) => $.actions.loadingMore)
                    : t(($) => $.actions.loadMore)}
                </Button>
                {listQuery.isFetchNextPageError ? (
                  <span className="text-caption text-destructive">
                    {t(($) => $.loadMoreError)}
                  </span>
                ) : null}
              </div>
            ) : null}
          </div>

          <SyncRecordDetail
            record={selectedRecord}
            retryResult={selectedRecord ? retryResults[selectedRecord.event_id] : undefined}
            onClose={() => setSelectedEventId(null)}
          />
        </div>
      )}

      <SyncRetryDialog
        key={stateResetKey}
        record={retryRecord}
        actionKind={retryRecord ? syncRetryActionKind(retryRecord.status) : null}
        cacheCtx={cacheCtx}
        canRetry={canRetry}
        onClose={() => setRetryTarget(null)}
        onDenied={handleDenied}
        onApplied={handleRetryApplied}
      />
    </div>
  );
}

function SyncRecordRow({
  record,
  selected,
  canRetry,
  onSelect,
  onRetry,
}: {
  record: SyncRecord;
  selected: boolean;
  canRetry: boolean;
  onSelect: () => void;
  onRetry: () => void;
}) {
  const { t } = useT("collab_t06");
  const label = useCollabLabel();
  const actionKind = syncRetryActionKind(record.status);
  const actionLabel = actionKind === "resend" ? t(($) => $.actions.resend) : t(($) => $.actions.retry);
  const objectLabel = label(`objectType.${record.object_type}`, record.object_type);
  const businessAction = normalizeSyncAction(record.action, record.target_state);
  const businessActionLabel = label(
    `action.${businessAction}`,
    businessAction === "unknown" ? t(($) => $.action.unknown) : businessAction,
  );
  return (
    <TableRow data-testid={`sync-row-${record.event_id}`} data-state={selected ? "selected" : undefined}>
      <TableCell>
        <div className="flex flex-col">
          <span className="font-medium">{objectLabel}</span>
          <span className="font-mono text-caption text-muted-foreground" title={record.object_id}>
            {shortId(record.object_id)}
          </span>
          <span className="font-mono text-caption text-muted-foreground" title={record.event_id}>
            {shortId(record.event_id)}
          </span>
        </div>
      </TableCell>
      <TableCell>{`${objectLabel} · ${businessActionLabel}`}</TableCell>
      <TableCell>{record.source_version}</TableCell>
      <TableCell>
        <SyncStatusBadge status={record.status} />
      </TableCell>
      <TableCell>{record.attempt}</TableCell>
      <TableCell className="max-w-[220px]">
        {record.last_error ? (
          <span className="block truncate text-caption text-destructive" title={record.last_error}>
            {record.last_error}
          </span>
        ) : (
          <span className="text-caption text-muted-foreground">—</span>
        )}
      </TableCell>
      <TableCell className="whitespace-nowrap text-caption text-muted-foreground">
        {formatDateTime(record.updated_at)}
      </TableCell>
      <TableCell>
        <div className="flex items-center gap-1">
          <Button variant="ghost" size="sm" onClick={onSelect}>
            {t(($) => $.actions.detail)}
          </Button>
          {actionKind ? (
            <Button
              variant="outline"
              size="sm"
              onClick={onRetry}
              disabled={!canRetry}
              title={!canRetry ? t(($) => $.retry.noPermission) : undefined}
            >
              {actionLabel}
            </Button>
          ) : null}
        </div>
      </TableCell>
    </TableRow>
  );
}

function SyncRecordDetail({
  record,
  retryResult,
  onClose,
}: {
  record: SyncRecord | null;
  retryResult?: SyncRetryEnvelope;
  onClose: () => void;
}) {
  const { t } = useT("collab_t06");
  const label = useCollabLabel();
  if (!record) {
    return (
      <Card className="h-fit" data-testid="sync-detail-empty">
        <CardHeader>
          <CardTitle className="text-body">{t(($) => $.detail.title)}</CardTitle>
        </CardHeader>
        <CardContent>
          <p className="text-body text-muted-foreground">{t(($) => $.detail.selectPrompt)}</p>
        </CardContent>
      </Card>
    );
  }
  const businessAction = normalizeSyncAction(record.action, record.target_state);
  const businessActionLabel = label(
    `action.${businessAction}`,
    businessAction === "unknown" ? t(($) => $.action.unknown) : businessAction,
  );
  return (
    <Card className="h-fit" data-testid="sync-detail">
      <CardHeader>
        <div className="flex items-start justify-between gap-2">
          <CardTitle className="text-body">{t(($) => $.detail.title)}</CardTitle>
          <Button
            variant="ghost"
            size="sm"
            onClick={onClose}
            aria-label={t(($) => $.actions.close)}
          >
            <XIcon className="size-4" />
          </Button>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <SyncStatusBadge status={record.status} />
          <ReadOnlySourceBadge />
        </div>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <dl className="grid gap-2 text-caption">
          <DetailField label={t(($) => $.detail.eventId)} value={record.event_id} mono />
          <DetailField
            label={t(($) => $.detail.objectId)}
            value={`${label(`objectType.${record.object_type}`, record.object_type)} · ${record.object_id}`}
            mono
          />
          <DetailField label={t(($) => $.detail.action)} value={businessActionLabel} />
          <DetailField
            label={t(($) => $.detail.eventType)}
            value={record.event_type}
            mono
          />
          <DetailField label={t(($) => $.detail.sourceVersion)} value={String(record.source_version)} />
          <DetailField label={t(($) => $.detail.attempts)} value={String(record.attempt)} />
          <DetailField
            label={t(($) => $.detail.lastError)}
            value={record.last_error || t(($) => $.detail.noError)}
          />
          <DetailField label={t(($) => $.detail.updatedAt)} value={formatDateTime(record.updated_at)} />
        </dl>
        {record.status === "skipped_stale" ? (
          <p className="text-caption text-muted-foreground">{t(($) => $.detail.skippedStaleNote)}</p>
        ) : null}
        <p className="text-caption text-muted-foreground">{t(($) => $.readOnly.masterNote)}</p>
        {retryResult ? (
          <Alert data-testid="sync-detail-retry-result">
            <AlertTitle>{t(($) => $.detail.retryAccepted)}</AlertTitle>
            <AlertDescription>
              {t(($) => $.detail.retryAcceptedDesc, {
                eventId: retryResult.data.event_id,
                attempt: retryResult.data.attempt,
                scheduledAt: retryResult.data.scheduled_at,
              })}
            </AlertDescription>
          </Alert>
        ) : null}
      </CardContent>
    </Card>
  );
}

function DetailField({
  label,
  value,
  mono,
}: {
  label: string;
  value: string;
  mono?: boolean;
}) {
  return (
    <div className="flex flex-col gap-0.5">
      <dt className="text-muted-foreground">{label}</dt>
      <dd className={mono ? "break-all font-mono" : undefined}>{value}</dd>
    </div>
  );
}
