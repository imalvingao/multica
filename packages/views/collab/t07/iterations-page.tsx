"use client";

import { useState } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { Button } from "@multica/ui/components/ui/button";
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
import { ITERATION_STATUSES, iterationListInfiniteOptions } from "@multica/core/collab/t07";
import { AppLink, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import type { CollabPaths } from "./paths";
import {
  readInitialScopeDraft,
  scopeDraftToScope,
  useCollabPageContext,
  withScopeQuery,
  type ScopeDraft,
} from "./context";
import {
  CollabPageShell,
  ErrorAlert,
  IterationStateBadge,
  LoadingRows,
  PermissionHint,
  formatDateTime,
} from "./components/common";
import { ScopeSelector } from "./components/scope-selector";

/**
 * Iteration list (REQ P2-IV-01). Scope is selected explicitly and drives the
 * deep-linkable list query; creation is only offered from this demand-side
 * surface.
 */
export function IterationsPage({
  paths: pathsProp,
  tenantId: tenantIdProp,
}: {
  paths?: CollabPaths;
  tenantId?: string;
} = {}) {
  const { t } = useT("collab_t07");
  const { push } = useNavigation();
  const ctx = useCollabPageContext(tenantIdProp, pathsProp);
  const [draft, setDraft] = useState<ScopeDraft | null>(null);
  const [state, setState] = useState("");

  const effectiveDraft = draft ?? readInitialScopeDraft(ctx);
  const scope = scopeDraftToScope(effectiveDraft);

  const query = useInfiniteQuery(
    iterationListInfiniteOptions(ctx.tenantId, scope, state || undefined),
  );
  const items = query.data?.pages.flatMap((page) => page.items) ?? [];

  const stateItems = [
    { value: "all", label: t(($) => $.common.all_states) },
    ...ITERATION_STATUSES.map((value) => ({
      value,
      label:
        value === "plan"
          ? t(($) => $.iterations.state.plan)
          : value === "in_progress"
            ? t(($) => $.iterations.state.in_progress)
            : value === "completed"
              ? t(($) => $.iterations.state.completed)
              : t(($) => $.iterations.state.cancelled),
    })),
  ];

  if (!ctx.paths) {
    return (
      <div className="mx-auto w-full max-w-6xl px-4 py-6">
        <p className="text-body text-muted-foreground">{t(($) => $.shell.workspace_only)}</p>
      </div>
    );
  }
  const paths = ctx.paths;

  return (
    <CollabPageShell
      title={t(($) => $.iterations.title)}
      subtitle={t(($) => $.iterations.subtitle)}
      paths={paths}
      active="iterations"
      actions={
        <Button
          disabled={!scope}
          data-testid="new-iteration-button"
          onClick={() => push(withScopeQuery(paths.iterationNew(), scope))}
        >
          {t(($) => $.iterations.new)}
        </Button>
      }
    >
      <ScopeSelector
        draft={effectiveDraft}
        onChange={setDraft}
        tenantId={ctx.tenantId}
        workspaces={ctx.workspaces}
      >
        <div className="flex flex-col gap-1">
          <span className="text-caption text-muted-foreground">{t(($) => $.iterations.fields.state)}</span>
          <Select
            items={stateItems}
            value={state || "all"}
            onValueChange={(value) => {
              const next = String(value ?? "all");
              setState(next === "all" ? "" : next);
            }}
          >
            <SelectTrigger className="w-44" aria-label={t(($) => $.iterations.fields.state)} data-testid="iteration-state-filter">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {stateItems.map((item) => (
                <SelectItem key={item.value} value={item.value}>
                  {item.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
      </ScopeSelector>

      <PermissionHint>{t(($) => $.permission.actions_hint)}</PermissionHint>

      {!ctx.hasTenant ? (
        <p className="text-body text-muted-foreground">{t(($) => $.shell.tenant_required)}</p>
      ) : !scope ? (
        <p className="text-body text-muted-foreground">{t(($) => $.scope.invalid)}</p>
      ) : query.isLoading ? (
        <LoadingRows />
      ) : query.error ? (
        <ErrorAlert error={query.error} onRetry={() => void query.refetch()} />
      ) : items.length === 0 ? (
        <div className="flex flex-col items-start gap-2 rounded-lg border border-dashed border-border p-6">
          <p className="text-body font-medium">{t(($) => $.iterations.empty)}</p>
          <p className="text-caption text-muted-foreground">{t(($) => $.iterations.empty_hint)}</p>
        </div>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t(($) => $.iterations.fields.name)}</TableHead>
              <TableHead>{t(($) => $.iterations.fields.goal)}</TableHead>
              <TableHead>{t(($) => $.iterations.fields.requirement_ids)}</TableHead>
              <TableHead>{t(($) => $.iterations.fields.state)}</TableHead>
              <TableHead>{t(($) => $.iterations.fields.start_at)}</TableHead>
              <TableHead>{t(($) => $.iterations.fields.end_at)}</TableHead>
              <TableHead>{t(($) => $.iterations.fields.rev)}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((item) => (
              <TableRow key={item.id} data-testid={`iteration-row-${item.id}`}>
                <TableCell>
                  <AppLink href={paths.iterationDetail(item.id)} className="font-medium hover:underline">
                    {item.name}
                  </AppLink>
                </TableCell>
                <TableCell className="max-w-64 truncate" title={item.goal}>
                  {item.goal || (
                    <span className="text-muted-foreground">{t(($) => $.common.not_set)}</span>
                  )}
                </TableCell>
                <TableCell data-testid={`iteration-requirement-count-${item.id}`}>
                  {item.requirement_ids.length}
                </TableCell>
                <TableCell>
                  <IterationStateBadge state={item.state} />
                </TableCell>
                <TableCell>{formatDateTime(item.start_at)}</TableCell>
                <TableCell>{formatDateTime(item.end_at)}</TableCell>
                <TableCell>{item.rev}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}

      {query.hasNextPage ? (
        <div>
          <Button
            variant="outline"
            onClick={() => void query.fetchNextPage()}
            disabled={query.isFetchingNextPage}
            data-testid="load-more-iterations"
          >
            {t(($) => $.common.load_more)}
          </Button>
        </div>
      ) : null}
    </CollabPageShell>
  );
}
