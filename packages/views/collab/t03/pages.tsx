"use client";

import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, ArrowLeftRight } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  applyDeltaToSnapshot,
  canAct,
  collabBaselineOptions,
  collabBaselinesOptions,
  collabChangeOptions,
  collabEventsOptions,
  collabRequirementOptions,
  compareBaselines,
  type Baseline,
  type BaselineSnapshot,
  type CollabEvent,
} from "@multica/core/collab/t03";
import { AppLink, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { EntityPicker, pickedId, pickerScopeFromIds } from "../pickers";
import {
  useCollabClient,
  useCollabPaths,
  useCollabQueryContext,
} from "./context";
import {
  BaselinesPanel,
  BaselineDetailView,
  BaselineVersionList,
  ConfirmBaselineDialog,
} from "./baseline-section";
import {
  AdvanceChangeDialog,
  ArchiveChangeDialog,
  ChangesPanel,
  DecideChangeDialog,
  EditChangeDialog,
  baselineNoLabel,
} from "./change-section";
import { HistoryEventList, HistoryPanel } from "./history-section";
import { ReviewsPanel } from "./reviews-section";
import { CollabGateDetailDialog } from "../checks-page";
import { RequirementWorkbench } from "./requirement-workbench";
import {
  ChangeStatusBadge,
  CollabErrorAlert,
  DeltaView,
  EmptyBlock,
  ErrorBlock,
  ImpactView,
  LoadingBlock,
  RequirementLookup,
  RequirementStateBadge,
  SnapshotView,
  actorName,
  formatDateTime,
  useCollabLabel,
} from "./shared";

function BackToCollab() {
  const { t } = useT("collab_t03");
  const wsPaths = useCollabPaths();
  if (!wsPaths) return null;
  return (
    <AppLink
      href={wsPaths.collabOverview()}
      className="inline-flex items-center gap-1 text-caption text-muted-foreground underline underline-offset-4"
    >
      <ArrowLeft className="size-3" />
      {t(($) => $.title)}
    </AppLink>
  );
}

export function CollabHomePage() {
  const { t } = useT("collab_t03");
  const wsPaths = useCollabPaths();
  const { push } = useNavigation();

  const cards = wsPaths
    ? [
        {
          key: "reviews",
          href: wsPaths.collabReviews(),
          title: t(($) => $.nav.reviews),
          desc: t(($) => $.home.reviews_desc),
        },
        {
          key: "baselines",
          href: wsPaths.collabBaselines(),
          title: t(($) => $.nav.baselines),
          desc: t(($) => $.home.baselines_desc),
        },
        {
          key: "changes",
          href: wsPaths.collabChanges(),
          title: t(($) => $.nav.changes),
          desc: t(($) => $.home.changes_desc),
        },
        {
          key: "history",
          href: wsPaths.collabRequirementHistory(),
          title: t(($) => $.nav.history),
          desc: t(($) => $.home.history_desc),
        },
      ]
    : [];

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-col gap-1">
        <h1 className="text-title-lg font-medium">{t(($) => $.title)}</h1>
        <p className="text-body text-muted-foreground">{t(($) => $.subtitle)}</p>
      </header>
      <section className="rounded-lg border p-4">
        <h2 className="text-title-sm font-medium">{t(($) => $.home.lookup_title)}</h2>
        <p className="mt-1 text-caption text-muted-foreground">{t(($) => $.home.lookup_description)}</p>
        <div className="mt-3">
          <RequirementLookup
            onSubmit={(id) => {
              if (wsPaths) push(wsPaths.collabRequirement(id));
            }}
          />
        </div>
      </section>
      {cards.length > 0 ? (
        <section className="flex flex-col gap-3">
          <h2 className="text-title-sm font-medium">{t(($) => $.home.sections_title)}</h2>
          <div className="grid gap-3 sm:grid-cols-2">
            {cards.map((card) => (
              <AppLink
                key={card.key}
                href={card.href}
                className="rounded-lg border p-4 transition-colors hover:bg-muted/40"
              >
                <div className="text-title-sm font-medium">{card.title}</div>
                <p className="mt-1 text-caption text-muted-foreground">{card.desc}</p>
              </AppLink>
            ))}
          </div>
        </section>
      ) : null}
    </div>
  );
}

export function RequirementWorkbenchPage({ requirementId }: { requirementId: string }) {
  return <RequirementWorkbench requirementId={requirementId} />;
}

