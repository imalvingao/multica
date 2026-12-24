"use client";

import * as React from "react";
import { toast } from "sonner";
import { AlertCircle, CheckCircle2, Eye } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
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
import { tenantWorkspaceApi, type AccessConversionPreview } from "@multica/core/tenant/api";
import { useResolveMigrationConflicts } from "@multica/core/tenant/mutations";
import type { ConflictDecision, MigrationConflict, MigrationReport } from "@multica/core/tenant/schema";
import { useT } from "../i18n";
import {
  EmptyBlock,
  InlineSpinner,
  useTenantErrorText,
} from "./shared";

type ConflictKind = "project" | "guest";

function conflictKind(conflict: MigrationConflict): ConflictKind {
  if (conflict.project_id) return "project";
  if (conflict.user_id) return "guest";
  if (conflict.type.toLowerCase().includes("guest") || conflict.type.toLowerCase().includes("restricted")) {
    return "guest";
  }
  return "project";
}

function defaultDecision(kind: ConflictKind): ConflictDecision {
  return kind === "project" ? "convert_project" : "promote_member";
}

function conflictStatusLabel(
  status: string,
  t: ReturnType<typeof useT<"tenant">>["t"],
): string {
  return status === "resolved" ? t(($) => $.status.conflict.resolved) : t(($) => $.status.conflict.pending_confirmation);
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
  const errorText = useTenantErrorText();
  const resolve = useResolveMigrationConflicts(tenantId, platform);
  const [decisions, setDecisions] = React.useState<Record<string, ConflictDecision>>({});
  const [error, setError] = React.useState<unknown>(null);
  const [preview, setPreview] = React.useState<{
    conflict: MigrationConflict;
    data: AccessConversionPreview;
  } | null>(null);
  const [previewLoading, setPreviewLoading] = React.useState<string | null>(null);
  const [applying, setApplying] = React.useState(false);
  const [previewError, setPreviewError] = React.useState<unknown>(null);

  const pending = report.conflicts.filter((c) => c.status !== "resolved");

  function decisionFor(conflict: MigrationConflict): ConflictDecision {
    return decisions[conflict.id] ?? defaultDecision(conflictKind(conflict));
  }

  async function handleResolve() {
    setError(null);
    const items = pending.map((conflict) => ({
      conflict_id: conflict.id,
      decision: decisionFor(conflict),
      expected_hash: conflict.hash,
    }));
    if (items.length === 0) return;
    try {
      const result = await resolve.mutateAsync(items);
      const failures = result.items.filter((item) => item.error || item.code);
      if (failures.length > 0) {
        toast.error(failures[0]?.error || failures[0]?.code || t(($) => $.common.error));
      } else {
        toast.success(t(($) => $.platform.migration.resolveSuccess));
        setDecisions({});
      }
    } catch (err) {
      setError(err);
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
                const targetName =
                  kind === "project"
                    ? `${conflict.project_title ?? conflict.project_id ?? ""}${conflict.workspace_name ? ` · ${conflict.workspace_name}` : ""}`
                    : `${conflict.user_name ?? ""} ${conflict.user_email ?? ""}`.trim() || conflict.user_id || "";
                return (
                  <TableRow key={conflict.id}>
                    <TableCell>
                      <Badge variant={kind === "project" ? "info" : "warning"}>
                        {kind === "project"
                          ? t(($) => $.scope.project)
                          : t(($) => $.roles.restricted)}
                      </Badge>
                      {conflict.self_grant_blocked ? (
                        <div className="mt-1 text-caption text-warning">
                          {t(($) => $.platform.migration.selfGrantBlocked)}
                        </div>
                      ) : null}
                    </TableCell>
                    <TableCell>
                      <div className="font-medium">{targetName}</div>
                      {conflict.summary ? (
                        <div className="text-caption text-muted-foreground">{conflict.summary}</div>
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
                        <Select
                          items={
                            kind === "project"
                              ? [
                                  {
                                    value: "convert_project",
                                    label: t(($) => $.platform.migration.convertProject),
                                  },
                                  {
                                    value: "keep_legacy",
                                    label: t(($) => $.platform.migration.keepLegacy),
                                  },
                                ]
                              : [
                                  {
                                    value: "promote_member",
                                    label: t(($) => $.platform.migration.promoteMember),
                                  },
                                  {
                                    value: "keep_guest",
                                    label: t(($) => $.platform.migration.keepGuest),
                                  },
                                ]
                          }
                          value={decisionFor(conflict)}
                          onValueChange={(value) =>
                            setDecisions((prev) => ({
                              ...prev,
                              [conflict.id]: String(value) as ConflictDecision,
                            }))
                          }
                        >
                          <SelectTrigger className="w-56" aria-label={t(($) => $.platform.migration.decision)}>
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {kind === "project" ? (
                              <>
                                <SelectItem value="convert_project">
                                  {t(($) => $.platform.migration.convertProject)}
                                </SelectItem>
                                <SelectItem value="keep_legacy">
                                  {t(($) => $.platform.migration.keepLegacy)}
                                </SelectItem>
                              </>
                            ) : (
                              <>
                                <SelectItem value="promote_member">
                                  {t(($) => $.platform.migration.promoteMember)}
                                </SelectItem>
                                <SelectItem value="keep_guest">
                                  {t(($) => $.platform.migration.keepGuest)}
                                </SelectItem>
                              </>
                            )}
                          </SelectContent>
                        </Select>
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
