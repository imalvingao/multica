"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { AlertCircle, RefreshCw } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { toast } from "sonner";
import { useActorName } from "@multica/core/workspace/hooks";
import { isImeComposing } from "@multica/core/utils";
import {
  commentRequiredForTarget,
  createIdempotencyKey,
  hasDraftErrors,
  isCanonicalReceiverId,
  receiverKey,
  receiverOptionsForTarget,
  useCreateHandover,
  validateHandoverDraft,
  validateReceiverScope,
  type HandoverConfig,
  type HandoverDraftError,
  type HandoverScope,
  type ReceiverKind,
  type SubjectRef,
} from "@multica/core/collab/t10";
import { useT } from "../../i18n";
import { isApiErrorCode, useHandoverErrorText } from "../errors";

export interface CreateHandoverDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  scope: HandoverScope;
  subject: SubjectRef;
  config: HandoverConfig;
  onCreated?: () => void;
  onRefresh?: () => void;
}

function ReceiverErrorText({ error }: { error: HandoverDraftError }) {
  const { t } = useT("handovers");
  switch (error) {
    case "empty":
      return <>{t(($) => $.create.receivers_empty)}</>;
    case "duplicate":
      return <>{t(($) => $.create.receivers_duplicate)}</>;
    case "invalid_id":
      return <>{t(($) => $.create.receivers_invalid_id)}</>;
    case "kind_not_allowed":
      return <>{t(($) => $.create.receivers_kind_not_allowed)}</>;
    case "out_of_scope":
      return <>{t(($) => $.create.receivers_out_of_scope)}</>;
    default:
      return <>{t(($) => $.create.receivers_empty)}</>;
  }
}

