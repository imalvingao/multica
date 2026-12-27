"use client";

import { useRef, useState } from "react";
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
  type SolutionType,
} from "@multica/core/collab";
import { useT } from "../../i18n";
import {
  useCollabClient,
  useCollabScope,
  useCollabWriteScope,
} from "../api-context";
import { useCollabErrorMessage } from "../errors";

export function UploadSolutionDialog({
  open,
  onOpenChange,
  epicId,
  requirementId,
  defaultType = "product",
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  epicId: string;
  requirementId?: string | null;
  defaultType?: SolutionType;
}) {
  const { t } = useT("collab");
  const client = useCollabClient();
  const scope = useCollabScope();
  const writeScope = useCollabWriteScope();
  const errorMessage = useCollabErrorMessage();
  const { createSolution } = useCollabMutations(client, scope);
  const fileInputRef = useRef<HTMLInputElement>(null);

  const [type, setType] = useState<SolutionType>(defaultType);
  const [no, setNo] = useState("");
  const [tag, setTag] = useState("");
  const [reason, setReason] = useState("");
  const [file, setFile] = useState<File | null>(null);
  const [fileError, setFileError] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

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
        const attachment = await client.uploadAttachment(
          file,
          writeScope,
          requirementId ?? "",
        );
        fileId = attachment.id;
      }
      await createSolution.mutateAsync({
        scope: writeScope,
        epic: epicId,
        type,
        no: trimmedNo,
        tag: trimmedTag,
        reason: trimmedReason,
        file: fileId,
      });
      toast.success(t(($) => $.upload.created));
      reset();
      onOpenChange(false);
    } catch (err) {
      setError(errorMessage(err) || t(($) => $.upload.error_fallback));
    } finally {
      setSubmitting(false);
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
          <Button type="button" onClick={() => void submit()} disabled={submitting}>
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
