"use client";

import { useState } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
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
import {
  RELEASE_STATUSES,
  releaseListInfiniteOptions,
  releaseParentOptionsOptions,
  type ReleaseStatus,
} from "@multica/core/collab/t07";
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
  LoadingRows,
  PermissionHint,
  ReleaseKindBadge,
  ReleaseStateBadge,
  formatDateTime,
} from "./components/common";
import {
  releaseParentText,
  resolveReleaseParent,
} from "./components/release-parent";
import { ScopeSelector } from "./components/scope-selector";

export function releaseStateLabel(t: ReturnType<typeof useT<"collab_t07">>["t"], state: ReleaseStatus): string {
  switch (state) {
    case "plan":
      return t(($) => $.releases.state.plan);
    case "in_development":
      return t(($) => $.releases.state.in_development);
    case "pending_publish":
      return t(($) => $.releases.state.pending_publish);
    case "published":
      return t(($) => $.releases.state.published);
    case "closed":
      return t(($) => $.releases.state.closed);
    case "cancelled":
      return t(($) => $.releases.state.cancelled);
  }
}

/**
 * Release list (REQ P2-IV-02). Scoped, state-filterable, and read-only on the
 * execution side; create entry lives only on this demand-side surface.
 */
export function ReleasesPage({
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
  const query = useInfiniteQuery(releaseListInfiniteOptions(ctx.tenantId, scope, state || undefined));
  const items = query.data?.pages.flatMap((page) => page.items) ?? [];
  const parents = useQuery(releaseParentOptionsOptions(ctx.tenantId, scope));
  const parentOptions = parents.data?.items ?? [];

  const stateItems = [
    { value: "all", label: t(($) => $.common.all_states) },
    ...RELEASE_STATUSES.map((value) => ({ value, label: releaseStateLabel(t, value) })),
  ];

  const paths = ctx.paths;
  if (!paths) {
    return (
      <div className="mx-auto w-full max-w-6xl px-4 py-6">
        <p className="text-body text-muted-foreground">{t(($) => $.shell.workspace_only)}</p>
      </div>
    );
  }

  return (
    <CollabPageShell
      title={t(($) => $.releases.title)}
      subtitle={t(($) => $.releases.subtitle)}
      paths={paths}
      active="releases"
      actions={
        <Button
          disabled={!scope}
          data-testid="new-release-button"
          onClick={() => push(withScopeQuery(paths.releaseNew(), scope))}
        >
          {t(($) => $.releases.new)}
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
          <span className="text-caption text-muted-foreground">{t(($) => $.releases.fields.state)}</span>
          <Select
            items={stateItems}
            value={state || "all"}
            onValueChange={(value) => {
              const next = String(value ?? "all");
              setState(next === "all" ? "" : next);
            }}
          >
            <SelectTrigger className="w-48" aria-label={t(($) => $.releases.fields.state)} data-testid="release-state-filter">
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
          <p className="text-body font-medium">{t(($) => $.releases.empty)}</p>
          <p className="text-caption text-muted-foreground">{t(($) => $.releases.empty_hint)}</p>
        </div>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t(($) => $.releases.fields.number)}</TableHead>
              <TableHead>{t(($) => $.releases.fields.name)}</TableHead>
              <TableHead>{t(($) => $.releases.fields.kind)}</TableHead>
              <TableHead>{t(($) => $.releases.fields.state)}</TableHead>
              <TableHead>{t(($) => $.releases.fields.parent)}</TableHead>
              <TableHead>{t(($) => $.releases.fields.target)}</TableHead>
              <TableHead>{t(($) => $.releases.fields.updated_at)}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((item) => (
              <TableRow key={item.id} data-testid={`release-row-${item.id}`}>
                <TableCell>
                  <AppLink href={paths.releaseDetail(item.id)} className="font-medium hover:underline">
                    {item.number}
                  </AppLink>
                </TableCell>
                <TableCell>
                  {item.name || (
                    <span className="text-muted-foreground">{t(($) => $.common.not_set)}</span>
                  )}
                </TableCell>
                <TableCell>
                  <ReleaseKindBadge kind={item.kind} />
                </TableCell>
                <TableCell>
                  <ReleaseStateBadge state={item.state} />
                </TableCell>
                <TableCell className="text-caption" data-testid={`release-parent-${item.id}`}>
                  {releaseParentText(
                    t,
                    resolveReleaseParent({
                      parent: item.parent,
                      releaseKind: item.kind,
                      options: parentOptions,
                      loading: parents.isLoading,
                      loaded: parents.isSuccess,
                      selfId: item.id,
                    }),
                  )}
                </TableCell>
                <TableCell>{item.target}</TableCell>
                <TableCell>{formatDateTime(item.updated_at)}</TableCell>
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
            data-testid="load-more-releases"
          >
            {t(($) => $.common.load_more)}
          </Button>
        </div>
      ) : null}
    </CollabPageShell>
  );
}
