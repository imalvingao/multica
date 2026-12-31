"use client";

import { useCallback, useState } from "react";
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
import { useWorkspaceId } from "@multica/core/hooks";
import { memberListOptions } from "@multica/core/workspace/queries";
import {
  baselineListOptions,
  useCollabMutations,
  type Epic,
} from "@multica/core/collab/t08";
import type { PickerLoadInput, PickerOption, PickerPage } from "@multica/core/collab/pickers";
import { useT } from "../../../i18n";
import {
  EntityPicker,
  multiValue,
  pickedId,
  pickedIds,
  pickerScopeFromIds,
  singleValue,
} from "../../pickers";
import { pickerSourceFingerprint } from "../../pickers/fingerprint";
import {
  isCompleteCollabWriteScope,
  useCollabClient,
  useCollabScope,
  useCollabWriteScopeState,
} from "../api-context";
import { useCollabErrorMessage } from "../errors";
import { CollabNotice } from "./collab-ui";

function cursorOffset(cursor: string | null | undefined): number {
  if (!cursor) return 0;
  const value = Number.parseInt(cursor, 10);
  return Number.isFinite(value) && value >= 0 ? value : 0;
}

function localPage(
  items: PickerOption[],
  input: PickerLoadInput,
): PickerPage {
  const limit = input.limit ?? 20;
  const offset = cursorOffset(input.cursor);
  const page = items.slice(offset, offset + limit);
  const next = offset + limit < items.length ? String(offset + limit) : null;
  return { items: page, nextCursor: next };
}

function matchesQuery(option: PickerOption, q: string): boolean {
  if (!q) return true;
  return (
    option.label.toLowerCase().includes(q) ||
    option.id.toLowerCase().includes(q) ||
    (option.hint ?? "").toLowerCase().includes(q)
  );
}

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
  const pickerScope = pickerScopeFromIds(
    scope.tenant_id,
    scope.workspace_id,
    scope.project_id,
  );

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
  const baselineUnavailable = baselinesQuery.isError || confirmedBaselines.length === 0;

  const baselineOptions: PickerOption[] = confirmedBaselines.map((b) => ({
    kind: "baseline",
    id: b.id,
    label: [b.no, b.requirementTitle ?? b.requirementId ?? b.id]
      .filter(Boolean)
      .join(" · "),
    hint: b.no ?? undefined,
  }));
  const memberOptions: PickerOption[] = members.map((m) => ({
    kind: "user",
    id: m.user_id,
    label: m.name || m.email || m.user_id,
    hint: m.email || undefined,
  }));

  const loadBaselines = useCallback(
    async (input: PickerLoadInput): Promise<PickerPage> => {
      const q = (input.q ?? "").trim().toLowerCase();
      return localPage(baselineOptions.filter((option) => matchesQuery(option, q)), input);
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [confirmedBaselines, baselinesQuery.dataUpdatedAt],
  );
  const resolveBaseline = useCallback(
    async (id: string): Promise<PickerOption | null> =>
      baselineOptions.find((option) => option.id === id) ?? null,
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [confirmedBaselines, baselinesQuery.dataUpdatedAt],
  );
  const loadMembers = useCallback(
    async (input: PickerLoadInput): Promise<PickerPage> => {
      const q = (input.q ?? "").trim().toLowerCase();
      return localPage(memberOptions.filter((option) => matchesQuery(option, q)), input);
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [members, membersQuery.dataUpdatedAt],
  );
  const resolveMember = useCallback(
    async (id: string): Promise<PickerOption | null> =>
      memberOptions.find((option) => option.id === id) ?? null,
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [members, membersQuery.dataUpdatedAt],
  );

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
            {baselinesQuery.isError ? (
              <div className="flex flex-col gap-1.5">
                <p className="text-caption text-warning">
                  {t(($) => $.create.baseline_load_error)}
                </p>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => void baselinesQuery.refetch()}
                  disabled={baselinesQuery.isFetching}
                >
                  {t(($) => $.page.retry)}
                </Button>
              </div>
            ) : baselinesQuery.isLoading ? (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.common.loading)}
              </p>
            ) : confirmedBaselines.length === 0 ? (
              <p className="text-caption text-warning">
                {t(($) => $.create.baseline_required)}
              </p>
            ) : null}
            {!baselineUnavailable && !baselinesQuery.isLoading ? (
              <EntityPicker
                id="collab-create-baseline"
                kind="baseline"
                scope={pickerScope}
                filters={{ state: "confirmed" }}
                value={singleValue("baseline", baselineId)}
                onChange={(next) => setBaselineId(pickedId(next))}
                load={loadBaselines}
                resolve={resolveBaseline}
                cacheKey={pickerSourceFingerprint("baselines", baselineOptions)}
                placeholder={t(($) => $.create.baseline_placeholder)}
                aria-label={t(($) => $.create.baseline_label)}
                disabled={submitting}
                clearable={false}
              />
            ) : null}
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-create-owner">
              {t(($) => $.create.owner_label)}
            </Label>
            <EntityPicker
              id="collab-create-owner"
              kind="user"
              scope={pickerScope}
              workspaceId={wsId}
              value={singleValue("user", ownerId)}
              onChange={(next) => setOwnerId(pickedId(next))}
              load={loadMembers}
              resolve={resolveMember}
              cacheKey={pickerSourceFingerprint("members", memberOptions)}
              placeholder={t(($) => $.create.owner_none)}
              aria-label={t(($) => $.create.owner_label)}
              disabled={submitting}
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-create-followers">
              {t(($) => $.create.followers_label)}
            </Label>
            <EntityPicker
              id="collab-create-followers"
              kind="user"
              scope={pickerScope}
              workspaceId={wsId}
              multiple
              value={multiValue("user", followers)}
              onChange={(next) => setFollowers(pickedIds(next))}
              load={loadMembers}
              resolve={resolveMember}
              cacheKey={pickerSourceFingerprint("members", memberOptions)}
              placeholder={t(($) => $.create.owner_none)}
              aria-label={t(($) => $.create.followers_label)}
              disabled={submitting}
            />
          </div>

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
