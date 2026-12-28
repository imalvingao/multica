"use client";

import { useState } from "react";
import { toast } from "sonner";
import { useT } from "../../../i18n";
import {
  useCollabClient,
  useCollabWriteScopeState,
} from "../api-context";
import {
  toCollabError,
  useCollabMutations,
  type SolutionVersion,
} from "@multica/core/collab/t08";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Label } from "@multica/ui/components/ui/label";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Loader2 } from "@multica/ui/icons";
import { useCollabErrorMessage } from "../errors";
import { CollabNotice } from "./collab-ui";

export function ActivateSolutionDialog({
  open,
  onOpenChange,
  solution,
  epicId,
  onReload,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  solution: SolutionVersion | null;
  epicId: string;
  onReload?: () => void;
}) {
  const { t } = useT("collab_t08");
  const client = useCollabClient();
  const writeScopeState = useCollabWriteScopeState();
  const writeScope = writeScopeState.scope;
  const writeReady = writeScopeState.ready;
  const errorMessage = useCollabErrorMessage();
  const { activateSolution } = useCollabMutations(client, writeScope);

  const [reason, setReason] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [conflict, setConflict] = useState(false);
  const submitting = activateSolution.isPending;

  const close = (next: boolean) => {
    if (submitting) return;
    if (!next) {
      setReason("");
      setError(null);
      setConflict(false);
    }
    onOpenChange(next);
  };

  const submit = async () => {
    if (!solution) return;
    if (!writeReady) {
      setError(t(($) => $.scope.write_unavailable));
      return;
    }
    const trimmed = reason.trim();
    if (!trimmed) {
      setError(t(($) => $.activate.reason_required));
      return;
    }
    setError(null);
    setConflict(false);
    try {
      await activateSolution.mutateAsync({
        id: solution.id,
        rev: solution.rev,
        reason: trimmed,
        epicId,
      });
      toast.success(t(($) => $.activate.success));
      setReason("");
      onOpenChange(false);
    } catch (err) {
      if (isRevConflictError(err)) {
        setConflict(true);
        setError(t(($) => $.activate.conflict));
      } else {
        setError(errorMessage(err) || t(($) => $.activate.error_fallback));
      }
    }
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="sm:max-w-md" showCloseButton>
        <DialogHeader>
          <DialogTitle>{t(($) => $.activate.title)}</DialogTitle>
          <DialogDescription>
            {t(($) => $.activate.description, {
              version: solution ? `${solution.no}${solution.tag ? ` (${solution.tag})` : ""}` : "",
            })}
          </DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-3">
          {!writeReady ? (
            <CollabNotice message={t(($) => $.scope.write_unavailable)} />
          ) : null}
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-activate-reason">
              {t(($) => $.activate.reason_label)}
            </Label>
            <Textarea
              id="collab-activate-reason"
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder={t(($) => $.activate.reason_placeholder)}
              disabled={submitting}
            />
          </div>
          {error ? (
            <Alert variant="destructive">
              <AlertDescription>
                <div className="flex flex-col gap-2">
                  <span>{error}</span>
                  {conflict && onReload ? (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        onReload();
                        close(false);
                      }}
                    >
                      {t(($) => $.activate.reload)}
                    </Button>
                  ) : null}
                </div>
              </AlertDescription>
            </Alert>
          ) : null}
        </div>

        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => close(false)} disabled={submitting}>
            {t(($) => $.activate.cancel)}
          </Button>
          <Button
            type="button"
            onClick={() => void submit()}
            disabled={submitting || !solution || !writeReady}
          >
            {submitting ? (
              <>
                <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                {t(($) => $.activate.submitting)}
              </>
            ) : (
              t(($) => $.activate.submit)
            )}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function isRevConflictError(err: unknown): boolean {
  return toCollabError(err).code === "REV_CONFLICT";
}
