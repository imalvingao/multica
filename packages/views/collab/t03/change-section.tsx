"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Plus } from "@multica/ui/icons";
import { toast } from "sonner";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import { Label } from "@multica/ui/components/ui/label";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  applyDeltaToSnapshot,
  buildChangeDelta,
  canAct,
  collabBaselinesOptions,
  collabChangesOptions,
  diffCountLabel,
  type Baseline,
  type BaselineSnapshot,
  type ChangeDecision,
  type ChangeRequest,
  type CollabScope,
  type Proof,
} from "@multica/core/collab/t03";
import type { PickerLoadInput, PickerOption } from "@multica/core/collab/pickers";
import { AppLink, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { EntityPicker } from "../pickers";
import { useRequirementDraftGuard } from "../requirement-draft-guard";
import {
  useCollabClient,
  useCollabPaths,
  useCollabQueryContext,
  useInvalidateCollab,
} from "./context";
import {
  ChangeStatusBadge,
  CollabErrorAlert,
  DiscardChangesDialog,
  EMPTY_PROOF,
  EmptyBlock,
  ErrorBlock,
  ImpactForm,
  LoadingBlock,
  ProofFields,
  SnapshotForm,
  actorName,
  emptyImpactForm,
  emptyFormState,
  formStateToSnapshot,
  formatDateTime,
  impactFormToValue,
  impactToForm,
  isSameImpactForm,
  isSameSnapshotForm,
  snapshotToForm,
  validateSnapshotForm,
  type ImpactFormState,
  type SnapshotFormField,
  type SnapshotFormState,
} from "./shared";

const EDITABLE_CHANGE_STATES = ["draft", "assessing", "pending_confirm"];

function ChangeFormFields({
  baselines,
  sourceId,
  onSourceChange,
  sourceLocked,
  form,
  onFormChange,
  missing,
  reason,
  onReasonChange,
  reasonMissing,
  impactForm,
  onImpactFormChange,
  idPrefix,
  scope,
  requirementId,
  snapshotCriteria,
  priorityOptions,
}: {
  baselines: Baseline[];
  sourceId: string;
  onSourceChange: (id: string) => void;
  sourceLocked?: boolean;
  form: SnapshotFormState;
  onFormChange: (state: SnapshotFormState) => void;
  missing: SnapshotFormField[];
  reason: string;
  onReasonChange: (value: string) => void;
  reasonMissing: boolean;
  impactForm: ImpactFormState;
  onImpactFormChange: (state: ImpactFormState) => void;
  idPrefix: string;
  scope?: CollabScope;
  requirementId?: string;
  snapshotCriteria?: string[];
  priorityOptions?: string[];
}) {
  const { t } = useT("collab_t03");
  const sourceSelectId = `${idPrefix}-source`;
  const reasonId = `${idPrefix}-reason`;
  const baselineLabel = useCallback(
    (baseline: Baseline) => {
      const version = t(($) => $.common.baseline_version, { no: baseline.no });
      return baseline.snapshot.title ? `${version} · ${baseline.snapshot.title}` : version;
    },
    [t],
  );
  const sourceOptions = useMemo(
    () =>
      baselines.map((baseline) => ({
        id: baseline.id,
        label: baselineLabel(baseline),
        hint: baseline.target || baseline.snapshot.title || undefined,
      })),
    [baselines, baselineLabel],
  );
  const loadSourceBaselines = useCallback(
    async (input: PickerLoadInput) => {
      const q = (input.q ?? "").trim().toLowerCase();
      const items: PickerOption[] = sourceOptions
        .filter(
          (option) =>
            !q ||
            option.label.toLowerCase().includes(q) ||
            option.hint?.toLowerCase().includes(q) ||
            option.id.toLowerCase().includes(q),
        )
        .map((option) => ({
          kind: "baseline",
          id: option.id,
          label: option.label,
          hint: option.hint,
        }));
      return { items, nextCursor: null };
    },
    [sourceOptions],
  );
  const resolveSourceBaseline = useCallback(
    async (id: string) => {
      const found = sourceOptions.find((option) => option.id === id);
      return found
        ? { kind: "baseline", id: found.id, label: found.label, hint: found.hint }
        : null;
    },
    [sourceOptions],
  );
  return (
    <div className="flex flex-col gap-4">
      {!sourceLocked ? (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={sourceSelectId}>{t(($) => $.changes.source_baseline)}</Label>
          <EntityPicker
            id={sourceSelectId}
            idPrefix={sourceSelectId}
            kind="baseline"
            multiple={false}
            value={sourceId ? { kind: "baseline", id: sourceId } : null}
            onChange={(next) => {
              const picked = Array.isArray(next) ? next[0] : next;
              onSourceChange(picked?.id ?? "");
            }}
            load={loadSourceBaselines}
            resolve={resolveSourceBaseline}
            aria-label={t(($) => $.changes.source_baseline)}
            placeholder={t(($) => $.changes.source_required)}
          />
        </div>
      ) : null}
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={reasonId}>{t(($) => $.changes.reason)}</Label>
        <Textarea
          id={reasonId}
          value={reason}
          onChange={(event) => onReasonChange(event.target.value)}
          placeholder={t(($) => $.changes.reason_placeholder)}
          rows={2}
          aria-invalid={reasonMissing ? true : undefined}
        />
        {reasonMissing ? (
          <p className="text-caption text-destructive" role="alert">
            {t(($) => $.changes.reason_required)}
          </p>
        ) : null}
      </div>
      <div>
        <h3 className="mb-2 text-title-sm font-medium">{t(($) => $.changes.proposed_snapshot)}</h3>
        <SnapshotForm
          value={form}
          onChange={onFormChange}
          idPrefix={`${idPrefix}-snapshot`}
          errors={missing}
          scope={scope}
          priorityOptions={priorityOptions}
        />
      </div>
      <div>
        <h3 className="mb-2 text-title-sm font-medium">{t(($) => $.changes.impact)}</h3>
        <ImpactForm
          value={impactForm}
          onChange={onImpactFormChange}
          idPrefix={`${idPrefix}-impact`}
          scope={scope}
          requirementId={requirementId}
          snapshotCriteria={snapshotCriteria}
        />
      </div>
    </div>
  );
}

export function CreateChangeDialog({
  requirementTitle,
  requirementScope,
  baselines,
  open,
  onOpenChange,
  onCreated,
}: {
  requirementTitle?: string;
  requirementScope?: CollabScope;
  baselines: Baseline[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated?: (change: ChangeRequest) => void;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const scope = requirementScope ?? ctx.scope;
  const invalidate = useInvalidateCollab();
  const confirmed = useMemo(
    () => baselines.filter((baseline) => baseline.state === "confirmed"),
    [baselines],
  );
  const initialSource = confirmed[0];
  const [sourceId, setSourceId] = useState(initialSource?.id ?? "");
  const [form, setForm] = useState<SnapshotFormState>(() =>
    initialSource ? snapshotToForm(initialSource.snapshot) : emptyFormState(),
  );
  const [reason, setReason] = useState("");
  const [impactForm, setImpactForm] = useState<ImpactFormState>(emptyImpactForm);
  const [touched, setTouched] = useState(false);
  const impactDurationMissing = touched && !impactForm.affected_duration.trim();
  const [error, setError] = useState<unknown>(null);
  const [reloadedConfirmed, setReloadedConfirmed] = useState<Baseline[] | null>(null);
  const [discardOpen, setDiscardOpen] = useState(false);

  const availableConfirmed = reloadedConfirmed ?? confirmed;

  useEffect(() => {
    if (!sourceId && availableConfirmed.length > 0) {
      const first = availableConfirmed[0];
      if (first) {
        setSourceId(first.id);
        setForm(snapshotToForm(first.snapshot));
      }
    }
  }, [availableConfirmed, sourceId]);

  const source = availableConfirmed.find((baseline) => baseline.id === sourceId);
  const missing = touched ? validateSnapshotForm(form) : [];
  const reasonMissing = touched && !reason.trim();
  const sourceMissing = touched && !source;

  const proposed = formStateToSnapshot(form, source?.snapshot.title || requirementTitle || "");
  const delta = source ? buildChangeDelta(source.snapshot, proposed) : {};
  const initialConfirmed = confirmed[0];
  const dirty =
    sourceId !== (initialConfirmed?.id ?? "") ||
    !isSameSnapshotForm(form, source ? snapshotToForm(source.snapshot) : emptyFormState()) ||
    reason !== "" ||
    !isSameImpactForm(impactForm, emptyImpactForm());

  const mutation = useMutation({
    mutationFn: () => {
      if (!source) throw new Error("missing source baseline");
      return client.createChange({
        scope,
        requirement_id: source.requirement_id,
        from_id: source.id,
        reason: reason.trim(),
        delta,
        impact: impactFormToValue(impactForm),
      });
    },
  });

  const reset = () => {
    const first = availableConfirmed[0] ?? confirmed[0];
    setSourceId(first?.id ?? "");
    setForm(first ? snapshotToForm(first.snapshot) : emptyFormState());
    setReason("");
    setImpactForm(emptyImpactForm());
    setTouched(false);
    setError(null);
    setReloadedConfirmed(null);
    setDiscardOpen(false);
  };

  const close = () => {
    reset();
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
    "create-change",
  );

  const handleSourceChange = (nextId: string) => {
    setSourceId(nextId);
    const next = availableConfirmed.find((baseline) => baseline.id === nextId);
    if (next) setForm(snapshotToForm(next.snapshot));
  };

  const deltaEmpty = touched && source && diffCountLabel(delta) === 0;

  const handleReload = async () => {
    setError(null);
    try {
      const requirementId = availableConfirmed[0]?.requirement_id ?? "";
      const items = requirementId
        ? (await client.listBaselines({ requirementId, scope })).items
        : [];
      const fresh = items.filter((item) => item.state === "confirmed");
      await invalidate();
      if (requirementId && fresh.length === 0) {
        toast.message(t(($) => $.toast.latest_loaded));
        close();
        return;
      }
      if (fresh.length > 0) {
        setReloadedConfirmed(fresh);
        const nextSource = fresh.find((item) => item.id === sourceId) ?? fresh[0];
        if (nextSource && nextSource.id !== sourceId) {
          setSourceId(nextSource.id);
          setForm(snapshotToForm(nextSource.snapshot));
        }
      }
      toast.success(t(($) => $.toast.latest_loaded));
    } catch (err) {
      setError(err);
    }
  };

  const handleSubmit = async () => {
    setTouched(true);
    if (!source || !reason.trim()) return;
    if (validateSnapshotForm(form).length > 0) return;
    if (diffCountLabel(delta) === 0) return;
    if (!impactForm.affected_duration.trim()) return;
    setError(null);
    try {
      const result = await mutation.mutateAsync();
      toast.success(t(($) => $.toast.change_created));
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
            <DialogTitle>{t(($) => $.changes.create_dialog_title)}</DialogTitle>
            <DialogDescription>{t(($) => $.changes.create_dialog_description)}</DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            {availableConfirmed.length === 0 ? (
              <Alert variant="destructive">
                <AlertDescription>{t(($) => $.baselines.no_confirmed)}</AlertDescription>
              </Alert>
            ) : null}
            {sourceMissing ? (
              <Alert variant="destructive">
                <AlertDescription>{t(($) => $.changes.source_required)}</AlertDescription>
              </Alert>
            ) : null}
            {source ? (
              <ChangeFormFields
                baselines={availableConfirmed}
                sourceId={sourceId}
                onSourceChange={handleSourceChange}
                form={form}
                onFormChange={setForm}
                missing={missing}
                reason={reason}
                onReasonChange={setReason}
                reasonMissing={reasonMissing}
                impactForm={impactForm}
                onImpactFormChange={setImpactForm}
                idPrefix="collab-create-change"
                scope={source.scope ?? scope}
                requirementId={source.requirement_id}
                snapshotCriteria={source.snapshot.acceptance_criteria}
                priorityOptions={availableConfirmed
                  .map((baseline) => baseline.snapshot.priority)
                  .filter(Boolean)}
              />
            ) : null}
            {deltaEmpty ? (
              <Alert variant="destructive">
                <AlertDescription>{t(($) => $.changes.delta_empty)}</AlertDescription>
              </Alert>
            ) : null}
            {impactDurationMissing ? (
              <Alert variant="destructive">
                <AlertDescription>{t(($) => $.changes.affected_duration_required)}</AlertDescription>
              </Alert>
            ) : null}
            <CollabErrorAlert error={error} onReload={() => void handleReload()} />
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={requestClose} disabled={mutation.isPending}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button
              type="button"
              onClick={() => void handleSubmit()}
              disabled={mutation.isPending || availableConfirmed.length === 0}
            >
              {mutation.isPending ? t(($) => $.common.saving) : t(($) => $.changes.create)}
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

export function EditChangeDialog({
  change,
  sourceSnapshot,
  open,
  onOpenChange,
  onUpdated,
}: {
  change: ChangeRequest;
  sourceSnapshot: BaselineSnapshot | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onUpdated?: (change: ChangeRequest) => void;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const invalidate = useInvalidateCollab();
  const initialForm = sourceSnapshot
    ? snapshotToForm(applyDeltaToSnapshot(sourceSnapshot, change.delta))
    : emptyFormState();
  const initialImpactForm = impactToForm(change.impact);
  const [currentChange, setCurrentChange] = useState(change);
  const [form, setForm] = useState<SnapshotFormState>(initialForm);
  const [reason, setReason] = useState(change.reason);
  const [impactForm, setImpactForm] = useState<ImpactFormState>(initialImpactForm);
  const [baseline, setBaseline] = useState({
    form: initialForm,
    reason: change.reason,
    impact: initialImpactForm,
  });
  const [touched, setTouched] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [discardOpen, setDiscardOpen] = useState(false);

  const missing = touched ? validateSnapshotForm(form) : [];
  const reasonMissing = touched && !reason.trim();
  const impactDurationMissing = touched && !impactForm.affected_duration.trim();
  const proposed = formStateToSnapshot(form, sourceSnapshot?.title ?? "");
  const delta = sourceSnapshot ? buildChangeDelta(sourceSnapshot, proposed) : {};
  const dirty =
    !isSameSnapshotForm(form, baseline.form) ||
    reason !== baseline.reason ||
    !isSameImpactForm(impactForm, baseline.impact);

  const mutation = useMutation({
    mutationFn: () =>
      client.updateChange(
        currentChange.id,
        {
          reason: reason.trim(),
          delta,
          impact: impactFormToValue(impactForm),
        },
        { ifMatch: currentChange.rev },
      ),
  });

  const close = () => {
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
    "edit-change",
  );

  const handleReload = async () => {
    setError(null);
    try {
      const latest = (await client.getChange(currentChange.id)).data;
      await invalidate();
      const editable =
        EDITABLE_CHANGE_STATES.includes(latest.state) && canAct(latest.allowed_actions, "update");
      if (!editable) {
        toast.message(t(($) => $.toast.latest_loaded));
        close();
        return;
      }
      setCurrentChange(latest);
      const freshForm = sourceSnapshot
        ? snapshotToForm(applyDeltaToSnapshot(sourceSnapshot, latest.delta))
        : emptyFormState();
      const freshImpact = impactToForm(latest.impact);
      setForm(freshForm);
      setReason(latest.reason);
      setImpactForm(freshImpact);
      setBaseline({ form: freshForm, reason: latest.reason, impact: freshImpact });
      setTouched(false);
      toast.success(t(($) => $.toast.latest_loaded));
    } catch (err) {
      setError(err);
    }
  };

  const handleSubmit = async () => {
    setTouched(true);
    if (!sourceSnapshot || !reason.trim()) return;
    if (validateSnapshotForm(form).length > 0) return;
    if (!impactForm.affected_duration.trim()) return;
    setError(null);
    try {
      const result = await mutation.mutateAsync();
      toast.success(t(($) => $.toast.change_updated));
      close();
      await invalidate();
      onUpdated?.(result.data);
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
            <DialogTitle>{t(($) => $.changes.edit_dialog_title)}</DialogTitle>
            <DialogDescription>{t(($) => $.changes.edit_dialog_description)}</DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            {sourceSnapshot ? (
              <ChangeFormFields
                baselines={[]}
                sourceId={currentChange.from_id}
                onSourceChange={() => undefined}
                sourceLocked
                form={form}
                onFormChange={setForm}
                missing={missing}
                reason={reason}
                onReasonChange={setReason}
                reasonMissing={reasonMissing}
                impactForm={impactForm}
                onImpactFormChange={setImpactForm}
                idPrefix="collab-edit-change"
                scope={currentChange.scope}
                requirementId={currentChange.requirement_id}
                snapshotCriteria={sourceSnapshot?.acceptance_criteria}
                priorityOptions={
                  sourceSnapshot?.priority ? [sourceSnapshot.priority] : undefined
                }
              />
            ) : (
              <Alert variant="destructive">
                <AlertDescription>{t(($) => $.common.error_title)}</AlertDescription>
              </Alert>
            )}
            {impactDurationMissing ? (
              <Alert variant="destructive">
                <AlertDescription>{t(($) => $.changes.affected_duration_required)}</AlertDescription>
              </Alert>
            ) : null}
            <CollabErrorAlert error={error} onReload={() => void handleReload()} />
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={requestClose} disabled={mutation.isPending}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button
              type="button"
              onClick={() => void handleSubmit()}
              disabled={mutation.isPending || !sourceSnapshot}
            >
              {mutation.isPending ? t(($) => $.common.saving) : t(($) => $.common.submit)}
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

export function AdvanceChangeDialog({
  change,
  open,
  onOpenChange,
  onAdvanced,
}: {
  change: ChangeRequest;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onAdvanced?: (change: ChangeRequest) => void;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const invalidate = useInvalidateCollab();
  const [currentChange, setCurrentChange] = useState(change);
  const [error, setError] = useState<unknown>(null);
  const nextState = currentChange.state === "draft" ? "assessing" : "pending_confirm";
  const allowed =
    canAct(currentChange.allowed_actions, "update") &&
    (currentChange.state === "draft" || currentChange.state === "assessing");

  const mutation = useMutation({
    mutationFn: () => client.updateChange(currentChange.id, { state: nextState }, { ifMatch: currentChange.rev }),
  });

  const close = () => {
    setCurrentChange(change);
    setError(null);
    onOpenChange(false);
  };

  useRequirementDraftGuard(
    "workbench",
    {
      dirty: false,
      busy: mutation.isPending,
      discard: close,
    },
    "advance-change",
  );

  const handleReload = async () => {
    setError(null);
    try {
      const latest = (await client.getChange(currentChange.id)).data;
      await invalidate();
      if (!EDITABLE_CHANGE_STATES.includes(latest.state) || !canAct(latest.allowed_actions, "update")) {
        toast.message(t(($) => $.toast.latest_loaded));
        close();
        return;
      }
      setCurrentChange(latest);
      toast.success(t(($) => $.toast.latest_loaded));
    } catch (err) {
      setError(err);
    }
  };

  const handleSubmit = async () => {
    setError(null);
    try {
      const result = await mutation.mutateAsync();
      toast.success(t(($) => $.toast.change_updated));
      close();
      await invalidate();
      onAdvanced?.(result.data);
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
          <DialogTitle>{t(($) => $.changes.advance_dialog_title)}</DialogTitle>
          <DialogDescription>
            {t(($) => $.changes.advance_dialog_description, { state: nextState })}
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          {!allowed ? (
            <Alert variant="destructive">
              <AlertDescription>{t(($) => $.common.read_only)}</AlertDescription>
            </Alert>
          ) : null}
          <CollabErrorAlert error={error} onReload={() => void handleReload()} />
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={close} disabled={mutation.isPending}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button type="button" onClick={() => void handleSubmit()} disabled={mutation.isPending || !allowed}>
            {mutation.isPending ? t(($) => $.common.saving) : t(($) => $.common.submit)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function DecideChangeDialog({
  change,
  open,
  onOpenChange,
  onDecided,
}: {
  change: ChangeRequest;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDecided?: (result: { decision: ChangeDecision; baseline_id: string | null; baseline_no: number | null }) => void;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const invalidate = useInvalidateCollab();
  const [currentChange, setCurrentChange] = useState(change);
  const [decision, setDecision] = useState<ChangeDecision>("approve");
  const [proof, setProof] = useState<Proof>(EMPTY_PROOF);
  const [touched, setTouched] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const proofMissing = touched && !proof.ref.trim();
  const decideAllowed =
    canAct(currentChange.allowed_actions, "decide") && currentChange.state === "pending_confirm";

  const mutation = useMutation({
    mutationFn: (input: { decision: ChangeDecision; proof: Proof }) =>
      client.decideChange(currentChange.id, input.decision, input.proof, { ifMatch: currentChange.rev }),
  });

  const close = () => {
    setCurrentChange(change);
    setDecision("approve");
    setProof(EMPTY_PROOF);
    setTouched(false);
    setError(null);
    onOpenChange(false);
  };

  useRequirementDraftGuard(
    "workbench",
    {
      dirty:
        decision !== "approve" ||
        proof.ref.trim() !== "" ||
        (proof.note ?? "").trim() !== "" ||
        proof.type !== EMPTY_PROOF.type,
      busy: mutation.isPending,
      discard: close,
    },
    "decide-change",
  );

  const handleReload = async () => {
    setError(null);
    try {
      const latest = (await client.getChange(currentChange.id)).data;
      await invalidate();
      const decidable =
        latest.state === "pending_confirm" && canAct(latest.allowed_actions, "decide");
      if (!decidable) {
        toast.message(t(($) => $.toast.latest_loaded));
        close();
        return;
      }
      setCurrentChange(latest);
      toast.success(t(($) => $.toast.latest_loaded));
    } catch (err) {
      setError(err);
    }
  };

  const handleSubmit = async () => {
    setTouched(true);
    if (!proof.ref.trim() || !decision) return;
    setError(null);
    try {
      const result = await mutation.mutateAsync({
        decision,
        proof: { ...proof, ref: proof.ref.trim() },
      });
      toast.success(
        decision === "approve" ? t(($) => $.toast.change_approved) : t(($) => $.toast.change_rejected),
      );
      close();
      await invalidate();
      onDecided?.({
        decision,
        baseline_id: result.data.baseline_id ?? null,
        baseline_no: result.data.no ?? null,
      });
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
          <DialogTitle>{t(($) => $.changes.decide_dialog_title)}</DialogTitle>
          <DialogDescription>{t(($) => $.changes.decide_dialog_description)}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          {!decideAllowed ? (
            <Alert variant="destructive">
              <AlertDescription>{t(($) => $.changes.decide_requires_action)}</AlertDescription>
            </Alert>
          ) : null}
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-decide-change-decision">{t(($) => $.changes.decision)}</Label>
            <Select
              items={[
                { value: "approve", label: t(($) => $.changes.decision_approve) },
                { value: "reject", label: t(($) => $.changes.decision_reject) },
              ]}
              value={decision}
              onValueChange={(value) => setDecision(String(value ?? "approve") as ChangeDecision)}
            >
              <SelectTrigger id="collab-decide-change-decision">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="approve">{t(($) => $.changes.decision_approve)}</SelectItem>
                <SelectItem value="reject">{t(($) => $.changes.decision_reject)}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <Alert variant={decision === "approve" ? "default" : "destructive"}>
            <AlertDescription>
              {decision === "approve" ? t(($) => $.changes.approve_warning) : t(($) => $.changes.reject_warning)}
            </AlertDescription>
          </Alert>
          <ProofFields
            value={proof}
            onChange={setProof}
            idPrefix="collab-decide-change"
            refError={proofMissing ? t(($) => $.proof.ref_required) : undefined}
          />
          <CollabErrorAlert error={error} onReload={() => void handleReload()} />
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={close} disabled={mutation.isPending}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button
            type="button"
            onClick={() => void handleSubmit()}
            disabled={mutation.isPending || !decideAllowed}
          >
            {mutation.isPending ? t(($) => $.common.saving) : t(($) => $.changes.decide)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function ArchiveChangeDialog({
  change,
  open,
  onOpenChange,
  onArchived,
}: {
  change: ChangeRequest;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onArchived?: (change: ChangeRequest | null) => void;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const invalidate = useInvalidateCollab();
  const [currentChange, setCurrentChange] = useState(change);
  const [error, setError] = useState<unknown>(null);
  const mutation = useMutation({
    mutationFn: () => client.archiveChange(currentChange.id, { ifMatch: currentChange.rev }),
  });

  const close = () => {
    setCurrentChange(change);
    setError(null);
    onOpenChange(false);
  };

  useRequirementDraftGuard(
    "workbench",
    {
      dirty: false,
      busy: mutation.isPending,
      discard: close,
    },
    "archive-change",
  );

  const handleReload = async () => {
    setError(null);
    try {
      const latest = (await client.getChange(currentChange.id)).data;
      await invalidate();
      const archivable =
        EDITABLE_CHANGE_STATES.includes(latest.state) && canAct(latest.allowed_actions, "archive");
      if (!archivable) {
        toast.message(t(($) => $.toast.latest_loaded));
        close();
        return;
      }
      setCurrentChange(latest);
      toast.success(t(($) => $.toast.latest_loaded));
    } catch (err) {
      setError(err);
    }
  };

  const handleSubmit = async () => {
    setError(null);
    try {
      const result = await mutation.mutateAsync();
      toast.success(t(($) => $.toast.change_closed));
      close();
      await invalidate();
      onArchived?.(result.data);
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
          <DialogTitle>{t(($) => $.changes.archive_dialog_title)}</DialogTitle>
          <DialogDescription>{t(($) => $.changes.archive_dialog_description)}</DialogDescription>
        </DialogHeader>
        <CollabErrorAlert error={error} onReload={() => void handleReload()} />
        <DialogFooter>
          <Button type="button" variant="outline" onClick={close} disabled={mutation.isPending}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button
            type="button"
            variant="destructive"
            onClick={() => void handleSubmit()}
            disabled={mutation.isPending}
          >
            {mutation.isPending ? t(($) => $.common.saving) : t(($) => $.changes.archive)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function baselineNoLabel(baselines: Baseline[], baselineId: string): string {
  const baseline = baselines.find((item) => item.id === baselineId);
  return baseline && baseline.no > 0 ? `v${baseline.no}` : baselineId;
}

export function ChangesPanel({
  requirementId,
  requirementTitle,
  requirementScope,
}: {
  requirementId?: string;
  requirementTitle?: string;
  requirementScope?: CollabScope;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const wsPaths = useCollabPaths();
  const { push } = useNavigation();
  const [createOpen, setCreateOpen] = useState(false);
  const changesQuery = useQuery(
    collabChangesOptions(client, ctx, requirementId, requirementScope),
  );
  const baselinesQuery = useQuery({
    ...collabBaselinesOptions(client, ctx, requirementId ?? "", requirementScope),
    enabled: Boolean(requirementId),
  });

  const changes = changesQuery.data ?? [];
  const baselines = baselinesQuery.data ?? [];

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-title-sm font-medium">{t(($) => $.changes.title)}</h2>
          <p className="text-caption text-muted-foreground">{t(($) => $.changes.subtitle)}</p>
        </div>
        {requirementId ? (
          <Button type="button" size="sm" onClick={() => setCreateOpen(true)}>
            <Plus />
            {t(($) => $.changes.create)}
          </Button>
        ) : null}
      </div>

      {changesQuery.isLoading ? (
        <LoadingBlock />
      ) : changesQuery.error ? (
        <ErrorBlock error={changesQuery.error} onRetry={() => void changesQuery.refetch()} />
      ) : changes.length === 0 ? (
        <EmptyBlock title={t(($) => $.changes.empty)} />
      ) : (
        <ul className="flex flex-col gap-3">
          {changes.map((change) => (
            <li key={change.id} className="rounded-lg border p-3">
              <div className="flex flex-wrap items-center gap-2">
                <ChangeStatusBadge status={change.state} />
                <span className="text-body font-medium">{change.reason}</span>
                <div className="ml-auto flex items-center gap-2">
                  {wsPaths ? (
                    <Button
                      variant="outline"
                      size="sm"
                      nativeButton={false}
                      render={<AppLink href={wsPaths.collabChange(change.id)} />}
                    >
                      {t(($) => $.common.view)}
                    </Button>
                  ) : null}
                </div>
              </div>
              <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-caption text-muted-foreground">
                <span>
                  {t(($) => $.changes.from_baseline)}: {baselineNoLabel(baselines, change.from_id)}
                </span>
                {change.to_id ? (
                  <span>
                    {t(($) => $.changes.to_baseline)}: {baselineNoLabel(baselines, change.to_id)}
                  </span>
                ) : null}
                {change.created_by_name || change.created_by ? (
                  <span>
                    {t(($) => $.changes.proposed_by)}:{" "}
                    {actorName(change.created_by_name, change.created_by, t(($) => $.common.unknown_actor))}
                  </span>
                ) : null}
                {change.created_at ? <span>{formatDateTime(change.created_at)}</span> : null}
              </div>
              {change.state !== "confirmed" && change.state !== "rejected" && change.state !== "merged" ? (
                <p className="mt-2 text-caption text-muted-foreground">{t(($) => $.changes.pending_note)}</p>
              ) : null}
            </li>
          ))}
        </ul>
      )}

      {requirementId ? (
        <CreateChangeDialog
          requirementTitle={requirementTitle}
          requirementScope={requirementScope}
          baselines={baselines}
          open={createOpen}
          onOpenChange={setCreateOpen}
          onCreated={(change) => {
            setCreateOpen(false);
            if (wsPaths) push(wsPaths.collabChange(change.id));
          }}
        />
      ) : null}
    </div>
  );
}
