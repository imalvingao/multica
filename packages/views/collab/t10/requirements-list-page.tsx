"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { Plus } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
} from "@multica/ui/components/ui/card";
import { Label } from "@multica/ui/components/ui/label";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import { collabApi } from "@multica/core/collab/t10/api";
import {
  collabRequirementListOptions,
  collabTemplateOptions,
  collabTemplatesOptions,
} from "@multica/core/collab/t10/queries";
import type {
  CollabRequirement,
  RequirementEnvelope,
} from "@multica/core/collab/t10/schema";
import {
  DEFAULT_REQUIREMENT_STATES,
  type CollabScope,
  type CollabView,
} from "@multica/core/collab/t10/types";
import {
  hasAction,
  isScopeValid,
} from "@multica/core/collab/t10/validation";
import { useT } from "../../i18n";
import {
  CollabEmpty,
  CollabErrorNotice,
  CollabLink,
  CollabLoadingBlock,
  CollabPageHeader,
  CollabShell,
  InlineSpinner,
  RequirementStateBadge,
  ScopeFields,
  formatDateTime,
  useCollabLabel,
  useCollabLinks,
  useCollabScopeContext,
  useDefaultCollabScope,
} from "./shared";
import { CollabTransitionDialog } from "./transition-dialog";
import { OpenCombobox } from "../pickers";

const LIST_TABS = ["all", "participating", "created", "pending", "stale", "handover"] as const;
type ListTab = (typeof LIST_TABS)[number];

export interface CollabRequirementsPageProps {
  initialScope?: CollabScope;
  initialView?: CollabView;
}

export function CollabRequirementsPage(props: CollabRequirementsPageProps) {
  if (props.initialScope) {
    return (
      <CollabRequirementsListBody
        initialScope={props.initialScope}
        initialView={props.initialView}
      />
    );
  }
  return <AutoScopedRequirementsPage initialView={props.initialView} />;
}

function AutoScopedRequirementsPage({ initialView }: { initialView?: CollabView }) {
  const scope = useDefaultCollabScope();
  if (!scope) {
    return <ScopeMissingPage />;
  }
  return (
    <CollabRequirementsListBody initialScope={scope} initialView={initialView} />
  );
}

function ScopeMissingPage() {
  const { t } = useT("collab_t10");
  return (
    <CollabShell>
      <CollabPageHeader title={t(($) => $.list.title)} />
      <CollabEmpty
        title={t(($) => $.list.scopeMissingTitle)}
        description={t(($) => $.list.scopeMissingDesc)}
      />
    </CollabShell>
  );
}