function RequirementAssociation({
  requirementId,
  title,
  className = "underline underline-offset-4",
}: {
  requirementId: string;
  title?: string | null;
  className?: string;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const wsPaths = useCollabPaths();
  const knownTitle = title?.trim() ?? "";
  const requirementQuery = useQuery({
    ...collabRequirementOptions(client, ctx, requirementId),
    enabled: !!requirementId && !knownTitle,
  });
  const resolved = knownTitle || requirementQuery.data?.title?.trim() || "";
  const label =
    resolved ||
    (requirementQuery.isLoading
      ? t(($) => $.common.loading)
      : t(($) => $.common.unavailable));
  if (wsPaths) {
    return (
      <AppLink
        href={wsPaths.collabRequirement(requirementId)}
        className={className}
        title={requirementId}
        data-requirement-id={requirementId}
      >
        {label}
      </AppLink>
    );
  }
  return (
    <span title={requirementId} data-requirement-id={requirementId}>
      {label}
    </span>
  );
}

function RequirementFilterBanner({
  requirementId,
  clearHref,
}: {
  requirementId: string;
  clearHref?: string;
}) {
  const { t } = useT("collab_t03");
  const wsPaths = useCollabPaths();
  return (
    <div className="flex flex-wrap items-center gap-2 text-caption text-muted-foreground">
      <span>{t(($) => $.common.filter_by_requirement)}</span>
      <RequirementAssociation requirementId={requirementId} />
      {wsPaths && clearHref ? (
        <AppLink href={clearHref} className="underline underline-offset-4">
          {t(($) => $.common.clear_filter)}
        </AppLink>
      ) : null}
    </div>
  );
}

export function ReviewsPage({ requirementId }: { requirementId?: string }) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const wsPaths = useCollabPaths();
  const { push, searchParams } = useNavigation();
  const id = requirementId ?? searchParams.get("requirement_id") ?? "";
  const gateParam = searchParams.get("gate_id")?.trim() || null;
  const [openGateId, setOpenGateId] = useState<string | null>(gateParam);
  useEffect(() => {
    if (gateParam) setOpenGateId(gateParam);
  }, [gateParam]);
  const requirementQuery = useQuery({
    ...collabRequirementOptions(client, ctx, id),
    enabled: !!id,
  });
  const gateDetail = openGateId ? (
    <CollabGateDetailDialog
      gateId={openGateId}
      tenantId={ctx.scope.tenant_id}
      workspaceId={ctx.workspaceId}
      projectId={ctx.scope.project_id ?? null}
      permissionVersion={ctx.permissionVersion}
      onClose={() => {
        setOpenGateId(null);
        if (gateParam && wsPaths) push(wsPaths.collabReviews());
      }}
    />
  ) : null;

  if (!id) {
    return (
      <div className="flex flex-col gap-4">
        <BackToCollab />
        <header className="flex flex-col gap-1">
          <h1 className="text-title-lg font-medium">{t(($) => $.reviews.title)}</h1>
          <p className="text-body text-muted-foreground">{t(($) => $.reviews.subtitle)}</p>
        </header>
        <section className="rounded-lg border p-4">
          <p className="mb-3 text-caption text-muted-foreground">
            {t(($) => $.common.no_requirement_selected)}
          </p>
          <RequirementLookup
            onSubmit={(next) => {
              if (wsPaths) push(wsPaths.collabReviews(next));
            }}
          />
        </section>
        {gateDetail}
      </div>
    );
  }

  const requirement = requirementQuery.data;
  return (
    <div className="flex flex-col gap-4">
      <BackToCollab />
      <div className="flex flex-wrap items-center justify-between gap-2">
        <header className="flex flex-col gap-1">
          <h1 className="text-title-lg font-medium">{t(($) => $.reviews.title)}</h1>
          {requirement ? (
            <div className="flex flex-wrap items-center gap-2 text-caption text-muted-foreground">
              {wsPaths ? (
                <AppLink
                  href={wsPaths.collabRequirement(requirement.id)}
                  className="underline underline-offset-4"
                >
                  {requirement.title || requirement.id}
                </AppLink>
              ) : (
                <span>{requirement.title || requirement.id}</span>
              )}
              <RequirementStateBadge state={requirement.state} />
            </div>
          ) : null}
        </header>
      </div>
      {requirementQuery.isLoading ? (
        <LoadingBlock />
      ) : requirementQuery.error ? (
        <ErrorBlock error={requirementQuery.error} onRetry={() => void requirementQuery.refetch()} />
      ) : requirement ? (
        <ReviewsPanel requirementId={requirement.id} requirementRev={requirement.rev} />
      ) : null}
      {gateDetail}
    </div>
  );
}

