"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { RefreshCw, ShieldCheck } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import {
  CONTEXT_REF_SECTIONS,
  asOfIso,
  contextPrincipalFields,
  formatTimestamp,
  normalizeContextRefs,
  normalizeContextRelations,
  type CollabContextPack,
} from "@multica/core/collab/t06";
import {
  collabContextOptions,
  type CollabContextInput,
  type CollabScope,
} from "@multica/core/collab/t06/queries";
import { useCurrentTenantId } from "@multica/core/tenant/store";
import { useT } from "../../i18n";
import { useOptionalNavigation } from "../../navigation";
import { EmptyBlock, PageHeader } from "../../tenant/shared";
import { EntityPicker, pickedId, pickerScopeFromIds } from "../pickers";
import {
  CollabErrorNotice,
  CollabLoading,
  JsonBlock,
  useCollabLabels,
} from "./shared";

function resolveInitialContext(
  searchParams: URLSearchParams | null,
  initialTaskId?: string,
  initialAsOf?: string,
): { taskId: string; asOf: string } {
  const taskId = (initialTaskId ?? searchParams?.get("task_id") ?? "").trim();
  const rawAsOf = (initialAsOf ?? searchParams?.get("as_of") ?? "").trim();
  // Keep the full RFC3339 instant from the URL or props. Only pure dates are
  // expanded to end-of-day by `asOfIso` when the request is built.
  const asOf = /^\d{4}-\d{2}-\d{2}/.test(rawAsOf) ? rawAsOf : "";
  return { taskId, asOf };
}

function relationEndpoint(kind: string, id: string): string {
  if (!kind && !id) return "—";
  if (!kind) return id;
  if (!id) return kind;
  return `${kind}:${id}`;
}

export interface CollabContextViewProps {
  workspaceId: string;
  projectId?: string;
  initialTaskId?: string;
  initialAsOf?: string;
}

