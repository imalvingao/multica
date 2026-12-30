"use client";

import * as React from "react";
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
import {
  createIdempotencyKey,
  useRetrySyncMutation,
} from "@multica/core/collab/t06/mutations";
import type { CollabSyncCacheContext } from "@multica/core/collab/t06/queries";
import {
  isCollabForbiddenError,
  isCollabRetryableError,
} from "@multica/core/collab/t06/errors";
import {
  codePointLength,
  type SyncRecord,
  type SyncRetryActionKind,
  type SyncRetryEnvelope,
} from "@multica/core/collab/t06/schema";
import { useT } from "../../i18n";
import { InlineSpinner, useCollabErrorText } from "./shared";

export const SYNC_RETRY_REASON_MAX = 500;

interface SyncRetryDialogProps {
  record: SyncRecord | null;
  actionKind: SyncRetryActionKind | null;
  cacheCtx: CollabSyncCacheContext;
  /** False when the caller lacks `sync.retry` or a 403 denial disabled it. */
  canRetry: boolean;
  onClose: () => void;
  onDenied: () => void;
  onApplied: (eventId: string, envelope: SyncRetryEnvelope) => void;
}

export function SyncRetryDialog({
  record,
  actionKind,
  cacheCtx,
  canRetry,
  onClose,
  onDenied,
  onApplied,
}: SyncRetryDialogProps) {
  const { t } = useT("collab_t06");
  const errorText = useCollabErrorText();
  const retry = useRetrySyncMutation(cacheCtx);
  const [reason, setReason] = React.useState("");
  const [validation, setValidation] = React.useState<"required" | "too_long" | null>(null);
  const [submitError, setSubmitError] = React.useState<unknown>(null);
  const [result, setResult] = React.useState<SyncRetryEnvelope | null>(null);
  // Reuse the same Idempotency-Key across retries of the same uncertain
  // attempt (contract §4: timeout/network retries reuse the key); a changed
  // reason is a different request body and needs a fresh key.
  const keyRef = React.useRef<{ key: string; reason: string } | null>(null);
  const submitSeqRef = React.useRef(0);

  const eventId = record?.event_id ?? "";
  // Reset the form on event or identity/scope changes, but keep the denial
  // error visible when a 403 bumps the permission version and re-fetches.
  const scopeKey = `${cacheCtx.userId}|${cacheCtx.tenantId}|${cacheCtx.workspaceId}|${cacheCtx.projectId ?? ""}`;
  React.useEffect(() => {
    submitSeqRef.current += 1;
    setReason("");
    setValidation(null);
    setSubmitError(null);
    setResult(null);
    keyRef.current = null;
  }, [eventId, scopeKey]);

  const isPending = retry.isPending;
  const isDenied = isCollabForbiddenError(submitError);
  const canSubmit = canRetry && !isPending && !result;

  function handleClose() {
    if (isPending) return;
    onClose();
  }

  async function handleSubmit() {
    if (!record || !canSubmit) return;
    const trimmed = reason.trim();
    const trimmedLength = codePointLength(trimmed);
    if (trimmedLength === 0) {
      setValidation("required");
      return;
    }
    if (trimmedLength > SYNC_RETRY_REASON_MAX) {
      setValidation("too_long");
      return;
    }
    setValidation(null);
    setSubmitError(null);
    if (!keyRef.current || keyRef.current.reason !== trimmed) {
      keyRef.current = { key: createIdempotencyKey(), reason: trimmed };
    }
    const seq = ++submitSeqRef.current;
    try {
      const envelope = await retry.mutateAsync({
        eventId: record.event_id,
        reason: trimmed,
        rev: record.rev,
        idempotencyKey: keyRef.current.key,
      });
      if (seq !== submitSeqRef.current) return;
      setResult(envelope);
      onApplied(record.event_id, envelope);
    } catch (error) {
      if (seq !== submitSeqRef.current) return;
      if (isCollabForbiddenError(error)) onDenied();
      // Network failures and retryable errors leave the outcome unknown, so
      // keep the key for a replay; deterministic 4xx rejections released it.
      if (!isCollabRetryableError(error)) keyRef.current = null;
      setSubmitError(error);
    }
  }

  const isResend = actionKind === "resend";
  const title = isResend
    ? t(($) => $.retry.resendTitle)
    : t(($) => $.retry.title);
  const confirmLabel = isResend
    ? t(($) => $.retry.resendConfirm)
    : t(($) => $.retry.confirm);
  const validationMessage =
    validation === "required"
      ? t(($) => $.retry.reasonRequired)
      : validation === "too_long"
        ? t(($) => $.retry.reasonTooLong)
        : null;

  return (
    <Dialog open={!!record} onOpenChange={(open) => !open && handleClose()}>
      <DialogContent data-testid="sync-retry-dialog">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>
            {t(($) => $.retry.description)}
            {record ? ` (${record.event_id})` : ""}
          </DialogDescription>
        </DialogHeader>

        {result ? (
          <div className="flex flex-col gap-3" data-testid="sync-retry-result">
            <p className="text-body font-medium">{t(($) => $.retry.resultTitle)}</p>
            <p className="text-body text-muted-foreground">
              {t(($) => $.retry.resultSummary, {
                eventId: result.data.event_id,
                attempt: result.data.attempt,
              })}
            </p>
            <dl className="grid gap-2 text-body sm:grid-cols-2">
              <div>
                <dt className="text-caption text-muted-foreground">
                  {t(($) => $.retry.resultEventId)}
                </dt>
                <dd className="break-all font-mono text-caption">{result.data.event_id}</dd>
              </div>
              <div>
                <dt className="text-caption text-muted-foreground">
                  {t(($) => $.retry.resultAttempt)}
                </dt>
                <dd>{result.data.attempt}</dd>
              </div>
              <div>
                <dt className="text-caption text-muted-foreground">
                  {t(($) => $.retry.resultScheduledAt)}
                </dt>
                <dd className="font-mono text-caption">{result.data.scheduled_at}</dd>
              </div>
              <div>
                <dt className="text-caption text-muted-foreground">
                  {t(($) => $.retry.resultReason)}
                </dt>
                <dd>{result.data.reason}</dd>
              </div>
            </dl>
          </div>
        ) : (
          <div className="flex flex-col gap-2">
            <Label htmlFor="collab-sync-retry-reason">{t(($) => $.retry.reasonLabel)}</Label>
            <Textarea
              id="collab-sync-retry-reason"
              value={reason}
              onChange={(event) => {
                setReason(event.target.value);
                if (validation) setValidation(null);
              }}
              placeholder={t(($) => $.retry.reasonPlaceholder)}
              disabled={isPending || !canRetry}
              aria-invalid={validation !== null || undefined}
              aria-describedby={validationMessage ? "collab-sync-retry-reason-error" : undefined}
            />
            {validationMessage ? (
              <p
                id="collab-sync-retry-reason-error"
                className="text-caption text-destructive"
                role="alert"
              >
                {validationMessage}
              </p>
            ) : null}
            {submitError ? (
              <div className="flex flex-col gap-1" role="alert">
                <p className="text-caption text-destructive">{errorText(submitError)}</p>
                {isDenied ? (
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.retry.denied)}
                  </p>
                ) : null}
              </div>
            ) : null}
            {!canRetry ? (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.retry.noPermission)}
              </p>
            ) : null}
          </div>
        )}

        <DialogFooter>
          {result ? (
            <Button onClick={handleClose}>{t(($) => $.retry.done)}</Button>
          ) : (
            <>
              <Button variant="outline" onClick={handleClose} disabled={isPending}>
                {t(($) => $.retry.cancel)}
              </Button>
              <Button
                onClick={() => void handleSubmit()}
                disabled={!canSubmit}
                aria-busy={isPending || undefined}
              >
                {isPending ? <InlineSpinner /> : null}
                {isPending ? t(($) => $.retry.submitting) : confirmLabel}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