export function BaselinesPage({ requirementId }: { requirementId?: string }) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const wsPaths = useCollabPaths();
  const { push, searchParams } = useNavigation();
  const id = requirementId ?? searchParams.get("requirement_id") ?? "";
  const requirementQuery = useQuery({
    ...collabRequirementOptions(client, ctx, id),
    enabled: !!id,
  });
  const allBaselinesQuery = useQuery({
    ...collabBaselinesOptions(client, ctx),
    enabled: !id,
  });

  const allBaselines = allBaselinesQuery.data ?? [];

  return (
    <div className="flex flex-col gap-4">
      <BackToCollab />
      <div className="flex flex-wrap items-start justify-between gap-2">
        <header className="flex flex-col gap-1">
          <h1 className="text-title-lg font-medium">{t(($) => $.baselines.title)}</h1>
          <p className="text-body text-muted-foreground">{t(($) => $.baselines.subtitle)}</p>
        </header>
        {wsPaths ? (
          <Button
            variant="outline"
            size="sm"
            nativeButton={false}
            render={<AppLink href={wsPaths.collabBaselineCompare()} />}
          >
            <ArrowLeftRight />
            {t(($) => $.baselines.compare_versions)}
          </Button>
        ) : null}
      </div>
      {id ? (
        <>
          <RequirementFilterBanner
            requirementId={id}
            clearHref={wsPaths?.collabBaselines()}
          />
          {requirementQuery.error ? (
            <CollabErrorAlert
              error={requirementQuery.error}
              onReload={() => void requirementQuery.refetch()}
            />
          ) : null}
          <BaselinesPanel
            requirementId={id}
            requirementTitle={requirementQuery.data?.title}
            requirementScope={requirementQuery.data?.scope}
          />
        </>
      ) : (
        <>
          <section className="rounded-lg border p-4">
            <p className="mb-3 text-caption text-muted-foreground">
              {t(($) => $.common.filter_by_requirement)}
            </p>
            <RequirementLookup
              onSubmit={(next) => {
                if (wsPaths) push(wsPaths.collabBaselines(next));
              }}
            />
          </section>
          {allBaselinesQuery.isLoading ? (
            <LoadingBlock />
          ) : allBaselinesQuery.error ? (
            <ErrorBlock
              error={allBaselinesQuery.error}
              onRetry={() => void allBaselinesQuery.refetch()}
            />
          ) : allBaselines.length === 0 ? (
            <EmptyBlock title={t(($) => $.baselines.empty)} />
          ) : (
            <BaselineVersionList baselines={allBaselines} showConfirm={false} />
          )}
        </>
      )}
    </div>
  );
}

