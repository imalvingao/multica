"use client";

import * as React from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import {
  AlertCircle,
  Download,
  FilterX,
  RefreshCw,
  TriangleAlert,
} from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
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
  COLLAB_AUDIT_ACTIONS,
  COLLAB_AUDIT_ACTION_PREFIXES,
  COLLAB_AUDIT_CATEGORIES,
  COLLAB_AUDIT_RESULTS,
  formatTimestamp,
  isUuid,
  type CollabAuditRecord,
} from "@multica/core/collab/t06";
import { collabApi, type CollabExportResult } from "@multica/core/collab/t06/api";
import {
  collabAuditInfiniteOptions,
  collabAuditQueryFromInput,
  type CollabAuditInput,
  type CollabScope,
} from "@multica/core/collab/t06/queries";
import { useCurrentTenantId } from "@multica/core/tenant/store";
import { useT } from "../../i18n";
import { EmptyBlock, PageHeader } from "../../tenant/shared";
import { EntityPicker, OpenCombobox, pickedId, pickerScopeFromIds } from "../pickers";
import {
  CollabErrorNotice,
  CollabLoading,
  JsonBlock,
  ReadOnlyNotice,
  ShortId,
  collabErrorDetails,
  exportDateStamp,
  saveBlob,
  useCollabLabels,
} from "./shared";

const PAGE_SIZE = 50;
const ALL = "all";

interface AuditFilters {
  category: string;
  action: string;
  actorType: string;
  actorId: string;
  result: string;
  from: string;
  to: string;
}

const EMPTY_AUDIT_FILTERS: AuditFilters = {
  category: "",
  action: "",
  actorType: "",
  actorId: "",
  result: "",
  from: "",
  to: "",
};

function auditBoundary(value: string, endOfDay: boolean): string | undefined {
  const trimmed = value.trim();
  if (!trimmed) return undefined;
  const iso = /^\d{4}-\d{2}-\d{2}$/.test(trimmed)
    ? `${trimmed}T${endOfDay ? "23:59:59.999" : "00:00:00.000"}Z`
    : trimmed;
  const date = new Date(iso);
  return Number.isNaN(date.getTime()) ? undefined : date.toISOString();
}

function auditKey(record: CollabAuditRecord, index: number): string {
  if (record.id) return record.id;
  return `${record.occurred_at}:${record.action}:${record.actor_id ?? ""}:${record.target_id ?? ""}:${record.request_id ?? ""}:${index}`;
}

function filterAuditRecords(records: CollabAuditRecord[], filters: AuditFilters): CollabAuditRecord[] {
  const action = filters.action.trim();
  const actorId = filters.actorId.trim();
  const fromMs = auditBoundary(filters.from, false);
  const toMs = auditBoundary(filters.to, true);
  const fromValue = fromMs ? Date.parse(fromMs) : null;
  const toValue = toMs ? Date.parse(toMs) : null;
  return records.filter((record) => {
    if (filters.category && record.category !== filters.category) return false;
    // The server `action_prefix` filter is case-sensitive prefix matching.
    if (action && !record.action.startsWith(action)) return false;
    if (filters.actorType && record.actor_type !== filters.actorType) return false;
    if (actorId && record.actor_id !== actorId) return false;
    if (filters.result && record.result !== filters.result) return false;
    if (fromValue !== null || toValue !== null) {
      const occurred = Date.parse(record.occurred_at);
      if (!Number.isFinite(occurred)) return false;
      if (fromValue !== null && occurred < fromValue) return false;
      if (toValue !== null && occurred > toValue) return false;
    }
    return true;
  });
}

