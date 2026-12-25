"use client";

import * as React from "react";
import { toast } from "sonner";
import { AlertCircle, CheckCircle2, Eye } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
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
import { ApiError } from "@multica/core/api/errors";
import { tenantErrorKey } from "@multica/core/tenant/errors";
import { tenantWorkspaceApi, type AccessConversionPreview } from "@multica/core/tenant/api";
import { useResolveMigrationConflicts } from "@multica/core/tenant/mutations";
import {
  ConflictResolutionResultSchema,
  type ConflictDecision,
  type MigrationConflict,
  type MigrationReport,
} from "@multica/core/tenant/schema";
import { useT } from "../i18n";
import {
  EmptyBlock,
  InlineSpinner,
  useTenantErrorText,
  useTenantLabel,
} from "./shared";

type ConflictKind = "project" | "guest" | "agent" | "other";

const PROJECT_CONFLICT_TYPES = new Set([
  "legacy_project_visibility",
  "legacy_private_project_admin_access",
]);
const GUEST_CONFLICT_TYPES = new Set(["guest_membership"]);
const AGENT_CONFLICT_TYPES = new Set([
  "private_agent_scope",
  "agent_member_targets",
  "orphan_private_agent",
]);

const KIND_BADGE_VARIANT: Record<ConflictKind, NonNullable<BadgeProps["variant"]>> = {
  project: "info",
  guest: "warning",
  agent: "category",
  other: "neutral",
};

function conflictKind(conflict: MigrationConflict): ConflictKind {
  const type = conflict.type.trim().toLowerCase();
  if (GUEST_CONFLICT_TYPES.has(type)) return "guest";
  if (PROJECT_CONFLICT_TYPES.has(type)) return "project";
  if (AGENT_CONFLICT_TYPES.has(type)) return "agent";
  // Only fall back to the legacy field heuristics when the server omitted the
  // type entirely; an unknown type is resolved by the backend's default
  // branch, which accepts keep_legacy only.
  if (!type) {
    if (conflict.project_id) return "project";
    if (conflict.user_id) return "guest";
  }
  return "other";
}

function baseDecisions(kind: ConflictKind): ConflictDecision[] {
  switch (kind) {
    case "project":
      return ["convert_project", "keep_legacy"];
    case "guest":
      return ["promote_member", "keep_guest"];
    default:
      return ["keep_legacy"];
  }
}

function isSelfGrantBlocked(conflict: MigrationConflict, previewBlocked: ReadonlySet<string>): boolean {
  return (
    conflictKind(conflict) === "project" &&
    (conflict.self_grant_blocked || previewBlocked.has(conflict.id))
  );
}

function allowedDecisions(
  conflict: MigrationConflict,
  previewBlocked: ReadonlySet<string>,
): ConflictDecision[] {
  const kind = conflictKind(conflict);
  const base = baseDecisions(kind);
  const supported = conflict.supported_decisions.filter((decision): decision is ConflictDecision =>
    (base as string[]).includes(decision),
  );
  let options = supported.length > 0 ? supported : base;
  if (kind === "project" && isSelfGrantBlocked(conflict, previewBlocked)) {
    options = options.filter((decision) => decision === "keep_legacy");
  }
  if (kind !== "project") {
    options = options.filter((decision) => decision !== "convert_project");
  }
  if (options.length === 0) {
    options = kind === "project" && isSelfGrantBlocked(conflict, previewBlocked) ? ["keep_legacy"] : base;
  }
  return options;
}

function defaultDecision(
  conflict: MigrationConflict,
  previewBlocked: ReadonlySet<string>,
): ConflictDecision {
  const kind = conflictKind(conflict);
  const allowed = allowedDecisions(conflict, previewBlocked);
  if (kind === "project") {
    if (isSelfGrantBlocked(conflict, previewBlocked)) return "keep_legacy";
    return allowed.includes("convert_project") ? "convert_project" : allowed[0] ?? "keep_legacy";
  }
  if (kind === "guest") {
    return allowed.includes("promote_member") ? "promote_member" : allowed[0] ?? "keep_guest";
  }
  return "keep_legacy";
}

function conflictStatusLabel(
  status: string,
  t: ReturnType<typeof useT<"tenant">>["t"],
): string {
  return status === "resolved" ? t(($) => $.status.conflict.resolved) : t(($) => $.status.conflict.pending_confirmation);
}