export function BaselineDetailPage({ baselineId }: { baselineId: string }) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const wsPaths = useCollabPaths();
  const { push } = useNavigation();
  const [confirming, setConfirming] = useState<Baseline | null>(null);
  const baselineQuery = useQuery(collabBaselineOptions(client, ctx, baselineId));
  const baseline = baselineQuery.data;
  const versionsQuery = useQuery({
    ...collabBaselinesOptions(client, ctx, baseline?.requirement_id ?? "", baseline?.scope),
    enabled: !!baseline?.requirement_id,
  });
  const versions = versionsQuery.data ?? [];
  const current = versions.find((item) => item.state === "confirmed");

  if (baselineQuery.isLoading) {
    return <LoadingBlock />;
  }
  if (baselineQuery.error || !baseline) {
    return (
      <div className="flex flex-col gap-4">
        <BackToCollab />
        <ErrorBlock error={baselineQuery.error} onRetry={() => void baselineQuery.refetch()} />
      </div>
    );
  }

  const confirmAllowed = canAct(baseline.allowed_actions, "confirm");
  const isDraft = baseline.state === "draft";
  const supersededBy = versions.find((item) => item.source_baseline_id === baseline.id);
  const supersedes = baseline.source_baseline_id
    ? versions.find((item) => item.id === baseline.source_baseline_id)
    : undefined;

  return (
    <div className="flex flex-col gap-6">
      <BackToCollab />
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h1 className="text-title-lg font-medium">
            {baseline.no > 0
              ? t(($) => $.common.baseline_version, { no: baseline.no })
              : baseline.title || t(($) => $.baselines.draft_unversioned)}
          </h1>
          <div className="flex flex-wrap items-center gap-2 text-caption text-muted-foreground">
            <RequirementAssociation
              requirementId={baseline.requirement_id}
              title={baseline.requirement_title}
            />
            {wsPaths ? (
              <AppLink
                href={wsPaths.collabBaselines(baseline.requirement_id)}
                className="underline underline-offset-4"
              >
                {t(($) => $.baselines.versions_title)}
              </AppLink>
            ) : null}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {isDraft ? (
            <Button
              type="button"
              size="sm"
              disabled={!confirmAllowed}
              title={!confirmAllowed ? t(($) => $.baselines.confirm_requires_action) : undefined}
              onClick={() => setConfirming(baseline)}
            >
              {t(($) => $.baselines.confirm)}
            </Button>
          ) : null}
          {(baseline.state === "confirmed" || baseline.state === "superseded") &&
          current &&
          current.id !== baseline.id &&
          wsPaths ? (
            <Button
              variant="outline"
              size="sm"
              nativeButton={false}
              render={<AppLink href={wsPaths.collabBaselineCompare(baseline.id, current.id)} />}
            >
              <ArrowLeftRight />
              {t(($) => $.baselines.compare_with_current)}
            </Button>
          ) : null}
          {baseline.state === "superseded" && supersededBy && wsPaths ? (
            <Button
              variant="outline"
              size="sm"
              nativeButton={false}
              render={<AppLink href={wsPaths.collabBaseline(supersededBy.id)} />}
            >
              {supersededBy
                ? t(($) => $.baselines.superseded_by, { no: supersededBy.no })
                : t(($) => $.common.open_baseline)}
            </Button>
          ) : null}
        </div>
      </div>

      {isDraft && !confirmAllowed ? (
        <Alert>
          <AlertDescription>{t(($) => $.baselines.confirm_requires_action)}</AlertDescription>
        </Alert>
      ) : null}
      {baseline.source_baseline_id && wsPaths ? (
        <p className="text-caption text-muted-foreground">
          {supersedes
            ? t(($) => $.baselines.supersedes, { no: supersedes.no })
            : t(($) => $.baselines.supersedes, { no: "" })}{" "}
          <AppLink
            href={wsPaths.collabBaseline(baseline.source_baseline_id)}
            className="underline underline-offset-4"
          >
            {t(($) => $.common.open_baseline)}
          </AppLink>
        </p>
      ) : null}
      {baseline.source_change_id && wsPaths ? (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.baselines.source_change)}:{" "}
          <AppLink
            href={wsPaths.collabChange(baseline.source_change_id)}
            className="underline underline-offset-4"
          >
            {t(($) => $.common.open_change)}
          </AppLink>
        </p>
      ) : null}

      <BaselineDetailView baseline={baseline} />

      {versions.length > 0 ? (
        <section className="flex flex-col gap-3">
          <h2 className="text-title-sm font-medium">{t(($) => $.baselines.versions_title)}</h2>
          <BaselineVersionList
            baselines={versions}
            currentBaselineId={current?.id}
            showConfirm={false}
            onCompare={(from, to) => {
              if (wsPaths) push(wsPaths.collabBaselineCompare(from.id, to.id));
            }}
          />
        </section>
      ) : null}

      {confirming ? (
        <ConfirmBaselineDialog
          baseline={confirming}
          open
          onOpenChange={(open) => {
            if (!open) setConfirming(null);
          }}
          onConfirmed={() => setConfirming(null)}
        />
      ) : null}
    </div>
  );
}