function AuditFilterSelect({
  id,
  label,
  value,
  onChange,
  options,
}: {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  options: Array<{ value: string; label: string }>;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      <Select
        items={options}
        value={value || ALL}
        onValueChange={(next) => onChange(String(next ?? ALL))}
      >
        <SelectTrigger id={id} aria-label={label} className="w-full">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {options.map((option) => (
            <SelectItem key={option.value} value={option.value}>
              {option.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  );
}

export interface CollabAuditViewProps {
  workspaceId: string;
  projectId?: string;
}

export function CollabAuditView({ workspaceId, projectId }: CollabAuditViewProps) {
  const { t } = useT("collab_t06");
  const labels = useCollabLabels();
  const tenantId = useCurrentTenantId();
  const [filters, setFilters] = React.useState<AuditFilters>({ ...EMPTY_AUDIT_FILTERS });
  const [selectedKey, setSelectedKey] = React.useState<string | null>(null);
  const [exporting, setExporting] = React.useState(false);
  const [exportError, setExportError] = React.useState<unknown>(null);
  const [exportResult, setExportResult] = React.useState<CollabExportResult | null>(null);

  const scope = React.useMemo<CollabScope>(
    () => ({ wsId: workspaceId, tenantId, projectId }),
    [workspaceId, tenantId, projectId],
  );
  const pickerScope = React.useMemo(
    () => pickerScopeFromIds(tenantId, workspaceId, projectId),
    [tenantId, workspaceId, projectId],
  );
  const queryInput = React.useMemo<CollabAuditInput>(
    () => ({
      category: filters.category || undefined,
      // The text input is a search-like field; the server supports prefix
      // matching through `action_prefix` while `action` is exact.
      actionPrefix: filters.action.trim() || undefined,
      actorType: filters.actorType || undefined,
      actorId: isUuid(filters.actorId) ? filters.actorId.trim() : undefined,
      result: filters.result || undefined,
      from: auditBoundary(filters.from, false),
      to: auditBoundary(filters.to, true),
      limit: PAGE_SIZE,
    }),
    [filters],
  );

  const query = useInfiniteQuery(collabAuditInfiniteOptions(scope, queryInput));

  const loadedRecords = React.useMemo<CollabAuditRecord[]>(() => {
    const seen = new Set<string>();
    const list: CollabAuditRecord[] = [];
    (query.data?.pages ?? []).forEach((page) => {
      page.items.forEach((record, index) => {
        const key = auditKey(record, index);
        if (seen.has(key)) return;
        seen.add(key);
        list.push(record);
      });
    });
    return [...list].sort((a, b) => {
      const ta = Date.parse(a.occurred_at);
      const tb = Date.parse(b.occurred_at);
      if (Number.isFinite(ta) && Number.isFinite(tb) && ta !== tb) return tb - ta;
      return 0;
    });
  }, [query.data]);

  const actionSuggestions = React.useMemo(() => {
    const seen = new Set<string>();
    const values: string[] = [];
    const add = (raw: string | undefined) => {
      const value = (raw ?? "").trim();
      if (!value || seen.has(value)) return;
      seen.add(value);
      values.push(value);
    };
    add(filters.action);
    for (const action of COLLAB_AUDIT_ACTIONS) add(action);
    for (const prefix of COLLAB_AUDIT_ACTION_PREFIXES) add(prefix);
    for (const record of loadedRecords) add(record.action);
    return values;
  }, [filters.action, loadedRecords]);

  const filteredRecords = React.useMemo(
    () => filterAuditRecords(loadedRecords, filters),
    [loadedRecords, filters],
  );

  const selectedRecord = React.useMemo(() => {
    if (!selectedKey) return null;
    return (
      filteredRecords.find((record, index) => auditKey(record, index) === selectedKey) ??
      loadedRecords.find((record, index) => auditKey(record, index) === selectedKey) ??
      null
    );
  }, [filteredRecords, loadedRecords, selectedKey]);

  const activeFilters = Object.values(filters).some((value) => value.trim().length > 0);

  function updateFilter<K extends keyof AuditFilters>(key: K, value: AuditFilters[K]) {
    setFilters((current) => ({ ...current, [key]: value }));
  }

  function clearFilters() {
    setFilters({ ...EMPTY_AUDIT_FILTERS });
  }

  async function handleExport() {
    setExporting(true);
    setExportError(null);
    setExportResult(null);
    try {
      const result = await collabApi.exportAuditCsv(collabAuditQueryFromInput(scope, queryInput));
      saveBlob(result.blob, `collab-audit-${exportDateStamp()}.csv`);
      setExportResult(result);
    } catch (error) {
      setExportError(error);
    } finally {
      setExporting(false);
    }
  }

  const initialError = query.isError && !query.data ? query.error : null;
  const loadMoreError = query.isFetchNextPageError ? query.error : null;
  const exportDetails = exportError ? collabErrorDetails(exportError) : null;
  const exportDenied =
    exportDetails?.status === 403 ||
    exportDetails?.code === "DENIED" ||
    exportDetails?.code === "HUMAN_REQUIRED";

  const categoryOptions = [
    { value: ALL, label: t(($) => $.filters.all) },
    ...COLLAB_AUDIT_CATEGORIES.map((value) => ({
      value,
      label: labels.auditCategory(value),
    })),
  ];
  const actorTypeOptions = [
    { value: ALL, label: t(($) => $.filters.all) },
    { value: "user", label: labels.actorType("user") },
    { value: "agent", label: labels.actorType("agent") },
    { value: "system", label: labels.actorType("system") },
  ];
  const resultOptions = [
    { value: ALL, label: t(($) => $.filters.all) },
    ...COLLAB_AUDIT_RESULTS.map((value) => ({
      value,
      label: labels.auditResult(value),
    })),
  ];

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
      <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-8">
        <PageHeader
          title={t(($) => $.title.audit)}
          subtitle={t(($) => $.subtitle.audit)}
          actions={
            <div className="flex items-center gap-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void query.refetch()}
                disabled={query.isFetching}
              >
                <RefreshCw className={query.isFetching ? "size-4 animate-spin motion-reduce:animate-none" : "size-4"} />
                {t(($) => $.common.refresh)}
              </Button>
              <Button
                type="button"
                size="sm"
                onClick={() => void handleExport()}
                disabled={exporting}
              >
                <Download className="size-4" />
                {exporting ? t(($) => $.audit.exporting) : t(($) => $.audit.export)}
              </Button>
            </div>
          }
        />

        <ReadOnlyNotice
          title={t(($) => $.audit.readOnly)}
          description={t(($) => $.audit.immutableNote)}
        />

        <section className="flex flex-col gap-3 rounded-lg border p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="font-heading text-label font-medium">
              {t(($) => $.filters.title)}
            </h2>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={clearFilters}
              disabled={!activeFilters}
            >
              <FilterX className="size-4" />
              {t(($) => $.filters.clear)}
            </Button>
          </div>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <AuditFilterSelect
              id="collab-audit-category"
              label={t(($) => $.audit.filters.category)}
              value={filters.category || ALL}
              onChange={(value) => updateFilter("category", value === ALL ? "" : value)}
              options={categoryOptions}
            />
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-audit-action">{t(($) => $.audit.filters.action)}</Label>
              <OpenCombobox
                id="collab-audit-action"
                aria-label={t(($) => $.audit.filters.action)}
                value={filters.action}
                options={actionSuggestions}
                onChange={(next) =>
                  updateFilter("action", typeof next === "string" ? next : next[0] ?? "")
                }
              />
            </div>
            <AuditFilterSelect
              id="collab-audit-actor-type"
              label={t(($) => $.audit.filters.actorType)}
              value={filters.actorType || ALL}
              onChange={(value) => {
                const next = value === ALL ? "" : value;
                setFilters((current) => ({
                  ...current,
                  actorType: next,
                  actorId: next === current.actorType ? current.actorId : "",
                }));
              }}
              options={actorTypeOptions}
            />
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-audit-actor-id">{t(($) => $.audit.filters.actorId)}</Label>
              <EntityPicker
                id="collab-audit-actor-id"
                idPrefix="collab-audit-actor"
                kind="audit_actor"
                filters={filters.actorType ? { auditActorType: filters.actorType } : undefined}
                scope={pickerScope}
                workspaceId={workspaceId}
                value={filters.actorId ? { kind: "audit_actor", id: filters.actorId } : null}
                onChange={(next) => updateFilter("actorId", pickedId(next))}
                aria-label={t(($) => $.audit.filters.actorId)}
                placeholder={t(($) => $.audit.filters.actorIdPlaceholder)}
              />
            </div>
            <AuditFilterSelect
              id="collab-audit-result"
              label={t(($) => $.audit.filters.result)}
              value={filters.result || ALL}
              onChange={(value) => updateFilter("result", value === ALL ? "" : value)}
              options={resultOptions}
            />
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-audit-from">{t(($) => $.audit.filters.from)}</Label>
              <Input
                id="collab-audit-from"
                type="date"
                value={filters.from}
                onChange={(event) => updateFilter("from", event.target.value)}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-audit-to">{t(($) => $.audit.filters.to)}</Label>
              <Input
                id="collab-audit-to"
                type="date"
                value={filters.to}
                onChange={(event) => updateFilter("to", event.target.value)}
              />
            </div>
          </div>
        </section>

        {exportError ? (
          <Alert variant="destructive" role="alert">
            <AlertCircle />
            <AlertTitle>{t(($) => $.common.error)}</AlertTitle>
            <AlertDescription>
              <span>
                {exportDenied
                  ? t(($) => $.audit.exportDenied)
                  : t(($) => $.audit.exportFailed)}
              </span>
              {exportDetails?.traceId ? (
                <span className="ml-2 text-caption text-muted-foreground">
                  {t(($) => $.traceErrors.traceId)}: {exportDetails.traceId}
                </span>
              ) : null}
            </AlertDescription>
          </Alert>
        ) : null}

        {exportResult?.truncated ? (
          <Alert data-testid="collab-export-truncated">
            <TriangleAlert />
            <AlertTitle>{t(($) => $.audit.exportTruncatedTitle)}</AlertTitle>
            <AlertDescription>
              <span>{t(($) => $.audit.exportTruncated)}</span>
              {exportResult.traceId ? (
                <span className="ml-2 text-caption text-muted-foreground">
                  {t(($) => $.traceErrors.traceId)}: {exportResult.traceId}
                </span>
              ) : null}
            </AlertDescription>
          </Alert>
        ) : null}

        {query.isLoading ? (
          <CollabLoading label={t(($) => $.audit.loading)} />
        ) : initialError ? (
          <CollabErrorNotice
            error={initialError}
            onRetry={() => void query.refetch()}
            onReload={() => void query.refetch()}
          />
        ) : (
          <>
            <div className="text-caption text-muted-foreground" data-testid="collab-audit-count">
              {t(($) => $.audit.loadedCount, {
                shown: filteredRecords.length,
                total: loadedRecords.length,
              })}
            </div>

            {filteredRecords.length === 0 ? (
              <EmptyBlock
                title={
                  activeFilters
                    ? t(($) => $.audit.emptyFilteredTitle)
                    : t(($) => $.audit.emptyTitle)
                }
                description={
                  activeFilters
                    ? t(($) => $.audit.emptyFilteredDescription)
                    : t(($) => $.audit.emptyDescription)
                }
                action={
                  activeFilters ? (
                    <Button type="button" variant="outline" size="sm" onClick={clearFilters}>
                      <FilterX className="size-4" />
                      {t(($) => $.filters.clear)}
                    </Button>
                  ) : undefined
                }
              />
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t(($) => $.audit.table.time)}</TableHead>
                    <TableHead>{t(($) => $.audit.table.category)}</TableHead>
                    <TableHead>{t(($) => $.audit.table.action)}</TableHead>
                    <TableHead>{t(($) => $.audit.table.actor)}</TableHead>
                    <TableHead>{t(($) => $.audit.table.target)}</TableHead>
                    <TableHead>{t(($) => $.audit.table.result)}</TableHead>
                    <TableHead>{t(($) => $.audit.table.reason)}</TableHead>
                    <TableHead>{t(($) => $.audit.table.details)}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {filteredRecords.map((record, index) => {
                    const key = auditKey(record, index);
                    const expanded = selectedKey === key;
                    return (
                      <TableRow key={key} data-testid="collab-audit-row">
                        <TableCell className="whitespace-nowrap text-caption text-muted-foreground">
                          {formatTimestamp(record.occurred_at)}
                        </TableCell>
                        <TableCell>
                          <Badge
                            variant={record.category === "collab_security" ? "warning" : "neutral"}
                          >
                            {labels.auditCategory(record.category)}
                          </Badge>
                        </TableCell>
                        <TableCell className="font-medium">{record.action || "—"}</TableCell>
                        <TableCell className="text-caption">
                          <span className="flex flex-col gap-0.5">
                            <span>{labels.actorType(record.actor_type)}</span>
                            {record.actor_id ? <ShortId value={record.actor_id} /> : null}
                          </span>
                        </TableCell>
                        <TableCell className="text-caption">
                          <span className="flex flex-col gap-0.5">
                            <span>{record.target_type || "—"}</span>
                            {record.target_id ? <ShortId value={record.target_id} /> : null}
                          </span>
                        </TableCell>
                        <TableCell>
                          <Badge
                            variant={
                              record.result === "success"
                                ? "success"
                                : record.result === "denied" || record.result === "failed"
                                  ? "destructive"
                                  : "outline"
                            }
                          >
                            {labels.auditResult(record.result) || "—"}
                          </Badge>
                        </TableCell>
                        <TableCell className="font-mono text-caption">
                          {record.reason_code ?? "—"}
                        </TableCell>
                        <TableCell>
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            aria-expanded={expanded}
                            onClick={() => setSelectedKey(expanded ? null : key)}
                          >
                            {expanded
                              ? t(($) => $.audit.table.hide)
                              : t(($) => $.audit.table.view)}
                          </Button>
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
            )}

            {selectedRecord ? (
              <section
                className="flex flex-col gap-3 rounded-lg border bg-card p-4"
                data-testid="collab-audit-detail"
              >
                <h2 className="font-heading text-label font-medium">
                  {t(($) => $.audit.detailTitle)}
                </h2>
                <dl className="grid gap-2 sm:grid-cols-2">
                  <div>
                    <dt className="text-caption text-muted-foreground">
                      {t(($) => $.audit.table.record)}
                    </dt>
                    <dd className="font-mono text-caption break-all">{selectedRecord.id || "—"}</dd>
                  </div>
                  <div>
                    <dt className="text-caption text-muted-foreground">
                      {t(($) => $.audit.table.trace)}
                    </dt>
                    <dd className="font-mono text-caption break-all">
                      {selectedRecord.trace_id || selectedRecord.request_id || "—"}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-caption text-muted-foreground">
                      {t(($) => $.audit.table.request)}
                    </dt>
                    <dd className="font-mono text-caption break-all">
                      {selectedRecord.request_id || "—"}
                    </dd>
                  </div>
                </dl>
                <div>
                  <h3 className="mb-1 font-heading text-label font-medium">
                    {t(($) => $.audit.table.metadata)}
                  </h3>
                  <JsonBlock value={selectedRecord.metadata} />
                </div>
              </section>
            ) : filteredRecords.length > 0 ? (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.audit.selectPrompt)}
              </p>
            ) : null}

            {loadMoreError ? (
              <CollabErrorNotice
                error={loadMoreError}
                onRetry={() => void query.fetchNextPage()}
              />
            ) : null}

            {query.hasNextPage ? (
              <div className="flex justify-center">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => void query.fetchNextPage()}
                  disabled={query.isFetchingNextPage}
                >
                  {query.isFetchingNextPage
                    ? t(($) => $.audit.loadingMore)
                    : t(($) => $.audit.loadMore)}
                </Button>
              </div>
            ) : null}
          </>
        )}
      </div>
    </div>
  );
}