function conflictObjectName(conflict: MigrationConflict): string {
  if (conflict.object_name) return conflict.object_name;
  if (conflict.agent_name) return conflict.agent_name;
  const kind = conflictKind(conflict);
  if (kind === "project") {
    return [conflict.project_title ?? conflict.project_id, conflict.workspace_name]
      .filter(Boolean)
      .join(" · ");
  }
  if (kind === "guest") {
    return (
      [conflict.user_name, conflict.user_email].filter(Boolean).join(" ") ||
      conflict.user_id ||
      conflict.object_id ||
      ""
    );
  }
  if (conflict.user_name || conflict.user_email) {
    return [conflict.user_name, conflict.user_email].filter(Boolean).join(" ");
  }
  return [conflict.object_id ?? conflict.id, conflict.workspace_name].filter(Boolean).join(" · ");
}

type ResolveResultItem = {
  conflict_id?: string;
  decision?: string;
  status?: string;
  code?: string | null;
  error?: string | null;
};

type ResolveFailure = {
  conflictId: string;
  code?: string;
  error?: string;
};

function failuresFromItems(items: ResolveResultItem[]): ResolveFailure[] {
  return items
    .filter((item) => item.status === "error" || Boolean(item.error) || Boolean(item.code))
    .map((item) => ({
      conflictId: item.conflict_id ?? "",
      code: item.code ?? undefined,
      error: item.error ?? undefined,
    }));
}

function failureItemsFromError(error: unknown): ResolveResultItem[] {
  if (!(error instanceof ApiError)) return [];
  const parsed = ConflictResolutionResultSchema.safeParse(error.body);
  return parsed.success ? parsed.data.items : [];
}