export function BaselineComparePage({
  fromId,
  toId,
}: {
  fromId?: string;
  toId?: string;
}) {
  const { t } = useT("collab_t03");
  const label = useCollabLabel();
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const wsPaths = useCollabPaths();
  const { searchParams, replace } = useNavigation();
  const from = fromId ?? searchParams.get("from") ?? "";
  const to = toId ?? searchParams.get("to") ?? "";

  const fromQuery = useQuery({
    ...collabBaselineOptions(client, ctx, from),
    enabled: !!from,
  });
  const toQuery = useQuery({
    ...collabBaselineOptions(client, ctx, to),
    enabled: !!to,
  });
  const fromBaseline = fromQuery.data;
  const toBaseline = toQuery.data;
  const listQuery = useQuery(
    collabBaselinesOptions(client, ctx, undefined, fromBaseline?.scope ?? toBaseline?.scope),
  );

  const baselines = listQuery.data ?? [];
  const pickerScope = useMemo(
    () => pickerScopeFromIds(ctx.scope.tenant_id, ctx.workspaceId, ctx.scope.project_id),
    [ctx.scope.tenant_id, ctx.scope.project_id, ctx.workspaceId],
  );
  const requirementFilter = fromBaseline?.requirement_id ?? toBaseline?.requirement_id;
  const baselineFilters = useMemo(
    () => (requirementFilter ? { requirementId: requirementFilter } : undefined),
    [requirementFilter],
  );

  const update = (nextFrom: string, nextTo: string) => {
    if (wsPaths) replace(wsPaths.collabBaselineCompare(nextFrom || undefined, nextTo || undefined));
  };

  const updateFrom = (nextFrom: string) => {
    let nextTo = to;
    const picked = baselines.find((baseline) => baseline.id === nextFrom);
    if (picked && toBaseline && toBaseline.requirement_id !== picked.requirement_id) {
      nextTo = "";
    }
    update(nextFrom, nextTo);
  };

  const updateTo = (nextTo: string) => {
    let nextFrom = from;
    const picked = baselines.find((baseline) => baseline.id === nextTo);
    if (picked && fromBaseline && fromBaseline.requirement_id !== picked.requirement_id) {
      nextFrom = "";
    }
    update(nextFrom, nextTo);
  };

  const comparison =
    fromBaseline && toBaseline ? compareBaselines(fromBaseline, toBaseline) : null;
  const bothMissing = !!fromQuery.error || !!toQuery.error;

  return (
    <div className="flex flex-col gap-6">
      <BackToCollab />
      <header className="flex flex-col gap-1">
        <h1 className="text-title-lg font-medium">{t(($) => $.compare.title)}</h1>
        <p className="text-body text-muted-foreground">{t(($) => $.compare.subtitle)}</p>
      </header>

      <section className="grid gap-4 rounded-lg border p-4 sm:grid-cols-[1fr_auto_1fr] sm:items-end">
        <div className="flex flex-col gap-1.5">
          <label className="text-caption font-medium" htmlFor="collab-compare-from">
            {t(($) => $.compare.from)}
          </label>
          <EntityPicker
            id="collab-compare-from"
            idPrefix="collab-compare-from"
            kind="baseline"
            scope={pickerScope}
            workspaceId={ctx.workspaceId}
            filters={baselineFilters}
            value={from ? { kind: "baseline", id: from } : null}
            onChange={(next) => updateFrom(pickedId(next))}
            aria-label={t(($) => $.compare.from)}
            placeholder={t(($) => $.compare.select_from)}
          />
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => update(to, from)}
          aria-label={t(($) => $.compare.swap)}
        >
          <ArrowLeftRight />
          {t(($) => $.compare.swap)}
        </Button>
        <div className="flex flex-col gap-1.5">
          <label className="text-caption font-medium" htmlFor="collab-compare-to">
            {t(($) => $.compare.to)}
          </label>
          <EntityPicker
            id="collab-compare-to"
            idPrefix="collab-compare-to"
            kind="baseline"
            scope={pickerScope}
            workspaceId={ctx.workspaceId}
            filters={baselineFilters}
            value={to ? { kind: "baseline", id: to } : null}
            onChange={(next) => updateTo(pickedId(next))}
            aria-label={t(($) => $.compare.to)}
            placeholder={t(($) => $.compare.select_to)}
          />
        </div>
      </section>

      {!from || !to ? (
        <Alert>
          <AlertDescription>{t(($) => $.compare.need_both)}</AlertDescription>
        </Alert>
      ) : fromQuery.isLoading || toQuery.isLoading ? (
        <LoadingBlock />
      ) : bothMissing || !fromBaseline || !toBaseline ? (
        <Alert variant="destructive">
          <AlertDescription>{t(($) => $.compare.not_found)}</AlertDescription>
        </Alert>
      ) : comparison ? (
        <section className="flex flex-col gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-body font-medium">
              {t(($) => $.common.baseline_version, { no: fromBaseline.no })} →{" "}
              {t(($) => $.common.baseline_version, { no: toBaseline.no })}
            </span>
            <Badge variant={comparison.changedCount > 0 ? "warning" : "neutral"} data-testid="compare-count">
              {comparison.changedCount > 0
                ? t(($) => $.compare.changed_count, { count: comparison.changedCount })
                : t(($) => $.compare.no_changes)}
            </Badge>
          </div>
          <div className="overflow-x-auto rounded-lg border">
            <table className="w-full border-collapse text-body">
              <thead>
                <tr className="border-b text-left text-caption text-muted-foreground">
                  <th className="p-2 font-medium">{t(($) => $.compare.field)}</th>
                  <th className="p-2 font-medium">{t(($) => $.compare.before)}</th>
                  <th className="p-2 font-medium">{t(($) => $.compare.after)}</th>
                  <th className="p-2 font-medium">{t(($) => $.common.status)}</th>
                </tr>
              </thead>
              <tbody>
                {comparison.rows.map((row) => (
                  <tr
                    key={row.field}
                    className="border-b align-top last:border-b-0"
                    data-field={row.field}
                    data-changed={row.changed ? "true" : "false"}
                  >
                    <th scope="row" className="w-40 p-2 text-left font-medium">
                      {label(row.labelKey)}
                    </th>
                    <td className="whitespace-pre-wrap p-2 text-muted-foreground">{row.before}</td>
                    <td className="whitespace-pre-wrap p-2">{row.after}</td>
                    <td className="p-2">
                      <Badge variant={row.changed ? "warning" : "neutral"}>
                        {row.changed ? t(($) => $.compare.changed) : t(($) => $.compare.unchanged)}
                      </Badge>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      ) : null}
    </div>
  );
}

export function ChangesPage({ requirementId }: { requirementId?: string }) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const wsPaths = useCollabPaths();
  const { push, searchParams } = useNavigation();
  const id = requirementId ?? searchParams.get("requirement_id") ?? "";
  const requirementQuery = useQuery({
    ...collabRequirementOptions(client, ctx, id),
    enabled: !!id,
  });

  return (
    <div className="flex flex-col gap-4">
      <BackToCollab />
      <header className="flex flex-col gap-1">
        <h1 className="text-title-lg font-medium">{t(($) => $.changes.title)}</h1>
        <p className="text-body text-muted-foreground">{t(($) => $.changes.subtitle)}</p>
      </header>
      {id ? (
        <>
          <RequirementFilterBanner
            requirementId={id}
            clearHref={wsPaths?.collabChanges()}
          />
          <ChangesPanel
            requirementId={id}
            requirementTitle={requirementQuery.data?.title}
            requirementScope={requirementQuery.data?.scope}
          />
        </>
      ) : (
        <>
          <section className="rounded-lg border p-4">
            <p className="mb-3 text-caption text-muted-foreground">
              {t(($) => $.common.filter_by_requirement)}
            </p>
            <RequirementLookup
              onSubmit={(next) => {
                if (wsPaths) push(wsPaths.collabChanges(next));
              }}
            />
          </section>
          <ChangesPanel />
        </>
      )}
    </div>
  );
}

export function ChangeDetailPage({ changeId }: { changeId: string }) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const wsPaths = useCollabPaths();
  const [editOpen, setEditOpen] = useState(false);
  const [advanceOpen, setAdvanceOpen] = useState(false);
  const [decideOpen, setDecideOpen] = useState(false);
  const [archiveOpen, setArchiveOpen] = useState(false);

  const changeQuery = useQuery(collabChangeOptions(client, ctx, changeId));
  const change = changeQuery.data;
  const sourceQuery = useQuery({
    ...collabBaselineOptions(client, ctx, change?.from_id ?? ""),
    enabled: !!change?.from_id,
  });
  const sourceBaseline = sourceQuery.data;
  const requirementQuery = useQuery({
    ...collabRequirementOptions(client, ctx, change?.requirement_id ?? ""),
    enabled: !!change?.requirement_id,
  });
  const listScope = change?.scope ?? sourceBaseline?.scope ?? requirementQuery.data?.scope;
  const versionsQuery = useQuery({
    ...collabBaselinesOptions(client, ctx, change?.requirement_id ?? "", listScope),
    enabled: !!change?.requirement_id,
  });
  const eventsQuery = useQuery({
    ...collabEventsOptions(client, ctx, change?.requirement_id ?? "", listScope),
    enabled: !!change?.requirement_id,
  });
  const versions = versionsQuery.data ?? [];
  const proposedSnapshot: BaselineSnapshot | null = useMemo(() => {
    if (!sourceBaseline || !change) return null;
    return applyDeltaToSnapshot(sourceBaseline.snapshot, change.delta);
  }, [sourceBaseline, change]);

  const relatedEvents = useMemo(() => {
    const items = eventsQuery.data ?? [];
    if (!change) return [];
    return items.filter((event: CollabEvent) => {
      const refs = event.refs ?? {};
      const payload = event.payload ?? {};
      return (
        refs.change_id === change.id ||
        payload.change_id === change.id ||
        (!!change.to_id && refs.baseline_id === change.to_id)
      );
    });
  }, [eventsQuery.data, change]);

  if (changeQuery.isLoading) {
    return <LoadingBlock />;
  }
  if (changeQuery.error || !change) {
    return (
      <div className="flex flex-col gap-4">
        <BackToCollab />
        <ErrorBlock error={changeQuery.error} onRetry={() => void changeQuery.refetch()} />
      </div>
    );
  }

  const editable = ["draft", "assessing", "pending_confirm"].includes(change.state);
  const canAdvance = change.state === "draft" || change.state === "assessing";
  const canUpdate = canAct(change.allowed_actions, "update");
  const canDecide = canAct(change.allowed_actions, "decide") && change.state === "pending_confirm";
  const canArchive = canAct(change.allowed_actions, "archive");
  const fromNo = sourceBaseline?.no ?? versions.find((item) => item.id === change.from_id)?.no ?? 0;
  const targetBaseline = change.to_id ? versions.find((item) => item.id === change.to_id) : undefined;

  return (
    <div className="flex flex-col gap-6">
      <BackToCollab />
      <div className="flex flex-wrap items-start justify-between gap-3">
        <header className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-title-lg font-medium">{change.reason || change.id}</h1>
            <ChangeStatusBadge status={change.state} />
          </div>
          <div className="flex flex-wrap items-center gap-2 text-caption text-muted-foreground">
            <RequirementAssociation
              requirementId={change.requirement_id}
              title={requirementQuery.data?.title}
            />
            {wsPaths ? (
              <AppLink
                href={wsPaths.collabChanges(change.requirement_id)}
                className="underline underline-offset-4"
              >
                {t(($) => $.changes.title)}
              </AppLink>
            ) : null}
            {change.created_by_name || change.created_by ? (
              <span>
                {t(($) => $.changes.proposed_by)}:{" "}
                {actorName(change.created_by_name, change.created_by, t(($) => $.common.unknown_actor))}
              </span>
            ) : null}
            {change.created_at ? <span>{formatDateTime(change.created_at)}</span> : null}
            <span>{t(($) => $.common.rev, { rev: change.rev })}</span>
          </div>
        </header>
        <div className="flex flex-wrap items-center gap-2">
          {editable ? (
            <>
              {canAdvance ? (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={!canUpdate}
                  title={!canUpdate ? t(($) => $.common.read_only) : undefined}
                  onClick={() => setAdvanceOpen(true)}
                >
                  {t(($) => $.changes.advance)}
                </Button>
              ) : null}
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={!canUpdate}
                title={!canUpdate ? t(($) => $.common.read_only) : undefined}
                onClick={() => setEditOpen(true)}
              >
                {t(($) => $.changes.edit)}
              </Button>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={!canArchive}
                title={!canArchive ? t(($) => $.common.read_only) : undefined}
                onClick={() => setArchiveOpen(true)}
              >
                {t(($) => $.changes.archive)}
              </Button>
              {change.state === "pending_confirm" ? (
                <Button
                  type="button"
                  size="sm"
                  disabled={!canDecide}
                  title={!canDecide ? t(($) => $.changes.decide_requires_action) : undefined}
                  onClick={() => setDecideOpen(true)}
                >
                  {t(($) => $.changes.decide)}
                </Button>
              ) : null}
            </>
          ) : null}
        </div>
      </div>

      {change.state === "pending_confirm" || change.state === "draft" || change.state === "assessing" ? (
        <Alert>
          <AlertDescription>{t(($) => $.changes.pending_note)}</AlertDescription>
        </Alert>
      ) : null}
      {change.state === "rejected" ? (
        <Alert variant="destructive">
          <AlertDescription>{t(($) => $.changes.rejected_note)}</AlertDescription>
        </Alert>
      ) : null}
      {change.state === "confirmed" ? (
        <Alert>
          <AlertDescription>
            {targetBaseline?.no != null
              ? t(($) => $.changes.confirmed_note, { no: targetBaseline.no })
              : t(($) => $.changes.confirmed_note, { no: "" })}
          </AlertDescription>
        </Alert>
      ) : null}
      {change.state === "pending_confirm" && !canDecide ? (
        <Alert>
          <AlertDescription>{t(($) => $.changes.decide_requires_action)}</AlertDescription>
        </Alert>
      ) : null}

      <section className="grid gap-4 rounded-lg border p-4 sm:grid-cols-2">
        <div className="flex flex-col gap-1">
          <span className="text-caption text-muted-foreground">{t(($) => $.changes.from_baseline)}</span>
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-body font-medium">
              {fromNo > 0
                ? t(($) => $.common.baseline_version, { no: fromNo })
                : change.from_id}
            </span>
            {wsPaths ? (
              <AppLink
                href={wsPaths.collabBaseline(change.from_id)}
                className="text-caption underline underline-offset-4"
              >
                {t(($) => $.changes.view_source)}
              </AppLink>
            ) : null}
          </div>
        </div>
        <div className="flex flex-col gap-1">
          <span className="text-caption text-muted-foreground">{t(($) => $.changes.to_baseline)}</span>
          <div className="flex flex-wrap items-center gap-2">
            {change.to_id ? (
              <>
                <span className="text-body font-medium" data-testid="generated-baseline">
                  {targetBaseline && targetBaseline.no > 0
                    ? t(($) => $.common.baseline_version, { no: targetBaseline.no })
                    : baselineNoLabel(versions, change.to_id)}
                </span>
                {wsPaths ? (
                  <>
                    <AppLink
                      href={wsPaths.collabBaseline(change.to_id)}
                      className="text-caption underline underline-offset-4"
                    >
                      {t(($) => $.changes.view_generated)}
                    </AppLink>
                    <AppLink
                      href={wsPaths.collabBaselineCompare(change.from_id, change.to_id)}
                      className="text-caption underline underline-offset-4"
                    >
                      {t(($) => $.changes.compare_with_source)}
                    </AppLink>
                  </>
                ) : null}
              </>
            ) : (
              <span className="text-body text-muted-foreground">
                {t(($) => $.changes.to_baseline_none)}
              </span>
            )}
          </div>
        </div>
        {change.decided_by || change.decided_at || change.decision_proof ? (
          <div className="sm:col-span-2">
            <div className="flex flex-wrap gap-x-4 gap-y-1 text-caption text-muted-foreground">
              {change.decided_by || change.decided_by_name ? (
                <span>
                  {t(($) => $.changes.decided_by)}:{" "}
                  {actorName(change.decided_by_name, change.decided_by, t(($) => $.common.unknown_actor))}
                </span>
              ) : null}
              {change.decided_at ? (
                <span>
                  {t(($) => $.changes.decided_at)}: {formatDateTime(change.decided_at)}
                </span>
              ) : null}
              {change.decision_proof?.ref ? (
                <span>
                  {t(($) => $.proof.title)}: {change.decision_proof.ref}
                </span>
              ) : null}
            </div>
          </div>
        ) : null}
      </section>

      <section className="flex flex-col gap-2">
        <h2 className="text-title-sm font-medium">{t(($) => $.changes.delta)}</h2>
        <DeltaView delta={change.delta} sourceSnapshot={sourceBaseline?.snapshot} />
      </section>

      <section className="flex flex-col gap-2">
        <h2 className="text-title-sm font-medium">{t(($) => $.changes.impact)}</h2>
        <ImpactView impact={change.impact} />
      </section>

      {proposedSnapshot ? (
        <details className="rounded-lg border p-4">
          <summary className="cursor-pointer text-title-sm font-medium">
            {t(($) => $.changes.proposed_snapshot)}
          </summary>
          <div className="mt-3">
            <SnapshotView snapshot={proposedSnapshot} />
          </div>
        </details>
      ) : null}

      <section className="flex flex-col gap-3">
        <h2 className="text-title-sm font-medium">{t(($) => $.changes.history_title)}</h2>
        {eventsQuery.isLoading ? (
          <LoadingBlock />
        ) : eventsQuery.error ? (
          <ErrorBlock error={eventsQuery.error} onRetry={() => void eventsQuery.refetch()} />
        ) : (
          <HistoryEventList events={relatedEvents} showRequirement={false} />
        )}
      </section>

      {advanceOpen ? (
        <AdvanceChangeDialog
          change={change}
          open
          onOpenChange={(open) => {
            if (!open) setAdvanceOpen(false);
          }}
          onAdvanced={() => setAdvanceOpen(false)}
        />
      ) : null}
      {editOpen && proposedSnapshot ? (
        <EditChangeDialog
          change={change}
          sourceSnapshot={sourceBaseline?.snapshot ?? null}
          open
          onOpenChange={(open) => {
            if (!open) setEditOpen(false);
          }}
          onUpdated={() => setEditOpen(false)}
        />
      ) : null}
      {decideOpen ? (
        <DecideChangeDialog
          change={change}
          open
          onOpenChange={(open) => {
            if (!open) setDecideOpen(false);
          }}
          onDecided={() => setDecideOpen(false)}
        />
      ) : null}
      {archiveOpen ? (
        <ArchiveChangeDialog
          change={change}
          open
          onOpenChange={(open) => {
            if (!open) setArchiveOpen(false);
          }}
          onArchived={() => setArchiveOpen(false)}
        />
      ) : null}
    </div>
  );
}