export function CreateHandoverDialog({
  open,
  onOpenChange,
  scope,
  subject,
  config,
  onCreated,
  onRefresh,
}: CreateHandoverDialogProps) {
  const { t } = useT("handovers");
  const errorText = useHandoverErrorText();
  const { getActorName } = useActorName();
  const create = useCreateHandover(scope);
  const [toState, setToState] = useState("");
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const [manualDraft, setManualDraft] = useState<Record<ReceiverKind, string>>({
    user: "",
    agent: "",
  });
  const [manualError, setManualError] = useState<{
    kind: ReceiverKind;
    error: HandoverDraftError;
  } | null>(null);
  const [comment, setComment] = useState("");
  const [commentTouched, setCommentTouched] = useState(false);
  const [submitted, setSubmitted] = useState(false);
  const [serverError, setServerError] = useState<unknown>(null);
  const keyRef = useRef<string>("");

  useEffect(() => {
    if (!open) return;
    setToState(config.to_states[0] ?? "");
    setSelected(new Set());
    setManualDraft({ user: "", agent: "" });
    setManualError(null);
    setComment("");
    setCommentTouched(false);
    setSubmitted(false);
    setServerError(null);
    keyRef.current = createIdempotencyKey();
    // Resetting only when the dialog opens for a subject.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, subject.kind, subject.id]);

  const receivers = useMemo(
    () =>
      [...selected].map((key) => {
        const separator = key.indexOf(":");
        const kind = key.slice(0, separator) as ReceiverKind;
        const id = key.slice(separator + 1);
        return { kind, id };
      }),
    [selected],
  );

  const options = useMemo(
    () => receiverOptionsForTarget(config, toState),
    [config, toState],
  );
  const draftErrors = useMemo(
    () => validateHandoverDraft({ to_state: toState, receivers, comment }, config),
    [toState, receivers, comment, config],
  );
  const commentRequired = commentRequiredForTarget(config, toState);
  const showErrors = submitted || selected.size > 0;
  const showCommentError =
    Boolean(draftErrors.comment) && (submitted || commentTouched);

  const changeToState = (value: string) => {
    setToState(value);
    // A receiver valid for one edge may be out of scope for another; reset
    // selections and any manual entry whenever the target edge changes.
    setSelected(new Set());
    setManualDraft({ user: "", agent: "" });
    setManualError(null);
    setCommentTouched(false);
    setSubmitted(false);
    setServerError(null);
    keyRef.current = createIdempotencyKey();
  };

  const toggleReceiver = (kind: ReceiverKind, id: string) => {
    const key = receiverKey({ kind, id });
    setSelected((previous) => {
      const next = new Set(previous);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
    setServerError(null);
  };

  const addManualReceiver = (kind: ReceiverKind) => {
    const id = manualDraft[kind].trim();
    if (!isCanonicalReceiverId(id)) {
      setManualError({ kind, error: "invalid_id" });
      return;
    }
    const key = receiverKey({ kind, id });
    if (selected.has(key)) {
      setManualError({ kind, error: "duplicate" });
      return;
    }
    const scopeError = validateReceiverScope(
      [{ kind, id }],
      config,
      toState,
    );
    if (scopeError) {
      setManualError({ kind, error: scopeError });
      return;
    }
    setSelected((previous) => new Set(previous).add(key));
    setManualDraft((previous) => ({ ...previous, [kind]: "" }));
    setManualError(null);
    setSubmitted(false);
    setServerError(null);
  };

  const submit = async () => {
    setSubmitted(true);
    setServerError(null);
    if (hasDraftErrors(draftErrors)) return;
    try {
      await create.mutateAsync({
        subject,
        to_state: toState.trim(),
        receivers,
        comment: comment.trim().length > 0 ? comment.trim() : undefined,
        idempotencyKey: keyRef.current,
      });
      toast.success(t(($) => $.toast.created));
      onCreated?.();
      onOpenChange(false);
    } catch (err) {
      setServerError(err);
      if (isApiErrorCode(err, "HANDOVER_LOCKED")) onRefresh?.();
    }
  };

  const renderGroup = (
    heading: string,
    candidates: { kind: ReceiverKind; id: string; name?: string }[],
  ) => {
    if (candidates.length === 0) return null;
    return (
      <div className="space-y-1.5">
        <p className="text-caption font-medium text-muted-foreground">{heading}</p>
        <div className="space-y-1">
          {candidates.map((candidate) => {
            const key = receiverKey(candidate);
            const name =
              candidate.name ??
              getActorName(candidate.kind === "agent" ? "agent" : "member", candidate.id);
            return (
              <label
                key={key}
                className="flex cursor-pointer items-center gap-2 rounded-sm px-1 py-1 text-body hover:bg-muted/50"
              >
                <Checkbox
                  checked={selected.has(key)}
                  onCheckedChange={() => toggleReceiver(candidate.kind, candidate.id)}
                  aria-label={name}
                />
                <span className="min-w-0 flex-1 truncate">{name}</span>
                <span className="text-caption text-muted-foreground">{candidate.kind}</span>
              </label>
            );
          })}
        </div>
      </div>
    );
  };

  const hasCandidates = options.users.length > 0 || options.agents.length > 0;
  const manualKinds = options.manualKinds;
  const extraSelected = receivers.filter(
    (receiver) =>
      !options.users.some(
        (candidate) => candidate.kind === receiver.kind && candidate.id === receiver.id,
      ) &&
      !options.agents.some(
        (candidate) => candidate.kind === receiver.kind && candidate.id === receiver.id,
      ),
  );
  const kindLabel = (kind: ReceiverKind) =>
    kind === "user"
      ? t(($) => $.create.receiver_kind_user)
      : t(($) => $.create.receiver_kind_agent);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent data-slot="create-handover-dialog" className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t(($) => $.create.title)}</DialogTitle>
          <DialogDescription>{t(($) => $.create.description)}</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          {!config.configured ? (
            <p className="text-caption text-muted-foreground" data-slot="handover-config-fallback">
              {t(($) => $.create.config_fallback)}
            </p>
          ) : null}
          {serverError ? (
            <Alert variant="destructive" data-slot="create-handover-error">
              <AlertCircle />
              <AlertDescription>{errorText(serverError)}</AlertDescription>
              {isApiErrorCode(serverError, "HANDOVER_LOCKED") && onRefresh ? (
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

          <div className="space-y-1.5">
            <Label htmlFor="handover-create-to-state" className="text-caption text-muted-foreground">
              {t(($) => $.create.to_state_label)}
            </Label>
            {config.to_states.length > 0 ? (
              <select
                id="handover-create-to-state"
                className="h-8 w-full rounded-input border border-input bg-transparent px-2.5 text-body outline-none focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring"
                value={toState}
                onChange={(event) => changeToState(event.target.value)}
                aria-invalid={submitted && draftErrors.to_state ? true : undefined}
              >
                {config.to_states.map((state) => (
                  <option key={state} value={state}>
                    {state}
                  </option>
                ))}
              </select>
            ) : (
              <Input
                id="handover-create-to-state"
                value={toState}
                onChange={(event) => changeToState(event.target.value)}
                placeholder={t(($) => $.create.to_state_placeholder)}
                aria-invalid={submitted && draftErrors.to_state ? true : undefined}
              />
            )}
            {submitted && draftErrors.to_state ? (
              <p className="text-label text-destructive" role="alert">
                {draftErrors.to_state === "not_allowed"
                  ? t(($) => $.create.to_state_not_allowed)
                  : t(($) => $.create.to_state_required)}
              </p>
            ) : null}
          </div>

          <div className="space-y-2">
            <div className="space-y-0.5">
              <p className="text-caption text-muted-foreground">
                {t(($) => $.create.receivers_label)}
              </p>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.create.receivers_hint)}
              </p>
              <p
                className="text-caption text-muted-foreground"
                data-slot="receivers-frozen-hint"
              >
                {t(($) => $.create.receivers_frozen_hint)}
              </p>
            </div>
            {hasCandidates ? (
              <div className="space-y-3">
                {renderGroup(t(($) => $.create.users_group), options.users)}
                {renderGroup(t(($) => $.create.agents_group), options.agents)}
              </div>
            ) : null}
            {manualKinds.length > 0 ? (
              <div className="space-y-2" data-slot="handover-manual-receivers">
                {manualKinds.map((kind) => {
                  const inputId = `handover-create-manual-${kind}`;
                  const error =
                    manualError?.kind === kind ? manualError.error : null;
                  return (
                    <div key={kind} className="space-y-1">
                      <Label
                        htmlFor={inputId}
                        className="text-caption text-muted-foreground"
                      >
                        {t(($) => $.create.manual_receiver_label, {
                          kind: kindLabel(kind),
                        })}
                      </Label>
                      <div className="flex items-center gap-2">
                        <Input
                          id={inputId}
                          value={manualDraft[kind]}
                          onChange={(event) => {
                            const value = event.target.value;
                            setManualDraft((previous) => ({
                              ...previous,
                              [kind]: value,
                            }));
                            if (manualError?.kind === kind) setManualError(null);
                          }}
                          onKeyDown={(event) => {
                            if (isImeComposing(event)) return;
                            if (event.key === "Enter") {
                              event.preventDefault();
                              addManualReceiver(kind);
                            }
                          }}
                          placeholder={t(
                            ($) => $.create.manual_receiver_placeholder,
                          )}
                          aria-invalid={error ? true : undefined}
                        />
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          onClick={() => addManualReceiver(kind)}
                        >
                          {t(($) => $.create.add_receiver)}
                        </Button>
                      </div>
                      {error ? (
                        <p
                          className="text-label text-destructive"
                          role="alert"
                          data-slot="manual-receiver-error"
                        >
                          <ReceiverErrorText error={error} />
                        </p>
                      ) : null}
                    </div>
                  );
                })}
              </div>
            ) : null}
            {extraSelected.length > 0 ? (
              <div className="space-y-1.5" data-slot="handover-selected-receivers">
                <p className="text-caption font-medium text-muted-foreground">
                  {t(($) => $.create.selected_receivers)}
                </p>
                <div className="space-y-1">
                  {extraSelected.map((receiver) => (
                    <div
                      key={receiverKey(receiver)}
                      className="flex items-center gap-2 rounded-sm border px-2 py-1 text-body"
                      data-receiver-kind={receiver.kind}
                      data-receiver-id={receiver.id}
                    >
                      <span className="min-w-0 flex-1 truncate">{receiver.id}</span>
                      <span className="text-caption text-muted-foreground">
                        {kindLabel(receiver.kind)}
                      </span>
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        onClick={() => toggleReceiver(receiver.kind, receiver.id)}
                        aria-label={t(($) => $.create.remove_receiver, {
                          id: receiver.id,
                        })}
                      >
                        {t(($) => $.create.remove)}
                      </Button>
                    </div>
                  ))}
                </div>
              </div>
            ) : null}
            {!hasCandidates && manualKinds.length === 0 ? (
              <p className="text-label text-muted-foreground" data-slot="handover-no-receivers">
                {t(($) => $.create.no_receivers)}
              </p>
            ) : null}
            {showErrors && draftErrors.receivers ? (
              <p className="text-label text-destructive" role="alert" data-slot="receiver-scope-error">
                <ReceiverErrorText error={draftErrors.receivers} />
              </p>
            ) : null}
          </div>

          <div className="space-y-1.5">
            <Label htmlFor="handover-create-comment" className="text-caption text-muted-foreground">
              {commentRequired
                ? t(($) => $.create.comment_label_required)
                : t(($) => $.create.comment_label)}
            </Label>
            <Textarea
              id="handover-create-comment"
              value={comment}
              onChange={(event) => {
                setComment(event.target.value);
                setCommentTouched(true);
              }}
              placeholder={t(($) => $.create.comment_placeholder)}
              rows={2}
              aria-required={commentRequired || undefined}
              aria-invalid={showCommentError ? true : undefined}
            />
            {showCommentError ? (
              <p
                className="text-label text-destructive"
                role="alert"
                data-slot="comment-required-error"
              >
                {t(($) => $.create.comment_required)}
              </p>
            ) : null}
          </div>
        </div>
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
            disabled={create.isPending}
          >
            {t(($) => $.create.cancel)}
          </Button>
          <Button
            type="button"
            onClick={() => void submit()}
            disabled={create.isPending}
          >
            {create.isPending ? t(($) => $.create.submitting) : t(($) => $.create.submit)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