export function MigrationConflictsPanel({
  tenantId,
  report,
  platform = false,
}: {
  tenantId: string;
  report: MigrationReport;
  platform?: boolean;
}) {
  const { t } = useT("tenant");
  const label = useTenantLabel();
  const errorText = useTenantErrorText();
  const resolve = useResolveMigrationConflicts(tenantId, platform);
  const [decisions, setDecisions] = React.useState<Record<string, ConflictDecision>>({});
  const [previewBlocked, setPreviewBlocked] = React.useState<ReadonlySet<string>>(() => new Set());
  const [error, setError] = React.useState<unknown>(null);
  const [resolveFailures, setResolveFailures] = React.useState<ResolveFailure[]>([]);
  const [preview, setPreview] = React.useState<{
    conflict: MigrationConflict;
    data: AccessConversionPreview;
  } | null>(null);
  const [previewLoading, setPreviewLoading] = React.useState<string | null>(null);
  const [applying, setApplying] = React.useState(false);
  const [previewError, setPreviewError] = React.useState<unknown>(null);

  const pending = report.conflicts.filter((c) => c.status !== "resolved");

  function decisionFor(conflict: MigrationConflict): ConflictDecision {
    const allowed = allowedDecisions(conflict, previewBlocked);
    const selected = decisions[conflict.id];
    if (selected && allowed.includes(selected)) return selected;
    return defaultDecision(conflict, previewBlocked);
  }

  function conflictTypeLabel(type: string): string {
    const normalized = type.trim().toLowerCase();
    const key = `platform.migration.conflictTypes.${normalized}`;
    const translated = label(key);
    if (translated !== key) return translated;
    return type.trim() || label("platform.migration.conflictTypes.other");
  }

  function conflictSummary(conflict: MigrationConflict): string {
    const summary = conflict.summary?.trim();
    if (summary && summary !== conflict.type) return summary;
    const impact = conflict.impact?.trim();
    if (!impact) return "";
    const key = `platform.migration.impacts.${impact}`;
    const translated = label(key);
    return translated !== key ? translated : impact;
  }

  function decisionLabel(decision: ConflictDecision): string {
    switch (decision) {
      case "convert_project":
        return t(($) => $.platform.migration.convertProject);
      case "keep_legacy":
        return t(($) => $.platform.migration.keepLegacy);
      case "promote_member":
        return t(($) => $.platform.migration.promoteMember);
      case "keep_guest":
        return t(($) => $.platform.migration.keepGuest);
    }
  }

  function failureLabel(failure: ResolveFailure): string {
    const conflict = report.conflicts.find((c) => c.id === failure.conflictId);
    if (!conflict) return failure.conflictId || t(($) => $.common.unknown);
    return conflictObjectName(conflict) || conflict.id;
  }

  function failureReason(failure: ResolveFailure): string {
    const key = tenantErrorKey(failure.code);
    if (key) {
      const translated = label(key);
      if (translated !== key) return translated;
    }
    return failure.error || failure.code || t(($) => $.common.error);
  }

  function reportFailures(failures: ResolveFailure[]) {
    setResolveFailures(failures);
    toast.error(
      failures.map((failure) => `${failureLabel(failure)}: ${failureReason(failure)}`).join("\n"),
    );
  }

  async function handleResolve() {
    setError(null);
    setResolveFailures([]);
    const items = pending.map((conflict) => ({
      conflict_id: conflict.id,
      decision: decisionFor(conflict),
      expected_hash: conflict.hash,
    }));
    if (items.length === 0) return;
    try {
      const result = await resolve.mutateAsync(items);
      const failures = failuresFromItems(result.items);
      if (failures.length > 0) {
        reportFailures(failures);
      } else {
        toast.success(t(($) => $.platform.migration.resolveSuccess));
        setDecisions({});
      }
    } catch (err) {
      const failures = failuresFromItems(failureItemsFromError(err));
      if (failures.length > 0) {
        reportFailures(failures);
      } else {
        setError(err);
      }
    }
  }

  async function handlePreview(conflict: MigrationConflict) {
    if (!conflict.workspace_id || !conflict.project_id) return;
    setPreviewError(null);
    setPreviewLoading(conflict.id);
    try {
      const data = await tenantWorkspaceApi.previewAccessConversion(
        conflict.workspace_id,
        conflict.project_id,
      );
      if (data.self_grant_blocked) {
        setPreviewBlocked((prev) => new Set(prev).add(conflict.id));
        setDecisions((prev) => ({ ...prev, [conflict.id]: "keep_legacy" }));
      }
      setPreview({ conflict, data });
    } catch (err) {
      setPreviewError(err);
    } finally {
      setPreviewLoading(null);
    }
  }

  async function handleConfirmPreview() {
    if (!preview?.conflict.workspace_id || !preview.conflict.project_id) return;
    setApplying(true);
    setPreviewError(null);
    try {
      await tenantWorkspaceApi.applyAccessConversion(
        preview.conflict.workspace_id,
        preview.conflict.project_id,
        preview.data.expected_hash || preview.conflict.hash,
      );
      toast.success(t(($) => $.workspace.conversionApplied));
      setPreview(null);
    } catch (err) {
      setPreviewError(err);
    } finally {
      setApplying(false);
    }
  }

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-3">
        {report.readiness.ready_for_tenant_mode ? (
          <Badge variant="success">
            <CheckCircle2 />
            {t(($) => $.platform.migration.ready)}
          </Badge>
        ) : (
          <Badge variant="warning">
            <AlertCircle />
            {t(($) => $.platform.migration.notReady)}
          </Badge>
        )}
        <span className="text-body text-muted-foreground">
          {t(($) => $.platform.migration.pendingProjects)}: {report.pending_project_count}
        </span>
        <span className="text-body text-muted-foreground">
          {t(($) => $.platform.migration.pendingGuests)}: {report.pending_guest_count}
        </span>
      </div>
      {report.readiness.blockers.length > 0 ? (
        <Alert variant="destructive">
          <AlertCircle />
          <AlertTitle>{t(($) => $.platform.migration.blockers)}</AlertTitle>
          <AlertDescription>
            <ul className="list-disc pl-4">
              {report.readiness.blockers.map((blocker) => (
                <li key={blocker}>{blocker}</li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      ) : null}
      {previewError ? (
        <Alert variant="destructive">
          <AlertDescription>{errorText(previewError)}</AlertDescription>
        </Alert>
      ) : null}
      {resolveFailures.length > 0 ? (
        <Alert variant="destructive">
          <AlertCircle />
          <AlertTitle>{t(($) => $.platform.migration.resolveFailuresTitle)}</AlertTitle>
          <AlertDescription>
            <ul className="list-disc pl-4">
              {resolveFailures.map((failure, index) => (
                <li key={`${failure.conflictId}-${index}`}>
                  <span className="font-medium">{failureLabel(failure)}</span>
                  {": "}
                  <span>{failureReason(failure)}</span>
                </li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      ) : null}
      {report.conflicts.length === 0 ? (
        <EmptyBlock title={t(($) => $.platform.migration.empty)} />
      ) : (
        <>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t(($) => $.platform.migration.type)}</TableHead>
                <TableHead>{t(($) => $.common.name)}</TableHead>
                <TableHead>{t(($) => $.common.status)}</TableHead>
                <TableHead>{t(($) => $.platform.migration.decision)}</TableHead>
                <TableHead className="text-right">{t(($) => $.common.actions)}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {report.conflicts.map((conflict) => {
                const kind = conflictKind(conflict);
                const resolved = conflict.status === "resolved";
                const blocked = isSelfGrantBlocked(conflict, previewBlocked);
                const allowed = allowedDecisions(conflict, previewBlocked);
                const optionList = baseDecisions(kind);
                const targetName = conflictObjectName(conflict);
                const summary = conflictSummary(conflict);
                return (
                  <TableRow key={conflict.id}>
                    <TableCell>
                      <Badge variant={KIND_BADGE_VARIANT[kind]}>
                        {conflictTypeLabel(conflict.type)}
                      </Badge>
                      {blocked ? (
                        <div className="mt-1 text-caption text-warning">
                          {t(($) => $.platform.migration.selfGrantBlocked)}
                        </div>
                      ) : null}
                    </TableCell>
                    <TableCell>
                      <div className="font-medium">{targetName}</div>
                      {summary ? (
                        <div className="text-caption text-muted-foreground">{summary}</div>
                      ) : null}
                    </TableCell>
                    <TableCell>
                      <Badge variant={resolved ? "success" : "warning"}>
                        {conflictStatusLabel(conflict.status, t)}
                      </Badge>
                    </TableCell>
                    <TableCell>
                      {resolved ? (
                        "—"
                      ) : (
                        <div className="flex flex-col gap-1">
                          <Select
                            items={optionList.map((value) => ({
                              value,
                              label: decisionLabel(value),
                            }))}
                            value={decisionFor(conflict)}
                            onValueChange={(value) => {
                              const next = String(value) as ConflictDecision;
                              if (!allowed.includes(next)) return;
                              setDecisions((prev) => ({
                                ...prev,
                                [conflict.id]: next,
                              }));
                            }}
                          >
                            <SelectTrigger className="w-56" aria-label={t(($) => $.platform.migration.decision)}>
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {optionList.map((value) => (
                                <SelectItem
                                  key={value}
                                  value={value}
                                  disabled={!allowed.includes(value)}
                                >
                                  {decisionLabel(value)}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                          {optionList.length === 1 ? (
                            <span className="text-caption text-muted-foreground">
                              {t(($) => $.platform.migration.keepLegacyOnly)}
                            </span>
                          ) : null}
                        </div>
                      )}
                    </TableCell>
                    <TableCell className="text-right">
                      {!resolved && !platform && kind === "project" && conflict.workspace_id && conflict.project_id ? (
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => void handlePreview(conflict)}
                          disabled={previewLoading === conflict.id}
                        >
                          {previewLoading === conflict.id ? <InlineSpinner /> : <Eye />}
                          {t(($) => $.platform.migration.preview)}
                        </Button>
                      ) : null}
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
          {pending.length > 0 ? (
            <div className="flex justify-end">
              <Button onClick={handleResolve} disabled={resolve.isPending}>
                {resolve.isPending ? <InlineSpinner /> : null}
                {t(($) => $.platform.migration.resolveSelected)}
              </Button>
            </div>
          ) : null}
          {error ? (
            <Alert variant="destructive">
              <AlertDescription>{errorText(error)}</AlertDescription>
            </Alert>
          ) : null}
        </>
      )}

      <Dialog open={!!preview} onOpenChange={(open) => !open && setPreview(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.platform.migration.previewTitle)}</DialogTitle>
            <DialogDescription>
              {preview?.conflict.project_title ?? preview?.conflict.project_id}
            </DialogDescription>
          </DialogHeader>
          {preview ? (
            <div className="flex flex-col gap-3 text-body">
              {preview.data.self_grant_blocked ? (
                <Alert variant="destructive">
                  <AlertCircle />
                  <AlertDescription>{t(($) => $.platform.migration.selfGrantBlocked)}</AlertDescription>
                </Alert>
              ) : null}
              <div>
                <div className="text-label font-medium">{t(($) => $.platform.migration.willAdd)}</div>
                {preview.data.will_add.length === 0 ? (
                  <p className="text-muted-foreground">—</p>
                ) : (
                  <ul className="list-disc pl-4">
                    {preview.data.will_add.map((m) => (
                      <li key={m.user_id}>{m.name || m.email || m.user_id}</li>
                    ))}
                  </ul>
                )}
              </div>
              <div>
                <div className="text-label font-medium">{t(($) => $.platform.migration.willRemove)}</div>
                {preview.data.will_remove.length === 0 ? (
                  <p className="text-muted-foreground">—</p>
                ) : (
                  <ul className="list-disc pl-4">
                    {preview.data.will_remove.map((m) => (
                      <li key={m.user_id}>{m.name || m.email || m.user_id}</li>
                    ))}
                  </ul>
                )}
              </div>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.tenant.batchConfirmDesc)}
              </p>
            </div>
          ) : null}
          <DialogFooter>
            <Button variant="outline" onClick={() => setPreview(null)}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button
              onClick={handleConfirmPreview}
              disabled={applying || preview?.data.self_grant_blocked}
            >
              {applying ? <InlineSpinner /> : null}
              {t(($) => $.platform.migration.confirmApply)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