export function HistoryPage({ requirementId }: { requirementId?: string }) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const wsPaths = useCollabPaths();
  const { push, searchParams } = useNavigation();
  const id = requirementId ?? searchParams.get("requirement_id") ?? "";
  const requirementQuery = useQuery({
    ...collabRequirementOptions(client, ctx, id),
    enabled: !!id,
  });

  return (
    <div className="flex flex-col gap-4">
      <BackToCollab />
      <header className="flex flex-col gap-1">
        <h1 className="text-title-lg font-medium">{t(($) => $.history.title)}</h1>
        <p className="text-body text-muted-foreground">{t(($) => $.history.subtitle)}</p>
      </header>
      {id ? (
        <>
          <RequirementFilterBanner
            requirementId={id}
            clearHref={wsPaths?.collabRequirementHistory()}
          />
          <HistoryPanel requirementId={id} scope={requirementQuery.data?.scope} />
        </>
      ) : (
        <>
          <section className="rounded-lg border p-4">
            <p className="mb-3 text-caption text-muted-foreground">
              {t(($) => $.common.filter_by_requirement)}
            </p>
            <RequirementLookup
              onSubmit={(next) => {
                if (wsPaths) push(wsPaths.collabRequirementHistory(next));
              }}
            />
          </section>
          <HistoryPanel showRequirement />
        </>
      )}
    </div>
  );
}
