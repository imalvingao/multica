"use client";

import { useEffect, useRef, useState } from "react";
import { toast } from "sonner";
import { Loader2 } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  useCollabMutations,
  validateAttachmentFile,
  type CollabScope,
  type SolutionType,
} from "@multica/core/collab/t08";
import { useT } from "../../../i18n";
import {
  isCompleteCollabWriteScope,
  useCollabClient,
  useCollabScope,
  useCollabWriteScopeState,
} from "../api-context";
import { useCollabErrorMessage } from "../errors";
import { CollabNotice } from "./collab-ui";

interface UploadTarget {
  scope: CollabScope;
  workspaceId: string;
  tenantId: string;
  epicId: string;
  requirementId: string;
}

type UploadContextCheck =
  | { valid: true }
  | { valid: false; message: string | null };

export function UploadSolutionDialog({
  open,
  onOpenChange,
  epicId,
  requirementId,
  defaultType = "product",
  epicArchived = false,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  epicId: string;
  requirementId?: string | null;
  defaultType?: SolutionType;
  epicArchived?: boolean;
}) {
  const { t } = useT("collab_t08");
  const client = useCollabClient();
  const scope = useCollabScope();
  const writeScopeState = useCollabWriteScopeState();
  const writeScope = writeScopeState.scope;
  const writeScopeRef = useRef(writeScopeState);
  writeScopeRef.current = writeScopeState;
  const epicStateRef = useRef({
    epicId,
    requirementId: requirementId ?? "",
    epicArchived,
  });
  epicStateRef.current = {
    epicId,
    requirementId: requirementId ?? "",
    epicArchived,
  };
  const openRef = useRef(open);
  openRef.current = open;
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);
  const errorMessage = useCollabErrorMessage();
  const { createSolution } = useCollabMutations(client, scope);
  const fileInputRef = useRef<HTMLInputElement>(null);

  const [type, setType] = useState<SolutionType>(defaultType);
  // The dialog stays mounted while closed, so opening it from a type group
  // must re-apply the requested default type.
  useEffect(() => {
    if (open) setType(defaultType);
  }, [open, defaultType]);
  const [no, setNo] = useState("");
  const [tag, setTag] = useState("");
  const [reason, setReason] = useState("");
  const [file, setFile] = useState<File | null>(null);
  const [fileError, setFileError] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const scopeReady =
    writeScopeState.ready &&
    isCompleteCollabWriteScope(writeScope, writeScopeState.workspaceId);
  const blockedReason = epicArchived
    ? t(($) => $.solutions.upload_epic_archived)
    : !scopeReady
      ? t(($) => $.scope.write_unavailable)
      : null;

  const currentUploadTarget = (): UploadTarget | null => {
    const current = writeScopeRef.current;
    if (
      !current.ready ||
      !isCompleteCollabWriteScope(current.scope, current.workspaceId)
    ) {
      return null;
    }
    const tenantId = current.scope.tenant_id;
    if (typeof tenantId !== "string" || !tenantId.trim()) return null;
    const epic = epicStateRef.current;
    return {
      scope: {
        kind: "workspace",
        workspace_id: current.workspaceId,
        tenant_id: tenantId,
      },
      workspaceId: current.workspaceId,
      tenantId,
      epicId: epic.epicId,
      requirementId: epic.requirementId,
    };
  };

  const checkUploadContext = (target: UploadTarget): UploadContextCheck => {
    if (!mountedRef.current || !openRef.current) {
      return { valid: false, message: null };
    }
    const current = writeScopeRef.current;
    const epic = epicStateRef.current;
    if (
      !current.ready ||
      current.workspaceId !== target.workspaceId ||
      !isCompleteCollabWriteScope(current.scope, target.workspaceId) ||
      current.scope.tenant_id !== target.tenantId ||
      epic.epicId !== target.epicId ||
      epic.requirementId !== target.requirementId
    ) {
      return { valid: false, message: t(($) => $.scope.write_unavailable) };
    }
    if (epic.epicArchived) {
      return { valid: false, message: t(($) => $.solutions.upload_epic_archived) };
    }
    return { valid: true };
  };

  const fileErrorText = (reasonCode: "too_large" | "svg" | "empty"): string => {
    if (reasonCode === "too_large") return t(($) => $.upload.file_too_large);
    if (reasonCode === "svg") return t(($) => $.upload.file_svg_denied);
    return t(($) => $.upload.file_empty);
  };

  const reset = () => {
    setType(defaultType);
    setNo("");
    setTag("");
    setReason("");
    setFile(null);
    setFileError(null);
    setError(null);
    if (fileInputRef.current) fileInputRef.current.value = "";
  };

  const close = (next: boolean) => {
    if (submitting) return;
    if (!next) reset();
    onOpenChange(next);
  };

  const onPickFile = (picked: File | null) => {
    setFileError(null);
    if (!picked) {
      setFile(null);
      return;
    }
    const check = validateAttachmentFile(picked);
    if (!check.ok) {
      setFile(null);
      setFileError(fileErrorText(check.reason));
      if (fileInputRef.current) fileInputRef.current.value = "";
      return;
    }
    setFile(picked);
  };

  const submit = async () => {
    const target = currentUploadTarget();
    if (!target) {
      setError(t(($) => $.scope.write_unavailable));
      return;
    }
    const startCheck = checkUploadContext(target);
    if (!startCheck.valid) {
      if (startCheck.message) setError(startCheck.message);
      return;
    }
    const trimmedNo = no.trim();
    const trimmedTag = tag.trim();
    const trimmedReason = reason.trim();
    if (!trimmedNo) {
      setError(t(($) => $.upload.no_required));
      return;
    }
    if (!trimmedTag) {
      setError(t(($) => $.upload.tag_required));
      return;
    }
    if (!trimmedReason) {
      setError(t(($) => $.upload.reason_required));
      return;
    }
    if (file) {
      const check = validateAttachmentFile(file);
      if (!check.ok) {
        setFileError(fileErrorText(check.reason));
        return;
      }
      if (!requirementId) {
        setError(t(($) => $.upload.requirement_missing));
        return;
      }
    }
    setError(null);
    setSubmitting(true);
    try {
      let fileId: string | null = null;
      if (file) {
        const blockedBeforeUpload = checkUploadContext(target);
        if (!blockedBeforeUpload.valid) {
          if (blockedBeforeUpload.message) setError(blockedBeforeUpload.message);
          return;
        }
        const attachment = await client.uploadAttachment(
          file,
          target.scope,
          target.requirementId,
        );
        fileId = attachment.id;
      }
      const blockedBeforeCreate = checkUploadContext(target);
      if (!blockedBeforeCreate.valid) {
        if (blockedBeforeCreate.message) setError(blockedBeforeCreate.message);
        return;
      }
      await createSolution.mutateAsync({
        scope: target.scope,
        epic: target.epicId,
        type,
        no: trimmedNo,
        tag: trimmedTag,
        reason: trimmedReason,
        file: fileId,
      });
      if (mountedRef.current) {
        toast.success(t(($) => $.upload.created));
        reset();
        onOpenChange(false);
      }
    } catch (err) {
      if (mountedRef.current) {
        setError(errorMessage(err) || t(($) => $.upload.error_fallback));
      }
    } finally {
      if (mountedRef.current) setSubmitting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="sm:max-w-md" showCloseButton>
        <DialogHeader>
          <DialogTitle>{t(($) => $.upload.title)}</DialogTitle>
          <DialogDescription>{t(($) => $.upload.description)}</DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-3">
          {blockedReason ? <CollabNotice message={blockedReason} /> : null}
          <div className="grid grid-cols-2 gap-3">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-upload-type">{t(($) => $.upload.type_label)}</Label>
              <select
                id="collab-upload-type"
                className="h-8 w-full rounded-md border border-input bg-transparent px-2 text-body outline-none focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring"
                value={type}
                onChange={(e) => setType(e.target.value === "tech" ? "tech" : "product")}
                disabled={submitting}
              >
                <option value="product">{t(($) => $.solutions.product)}</option>
                <option value="tech">{t(($) => $.solutions.tech)}</option>
              </select>
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-upload-no">{t(($) => $.upload.no_label)}</Label>
              <Input
                id="collab-upload-no"
                value={no}
                onChange={(e) => setNo(e.target.value)}
                placeholder={t(($) => $.upload.no_placeholder)}
                disabled={submitting}
              />
            </div>
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-upload-tag">{t(($) => $.upload.tag_label)}</Label>
            <Input
              id="collab-upload-tag"
              value={tag}
              onChange={(e) => setTag(e.target.value)}
              placeholder={t(($) => $.upload.tag_placeholder)}
              disabled={submitting}
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-upload-reason">{t(($) => $.upload.reason_label)}</Label>
            <Textarea
              id="collab-upload-reason"
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder={t(($) => $.upload.reason_placeholder)}
              disabled={submitting}
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-upload-file">{t(($) => $.upload.file_label)}</Label>
            <input
              ref={fileInputRef}
              id="collab-upload-file"
              type="file"
              className="text-caption"
              onChange={(e) => onPickFile(e.target.files?.[0] ?? null)}
              disabled={submitting}
            />
            <p className="text-caption text-muted-foreground">
              {t(($) => $.upload.file_hint)}
            </p>
            {fileError ? (
              <p role="alert" className="text-caption text-destructive">
                {fileError}
              </p>
            ) : null}
          </div>

          {error ? (
            <Alert variant="destructive">
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          ) : null}
        </div>

        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => close(false)} disabled={submitting}>
            {t(($) => $.upload.cancel)}
          </Button>
          <Button
            type="button"
            onClick={() => void submit()}
            disabled={submitting || !!blockedReason}
          >
            {submitting ? (
              <>
                <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                {t(($) => $.upload.submitting)}
              </>
            ) : (
              t(($) => $.upload.submit)
            )}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
