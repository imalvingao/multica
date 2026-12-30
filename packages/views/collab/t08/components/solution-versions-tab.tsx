"use client";

import { getActiveLocale } from "../../../i18n/locale-state";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  ArrowUpCircle,
  Archive,
  Download,
  Loader2,
  Paperclip,
  Upload,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Badge } from "@multica/ui/components/ui/badge";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { useCurrentMember } from "@multica/core/permissions";
import { useWorkspaceId } from "@multica/core/hooks";
import { memberListOptions } from "@multica/core/workspace/queries";
import {
  canCollabAction,
  epicSolutionsOptions,
  toCollabError,
  useCollabMutations,
  type SolutionType,
  type SolutionVersion,
} from "@multica/core/collab/t08";
import { useT } from "../../../i18n";
import {
  useCollabClient,
  useCollabScope,
  useCollabWriteScopeState,
} from "../api-context";
import { useCollabErrorMessage } from "../errors";
import {
  CollabErrorState,
  CollabNotice,
  StaleNotice,
  memberName,
  staleMessage,
  useSolutionTypeLabel,
} from "./collab-ui";
import { UploadSolutionDialog } from "./upload-solution-dialog";
import { ActivateSolutionDialog } from "./activate-solution-dialog";

function formatBytes(size: number | null): string | null {
  if (size === null || !Number.isFinite(size)) return null;
  if (size < 1024) return `${size} B`;
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`;
  return `${(size / (1024 * 1024)).toFixed(1)} MB`;
}

function formatDateTime(value: string | null): string | null {
  if (!value) return null;
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return null;
  try {
    return new Intl.DateTimeFormat(getActiveLocale(), {
      dateStyle: "medium",
      timeStyle: "short",
    }).format(d);
  } catch {
    return value;
  }
}

export function SolutionVersionsTab({
  epicId,
  requirementId,
  epicArchived = false,
  onReload,
}: {
  epicId: string;
  requirementId?: string | null;
  epicArchived?: boolean;
  onReload?: () => void;
}) {
  const { t } = useT("collab_t08");
  const wsId = useWorkspaceId();
  const client = useCollabClient();
  const scope = useCollabScope();
  const writeScopeState = useCollabWriteScopeState();
  const writeScope = writeScopeState.scope;
  const errorMessage = useCollabErrorMessage();
  const { userId, role } = useCurrentMember(wsId);
  const typeLabel = useSolutionTypeLabel();
  const { archiveSolution } = useCollabMutations(client, writeScope);

  const solutionsQuery = useQuery(epicSolutionsOptions(client, scope, epicId));
  const membersQuery = useQuery(memberListOptions(wsId));
  const members = membersQuery.data;
  const ctx = { userId, role };

  const [uploadOpen, setUploadOpen] = useState(false);
  const [uploadType, setUploadType] = useState<SolutionType>("product");
  const [activateTarget, setActivateTarget] = useState<SolutionVersion | null>(null);
  const [archiveTarget, setArchiveTarget] = useState<SolutionVersion | null>(null);
  const [archiveError, setArchiveError] = useState<string | null>(null);
  const [downloadingId, setDownloadingId] = useState<string | null>(null);

  const uploadDecision = canCollabAction(undefined, "solution.create", ctx);
  const uploadBlockReason = epicArchived
    ? t(($) => $.solutions.upload_epic_archived)
    : !uploadDecision.allowed
      ? t(($) => $.solutions.upload_denied)
      : !writeScopeState.ready
        ? t(($) => $.scope.write_unavailable)
        : null;
  const canOpenUpload = uploadBlockReason === null;
  const archiving = archiveSolution.isPending;

  const grouped = useMemo(() => {
    const items = solutionsQuery.data?.items ?? [];
    const byType: Record<SolutionType, SolutionVersion[]> = { product: [], tech: [] };
    for (const item of items) {
      if (item.type === "product" || item.type === "tech") byType[item.type].push(item);
    }
    return byType;
  }, [solutionsQuery.data]);

  const reloadAll = () => {
    void solutionsQuery.refetch();
    onReload?.();
  };

  const openUpload = (type: SolutionType) => {
    if (!canOpenUpload) return;
    setUploadType(type);
    setUploadOpen(true);
  };

  const download = async (sol: SolutionVersion) => {
    if (!sol.fileId) return;
    setDownloadingId(sol.id);
    try {
      const blob = await client.downloadAttachment(sol.fileId);
      if (typeof URL !== "undefined" && typeof URL.createObjectURL === "function") {
        const url = URL.createObjectURL(blob);
        try {
          const a = document.createElement("a");
          a.href = url;
          a.download = sol.fileName ?? `${sol.type}-${sol.no}`;
          document.body.appendChild(a);
          a.click();
          a.remove();
        } finally {
          URL.revokeObjectURL(url);
        }
      }
    } catch (err) {
      toast.error(errorMessage(err) || t(($) => $.solutions.download_failed));
    } finally {
      setDownloadingId(null);
    }
  };

  const confirmArchive = async () => {
    if (!archiveTarget) return;
    if (!writeScopeState.ready) {
      setArchiveError(t(($) => $.scope.write_unavailable));
      return;
    }
    setArchiveError(null);
    try {
      await archiveSolution.mutateAsync({
        id: archiveTarget.id,
        rev: archiveTarget.rev,
        epicId,
      });
      toast.success(t(($) => $.solutions.archive_success));
      setArchiveTarget(null);
    } catch (err) {
      const code = toCollabError(err).code;
      setArchiveError(
        code === "REV_CONFLICT"
          ? t(($) => $.solutions.archive_conflict)
          : code === "INVALID_EDGE"
            ? t(($) => $.solutions.archive_invalid_edge)
            : errorMessage(err) || t(($) => $.solutions.archive_error_fallback),
      );
    }
  };

  if (solutionsQuery.isLoading) {
    return (
      <div className="flex flex-col gap-2">
        {[0, 1].map((i) => (
          <Skeleton key={i} className="h-24 w-full rounded-lg" />
        ))}
      </div>
    );
  }

  if (solutionsQuery.isError) {
    return (
      <CollabErrorState
        title={t(($) => $.solutions.load_error_title)}
        description={errorMessage(solutionsQuery.error)}
        onRetry={reloadAll}
        retryLabel={t(($) => $.solutions.retry)}
      />
    );
  }

  const total = grouped.product.length + grouped.tech.length;

  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between gap-2">
        <p className="text-caption text-muted-foreground">
          {t(($) => $.solutions.count_hint, { total: String(total) })}
        </p>
        {canOpenUpload ? (
          <Button type="button" size="sm" onClick={() => openUpload("product")}>
            <Upload className="size-3.5" />
            {t(($) => $.solutions.upload)}
          </Button>
        ) : (
          <Tooltip>
            <TooltipTrigger render={<span className="inline-flex" />}>
              <Button type="button" size="sm" disabled>
                <Upload className="size-3.5" />
                {t(($) => $.solutions.upload)}
              </Button>
            </TooltipTrigger>
            <TooltipContent>{uploadBlockReason}</TooltipContent>
          </Tooltip>
        )}
      </div>

      {!writeScopeState.ready ? (
        <CollabNotice message={t(($) => $.scope.write_unavailable)} />
      ) : epicArchived ? (
        <CollabNotice message={t(($) => $.solutions.upload_epic_archived)} />
      ) : null}

      {total === 0 ? (
        <div className="rounded-lg border border-dashed border-border px-4 py-8 text-center">
          <p className="text-body font-medium">{t(($) => $.solutions.empty_title)}</p>
          <p className="mt-1 text-caption text-muted-foreground">
            {t(($) => $.solutions.empty_desc)}
          </p>
        </div>
      ) : (
        (["product", "tech"] as const).map((type) => {
          const versions = grouped[type];
          return (
            <section
              key={type}
              aria-label={typeLabel(type)}
              className="flex flex-col gap-2"
            >
              <div className="flex items-center justify-between gap-2">
                <h3 className="text-body font-medium">{typeLabel(type)}</h3>
                {uploadDecision.allowed ? (
                  canOpenUpload ? (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() => openUpload(type)}
                    >
                      <Upload className="size-3.5" />
                      {t(($) => $.solutions.upload_type, { type: typeLabel(type) })}
                    </Button>
                  ) : (
                    <Tooltip>
                      <TooltipTrigger render={<span className="inline-flex" />}>
                        <Button type="button" size="sm" variant="ghost" disabled>
                          <Upload className="size-3.5" />
                          {t(($) => $.solutions.upload_type, { type: typeLabel(type) })}
                        </Button>
                      </TooltipTrigger>
                      <TooltipContent>{uploadBlockReason}</TooltipContent>
                    </Tooltip>
                  )
                ) : null}
              </div>
              {versions.length === 0 ? (
                <p className="rounded-lg border border-dashed border-border px-3 py-4 text-caption text-muted-foreground">
                  {t(($) => $.solutions.type_empty, { type: typeLabel(type) })}
                </p>
              ) : (
                <ul className="flex flex-col gap-2">
                  {versions.map((sol) => {
                    const canActivate = canCollabAction(
                      sol.allowedActions,
                      "solution.update",
                      ctx,
                    ).allowed;
                    const canArchive = canCollabAction(
                      sol.allowedActions,
                      "solution.archive",
                      ctx,
                    ).allowed;
                    const creator = memberName(members, sol.createdBy);
                    const created = formatDateTime(sol.createdAt);
                    const fileSize = formatBytes(sol.fileSize);
                    const activateDisabled =
                      sol.active || !canActivate || !writeScopeState.ready;
                    // The server archives only unactivated drafts: active,
                    // archived, and previously activated versions (including
                    // records whose activation fields are populated) are
                    // rejected with INVALID_EDGE.
                    const archivable =
                      sol.state !== "archived" &&
                      !sol.archivedAt &&
                      !sol.active &&
                      sol.state !== "active" &&
                      !sol.activatedAt &&
                      !sol.activatedBy &&
                      !sol.activationReason;
                    const archiveDisabled = !canArchive || !writeScopeState.ready;

                    const activateButton = (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={activateDisabled}
                        onClick={() => setActivateTarget(sol)}
                      >
                        <ArrowUpCircle className="size-3.5" />
                        {t(($) => $.solutions.activate)}
                      </Button>
                    );
                    const archiveButton = (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={archiveDisabled}
                        onClick={() => {
                          setArchiveError(null);
                          setArchiveTarget(sol);
                        }}
                      >
                        <Archive className="size-3.5" />
                        {t(($) => $.solutions.archive)}
                      </Button>
                    );

                    return (
                      <li
                        key={sol.id}
                        className="rounded-lg border border-border bg-card p-3"
                      >
                        <div className="flex flex-wrap items-start gap-2">
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="text-body font-medium tabular-nums">
                                {t(($) => $.solutions.version_no, { no: sol.no })}
                              </span>
                              {sol.tag ? (
                                <Badge variant="outline" size="sm">
                                  {sol.tag}
                                </Badge>
                              ) : null}
                              {sol.active ? (
                                <Badge variant="default" size="sm">
                                  {t(($) => $.solutions.active_badge)}
                                </Badge>
                              ) : null}
                            </div>
                            {sol.reason ? (
                              <p className="mt-1 whitespace-pre-wrap text-caption text-foreground">
                                <span className="text-muted-foreground">
                                  {t(($) => $.solutions.change_note)}:
                                </span>{" "}
                                {sol.reason}
                              </p>
                            ) : null}
                            <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-caption text-muted-foreground">
                              {creator ? (
                                <span>
                                  {t(($) => $.solutions.created_by)}: {creator}
                                </span>
                              ) : null}
                              {created ? (
                                <span>
                                  {t(($) => $.solutions.created_at)}: {created}
                                </span>
                              ) : null}
                              {sol.fileId ? (
                                <span className="inline-flex items-center gap-1">
                                  <Paperclip className="size-3" />
                                  {sol.fileName ?? t(($) => $.solutions.file_unnamed)}
                                  {fileSize ? ` (${fileSize})` : ""}
                                </span>
                              ) : (
                                <span>{t(($) => $.solutions.file_missing)}</span>
                              )}
                            </div>
                          </div>
                          <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                            {sol.fileId ? (
                              <Button
                                type="button"
                                size="sm"
                                variant="ghost"
                                disabled={downloadingId === sol.id}
                                onClick={() => void download(sol)}
                              >
                                {downloadingId === sol.id ? (
                                  <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                                ) : (
                                  <Download className="size-3.5" />
                                )}
                                {t(($) => $.solutions.download)}
                              </Button>
                            ) : null}
                            {!sol.active ? (
                              canActivate ? (
                                activateButton
                              ) : (
                                <Tooltip>
                                  <TooltipTrigger render={<span className="inline-flex" />}>
                                    {activateButton}
                                  </TooltipTrigger>
                                  <TooltipContent>
                                    {!writeScopeState.ready
                                      ? t(($) => $.scope.write_unavailable)
                                      : t(($) => $.solutions.activate_denied)}
                                  </TooltipContent>
                                </Tooltip>
                              )
                            ) : null}
                            {archivable ? (
                              canArchive ? (
                                archiveButton
                              ) : (
                                <Tooltip>
                                  <TooltipTrigger render={<span className="inline-flex" />}>
                                    {archiveButton}
                                  </TooltipTrigger>
                                  <TooltipContent>
                                    {!writeScopeState.ready
                                      ? t(($) => $.scope.write_unavailable)
                                      : t(($) => $.solutions.archive_denied)}
                                  </TooltipContent>
                                </Tooltip>
                              )
                            ) : null}
                          </div>
                        </div>

                        {sol.stale ? (
                          <div className="mt-2">
                            <StaleNotice
                              message={staleMessage(
                                sol.staleReason,
                                t(($) => $.solutions.stale_title),
                              )}
                              hint={t(($) => $.solutions.stale_hint)}
                            />
                          </div>
                        ) : null}
                      </li>
                    );
                  })}
                </ul>
              )}
            </section>
          );
        })
      )}

      <UploadSolutionDialog
        open={uploadOpen}
        onOpenChange={setUploadOpen}
        epicId={epicId}
        requirementId={requirementId}
        defaultType={uploadType}
        epicArchived={epicArchived}
      />

      <ActivateSolutionDialog
        open={activateTarget !== null}
        onOpenChange={(open) => {
          if (!open) setActivateTarget(null);
        }}
        solution={activateTarget}
        epicId={epicId}
        onReload={reloadAll}
      />

      <Dialog
        open={archiveTarget !== null}
        onOpenChange={(open) => {
          if (archiving) return;
          if (!open) {
            setArchiveTarget(null);
            setArchiveError(null);
          }
        }}
      >
        <DialogContent className="sm:max-w-md" showCloseButton>
          <DialogHeader>
            <DialogTitle>{t(($) => $.solutions.archive_confirm_title)}</DialogTitle>
            <DialogDescription>
              {t(($) => $.solutions.archive_confirm_desc, {
                version: archiveTarget?.no ?? "",
              })}
            </DialogDescription>
          </DialogHeader>
          {archiveError ? (
            <div role="alert" className="text-caption text-destructive">
              {archiveError}
            </div>
          ) : null}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={archiving}
              onClick={() => {
                setArchiveTarget(null);
                setArchiveError(null);
              }}
            >
              {t(($) => $.solutions.archive_cancel)}
            </Button>
            <Button
              type="button"
              variant="destructive"
              disabled={archiving}
              onClick={() => void confirmArchive()}
            >
              {archiving ? (
                <>
                  <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                  {t(($) => $.solutions.archiving)}
                </>
              ) : (
                t(($) => $.solutions.archive_confirm)
              )}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
