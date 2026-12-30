"use client";

import { useEffect, useRef, useState } from "react";
import { AlertCircle, RefreshCw } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { toast } from "sonner";
import {
  createIdempotencyKey,
  useDecideHandover,
  type Handover,
  type HandoverAction,
  type HandoverScope,
} from "@multica/core/collab/t10";
import { useT } from "../../i18n";
import { isApiErrorCode, useHandoverErrorText } from "../errors";

export interface HandoverActionDialogProps {
  scope: HandoverScope;
  handover: Handover;
  action: HandoverAction | null;
  onOpenChange: (open: boolean) => void;
  /** Called when the user asks to refresh after a revision conflict. */
  onRefresh?: () => void;
}

const REASON_REQUIRED: ReadonlySet<HandoverAction> = new Set(["reject", "revoke"]);

export function HandoverActionDialog({
  scope,
  handover,
  action,
  onOpenChange,
  onRefresh,
}: HandoverActionDialogProps) {
  const { t } = useT("handovers");
  const errorText = useHandoverErrorText();
  const decide = useDecideHandover(scope);
  const [reason, setReason] = useState("");
  const [localError, setLocalError] = useState<string | null>(null);
  const [serverError, setServerError] = useState<unknown>(null);
  const keyRef = useRef<string>("");

  const open = action !== null;

  useEffect(() => {
    if (!open) return;
    setReason("");
    setLocalError(null);
    setServerError(null);
    keyRef.current = createIdempotencyKey();
  }, [open, action, handover.id, handover.rev]);

  if (!action) return null;

  const requiresReason = REASON_REQUIRED.has(action);
  const isConflict = isApiErrorCode(serverError, "REV_CONFLICT");

  const title =
    action === "accept"
      ? t(($) => $.action_dialog.accept_title)
      : action === "reject"
        ? t(($) => $.action_dialog.reject_title)
        : action === "revoke"
          ? t(($) => $.action_dialog.revoke_title)
          : t(($) => $.action_dialog.remind_title);

  const description =
    action === "accept"
      ? t(($) => $.action_dialog.accept_description)
      : action === "reject"
        ? t(($) => $.action_dialog.reject_description)
        : action === "revoke"
          ? t(($) => $.action_dialog.revoke_description)
          : t(($) => $.action_dialog.remind_description);

  const submitLabel =
    action === "accept"
      ? t(($) => $.action_dialog.submit_accept)
      : action === "reject"
        ? t(($) => $.action_dialog.submit_reject)
        : action === "revoke"
          ? t(($) => $.action_dialog.submit_revoke)
          : t(($) => $.action_dialog.submit_remind);

  const toastMessage =
    action === "accept"
      ? t(($) => $.toast.accepted)
      : action === "reject"
        ? t(($) => $.toast.rejected)
        : action === "revoke"
          ? t(($) => $.toast.revoked)
          : t(($) => $.toast.reminded);

  const submit = async () => {
    setLocalError(null);
    setServerError(null);
    const trimmed = reason.trim();
    if (requiresReason && trimmed.length === 0) {
      setLocalError(t(($) => $.action_dialog.reason_required));
      return;
    }
    try {
      await decide.mutateAsync({
        id: handover.id,
        rev: handover.rev,
        action,
        reason: trimmed.length > 0 ? trimmed : undefined,
        idempotencyKey: keyRef.current,
      });
      toast.success(toastMessage);
      onOpenChange(false);
    } catch (err) {
      setServerError(err);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent data-slot="handover-action-dialog">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <div className="space-y-3">
          {isConflict ? (
            <Alert variant="destructive" data-slot="handover-conflict-alert">
              <AlertCircle />
              <AlertTitle>{t(($) => $.detail.conflict_title)}</AlertTitle>
              <AlertDescription>
                {t(($) => $.detail.conflict_description)}
              </AlertDescription>
              {onRefresh ? (
                <div className="col-start-2 mt-1">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      onRefresh();
                      onOpenChange(false);
                    }}
                  >
                    <RefreshCw />
                    {t(($) => $.detail.conflict_refresh)}
                  </Button>
                </div>
              ) : null}
            </Alert>
          ) : null}
          {!isConflict && serverError ? (
            <Alert variant="destructive" data-slot="handover-action-error">
              <AlertCircle />
              <AlertDescription>{errorText(serverError)}</AlertDescription>
            </Alert>
          ) : null}
          <div className="space-y-1.5">
            <Label htmlFor="handover-action-reason" className="text-caption text-muted-foreground">
              {requiresReason
                ? t(($) => $.action_dialog.reason_label)
                : action === "remind"
                  ? t(($) => $.action_dialog.remind_note_label)
                  : t(($) => $.action_dialog.comment_label)}
            </Label>
            <Textarea
              id="handover-action-reason"
              value={reason}
              onChange={(event) => {
                setReason(event.target.value);
                setLocalError(null);
              }}
              placeholder={
                action === "remind"
                  ? t(($) => $.action_dialog.remind_placeholder)
                  : requiresReason
                    ? t(($) => $.action_dialog.reason_placeholder)
                    : t(($) => $.action_dialog.comment_placeholder)
              }
              aria-invalid={localError ? true : undefined}
              rows={3}
            />
            {localError ? (
              <p className="text-label text-destructive" role="alert">
                {localError}
              </p>
            ) : null}
          </div>
        </div>
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
            disabled={decide.isPending}
          >
            {t(($) => $.action.close)}
          </Button>
          <Button
            type="button"
            variant={action === "reject" || action === "revoke" ? "destructive" : "default"}
            onClick={() => void submit()}
            disabled={decide.isPending}
          >
            {decide.isPending ? t(($) => $.action.submitting) : submitLabel}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
