"use client";

import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import type {
  ResolvedSolutionRef,
  SplitSolutionChange,
  SplitSolutionConflict,
  SplitSolutionLock,
} from "@multica/core/collab/split";
import { SplitSection, useSplitT, type SplitT } from "./shared";

/** Human label for a solution version reference (stale/old versions stay readable). */
export function splitSolutionRefLabel(
  t: SplitT,
  ref: ResolvedSolutionRef,
  options: { markNotCurrent?: boolean } = {},
): string {
  if (!ref.resolved) {
    return t(($) => $.solution.unknown_ref, { id: ref.id });
  }
  const typeLabel =
    ref.type === "tech"
      ? t(($) => $.solution.type_tech)
      : ref.type === "product"
        ? t(($) => $.solution.type_product)
        : null;
  const base = typeLabel
    ? t(($) => $.solution.version_label, { type: typeLabel, no: ref.no ?? ref.id })
    : ref.no ?? ref.id;
  if (options.markNotCurrent && !ref.active) {
    return `${base} (${t(($) => $.solution.not_current)})`;
  }
  return base;
}

export function shortSnapshotHash(hash: string): string {
  if (!hash) return "";
  return hash.length > 12 ? hash.slice(0, 12) : hash;
}

function changeLabel(t: SplitT, change: SplitSolutionChange): string {
  const before = change.before
    ? splitSolutionRefLabel(t, change.before, { markNotCurrent: true })
    : change.kind === "snapshot"
      ? shortSnapshotHash(change.beforeText)
      : change.beforeText || t(($) => $.solution.change_none);
  const after = change.after
    ? splitSolutionRefLabel(t, change.after, { markNotCurrent: true })
    : change.kind === "snapshot"
      ? shortSnapshotHash(change.afterText)
      : change.afterText || t(($) => $.solution.change_none);
  const values = { before, after };
  if (change.kind === "baseline") return t(($) => $.solution.change_baseline, values);
  if (change.kind === "snapshot") return t(($) => $.solution.change_snapshot, values);
  if (change.type === "tech") return t(($) => $.solution.change_tech, values);
  return t(($) => $.solution.change_product, values);
}

function changeKey(change: SplitSolutionChange, index: number): string {
  return `${change.kind}:${change.type ?? ""}:${index}`;
}

/** Fixed solution versions shown for an epic split snapshot. */
export function SplitSolutionLockPanel({
  lock,
  className,
}: {
  lock: SplitSolutionLock;
  className?: string;
}) {
  const t = useSplitT();
  const refs = lock.resolvedRefs.length > 0 ? lock.resolvedRefs : [lock.activeVersions.product, lock.activeVersions.tech].filter((ref): ref is ResolvedSolutionRef => !!ref);
  return (
    <SplitSection
      title={t(($) => $.solution.lock_title)}
      className={className}
      data-testid="split-solution-lock"
    >
      <p className="text-caption text-muted-foreground">{t(($) => $.solution.lock_hint)}</p>
      {refs.length === 0 ? (
        <p className="text-caption text-muted-foreground" data-testid="split-solution-lock-none">
          {t(($) => $.solution.lock_none)}
        </p>
      ) : (
        <div className="flex flex-wrap items-center gap-1.5" data-testid="split-solution-lock-refs">
          {refs.map((ref) => (
            <Badge
              key={ref.id}
              variant={ref.active ? "outline" : "destructive"}
              size="sm"
              title={ref.staleReason ?? undefined}
              data-testid={`split-solution-lock-${ref.id}`}
            >
              {splitSolutionRefLabel(t, ref, { markNotCurrent: true })}
            </Badge>
          ))}
        </div>
      )}
      {lock.snapshotHash ? (
        <p className="text-caption text-muted-foreground" data-testid="split-solution-snapshot">
          {t(($) => $.solution.snapshot)}: {shortSnapshotHash(lock.snapshotHash)}
        </p>
      ) : null}
    </SplitSection>
  );
}

export interface SplitSolutionConflictCompareProps {
  conflict: SplitSolutionConflict;
  acknowledged: boolean;
  onAcknowledgedChange: (acknowledged: boolean) => void;
  onReReview: () => void;
  onDiscard: () => void;
  busy?: boolean;
  /** True when the template requires agent steps, so an agent draft cannot be re-reviewed in place. */
  rereviewBlocked?: boolean;
}

/**
 * Version-change conflict review: shows what changed between the draft's
 * locked snapshot and the refreshed source, keeps old references readable and
 * requires an explicit acknowledgement before re-reviewing the draft.
 */
export function SplitSolutionConflictCompare({
  conflict,
  acknowledged,
  onAcknowledgedChange,
  onReReview,
  onDiscard,
  busy = false,
  rereviewBlocked = false,
}: SplitSolutionConflictCompareProps) {
  const t = useSplitT();
  return (
    <Alert variant="destructive" data-testid="split-solution-conflict">
      <AlertTitle>{t(($) => $.solution.change_title)}</AlertTitle>
      <AlertDescription className="flex flex-col gap-2">
        <p>{t(($) => $.solution.change_hint)}</p>
        <ul className="flex flex-col gap-1" data-testid="split-solution-changes">
          {conflict.changes.map((change, index) => (
            <li
              key={changeKey(change, index)}
              className="text-caption"
              data-testid={`split-solution-change-${change.kind}-${change.type ?? "source"}`}
            >
              {changeLabel(t, change)}
            </li>
          ))}
        </ul>
        <div className="flex flex-col gap-1" data-testid="split-solution-old-refs">
          <h4 className="text-caption font-medium">
            {t(($) => $.solution.old_refs_title)}
          </h4>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.solution.old_refs_hint)}
          </p>
          {conflict.draftRefs.length === 0 ? (
            <p className="text-caption text-muted-foreground">
              {t(($) => $.solution.old_refs_empty)}
            </p>
          ) : (
            <ul className="flex flex-col gap-1">
              {conflict.draftRefs.map((ref) => (
                <li
                  key={ref.id}
                  className="text-caption"
                  data-testid={`split-old-ref-${ref.id}`}
                >
                  {splitSolutionRefLabel(t, ref, { markNotCurrent: true })}
                  {ref.staleReason ? ` · ${ref.staleReason}` : ""}
                </li>
              ))}
            </ul>
          )}
        </div>
        <label className="flex items-start gap-2 text-caption">
          <Checkbox
            checked={acknowledged}
            disabled={busy}
            onCheckedChange={(checked) => onAcknowledgedChange(checked === true)}
            data-testid="split-solution-ack"
          />
          <span>{t(($) => $.solution.ack_label)}</span>
        </label>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            size="sm"
            disabled={!acknowledged || busy || rereviewBlocked}
            onClick={onReReview}
            data-testid="split-solution-rereview"
          >
            {busy ? t(($) => $.solution.rereviewing) : t(($) => $.solution.rereview)}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={onDiscard}
            data-testid="split-solution-discard"
          >
            {t(($) => $.solution.discard_restart)}
          </Button>
        </div>
        {rereviewBlocked ? (
          <p
            className="text-caption text-muted-foreground"
            data-testid="split-solution-rereview-blocked"
          >
            {t(($) => $.solution.rereview_blocked)}
          </p>
        ) : null}
      </AlertDescription>
    </Alert>
  );
}