function CollabRequirementsListBody({
  initialScope,
  initialView,
}: {
  initialScope: CollabScope;
  initialView?: CollabView;
}) {
  const { t } = useT("collab_t10");
  const label = useCollabLabel();
  const links = useCollabLinks();
  const [scope, setScope] = React.useState<CollabScope>(initialScope);
  const [view, setView] = React.useState<CollabView>(initialView ?? "all");
  const [handoverPending, setHandoverPending] = React.useState(false);
  const [stateFilter, setStateFilter] = React.useState("");
  const [typeFilter, setTypeFilter] = React.useState("");
  const [cursorStack, setCursorStack] = React.useState<Array<string | null>>([null]);
  const [transitionTarget, setTransitionTarget] =
    React.useState<CollabRequirement | null>(null);
  const [rowDetails, setRowDetails] = React.useState<Record<string, CollabRequirement>>({});
  const [rowLoadingId, setRowLoadingId] = React.useState<string | null>(null);
  const [rowError, setRowError] = React.useState<unknown>(null);

  const ctx = useCollabScopeContext(scope);
  const scopeValid = isScopeValid(scope);
  const cursor = cursorStack[cursorStack.length - 1] ?? null;

  const query = useQuery({
    ...collabRequirementListOptions({
      scope,
      ctx,
      view,
      state: stateFilter || undefined,
      type: typeFilter || undefined,
      handoverPending,
      cursor,
      limit: 50,
    }),
    enabled: scopeValid,
  });

  const items = query.data?.items ?? [];
  const selectedItem = transitionTarget;
  const activeTab: ListTab = handoverPending ? "handover" : view;

  const templateQuery = useQuery({
    ...collabTemplateOptions(
      transitionTarget?.template_id ?? "",
      ctx,
    ),
    enabled: !!transitionTarget?.template_id,
  });

  const templatesQuery = useQuery({
    ...collabTemplatesOptions({ scope, ctx }),
    enabled: scopeValid,
    retry: false,
  });

  const typeSuggestions = React.useMemo(() => {
    const values = new Set<string>();
    for (const template of templatesQuery.data?.items ?? []) {
      if (template.type) values.add(template.type);
    }
    return [...values].map((value) => ({ value, label: value }));
  }, [templatesQuery.data]);

  const stateSuggestions = React.useMemo(() => {
    const values = new Set<string>(DEFAULT_REQUIREMENT_STATES);
    for (const template of templatesQuery.data?.items ?? []) {
      for (const state of template.states ?? []) {
        if (state.code) values.add(state.code);
      }
    }
    return [...values].map((value) => ({ value, label: label(`state.${value}`) }));
  }, [label, templatesQuery.data]);

  function resetPaging() {
    setCursorStack([null]);
  }

  function updateScope(next: CollabScope) {
    setScope(next);
    resetPaging();
  }

  function clearFilters() {
    setStateFilter("");
    setTypeFilter("");
    resetPaging();
  }

  function selectTab(next: ListTab) {
    if (next === "handover") {
      setHandoverPending(true);
      setView("all");
    } else {
      setHandoverPending(false);
      setView(next);
    }
    resetPaging();
  }

  async function openRowTransition(item: CollabRequirement) {
    if (rowLoadingId) return;
    setRowError(null);
    if (item.allowed_actions_known) {
      if (
        hasAction(item, "transition") &&
        !item.archived &&
        !item.handover_locked
      ) {
        setTransitionTarget(item);
      }
      return;
    }
    setRowLoadingId(item.id);
    try {
      const envelope = await collabApi.getRequirement(item.id, {
        tenantId: scope.tenant_id || null,
      });
      const detail = envelope.data;
      setRowDetails((current) => ({ ...current, [item.id]: detail }));
      // The list response cannot tell permissions; only present the transition
      // dialog after detail actions confirm the row is operable.
      if (
        hasAction(detail, "transition") &&
        !detail.archived &&
        !detail.handover_locked
      ) {
        setTransitionTarget(detail);
      }
    } catch (err) {
      setRowError(err);
    } finally {
      setRowLoadingId(null);
    }
  }

  async function reloadTransitionRequirement() {
    const current = transitionTarget;
    if (!current) return;
    const envelope = await collabApi.getRequirement(current.id, {
      tenantId: scope.tenant_id || null,
    });
    setRowDetails((details) => ({ ...details, [current.id]: envelope.data }));
    setTransitionTarget(envelope.data);
  }

  function handleTransitioned(envelope: RequirementEnvelope) {
    const detail = envelope.data;
    if (detail.id) {
      setRowDetails((current) => ({ ...current, [detail.id]: detail }));
    }
    setTransitionTarget(null);
    void query.refetch();
  }

  const filtersActive = stateFilter !== "" || typeFilter !== "";
  const isAllView = activeTab === "all";
  const nextCursor = query.data?.next_cursor ?? null;

  return (
    <CollabShell>
      <CollabPageHeader
        title={t(($) => $.list.title)}
        subtitle={t(($) => $.list.subtitle)}
        actions={
          <Button
            render={<CollabLink href={links.create} />}
            nativeButton={false}
          >
            <Plus />
            {t(($) => $.list.create)}
          </Button>
        }
      />

      <Card>
        <CardContent className="flex flex-col gap-4 pt-4">
          <div className="flex flex-wrap items-center gap-2" role="tablist" aria-label={t(($) => $.list.viewsLabel)}>
            {LIST_TABS.map((candidate) => (
              <Button
                key={candidate}
                type="button"
                role="tab"
                size="sm"
                variant={activeTab === candidate ? "brand" : "ghost"}
                aria-selected={activeTab === candidate}
                onClick={() => selectTab(candidate)}
              >
                {label(`views.${candidate}`)}
              </Button>
            ))}
          </div>

          <div className="grid gap-3 md:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-list-state">{t(($) => $.list.stateFilter)}</Label>
              <OpenCombobox
                id="collab-list-state"
                idPrefix="collab-list-state-picker"
                value={stateFilter}
                options={stateSuggestions}
                aria-label={t(($) => $.list.stateFilter)}
                placeholder={t(($) => $.list.allStates)}
                onChange={(next) => {
                  setStateFilter(typeof next === "string" ? next : next[0] ?? "");
                  resetPaging();
                }}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-list-type">{t(($) => $.list.typeFilter)}</Label>
              <OpenCombobox
                id="collab-list-type"
                idPrefix="collab-list-type-picker"
                value={typeFilter}
                options={typeSuggestions}
                aria-label={t(($) => $.list.typeFilter)}
                placeholder={t(($) => $.list.typePlaceholder)}
                onChange={(next) => {
                  setTypeFilter(typeof next === "string" ? next : next[0] ?? "");
                  resetPaging();
                }}
              />
            </div>
          </div>

          <ScopeFields value={scope} onChange={updateScope} idPrefix="collab-list-scope" />

          {filtersActive ? (
            <div>
              <Button type="button" variant="ghost" size="xs" onClick={clearFilters}>
                {t(($) => $.list.clearFilters)}
              </Button>
            </div>
          ) : null}
        </CardContent>
      </Card>

      {!scopeValid ? (
        <CollabEmpty
          title={t(($) => $.list.scopeInvalidTitle)}
          description={t(($) => $.list.scopeInvalidDesc)}
        />
      ) : query.isLoading ? (
        <CollabLoadingBlock />
      ) : query.isError ? (
        <CollabErrorNotice error={query.error} onRetry={() => void query.refetch()} />
      ) : items.length === 0 ? (
        filtersActive ? (
          <CollabEmpty
            title={t(($) => $.list.emptyFilterTitle)}
            description={t(($) => $.list.emptyFilterDesc)}
            action={
              <Button type="button" variant="outline" size="sm" onClick={clearFilters}>
                {t(($) => $.list.clearFilters)}
              </Button>
            }
          />
        ) : !isAllView ? (
          <CollabEmpty
            title={t(($) => $.list.emptyViewTitle)}
            description={t(($) => $.list.emptyViewDesc)}
          />
        ) : (
          <CollabEmpty
            title={t(($) => $.list.emptyAllTitle)}
            description={t(($) => $.list.emptyAllDesc)}
            action={
              <Button
                render={<CollabLink href={links.create} />}
                nativeButton={false}
                size="sm"
              >
                <Plus />
                {t(($) => $.list.create)}
              </Button>
            }
          />
        )
      ) : (
        <Card>
          <CardContent className="flex flex-col gap-3 pt-4">
            {rowError ? <CollabErrorNotice error={rowError} /> : null}
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t(($) => $.list.colTitle)}</TableHead>
                  <TableHead>{t(($) => $.list.colState)}</TableHead>
                  <TableHead>{t(($) => $.list.colType)}</TableHead>
                  <TableHead>{t(($) => $.list.colPriority)}</TableHead>
                  <TableHead>{t(($) => $.list.colOwner)}</TableHead>
                  <TableHead>{t(($) => $.list.colUpdated)}</TableHead>
                  <TableHead>{t(($) => $.list.colActions)}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {items.map((item) => {
                  const knownDetail = rowDetails[item.id];
                  const resolved =
                    !item.allowed_actions_known && knownDetail
                      ? knownDetail
                      : item;
                  const actionsKnown = resolved.allowed_actions_known;
                  const canTransition =
                    hasAction(resolved, "transition") &&
                    !resolved.archived &&
                    !resolved.handover_locked;
                  const readOnly = actionsKnown
                    ? !canTransition
                    : resolved.archived || resolved.handover_locked;
                  return (
                    <TableRow key={item.id}>
                      <TableCell className="max-w-xs">
                        <CollabLink
                          href={links.detail(item.id)}
                          className="font-medium hover:underline"
                        >
                          {item.title || item.id}
                        </CollabLink>
                      </TableCell>
                      <TableCell>
                        <RequirementStateBadge state={item.state} />
                      </TableCell>
                      <TableCell>{item.type || "—"}</TableCell>
                      <TableCell>{item.priority || "—"}</TableCell>
                      <TableCell className="max-w-[10rem] truncate">
                        {item.owner || "—"}
                      </TableCell>
                      <TableCell>{formatDateTime(item.updated_at)}</TableCell>
                      <TableCell>
                        {!readOnly ? (
                          <Button
                            type="button"
                            variant="outline"
                            size="xs"
                            disabled={rowLoadingId === item.id}
                            onClick={() => void openRowTransition(item)}
                          >
                            {rowLoadingId === item.id ? (
                              <InlineSpinner />
                            ) : null}
                            {t(($) => $.list.transitionAction)}
                          </Button>
                        ) : (
                          <Badge variant="neutral">
                            {t(($) => $.list.readOnly)}
                          </Badge>
                        )}
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>

            {cursorStack.length > 1 || nextCursor ? (
              <div className="mt-4 flex items-center justify-between gap-2">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={cursorStack.length <= 1}
                  onClick={() =>
                    setCursorStack((current) =>
                      current.length > 1 ? current.slice(0, -1) : current,
                    )
                  }
                >
                  {t(($) => $.list.previous)}
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={!nextCursor}
                  onClick={() => {
                    if (nextCursor) setCursorStack((current) => [...current, nextCursor]);
                  }}
                >
                  {t(($) => $.list.next)}
                </Button>
              </div>
            ) : null}
          </CardContent>
        </Card>
      )}

      {selectedItem ? (
        <CollabTransitionDialog
          open={!!transitionTarget}
          onOpenChange={(open) => {
            if (!open) setTransitionTarget(null);
          }}
          requirement={selectedItem}
          template={templateQuery.data?.data}
          templateLoading={templateQuery.isLoading}
          onTransitioned={handleTransitioned}
          onReload={reloadTransitionRequirement}
        />
      ) : null}
    </CollabShell>
  );
}
