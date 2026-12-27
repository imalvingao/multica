"use client";

import { useEffect, useMemo, useState } from "react";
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
  buildDeltaFields,
  canAct,
  collabBaselinesOptions,
  collabChangesOptions,
  type Baseline,
  type BaselineSnapshot,
  type ChangeDecision,
  type ChangeRequest,
  type Proof,
} from "@multica/core/collab";
import { AppLink, useNavigation } from "../navigation";
import { useT } from "../i18n";
import {
  useCollabClient,
  useCollabPaths,
  useCollabQueryContext,
  useInvalidateCollab,
} from "./context";
import {
  ChangeStatusBadge,
  CollabErrorAlert,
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
  snapshotToForm,
  validateSnapshotForm,
  type ImpactFormState,
  type SnapshotFormField,
  type SnapshotFormState,
} from "./shared";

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
  deltaSummary,
  onDeltaSummaryChange,
  impactForm,
  onImpactFormChange,
  idPrefix,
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
  deltaSummary: string;
  onDeltaSummaryChange: (value: string) => void;
  impactForm: ImpactFormState;
  onImpactFormChange: (state: ImpactFormState) => void;
  idPrefix: string;
}) {
  const { t } = useT("collab");
  const sourceSelectId = `${idPrefix}-source`;
  const reasonId = `${idPrefix}-reason`;
  const summaryId = `${idPrefix}-delta-summary`;
  return (
    <div className="flex flex-col gap-4">
      {!sourceLocked ? (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={sourceSelectId}>{t(($) => $.changes.source_baseline)}</Label>
          <Select
            items={baselines.map((baseline) => ({
              value: baseline.id,
              label: t(($) => $.common.baseline_version, { no: baseline.no }),
            }))}
            value={sourceId}
            onValueChange={(value) => onSourceChange(String(value ?? ""))}
          >
            <SelectTrigger id={sourceSelectId}>
              <SelectValue placeholder={t(($) => $.changes.source_required)} />
            </SelectTrigger>
            <SelectContent>
              {baselines.map((baseline) => (
                <SelectItem key={baseline.id} value={baseline.id}>
                  {t(($) => $.common.baseline_version, { no: baseline.no })}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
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
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={summaryId}>{t(($) => $.changes.delta_summary)}</Label>
        <Textarea
          id={summaryId}
          value={deltaSummary}
          onChange={(event) => onDeltaSummaryChange(event.target.value)}
          placeholder={t(($) => $.changes.delta_summary_placeholder)}
          rows={2}
        />
      </div>
      <div>
        <h3 className="mb-2 text-title-sm font-medium">{t(($) => $.changes.proposed_snapshot)}</h3>
        <SnapshotForm value={form} onChange={onFormChange} idPrefix={`${idPrefix}-snapshot`} errors={missing} />
      </div>
      <div>
        <h3 className="mb-2 text-title-sm font-medium">{t(($) => $.changes.impact)}</h3>
        <ImpactForm value={impactForm} onChange={onImpactFormChange} idPrefix={`${idPrefix}-impact`} />
      </div>
    </div>
  );
}

export function CreateChangeDialog({
  requirementTitle,
  baselines,
  open,
  onOpenChange,
  onCreated,
}: {
  requirementTitle?: string;
  baselines: Baseline[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated?: (change: ChangeRequest) => void;
}) {
  const { t } = useT("collab");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const invalidate = useInvalidateCollab();
  const confirmed = useMemo(
    () => baselines.filter((baseline) => baseline.status === "confirmed"),
    [baselines],
  );
  const initialSource = confirmed[0];
  const [sourceId, setSourceId] = useState(initialSource?.id ?? "");
  const [form, setForm] = useState<SnapshotFormState>(() =>
    initialSource
      ? snapshotToForm(initialSource.snapshot)
      : emptyFormState(),
  );
  const [reason, setReason] = useState("");
  const [deltaSummary, setDeltaSummary] = useState("");
  const [impactForm, setImpactForm] = useState<ImpactFormState>(emptyImpactForm);
  const [touched, setTouched] = useState(false);
  const [error, setError] = useState<unknown>(null);

  useEffect(() => {
    if (!sourceId && confirmed.length > 0) {
      const first = confirmed[0];
      if (first) {
        setSourceId(first.id);
        setForm(snapshotToForm(first.snapshot));
      }
    }
  }, [confirmed, sourceId]);

  const source = confirmed.find((baseline) => baseline.id === sourceId);
  const missing = touched ? validateSnapshotForm(form) : [];
  const reasonMissing = touched && !reason.trim();
  const sourceMissing = touched && !source;

  const proposed = formStateToSnapshot(form, source?.snapshot.title || requirementTitle || "");
  const deltaFields = source ? buildDeltaFields(source.snapshot, proposed) : [];

  const mutation = useMutation({
    mutationFn: () => {
      if (!source) throw new Error("missing source baseline");
      return client.createChange({
        scope: ctx.scope,
        from_id: source.id,
        reason: reason.trim(),
        delta: { summary: deltaSummary.trim() || reason.trim(), fields: deltaFields },
        impact: impactFormToValue(impactForm),
      });
    },
  });

  const reset = () => {
    setSourceId(confirmed[0]?.id ?? "");
    setForm(confirmed[0] ? snapshotToForm(confirmed[0].snapshot) : emptyFormState());
    setReason("");
    setDeltaSummary("");
    setImpactForm(emptyImpactForm());
    setTouched(false);
    setError(null);
  };

  const close = () => {
    reset();
    onOpenChange(false);
  };

  const handleSourceChange = (nextId: string) => {
    setSourceId(nextId);
    const next = confirmed.find((baseline) => baseline.id === nextId);
    if (next) setForm(snapshotToForm(next.snapshot));
  };

  const deltaEmpty = touched && source && deltaFields.length === 0;

  const handleSubmit = async () => {
    setTouched(true);
    if (!source || !reason.trim()) return;
    if (validateSnapshotForm(form).length > 0) return;
    if (deltaFields.length === 0) return;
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
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && mutation.isPending) return;
        if (!next) close();
        else onOpenChange(true);
      }}
    >
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t(($) => $.changes.create_dialog_title)}</DialogTitle>
          <DialogDescription>{t(($) => $.changes.create_dialog_description)}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          {confirmed.length === 0 ? (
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
              baselines={confirmed}
              sourceId={sourceId}
              onSourceChange={handleSourceChange}
              form={form}
              onFormChange={setForm}
              missing={missing}
              reason={reason}
              onReasonChange={setReason}
              reasonMissing={reasonMissing}
              deltaSummary={deltaSummary}
              onDeltaSummaryChange={setDeltaSummary}
              impactForm={impactForm}
              onImpactFormChange={setImpactForm}
              idPrefix="collab-create-change"
            />
          ) : null}
          {deltaEmpty ? (
            <Alert variant="destructive">
              <AlertDescription>{t(($) => $.changes.delta_empty)}</AlertDescription>
            </Alert>
          ) : null}
          <CollabErrorAlert error={error} onReload={() => setError(null)} />
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={close} disabled={mutation.isPending}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button
            type="button"
            onClick={() => void handleSubmit()}
            disabled={mutation.isPending || confirmed.length === 0}
          >
            {mutation.isPending ? t(($) => $.common.saving) : t(($) => $.changes.create)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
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
  const { t } = useT("collab");
  const client = useCollabClient();
  const invalidate = useInvalidateCollab();
  const initialForm = sourceSnapshot
    ? snapshotToForm(applyDeltaToSnapshot(sourceSnapshot, change.delta))
    : emptyFormState();
  const [form, setForm] = useState<SnapshotFormState>(initialForm);
  const [reason, setReason] = useState(change.reason);
  const [deltaSummary, setDeltaSummary] = useState(change.delta.summary);
  const [impactForm, setImpactForm] = useState<ImpactFormState>(() => impactToForm(change.impact));
  const [touched, setTouched] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const missing = touched ? validateSnapshotForm(form) : [];
  const reasonMissing = touched && !reason.trim();
  const proposed = formStateToSnapshot(form, sourceSnapshot?.title ?? "");
  const deltaFields = sourceSnapshot ? buildDeltaFields(sourceSnapshot, proposed) : [];
  const deltaEmpty = touched && sourceSnapshot && deltaFields.length === 0;

  const mutation = useMutation({
    mutationFn: () =>
      client.updateChange(
        change.id,
        {
          reason: reason.trim(),
          delta: { summary: deltaSummary.trim() || reason.trim(), fields: deltaFields },
          impact: impactFormToValue(impactForm),
        },
        { ifMatch: change.rev },
      ),
  });

  const close = () => {
    setTouched(false);
    setError(null);
    onOpenChange(false);
  };

  const handleSubmit = async () => {
    setTouched(true);
    if (!sourceSnapshot || !reason.trim()) return;
    if (validateSnapshotForm(form).length > 0 || deltaFields.length === 0) return;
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
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && mutation.isPending) return;
        if (!next) close();
        else onOpenChange(true);
      }}
    >
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t(($) => $.changes.edit_dialog_title)}</DialogTitle>
          <DialogDescription>{t(($) => $.changes.edit_dialog_description)}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          {sourceSnapshot ? (
            <ChangeFormFields
              baselines={[]}
              sourceId={change.from_id}
              onSourceChange={() => undefined}
              sourceLocked
              form={form}
              onFormChange={setForm}
              missing={missing}
              reason={reason}
              onReasonChange={setReason}
              reasonMissing={reasonMissing}
              deltaSummary={deltaSummary}
              onDeltaSummaryChange={setDeltaSummary}
              impactForm={impactForm}
              onImpactFormChange={setImpactForm}
              idPrefix="collab-edit-change"
            />
          ) : (
            <Alert variant="destructive">
              <AlertDescription>{t(($) => $.common.error_title)}</AlertDescription>
            </Alert>
          )}
          {deltaEmpty ? (
            <Alert variant="destructive">
              <AlertDescription>{t(($) => $.changes.delta_empty)}</AlertDescription>
            </Alert>
          ) : null}
          <CollabErrorAlert error={error} onReload={() => setError(null)} />
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={close} disabled={mutation.isPending}>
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
  const { t } = useT("collab");
  const client = useCollabClient();
  const invalidate = useInvalidateCollab();
  const [decision, setDecision] = useState<ChangeDecision>("approved");
  const [proof, setProof] = useState<Proof>(EMPTY_PROOF);
  const [touched, setTouched] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const proofMissing = touched && !proof.ref.trim();
  const decideAllowed = canAct(change.allowed_actions, "decide");

  const mutation = useMutation({
    mutationFn: (input: { decision: ChangeDecision; proof: Proof }) =>
      client.decideChange(change.id, input.decision, input.proof, { ifMatch: change.rev }),
  });

  const close = () => {
    setDecision("approved");
    setProof(EMPTY_PROOF);
    setTouched(false);
    setError(null);
    onOpenChange(false);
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
        decision === "approved" ? t(($) => $.toast.change_approved) : t(($) => $.toast.change_rejected),
      );
      close();
      await invalidate();
      onDecided?.({
        decision,
        baseline_id: result.data.baseline_id ?? null,
        baseline_no: result.data.baseline_no ?? null,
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
                { value: "approved", label: t(($) => $.changes.decision_approve) },
                { value: "rejected", label: t(($) => $.changes.decision_reject) },
              ]}
              value={decision}
              onValueChange={(value) => setDecision(String(value ?? "approved") as ChangeDecision)}
            >
              <SelectTrigger id="collab-decide-change-decision">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="approved">{t(($) => $.changes.decision_approve)}</SelectItem>
                <SelectItem value="rejected">{t(($) => $.changes.decision_reject)}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <Alert variant={decision === "approved" ? "default" : "destructive"}>
            <AlertDescription>
              {decision === "approved" ? t(($) => $.changes.approve_warning) : t(($) => $.changes.reject_warning)}
            </AlertDescription>
          </Alert>
          <ProofFields
            value={proof}
            onChange={setProof}
            idPrefix="collab-decide-change"
            refError={proofMissing ? t(($) => $.proof.ref_required) : undefined}
          />
          <CollabErrorAlert error={error} onReload={() => setError(null)} />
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
  const { t } = useT("collab");
  const client = useCollabClient();
  const invalidate = useInvalidateCollab();
  const [error, setError] = useState<unknown>(null);
  const mutation = useMutation({
    mutationFn: () => client.archiveChange(change.id, { ifMatch: change.rev }),
  });

  const close = () => {
    setError(null);
    onOpenChange(false);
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
        <CollabErrorAlert error={error} onReload={() => setError(null)} />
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

export function ChangesPanel({
  requirementId,
  requirementTitle,
}: {
  requirementId?: string;
  requirementTitle?: string;
}) {
  const { t } = useT("collab");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const wsPaths = useCollabPaths();
  const { push } = useNavigation();
  const [createOpen, setCreateOpen] = useState(false);
  const changesQuery = useQuery(collabChangesOptions(client, ctx, requirementId));
  const baselinesQuery = useQuery({
    ...collabBaselinesOptions(client, ctx, requirementId ?? ""),
    enabled: Boolean(requirementId) && createOpen,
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
                <ChangeStatusBadge status={change.status} />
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
                  {t(($) => $.changes.from_baseline)}:{" "}
                  {change.from_no != null
                    ? t(($) => $.common.baseline_version, { no: change.from_no })
                    : change.from_id}
                </span>
                {change.to_baseline_no != null ? (
                  <span>
                    {t(($) => $.changes.to_baseline)}:{" "}
                    {t(($) => $.common.baseline_version, { no: change.to_baseline_no })}
                  </span>
                ) : null}
                {change.proposed_by_name || change.proposed_by ? (
                  <span>
                    {t(($) => $.changes.proposed_by)}:{" "}
                    {actorName(change.proposed_by_name, change.proposed_by, t(($) => $.common.unknown_actor))}
                  </span>
                ) : null}
                {change.created_at ? <span>{formatDateTime(change.created_at)}</span> : null}
              </div>
              {change.status !== "confirmed" &&
              change.status !== "rejected" &&
              change.status !== "closed" ? (
                <p className="mt-2 text-caption text-muted-foreground">{t(($) => $.changes.pending_note)}</p>
              ) : null}
            </li>
          ))}
        </ul>
      )}

      {requirementId ? (
        <CreateChangeDialog
          requirementTitle={requirementTitle}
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
