"use client";

import { useState } from "react";
import { toast } from "sonner";
import { useQuery } from "@tanstack/react-query";
import { Loader2 } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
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
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { useWorkspaceId } from "@multica/core/hooks";
import { memberListOptions } from "@multica/core/workspace/queries";
import {
  baselineListOptions,
  useCollabMutations,
  type Epic,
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

const SELECT_CLASS =
  "h-8 w-full rounded-md border border-input bg-background px-2 text-body outline-none focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50";

export function CreateEpicDialog({
  open,
  onOpenChange,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated?: (epic: Epic) => void;
}) {
  const { t } = useT("collab_t08");
  const wsId = useWorkspaceId();
  const client = useCollabClient();
  const scope = useCollabScope();
  const writeScopeState = useCollabWriteScopeState();
  const writeScope = writeScopeState.scope;
  const writeReady =
    writeScopeState.ready &&
    isCompleteCollabWriteScope(writeScope, writeScopeState.workspaceId);
  const errorMessage = useCollabErrorMessage();
  const { createEpic } = useCollabMutations(client, scope);

  const baselinesQuery = useQuery({
    ...baselineListOptions(client, scope),
    enabled: open,
  });
  const membersQuery = useQuery({
    ...memberListOptions(wsId),
    enabled: open,
  });

  const [title, setTitle] = useState("");
  const [baselineId, setBaselineId] = useState("");
  const [ownerId, setOwnerId] = useState("");
  const [followers, setFollowers] = useState<string[]>([]);
  const [error, setError] = useState<string | null>(null);
  const submitting = createEpic.isPending;

  const confirmedBaselines = (baselinesQuery.data?.items ?? []).filter(
    (b) => b.confirmed || b.state === "confirmed",
  );
  const members = membersQuery.data ?? [];
  const useManualBaseline = baselinesQuery.isError || confirmedBaselines.length === 0;

  const reset = () => {
    setTitle("");
    setBaselineId("");
    setOwnerId("");
    setFollowers([]);
    setError(null);
  };

  const close = (next: boolean) => {
    if (submitting) return;
    if (!next) reset();
    onOpenChange(next);
  };

  const toggleFollower = (userId: string) => {
    setFollowers((prev) =>
      prev.includes(userId) ? prev.filter((id) => id !== userId) : [...prev, userId],
    );
  };

  const submit = async () => {
    if (!writeReady) {
      setError(t(($) => $.scope.write_unavailable));
      return;
    }
    const trimmedTitle = title.trim();
    const baseline = baselineId.trim();
    if (!trimmedTitle) {
      setError(t(($) => $.create.title_required));
      return;
    }
    if (!baseline) {
      setError(t(($) => $.create.baseline_required_field));
      return;
    }
    setError(null);
    try {
      const epic = await createEpic.mutateAsync({
        scope: writeScope,
        title: trimmedTitle,
        baseline,
        owner: ownerId || null,
        followers,
      });
      toast.success(t(($) => $.create.created));
      reset();
      onOpenChange(false);
      onCreated?.(epic);
    } catch (err) {
      setError(errorMessage(err));
    }
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="sm:max-w-md" showCloseButton>
        <DialogHeader>
          <DialogTitle>{t(($) => $.create.title)}</DialogTitle>
          <DialogDescription>{t(($) => $.create.description)}</DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-3">
          {!writeReady ? (
            <CollabNotice message={t(($) => $.scope.write_unavailable)} />
          ) : null}
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-create-title">
              {t(($) => $.create.title_label)}
            </Label>
            <Input
              id="collab-create-title"
              value={title}
              placeholder={t(($) => $.create.title_placeholder)}
              onChange={(e) => setTitle(e.target.value)}
              disabled={submitting}
              autoComplete="off"
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-create-baseline">
              {t(($) => $.create.baseline_label)}
            </Label>
            {baselinesQuery.isLoading ? (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.common.loading)}
              </p>
            ) : useManualBaseline ? (
              <>
                {baselinesQuery.isError ? (
                  <p className="text-caption text-warning">
                    {t(($) => $.create.baseline_load_error)}
                  </p>
                ) : (
                  <p className="text-caption text-warning">
                    {t(($) => $.create.baseline_required)}
                  </p>
                )}
                <Input
                  id="collab-create-baseline"
                  value={baselineId}
                  placeholder={t(($) => $.create.baseline_placeholder)}
                  onChange={(e) => setBaselineId(e.target.value)}
                  disabled={submitting}
                  autoComplete="off"
                />
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.create.baseline_manual_hint)}
                </p>
              </>
            ) : (
              <select
                id="collab-create-baseline"
                className={SELECT_CLASS}
                value={baselineId}
                onChange={(e) => setBaselineId(e.target.value)}
                disabled={submitting}
              >
                <option value="">{t(($) => $.create.baseline_placeholder)}</option>
                {confirmedBaselines.map((b) => (
                  <option key={b.id} value={b.id}>
                    {[b.no, b.requirementTitle ?? b.requirementId ?? b.id]
                      .filter(Boolean)
                      .join(" · ")}
                  </option>
                ))}
              </select>
            )}
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-create-owner">
              {t(($) => $.create.owner_label)}
            </Label>
            <select
              id="collab-create-owner"
              className={SELECT_CLASS}
              value={ownerId}
              onChange={(e) => setOwnerId(e.target.value)}
              disabled={submitting}
            >
              <option value="">{t(($) => $.create.owner_none)}</option>
              {members.map((m) => (
                <option key={m.user_id} value={m.user_id}>
                  {m.name}
                </option>
              ))}
            </select>
          </div>

          {members.length > 0 ? (
            <fieldset className="flex flex-col gap-1.5">
              <legend className="text-body font-medium">
                {t(($) => $.create.followers_label)}
              </legend>
              <div className="flex max-h-28 flex-col gap-1 overflow-y-auto rounded-md border border-border p-2">
                {members.map((m) => (
                  <label
                    key={m.user_id}
                    className="flex cursor-pointer items-center gap-2 text-body"
                  >
                    <Checkbox
                      checked={followers.includes(m.user_id)}
                      onCheckedChange={() => toggleFollower(m.user_id)}
                      disabled={submitting}
                      aria-label={m.name}
                    />
                    <span className="truncate">{m.name}</span>
                  </label>
                ))}
              </div>
            </fieldset>
          ) : null}

          {error ? (
            <Alert variant="destructive">
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          ) : null}
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => close(false)}
            disabled={submitting}
          >
            {t(($) => $.create.cancel)}
          </Button>
          <Button type="button" onClick={() => void submit()} disabled={submitting || !writeReady}>
            {submitting ? (
              <>
                <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                {t(($) => $.create.submitting)}
              </>
            ) : (
              t(($) => $.create.submit)
            )}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
