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
import {
  createIdempotencyKey,
  hasDraftErrors,
  receiverKey,
  useCreateHandover,
  validateHandoverDraft,
  type HandoverConfig,
  type HandoverDraftError,
  type HandoverScope,
  type ReceiverKind,
  type SubjectRef,
} from "@multica/core/collab";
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
  const [comment, setComment] = useState("");
  const [submitted, setSubmitted] = useState(false);
  const [serverError, setServerError] = useState<unknown>(null);
  const keyRef = useRef<string>("");

  useEffect(() => {
    if (!open) return;
    setToState(config.to_states[0] ?? "");
    setSelected(new Set());
    setComment("");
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

  const draftErrors = useMemo(
    () => validateHandoverDraft({ to_state: toState, receivers, comment }, config),
    [toState, receivers, comment, config],
  );
  const showErrors = submitted || selected.size > 0;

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

  const hasCandidates = config.users.length > 0 || config.agents.length > 0;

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
                onChange={(event) => {
                  setToState(event.target.value);
                  setServerError(null);
                }}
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
                onChange={(event) => {
                  setToState(event.target.value);
                  setServerError(null);
                }}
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
            </div>
            {hasCandidates ? (
              <div className="space-y-3">
                {renderGroup(t(($) => $.create.users_group), config.users)}
                {renderGroup(t(($) => $.create.agents_group), config.agents)}
              </div>
            ) : (
              <p className="text-label text-muted-foreground" data-slot="handover-no-receivers">
                {t(($) => $.create.no_receivers)}
              </p>
            )}
            {showErrors && draftErrors.receivers ? (
              <p className="text-label text-destructive" role="alert" data-slot="receiver-scope-error">
                <ReceiverErrorText error={draftErrors.receivers} />
              </p>
            ) : null}
          </div>

          <div className="space-y-1.5">
            <Label htmlFor="handover-create-comment" className="text-caption text-muted-foreground">
              {t(($) => $.create.comment_label)}
            </Label>
            <Textarea
              id="handover-create-comment"
              value={comment}
              onChange={(event) => setComment(event.target.value)}
              placeholder={t(($) => $.create.comment_placeholder)}
              rows={2}
            />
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