export function CollabContextView({
  workspaceId,
  projectId,
  initialTaskId,
  initialAsOf,
}: CollabContextViewProps) {
  const { t } = useT("collab_t06");
  const labels = useCollabLabels();
  const navigation = useOptionalNavigation();
  const tenantId = useCurrentTenantId();
  const [initial] = React.useState(() =>
    resolveInitialContext(navigation?.searchParams ?? null, initialTaskId, initialAsOf),
  );
  const [taskIdInput, setTaskIdInput] = React.useState(initial.taskId);
  const [asOfInput, setAsOfInput] = React.useState(initial.asOf);
  const [applied, setApplied] = React.useState<CollabContextInput>({
    taskId: initial.taskId || undefined,
    asOf: asOfIso(initial.asOf),
  });

  const scope = React.useMemo<CollabScope>(
    () => ({ wsId: workspaceId, tenantId, projectId }),
    [workspaceId, tenantId, projectId],
  );
  const pickerScope = React.useMemo(
    () => pickerScopeFromIds(tenantId, workspaceId, projectId),
    [tenantId, workspaceId, projectId],
  );
  const pickerAsOf = React.useMemo(() => asOfIso(asOfInput), [asOfInput]);

  const query = useQuery({
    ...collabContextOptions(scope, applied),
    enabled: Boolean(applied.taskId),
  });

  function handleSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next: CollabContextInput = {
      taskId: taskIdInput.trim() || undefined,
      asOf: asOfIso(asOfInput),
    };
    const unchanged =
      (next.taskId ?? "") === (applied.taskId ?? "") && (next.asOf ?? "") === (applied.asOf ?? "");
    setApplied(next);
    if (unchanged) void query.refetch();
  }

  const pack: CollabContextPack | undefined = query.data;
  const principalFields = pack ? contextPrincipalFields(pack.principal) : [];
  const refRows = pack ? normalizeContextRefs(pack.refs) : [];
  const relationRows = pack ? normalizeContextRelations(pack.relations) : [];
  const hasData =
    !!pack &&
    (principalFields.length > 0 ||
      refRows.length > 0 ||
      relationRows.length > 0 ||
      !!pack.valid_at);
  const effectiveValidAt = pack?.valid_at ?? applied.asOf ?? "";

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
      <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-8">
        <PageHeader
          title={t(($) => $.title.context)}
          subtitle={t(($) => $.subtitle.context)}
          actions={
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
          }
        />

        <Alert>
          <ShieldCheck />
          <AlertDescription>
            <span>{t(($) => $.context.preFilterNotice)}</span>{" "}
            <span className="text-muted-foreground">{t(($) => $.context.asOfHint)}</span>
          </AlertDescription>
        </Alert>

        <form
          className="flex flex-col gap-3 rounded-lg border p-4"
          onSubmit={handleSubmit}
          aria-label={t(($) => $.title.context)}
        >
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)_auto] lg:items-end">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-context-task-id">{t(($) => $.filters.taskId)}</Label>
              <EntityPicker
                id="collab-context-task-id"
                idPrefix="collab-context-task"
                kind="context_task"
                filters={pickerAsOf ? { asOf: pickerAsOf } : undefined}
                scope={pickerScope}
                workspaceId={workspaceId}
                value={taskIdInput ? { kind: "context_task", id: taskIdInput } : null}
                onChange={(next) => setTaskIdInput(pickedId(next))}
                aria-label={t(($) => $.filters.taskId)}
                placeholder={t(($) => $.filters.taskIdPlaceholder)}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-context-as-of">{t(($) => $.filters.asOf)}</Label>
              <Input
                id="collab-context-as-of"
                type="text"
                value={asOfInput}
                onChange={(event) => setAsOfInput(event.target.value)}
                placeholder={t(($) => $.filters.asOfPlaceholder)}
                autoComplete="off"
              />
            </div>
            <Button type="submit" size="sm">
              {t(($) => $.filters.load)}
            </Button>
          </div>
        </form>

        {!applied.taskId ? (
          <EmptyBlock
            title={t(($) => $.context.promptTitle)}
            description={t(($) => $.context.promptDescription)}
          />
        ) : query.isLoading ? (
          <CollabLoading label={t(($) => $.context.loading)} />
        ) : query.error ? (
          <CollabErrorNotice
            error={query.error}
            onRetry={() => void query.refetch()}
            onReload={() => void query.refetch()}
          />
        ) : !hasData ? (
          <EmptyBlock
            title={t(($) => $.context.emptyTitle)}
            description={t(($) => $.context.emptyDescription)}
          />
        ) : pack ? (
          <>
            <section className="grid gap-4 lg:grid-cols-2">
              <div className="flex flex-col gap-3 rounded-lg border bg-card p-4">
                <h2 className="font-heading text-label font-medium">
                  {t(($) => $.context.principal)}
                </h2>
                {principalFields.length === 0 ? (
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.context.principalEmpty)}
                  </p>
                ) : (
                  <dl className="grid gap-2 sm:grid-cols-2">
                    {principalFields.map((field) => (
                      <div key={field.key} className="min-w-0">
                        <dt className="text-caption text-muted-foreground">{field.key}</dt>
                        <dd className="font-mono text-caption break-all">{field.value}</dd>
                      </div>
                    ))}
                  </dl>
                )}
              </div>
              <div className="flex flex-col gap-3 rounded-lg border bg-card p-4">
                <h2 className="font-heading text-label font-medium">
                  {t(($) => $.context.summaryTitle)}
                </h2>
                <dl className="grid gap-2">
                  <div>
                    <dt className="text-caption text-muted-foreground">
                      {t(($) => $.context.validAt)}
                    </dt>
                    <dd className="flex flex-wrap items-center gap-2 text-body">
                      <time dateTime={effectiveValidAt || undefined}>
                        {effectiveValidAt ? formatTimestamp(effectiveValidAt) : "—"}
                      </time>
                      {effectiveValidAt ? (
                        <span className="font-mono text-caption text-muted-foreground">
                          {effectiveValidAt}
                        </span>
                      ) : null}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-caption text-muted-foreground">
                      {t(($) => $.filters.taskId)}
                    </dt>
                    <dd className="font-mono text-caption break-all">
                      {pack.task_id ?? applied.taskId ?? "—"}
                    </dd>
                  </div>
                  <div className="flex flex-wrap gap-2 text-caption text-muted-foreground">
                    <Badge variant="outline">
                      {t(($) => $.context.refCount, { count: refRows.length })}
                    </Badge>
                    <Badge variant="outline">
                      {t(($) => $.context.relationCount, { count: relationRows.length })}
                    </Badge>
                  </div>
                </dl>
              </div>
            </section>

            <section className="flex flex-col gap-3">
              <h2 className="font-heading text-heading font-semibold">
                {t(($) => $.context.refs)}
              </h2>
              {refRows.length === 0 ? (
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.context.emptyDescription)}
                </p>
              ) : (
                CONTEXT_REF_SECTIONS.map((section) => {
                  const rows = refRows.filter((row) => row.section === section);
                  if (rows.length === 0) return null;
                  return (
                    <div key={section} className="flex flex-col gap-2" data-testid={`collab-context-section-${section}`}>
                      <h3 className="flex items-center gap-2 font-heading text-label font-medium">
                        {labels.contextSection(section)}
                        <Badge variant="neutral" count={rows.length} />
                      </h3>
                      <div className="grid gap-2 sm:grid-cols-2">
                        {rows.map((row, index) => (
                          <div
                            key={`${section}-${row.kind}-${row.id}-${index}`}
                            className="flex flex-col gap-1.5 rounded-lg border bg-card p-3"
                          >
                            <div className="flex flex-wrap items-center gap-2">
                              <Badge variant="outline">{row.kind}</Badge>
                              <span className="font-medium">{row.label}</span>
                            </div>
                            {row.id ? (
                              <p className="font-mono text-caption break-all text-muted-foreground">
                                {row.id}
                              </p>
                            ) : null}
                            {row.fields.length > 0 ? (
                              <dl className="mt-1 grid gap-1 sm:grid-cols-2">
                                {row.fields.map((field) => (
                                  <div key={field.key} className="min-w-0">
                                    <dt className="text-caption text-muted-foreground">{field.key}</dt>
                                    <dd className="text-caption break-all">{field.value}</dd>
                                  </div>
                                ))}
                              </dl>
                            ) : null}
                          </div>
                        ))}
                      </div>
                    </div>
                  );
                })
              )}
            </section>

            <section className="flex flex-col gap-2">
              <h2 className="font-heading text-heading font-semibold">
                {t(($) => $.context.relations)}
              </h2>
              {relationRows.length === 0 ? (
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.context.relationsEmpty)}
                </p>
              ) : (
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t(($) => $.context.relationsTable.type)}</TableHead>
                      <TableHead>{t(($) => $.context.relationsTable.source)}</TableHead>
                      <TableHead>{t(($) => $.context.relationsTable.target)}</TableHead>
                      <TableHead>{t(($) => $.context.relationsTable.validFrom)}</TableHead>
                      <TableHead>{t(($) => $.context.relationsTable.validTo)}</TableHead>
                      <TableHead>{t(($) => $.context.relationsTable.fields)}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {relationRows.map((row, index) => (
                      <TableRow key={`${row.type}-${row.source}-${row.target}-${index}`}>
                        <TableCell className="font-medium">{row.type}</TableCell>
                        <TableCell className="font-mono text-caption break-all">
                          {relationEndpoint(row.sourceKind, row.source)}
                        </TableCell>
                        <TableCell className="font-mono text-caption break-all">
                          {relationEndpoint(row.targetKind, row.target)}
                        </TableCell>
                        <TableCell className="text-caption">
                          {row.validFrom ? formatTimestamp(row.validFrom) : "—"}
                        </TableCell>
                        <TableCell className="text-caption">
                          {row.validTo ? formatTimestamp(row.validTo) : "—"}
                        </TableCell>
                        <TableCell className="text-caption">
                          {row.fields.length > 0
                            ? row.fields.map((field) => `${field.key}: ${field.value}`).join("; ")
                            : "—"}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              )}
            </section>

            <details className="rounded-md border px-3 py-2">
              <summary className="cursor-pointer text-caption font-medium">
                {t(($) => $.context.raw)}
              </summary>
              <div className="mt-2">
                <JsonBlock value={pack} />
              </div>
            </details>
          </>
        ) : null}
      </div>
    </div>
  );
}
