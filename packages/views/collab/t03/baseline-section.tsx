"use client";

import { useEffect, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { ArrowLeftRight, Check, Lock, Plus } from "@multica/ui/icons";
import { toast } from "sonner";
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
import { canAct } from "@multica/core/collab/t03";
import {
  collabBaselinesOptions,
  type Baseline,
  type BaselineConfirmResult,
  type CollabScope,
  type Proof,
} from "@multica/core/collab/t03";
import { AppLink, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { useRequirementDraftGuard } from "../requirement-draft-guard";
import {
  useCollabClient,
  useCollabPaths,
  useCollabQueryContext,
  useInvalidateCollab,
} from "./context";
import {
  BaselineStatusBadge,
  CollabErrorAlert,
  DiscardChangesDialog,
  EMPTY_PROOF,
  EmptyBlock,
  ErrorBlock,
  LoadingBlock,
  ProofFields,
  SnapshotView,
  actorName,
  emptyFormState,
  formStateToSnapshot,
  formatDateTime,
  isSameSnapshotForm,
  snapshotToForm,
  validateSnapshotForm,
  SnapshotForm,
  type SnapshotFormState,
} from "./shared";

function initialBaselineForm(): SnapshotFormState {
  return { ...emptyFormState(), target: "baseline_confirmed" };
}

export function ConfirmBaselineDialog({
  baseline,
  open,
  onOpenChange,
  onConfirmed,
}: {
  baseline: Baseline;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onConfirmed?: (result: BaselineConfirmResult) => void;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const invalidate = useInvalidateCollab();
  const [current, setCurrent] = useState(baseline);
  const [proof, setProof] = useState<Proof>(EMPTY_PROOF);
  const [touched, setTouched] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [loadingDetail, setLoadingDetail] = useState(false);

  // Single-item authorization and revisions always come from the detail
  // endpoint, never from the list row that opened this dialog.
  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    setLoadingDetail(true);
    setError(null);
    client
      .getBaseline(baseline.id)
      .then((result) => {
        if (cancelled) return;
        setCurrent(result.data);
        if (result.data.state !== "draft") {
          toast.message(t(($) => $.toast.latest_loaded));
          onOpenChange(false);
          void invalidate();
        }
      })
      .catch((err) => {
        if (!cancelled) setError(err);
      })
      .finally(() => {
        if (!cancelled) setLoadingDetail(false);
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, baseline.id]);

  const mutation = useMutation({
    mutationFn: (input: Proof) => client.confirmBaseline(current.id, input, { ifMatch: current.rev }),
  });

  const proofMissing = touched && !proof.ref.trim();
  const confirmAllowed = canAct(current.allowed_actions, "confirm") && current.state === "draft";

  const close = () => {
    setCurrent(baseline);
    setProof(EMPTY_PROOF);
    setTouched(false);
    setError(null);
    onOpenChange(false);
  };

  useRequirementDraftGuard(
    "workbench",
    {
      dirty:
        proof.ref.trim() !== "" ||
        (proof.note ?? "").trim() !== "" ||
        proof.type !== EMPTY_PROOF.type,
      busy: mutation.isPending,
      discard: close,
    },
    "confirm-baseline",
  );

  const handleReload = async () => {
    setError(null);
    setLoadingDetail(true);
    try {
      const result = (await client.getBaseline(current.id)).data;
      setCurrent(result);
      if (result.state !== "draft") {
        toast.message(t(($) => $.toast.latest_loaded));
        close();
        await invalidate();
        return;
      }
      toast.success(t(($) => $.toast.latest_loaded));
      await invalidate();
    } catch (err) {
      setError(err);
    } finally {
      setLoadingDetail(false);
    }
  };

  const handleSubmit = async () => {
    setTouched(true);
    if (!proof.ref.trim()) return;
    setError(null);
    try {
      const result = await mutation.mutateAsync({ ...proof, ref: proof.ref.trim() });
      toast.success(t(($) => $.toast.baseline_confirmed));
      close();
      await invalidate();
      onConfirmed?.(result.data);
    } catch (err) {
      setError(err);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && mutation.isPending) return;
        if (!next) close();
        else onOpenChange(true);
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {current.no > 0
              ? t(($) => $.baselines.confirm_dialog_title, { no: current.no })
              : t(($) => $.baselines.confirm_dialog_title_draft, { title: current.title })}
          </DialogTitle>
          <DialogDescription>{t(($) => $.baselines.confirm_dialog_description)}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          <Alert>
            <Lock />
            <AlertDescription>{t(($) => $.baselines.confirm_warning)}</AlertDescription>
          </Alert>
          <ProofFields
            value={proof}
            onChange={setProof}
            idPrefix="collab-confirm-baseline"
            refError={proofMissing ? t(($) => $.proof.ref_required) : undefined}
          />
          {!loadingDetail && !confirmAllowed ? (
            <p className="text-caption text-muted-foreground" role="note">
              {t(($) => $.baselines.confirm_requires_action)}
            </p>
          ) : null}
          <CollabErrorAlert error={error} onReload={() => void handleReload()} />
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={close} disabled={mutation.isPending}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button
            type="button"
            onClick={() => void handleSubmit()}
            disabled={mutation.isPending || loadingDetail || !confirmAllowed}
          >
            {mutation.isPending ? t(($) => $.common.saving) : t(($) => $.baselines.confirm)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function CreateBaselineDialog({
  requirementId,
  requirementTitle,
  requirementScope,
  open,
  onOpenChange,
  onCreated,
}: {
  requirementId: string;
  requirementTitle?: string;
  requirementScope?: CollabScope;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated?: (baseline: Baseline) => void;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const scope = requirementScope ?? ctx.scope;
  const invalidate = useInvalidateCollab();
  const [form, setForm] = useState<SnapshotFormState>(initialBaselineForm);
  const [touched, setTouched] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [discardOpen, setDiscardOpen] = useState(false);

  const missing = touched ? validateSnapshotForm(form) : [];
  const dirty = !isSameSnapshotForm(form, initialBaselineForm());

  const mutation = useMutation({
    mutationFn: () =>
      client.createBaseline({
        scope,
        requirement_id: requirementId,
        snapshot: formStateToSnapshot(form, requirementTitle ?? ""),
        target: form.target.trim(),
      }),
  });

  const close = () => {
    setForm(initialBaselineForm());
    setTouched(false);
    setError(null);
    setDiscardOpen(false);
    onOpenChange(false);
  };

  const requestClose = () => {
    if (mutation.isPending) return;
    if (dirty) {
      setDiscardOpen(true);
      return;
    }
    close();
  };

  useRequirementDraftGuard(
    "workbench",
    {
      dirty,
      busy: mutation.isPending,
      discard: close,
    },
    "create-baseline",
  );

  const handleReload = async () => {
    setError(null);
    try {
      const items = (await client.listBaselines({ requirementId, scope })).items;
      const hasConfirmed = items.some((item) => item.state === "confirmed");
      await invalidate();
      if (hasConfirmed) {
        toast.message(t(($) => $.baselines.change_request_required));
        close();
        return;
      }
      toast.success(t(($) => $.toast.latest_loaded));
    } catch (err) {
      setError(err);
    }
  };

  const handleSubmit = async () => {
    setTouched(true);
    const invalid = validateSnapshotForm(form);
    if (invalid.length > 0) return;
    setError(null);
    try {
      const result = await mutation.mutateAsync();
      toast.success(t(($) => $.toast.baseline_created));
      close();
      await invalidate();
      onCreated?.(result.data);
    } catch (err) {
      setError(err);
    }
  };

  return (
    <>
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!next) requestClose();
          else onOpenChange(true);
        }}
      >
        <DialogContent className="max-h-[85%] overflow-y-auto sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle>{t(($) => $.baselines.create_dialog_title)}</DialogTitle>
            <DialogDescription>{t(($) => $.baselines.create_dialog_description)}</DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            {missing.length > 0 ? (
              <Alert variant="destructive">
                <AlertDescription>{t(($) => $.baselines.snapshot_incomplete)}</AlertDescription>
              </Alert>
            ) : null}
            <SnapshotForm
              value={form}
              onChange={setForm}
              idPrefix="collab-create-baseline"
              errors={missing}
              scope={scope}
            />
            <CollabErrorAlert error={error} onReload={() => void handleReload()} />
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={requestClose} disabled={mutation.isPending}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button type="button" onClick={() => void handleSubmit()} disabled={mutation.isPending}>
              {mutation.isPending ? t(($) => $.common.saving) : t(($) => $.baselines.create)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <DiscardChangesDialog
        open={discardOpen}
        onOpenChange={setDiscardOpen}
        onDiscard={close}
      />
    </>
  );
}

/** Prefill a snapshot form from an existing baseline snapshot. */
export function baselineToForm(baseline: Baseline): SnapshotFormState {
  return snapshotToForm(baseline.snapshot);
}

export function BaselineVersionList({
  baselines,
  currentBaselineId,
  showConfirm = true,
  onConfirmClick,
  onCompare,
}: {
  baselines: Baseline[];
  currentBaselineId?: string;
  showConfirm?: boolean;
  onConfirmClick?: (baseline: Baseline) => void;
  onCompare?: (from: Baseline, to: Baseline) => void;
}) {
  const { t } = useT("collab_t03");
  const wsPaths = useCollabPaths();
  const sorted = [...baselines].sort((a, b) => b.no - a.no);
  const current = baselines.find((baseline) => baseline.id === currentBaselineId);

  return (
    <ul className="flex flex-col gap-3">
      {sorted.map((baseline) => {
        const confirmable = baseline.state === "draft";
        // List items carry no per-item authorization. The confirm dialog
        // resolves detail allowed_actions before enabling submission.
        const confirmAllowed = confirmable;
        const supersededBy = baselines.find((item) => item.source_baseline_id === baseline.id);
        const supersedes = baseline.source_baseline_id
          ? baselines.find((item) => item.id === baseline.source_baseline_id)
          : undefined;
        return (
          <li key={baseline.id} className="rounded-lg border p-3">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-title-sm font-medium">
                {baseline.no > 0
                  ? t(($) => $.common.baseline_version, { no: baseline.no })
                  : baseline.title || t(($) => $.baselines.draft_unversioned)}
              </span>
              <BaselineStatusBadge status={baseline.state} />
              {baseline.target ? (
                <span className="text-caption text-muted-foreground">{baseline.target}</span>
              ) : null}
              <div className="ml-auto flex flex-wrap items-center gap-2">
                {wsPaths ? (
                  <Button
                    variant="outline"
                    size="sm"
                    nativeButton={false}
                    render={<AppLink href={wsPaths.collabBaseline(baseline.id)} />}
                  >
                    {t(($) => $.baselines.view_detail)}
                  </Button>
                ) : null}
                {(baseline.state === "confirmed" || baseline.state === "superseded") &&
                current &&
                current.id !== baseline.id &&
                onCompare ? (
                  <Button variant="outline" size="sm" onClick={() => onCompare(baseline, current)}>
                    <ArrowLeftRight />
                    {t(($) => $.baselines.compare_with_current)}
                  </Button>
                ) : null}
                {showConfirm && confirmable ? (
                  <Button
                    size="sm"
                    disabled={!confirmAllowed}
                    title={!confirmAllowed ? t(($) => $.baselines.confirm_requires_action) : undefined}
                    onClick={() => onConfirmClick?.(baseline)}
                  >
                    <Check />
                    {t(($) => $.baselines.confirm)}
                  </Button>
                ) : null}
              </div>
            </div>
            <p className="mt-2 line-clamp-2 text-body text-muted-foreground">
              {baseline.snapshot.goal}
            </p>
            <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-caption text-muted-foreground">
              {baseline.created_at ? (
                <span>
                  {t(($) => $.common.created)}: {formatDateTime(baseline.created_at)}
                  {baseline.created_by_name || baseline.created_by
                    ? ` ${t(($) => $.common.by, {
                        name: actorName(baseline.created_by_name, baseline.created_by, t(($) => $.common.unknown_actor)),
                      })}`
                    : ""}
                </span>
              ) : null}
              {baseline.state === "confirmed" && baseline.confirmed_at ? (
                <span>
                  {formatDateTime(baseline.confirmed_at)}
                  {baseline.confirmed_by_name || baseline.confirmed_by
                    ? ` ${t(($) => $.common.by, {
                        name: actorName(baseline.confirmed_by_name, baseline.confirmed_by, t(($) => $.common.unknown_actor)),
                      })}`
                    : ""}
                </span>
              ) : null}
            </div>
            {baseline.state === "confirmed" ? (
              <p className="mt-2 text-caption text-muted-foreground">
                {t(($) => $.baselines.immutable_note)}
              </p>
            ) : null}
            {baseline.state === "superseded" ? (
              <p className="mt-2 text-caption text-muted-foreground">
                {t(($) => $.baselines.superseded_note)}
                {supersededBy ? (
                  <>
                    {" "}
                    {t(($) => $.baselines.superseded_by, { no: supersededBy.no })}{" "}
                    {wsPaths ? (
                      <AppLink
                        href={wsPaths.collabBaseline(supersededBy.id)}
                        className="underline underline-offset-4"
                      >
                        {t(($) => $.common.open_baseline)}
                      </AppLink>
                    ) : null}
                  </>
                ) : null}
              </p>
            ) : null}
            {supersedes ? (
              <p className="mt-1 text-caption text-muted-foreground">
                {t(($) => $.baselines.supersedes, { no: supersedes.no })}
              </p>
            ) : null}
            {confirmable && !confirmAllowed ? (
              <p className="mt-2 text-caption text-muted-foreground">
                {t(($) => $.baselines.confirm_requires_action)}
              </p>
            ) : null}
          </li>
        );
      })}
    </ul>
  );
}

export function BaselinesPanel({
  requirementId,
  requirementTitle,
  requirementScope,
}: {
  requirementId: string;
  requirementTitle?: string;
  requirementScope?: CollabScope;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const wsPaths = useCollabPaths();
  const { push } = useNavigation();
  const [createOpen, setCreateOpen] = useState(false);
  const [confirming, setConfirming] = useState<Baseline | null>(null);
  const query = useQuery(
    collabBaselinesOptions(client, ctx, requirementId, requirementScope),
  );

  const baselines = query.data ?? [];
  const current = baselines.find((baseline) => baseline.state === "confirmed");

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-title-sm font-medium">{t(($) => $.baselines.title)}</h2>
          <p className="text-caption text-muted-foreground">{t(($) => $.baselines.subtitle)}</p>
        </div>
        {current ? (
          <Button
            type="button"
            size="sm"
            disabled={!wsPaths}
            onClick={() => {
              if (wsPaths) push(wsPaths.collabChanges(requirementId));
            }}
          >
            <Plus />
            {t(($) => $.baselines.start_change_request)}
          </Button>
        ) : (
          <Button type="button" size="sm" onClick={() => setCreateOpen(true)}>
            <Plus />
            {t(($) => $.baselines.create)}
          </Button>
        )}
      </div>
      {current ? (
        <p className="text-caption text-muted-foreground" role="note">
          {t(($) => $.baselines.change_request_required)}
        </p>
      ) : null}

      {query.isLoading ? (
        <LoadingBlock />
      ) : query.error ? (
        <ErrorBlock error={query.error} onRetry={() => void query.refetch()} />
      ) : baselines.length === 0 ? (
        <EmptyBlock title={t(($) => $.baselines.empty_requirement)} />
      ) : (
        <BaselineVersionList
          baselines={baselines}
          currentBaselineId={current?.id}
          onConfirmClick={(baseline) => setConfirming(baseline)}
          onCompare={(from, to) =>
            wsPaths ? push(wsPaths.collabBaselineCompare(from.id, to.id)) : undefined
          }
        />
      )}

      <CreateBaselineDialog
        requirementId={requirementId}
        requirementTitle={requirementTitle}
        requirementScope={requirementScope}
        open={createOpen}
        onOpenChange={setCreateOpen}
      />
      {confirming ? (
        <ConfirmBaselineDialog
          baseline={confirming}
          open
          onOpenChange={(open) => {
            if (!open) setConfirming(null);
          }}
        />
      ) : null}
    </div>
  );
}

/** Read-only full snapshot plus metadata for a single baseline. */
export function BaselineDetailView({ baseline }: { baseline: Baseline }) {
  const { t } = useT("collab_t03");
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-title-lg font-medium">
          {baseline.no > 0
            ? t(($) => $.common.baseline_version, { no: baseline.no })
            : baseline.title || t(($) => $.baselines.draft_unversioned)}
        </span>
        <BaselineStatusBadge status={baseline.state} />
        {baseline.requirement_title ? (
          <span className="text-body text-muted-foreground">{baseline.requirement_title}</span>
        ) : null}
      </div>
      {baseline.state === "confirmed" ? (
        <Alert>
          <Lock />
          <AlertDescription>{t(($) => $.baselines.immutable_note)}</AlertDescription>
        </Alert>
      ) : null}
      {baseline.state === "superseded" ? (
        <Alert>
          <AlertDescription>{t(($) => $.baselines.superseded_note)}</AlertDescription>
        </Alert>
      ) : null}
      <dl className="grid gap-2 text-caption text-muted-foreground sm:grid-cols-2">
        {baseline.target ? (
          <div>
            <dt className="inline">{t(($) => $.baselines.target_label)}: </dt>
            <dd className="inline">{baseline.target}</dd>
          </div>
        ) : null}
        {baseline.created_at ? (
          <div>
            <dt className="inline">{t(($) => $.common.created)}: </dt>
            <dd className="inline">{formatDateTime(baseline.created_at)}</dd>
          </div>
        ) : null}
        {baseline.confirmed_at ? (
          <div>
            <dt className="inline">{t(($) => $.common.confirmed)}: </dt>
            <dd className="inline">
              {formatDateTime(baseline.confirmed_at)}
              {baseline.confirmed_by_name || baseline.confirmed_by
                ? ` ${t(($) => $.common.by, {
                    name: actorName(baseline.confirmed_by_name, baseline.confirmed_by, t(($) => $.common.unknown_actor)),
                  })}`
                : ""}
            </dd>
          </div>
        ) : null}
        {baseline.proof?.ref ? (
          <div>
            <dt className="inline">{t(($) => $.proof.title)}: </dt>
            <dd className="inline">
              {baseline.proof.type ? `${baseline.proof.type} · ` : ""}
              {baseline.proof.ref}
              {baseline.proof.note ? ` · ${baseline.proof.note}` : ""}
            </dd>
          </div>
        ) : null}
      </dl>
      {baseline.acceptance_refs.length > 0 ? (
        <section className="rounded-lg border p-4">
          <h3 className="mb-2 text-title-sm font-medium">{t(($) => $.fields.acceptance_refs)}</h3>
          <ul className="list-disc pl-4 text-body">
            {baseline.acceptance_refs.map((ref, index) => (
              <li key={`${ref.kind}-${index}`}>
                {ref.kind} · {ref.criteria} · {ref.assignee}
              </li>
            ))}
          </ul>
        </section>
      ) : null}
      <section className="rounded-lg border p-4">
        <h3 className="mb-3 text-title-sm font-medium">{t(($) => $.baselines.snapshot)}</h3>
        <SnapshotView snapshot={baseline.snapshot} />
      </section>
    </div>
  );
}
