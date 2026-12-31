"use client";

import * as React from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from "@multica/ui/components/ui/sheet";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import {
  buildSplitSolutionLock,
  canStartWithAgents,
  clearSplitBatches,
  clearSplitOfflineDraft,
  collabSplitApi,
  createSplitTreeState,
  defaultSplitEndpoint,
  defaultSplitSteps,
  detectSplitSolutionConflict,
  effectiveSplitSteps,
  hashSplitTree,
  isSplitConflictError,
  isSplitOfflineError,
  loadSplitOfflineDraft,
  mergeSplitViolations,
  newSplitIdempotencyKey,
  remapSplitSolutionNodes,
  setSplitStepAgent,
  splitAttemptRun,
  splitAvailableStepOptions,
  splitAvailableSteps,
  splitContextKey,
  splitErrorCode,
  splitKeys,
  splitLatestFailedAttempt,
  splitStepsPausedAt,
  splitStepsToEndpoint,
  toEditableNodes,
  toWireNodes,
  useCancelSplit,
  useConfirmSplit,
  useCreateSplitBatch,
  useGenerateSplit,
  useSaveSplitTree,
  useSplitBatch,
  useSplitOptions,
  validateSplitTree,
  type SplitAttempt,
  type SplitBatch,
  type SplitBatchCreateInput,
  type SplitEditableNode,
  type SplitKind,
  type SplitOfflineDraft,
  type SplitQueryContext,
  type SplitResultItem,
  type SplitRetryOptions,
  type SplitSolutionVersionInfo,
  type SplitSourceKind,
  type SplitStep,
  type SplitTreeEditState,
} from "@multica/core/collab/split";
import { CollabLink } from "../t10/shared";
import { useCollabActorDirectory } from "../t07/actor-picker";
import {
  SplitConflictCompare,
  SplitDiffPreview,
  SplitResultList,
} from "./diff-preview";
import {
  SplitOfflineBanner,
  SplitOfflineDiscardedNotice,
  SplitOfflineRestoredNotice,
} from "./offline-recovery";
import {
  kindLabel,
  sourceLabel,
  SplitErrorAlert,
  SplitSection,
  splitErrorMessage,
  splitGenerationErrorMessage,
  useSplitT,
  type SplitT,
} from "./shared";
import {
  SplitSolutionConflictCompare,
  SplitSolutionLockPanel,
} from "./solution-lock";
import { SplitTreeEditor } from "./tree-editor";

export type SplitScopeKind = "tenant" | "workspace" | "project";

export interface SplitSidebarSource {
  kind: SplitSourceKind;
  id: string;
  title?: string;
  code?: string;
}

export interface SplitSidebarContext extends SplitQueryContext {
  scopeKind?: SplitScopeKind;
  scopeLabel?: string;
}

export interface SplitSidebarProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  source: SplitSidebarSource;
  context: SplitSidebarContext;
  /** Existing batch to resume; omit/null to start a new split. */
  batchId?: string | null;
  breadcrumb?: Array<{ label: string; href?: string }>;
  baselineLabel?: string;
  existingPrimaryId?: string;
  sourceRev?: number;
  snapshotHash?: string;
  startSteps?: SplitStep[];
  includeChildren?: boolean;
  solutionOptions?: Array<{ id: string; name: string; disabled?: boolean }>;
  /** Epic solution catalog (active and old versions) for locking and readability. */
  solutionVersions?: SplitSolutionVersionInfo[];
  /** Baseline the draft was locked to, when known from the host session. */
  draftBaselineId?: string | null;
  onOpenTarget?: (item: SplitResultItem) => void;
  resolveTargetHref?: (item: SplitResultItem) => string | undefined;
  /** Host-provided run deep link; falls back to the step agent's page. */
  resolveRunHref?: (attempt: SplitAttempt, step: SplitStep | undefined) => string | undefined;
  onClose?: () => void;
  onCommitted?: (batch: SplitBatch) => void;
  onOpenReview?: () => void;
  onOpenHandover?: () => void;
  retry?: SplitRetryOptions;
}

function statusLabel(t: SplitT, status: SplitBatch["status"]): string {
  switch (status) {
    case "draft":
      return t(($) => $.status.draft);
    case "generating":
      return t(($) => $.status.generating);
    case "review":
      return t(($) => $.status.review);
    case "failed":
      return t(($) => $.status.failed);
    default:
      return t(($) => $.status.committed);
  }
}

function blockerLabel(t: SplitT, code: string): string {
  switch (code) {
    case "BASELINE_REQUIRED":
      return t(($) => $.blocker.BASELINE_REQUIRED);
    case "BASELINE_CHANGED":
      return t(($) => $.blocker.BASELINE_CHANGED);
    case "HANDOVER_PENDING":
      return t(($) => $.blocker.HANDOVER_PENDING);
    case "ROLE_UNMAPPED":
      return t(($) => $.blocker.ROLE_UNMAPPED);
    case "SOLUTION_REQUIRED":
      return t(($) => $.blocker.SOLUTION_REQUIRED);
    case "FORBIDDEN":
      return t(($) => $.blocker.FORBIDDEN);
    case "NOT_FOUND":
      return t(($) => $.blocker.NOT_FOUND);
    case "REVIEW_PENDING":
      return t(($) => $.blocker.REVIEW_PENDING);
    default:
      return t(($) => $.blocker.GENERIC);
  }
}

function scopeLabel(t: SplitT, context: SplitSidebarContext): string {
  if (context.scopeLabel) return context.scopeLabel;
  switch (context.scopeKind) {
    case "tenant":
      return t(($) => $.scope_tenant);
    case "project":
      return t(($) => $.scope_project);
    default:
      return t(($) => $.scope_workspace);
  }
}

function sourceTitle(t: SplitT, kind: SplitSourceKind): string {
  if (kind === "requirement") return t(($) => $.title);
  if (kind === "epic") return t(($) => $.title_epic);
  if (kind === "story") return t(($) => $.title_story);
  return t(($) => $.title_issue);
}

interface SplitConflictLocalSnapshot {
  nodes: SplitEditableNode[];
  includeChildren: boolean;
  selectedId: string | null;
}

/**
 * Shared split sidebar content (split.v1 §3.1/§3.3): options/blockers, start
 * panel, candidate tree editor with diff preview, generation progress,
 * offline recovery and committed result list. All permission decisions come
 * from the server `options.allowed`/`blockers`; no client-side adjudication.
 */
export function SplitSidebarPanel({
  source,
  context,
  batchId: batchIdProp = null,
  breadcrumb = [],
  baselineLabel,
  existingPrimaryId,
  sourceRev,
  snapshotHash,
  startSteps,
  includeChildren: includeChildrenProp,
  solutionOptions = [],
  solutionVersions = [],
  draftBaselineId = null,
  onOpenTarget,
  resolveTargetHref,
  resolveRunHref,
  onCommitted,
  onOpenReview,
  onOpenHandover,
  retry,
}: SplitSidebarProps) {
  const t = useSplitT();
  const queryClient = useQueryClient();
  const { agents } = useCollabActorDirectory();
  const slug = useWorkspaceSlug();
  const ctxKey = splitContextKey(context);

  const [batchId, setBatchId] = React.useState<string | null>(batchIdProp);
  const [createdBatch, setCreatedBatch] = React.useState<SplitBatch | null>(null);
  const [treeState, setTreeState] = React.useState<SplitTreeEditState>(() =>
    createSplitTreeState([]),
  );
  const [originalNodes, setOriginalNodes] = React.useState<ReturnType<typeof toEditableNodes>>(
    [],
  );
  const [selectedId, setSelectedId] = React.useState<string | null>(null);
  const [includeChildren, setIncludeChildren] = React.useState(
    includeChildrenProp ?? !!existingPrimaryId,
  );
  const [draft, setDraft] = React.useState<SplitOfflineDraft | null>(null);
  const [restoredNotice, setRestoredNotice] = React.useState(false);
  const [discardedNotice, setDiscardedNotice] = React.useState(false);
  const [actionError, setActionError] = React.useState<unknown>(null);
  const [conflictError, setConflictError] = React.useState<unknown>(null);
  const [conflictLocal, setConflictLocal] = React.useState<SplitConflictLocalSnapshot | null>(null);
  const [conflictRefreshed, setConflictRefreshed] = React.useState(false);
  const [savingForConfirm, setSavingForConfirm] = React.useState(false);
  const [retryingDraft, setRetryingDraft] = React.useState(false);
  const [snapshotAck, setSnapshotAck] = React.useState(false);
  const [snapshotConflictError, setSnapshotConflictError] = React.useState<unknown>(null);
  const [rereviewing, setRereviewing] = React.useState(false);
  const [oldDraftKept, setOldDraftKept] = React.useState<string | null>(null);
  const startedManifestRef = React.useRef<
    Map<string, { refs: string[]; baselineId: string | null; snapshotHash: string }>
  >(new Map());
  const [switchingManual, setSwitchingManual] = React.useState(false);
  const [stepChoices, setStepChoices] = React.useState<SplitStep[]>([]);
  const [endpointKind, setEndpointKind] = React.useState<SplitKind | null>(null);
  const stepChoicesKeyRef = React.useRef("");
  const confirmKeyRef = React.useRef<{ signature: string; key: string } | null>(null);
  const contextRef = React.useRef(context);
  contextRef.current = context;

  React.useEffect(() => {
    setBatchId(batchIdProp);
    setCreatedBatch(null);
    setActionError(null);
    setConflictError(null);
    setConflictLocal(null);
    setConflictRefreshed(false);
    setSnapshotAck(false);
    setSnapshotConflictError(null);
    setOldDraftKept(null);
  }, [batchIdProp]);

  const optionsQuery = useSplitOptions(context, source.kind, source.id, { existingPrimaryId });
  const options = optionsQuery.data;
  const batchQuery = useSplitBatch(context, batchId ?? "", { enabled: !!batchId });
  const batch = batchQuery.data ?? createdBatch;

  const solutionLock = React.useMemo(
    () =>
      options
        ? buildSplitSolutionLock({
            snapshotHash: options.snapshot_hash,
            baselineId: options.baseline_id,
            refs: options.prefill.solution_refs,
            versions: solutionVersions,
          })
        : null,
    [options, solutionVersions],
  );
  const draftSolutionRefs = React.useMemo(() => {
    if (!batch) return [];
    const seen = new Set<string>();
    const refs: string[] = [];
    for (const node of batch.nodes) {
      for (const id of node.fields.solution_refs ?? []) {
        if (seen.has(id)) continue;
        seen.add(id);
        refs.push(id);
      }
    }
    if (refs.length > 0) return refs;
    return startedManifestRef.current.get(batch.id)?.refs ?? [];
  }, [batch]);
  const draftLockedBaseline =
    (batch ? startedManifestRef.current.get(batch.id)?.baselineId : null) ?? draftBaselineId;
  const snapshotConflict = React.useMemo(() => {
    if (!batch || !options) return null;
    if (batch.status === "committed") return null;
    if (!batch.snapshot_hash || !options.snapshot_hash) return null;
    return detectSplitSolutionConflict({
      draftSnapshotHash: batch.snapshot_hash,
      currentSnapshotHash: options.snapshot_hash,
      draftRefs: draftSolutionRefs,
      currentRefs: options.prefill.solution_refs,
      draftBaselineId: draftLockedBaseline,
      currentBaselineId: options.baseline_id,
      versions: solutionVersions,
    });
  }, [batch, options, draftSolutionRefs, draftLockedBaseline, solutionVersions]);
  const snapshotConflictPending = !!snapshotConflict;
  // Re-review uploads the remapped draft into a freshly created batch. The
  // server only accepts a tree upload while the batch is review/failed, so an
  // agent-step draft can only be re-reviewed in place when every layer allows
  // manual editing (the agent steps are dropped to keep the new batch
  // editable). When the template requires agents, block instead of creating a
  // generating batch that would reject the tree with 409 REV_CONFLICT.
  const hasAgentSteps = !!batch?.steps.some((step) => step.agent_id !== null);
  const rereviewBlocked =
    !!batch && !!options && hasAgentSteps && !options.steps.every((step) => step.manual_allowed);
  const defaultSolutionRefs =
    source.kind === "epic" ? options?.prefill.solution_refs ?? [] : [];

  const createMutation = useCreateSplitBatch(context, retry);
  const saveMutation = useSaveSplitTree(context, batch?.id ?? batchId ?? "", retry);
  const generateMutation = useGenerateSplit(context, batch?.id ?? batchId ?? "", retry);
  const cancelMutation = useCancelSplit(context, batch?.id ?? batchId ?? "", retry);
  const confirmMutation = useConfirmSplit(context, batch?.id ?? batchId ?? "", retry);

  // Drop cached candidate batches when this panel context goes away; host
  // reads (options, trace) and offline drafts survive for the page and for
  // disconnected recovery.
  React.useEffect(() => {
    return () => {
      clearSplitBatches(queryClient, contextRef.current);
    };
  }, [queryClient, ctxKey]);

  function refreshDraft() {
    if (!batchId) {
      setDraft(null);
      return;
    }
    setDraft(loadSplitOfflineDraft(contextRef.current, batchId));
  }

  React.useEffect(() => {
    if (!batchId) {
      setDraft(null);
      return;
    }
    setDraft(loadSplitOfflineDraft(contextRef.current, batchId));
  }, [batchId]);

  const steps = React.useMemo<SplitStep[]>(
    () => batch?.steps ?? startSteps ?? [],
    [batch?.steps, startSteps],
  );
  const resetKey = batch
    ? `${batch.id}:${batch.rev}:${batch.status}:${batch.nodes.length}`
    : "none";

  // Sync the editable tree with each newly persisted server revision. Local
  // edits keep the same reset key, so they are never wiped by polling.
  React.useEffect(() => {
    if (!batch) return;
    const editable = toEditableNodes(batch.nodes);
    setOriginalNodes(editable);
    setTreeState(createSplitTreeState(editable));
    setSelectedId((previous) =>
      previous && editable.some((node) => node.local_id === previous)
        ? previous
        : editable[0]?.local_id ?? null,
    );
    setIncludeChildren(batch.include_children);
    setDraft(loadSplitOfflineDraft(contextRef.current, batch.id));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [resetKey]);

  const editableStatus = batch?.status === "review" || batch?.status === "failed";
  const localIssues = React.useMemo(
    () =>
      validateSplitTree({
        nodes: treeState.nodes,
        steps: batch?.steps ?? startSteps ?? [],
        includeChildren,
        sourceKind: source.kind,
        existingPrimaryId,
        requireNonEmpty: true,
      }),
    [treeState.nodes, batch?.steps, startSteps, includeChildren, source.kind, existingPrimaryId],
  );
  // Client-side digests only compare the editor against the last server-persisted
  // nodes. The opaque server `tree_hash` is read from the batch response.
  const currentHash = React.useMemo(
    () => hashSplitTree(treeState.nodes, steps, includeChildren),
    [treeState.nodes, steps, includeChildren],
  );
  const savedHash = React.useMemo(
    () =>
      batch
        ? hashSplitTree(toEditableNodes(batch.nodes), batch.steps, batch.include_children)
        : "",
    [batch],
  );
  const dirty = !!batch && currentHash !== savedHash;
  const issues = React.useMemo(
    () =>
      dirty
        ? localIssues
        : mergeSplitViolations(
            localIssues,
            (batch?.violations ?? []).map((violation) => ({
              local_id: violation.local_id,
              field: violation.field,
              code: violation.code,
            })),
          ),
    [dirty, localIssues, batch?.violations],
  );

  const conflictPending = !!(conflictLocal && conflictRefreshed && batch);

  async function refreshSnapshotConflict(error: unknown): Promise<void> {
    setSnapshotConflictError(error);
    setSnapshotAck(false);
    await Promise.all([
      optionsQuery.refetch(),
      batchId
        ? queryClient.invalidateQueries({ queryKey: splitKeys.batch(contextRef.current, batchId) })
        : Promise.resolve(),
    ]);
  }

  function isSnapshotChangedError(error: unknown): boolean {
    return splitErrorCode(error) === "BASELINE_CHANGED";
  }

  function captureConflict(
    error: unknown,
    snapshot?: SplitConflictLocalSnapshot,
  ): void {
    if (!isSplitConflictError(error)) return;
    setConflictError(error);
    setConflictRefreshed(false);
    setConflictLocal((current) =>
      current ?? snapshot ?? {
        nodes: treeState.nodes,
        includeChildren,
        selectedId,
      },
    );
  }

  // Per-step agent choices live in local state so switching one layer keeps
  // the other choices; `effectiveSplitSteps` pauses at the first manual layer.
  // The default endpoint is the layer directly below the source; the user can
  // extend it up to the main issue (and sub-issues when enabled).
  const availableStepOptions = React.useMemo(
    () => splitAvailableStepOptions(options, source.kind, includeChildren, existingPrimaryId),
    [options, source.kind, includeChildren, existingPrimaryId],
  );
  const availableSteps = React.useMemo(
    () => splitAvailableSteps(options, source.kind, includeChildren, existingPrimaryId),
    [options, source.kind, includeChildren, existingPrimaryId],
  );
  const stepChoicesKey = `${source.kind}:${source.id}:${options?.source_rev ?? ""}:${options?.snapshot_hash ?? ""}:${startSteps ? startSteps.map((s) => `${s.kind}=${s.agent_id ?? ""}`).join(",") : ""}`;
  React.useEffect(() => {
    if (stepChoicesKeyRef.current === stepChoicesKey && stepChoices.length > 0) return;
    stepChoicesKeyRef.current = stepChoicesKey;
    setStepChoices(startSteps ? startSteps.map((step) => ({ ...step })) : availableSteps);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [stepChoicesKey]);
  const resolvedStepChoices = React.useMemo<SplitStep[]>(() => {
    if (startSteps) return startSteps;
    if (availableSteps.length === 0) {
      return stepChoices.length > 0 ? stepChoices : defaultSplitSteps(options);
    }
    return availableSteps.map((fallback) => {
      const chosen = stepChoices.find((step) => step.kind === fallback.kind);
      return {
        kind: fallback.kind,
        agent_id: chosen ? chosen.agent_id ?? null : fallback.agent_id ?? null,
      };
    });
  }, [startSteps, availableSteps, stepChoices, options]);
  const effectiveEndpoint = React.useMemo<SplitKind | null>(() => {
    if (startSteps) return startSteps[startSteps.length - 1]?.kind ?? null;
    if (endpointKind && availableStepOptions.some((step) => step.kind === endpointKind)) {
      return endpointKind;
    }
    if (endpointKind === "sub_issue" && availableStepOptions.some((step) => step.kind === "issue")) {
      return "issue";
    }
    return availableStepOptions[0]?.kind ?? defaultSplitEndpoint(options);
  }, [startSteps, endpointKind, availableStepOptions, options]);
  const chosenSteps = React.useMemo<SplitStep[]>(
    () => (startSteps ? startSteps.map((step) => ({ ...step })) : splitStepsToEndpoint(resolvedStepChoices, effectiveEndpoint)),
    [startSteps, resolvedStepChoices, effectiveEndpoint],
  );
  const effectiveStepChoices = React.useMemo(() => effectiveSplitSteps(chosenSteps), [chosenSteps]);
  const pausedLayer = splitStepsPausedAt(chosenSteps);
  const manualSteps = React.useMemo<SplitStep[]>(
    () => effectiveStepChoices.map((step) => ({ kind: step.kind, agent_id: null })),
    [effectiveStepChoices],
  );
  const manualAllowedFor = (kind: SplitKind): boolean =>
    startSteps ? true : options?.steps.find((step) => step.kind === kind)?.manual_allowed ?? true;
  const optionsManualAllowed =
    startSteps ? true : (options?.steps ?? []).every((step) => step.manual_allowed);
  const canStartAgent = canStartWithAgents(chosenSteps);
  const agentName = (agentId: string | null) => {
    if (!agentId) return t(($) => $.step_unknown);
    return agents.find((agent) => agent.id === agentId)?.name ?? t(($) => $.step_unknown);
  };
  const agentKnown = (agentId: string | null) =>
    !!agentId && agents.some((agent) => agent.id === agentId);

  function chooseStepAgent(kind: SplitKind, agentId: string | null) {
    setStepChoices(setSplitStepAgent(resolvedStepChoices, kind, agentId));
  }

  function handleIncludeChildrenChange(next: boolean) {
    setIncludeChildren(next);
    if (startSteps) return;
    if (
      next &&
      effectiveEndpoint === "issue" &&
      splitAvailableStepOptions(options, source.kind, true, existingPrimaryId).some(
        (step) => step.kind === "sub_issue",
      )
    ) {
      setEndpointKind("sub_issue");
    } else if (!next && effectiveEndpoint === "sub_issue") {
      setEndpointKind("issue");
    }
  }

  function runHrefFor(attempt: SplitAttempt): string | undefined {
    const step = steps.find((item) => item.kind === attempt.step);
    const custom = resolveRunHref?.(attempt, step);
    if (custom) return custom;
    const run = splitAttemptRun(attempt, steps);
    if (!run || !slug || !run.agentId) return undefined;
    return paths.workspace(slug).agentDetail(run.agentId);
  }

  async function handleStart(useAgents: boolean) {
    if (!options) return;
    const startStepsInput = useAgents ? effectiveStepChoices : manualSteps;
    if (useAgents && !canStartAgent) return;
    const input: SplitBatchCreateInput = {
      source: {
        kind: source.kind,
        id: source.id,
        rev: sourceRev ?? options.source_rev,
      },
      snapshot_hash: snapshotHash ?? options.snapshot_hash,
      steps: startStepsInput,
      include_children: includeChildren,
      ...(existingPrimaryId ? { existing_primary_id: existingPrimaryId } : {}),
    };
    setActionError(null);
    setConflictError(null);
    setConflictLocal(null);
    setConflictRefreshed(false);
    setSnapshotConflictError(null);
    setSnapshotAck(false);
    setOldDraftKept(null);
    try {
      const created = await createMutation.mutateAsync({ input });
      startedManifestRef.current.set(created.id, {
        refs: [...(options.prefill.solution_refs ?? [])],
        baselineId: options.baseline_id ?? null,
        snapshotHash: options.snapshot_hash,
      });
      setCreatedBatch(created);
      setBatchId(created.id);
    } catch (error) {
      setActionError(error);
      if (isSplitConflictError(error)) setConflictError(error);
      if (isSnapshotChangedError(error)) void optionsQuery.refetch();
    }
  }

  async function handleSave() {
    if (!batch) return;
    setActionError(null);
    setConflictError(null);
    try {
      await saveMutation.mutateAsync({
        rev: batch.rev,
        nodes: treeState.nodes,
        steps: batch.steps,
        includeChildren,
        // Store the server baseline hash so an offline draft's staleness can be
        // checked against server revisions without mixing hash algorithms.
        treeHash: batch.tree_hash,
      });
      setConflictLocal(null);
      setConflictRefreshed(false);
      refreshDraft();
      setRestoredNotice(false);
    } catch (error) {
      setActionError(error);
      captureConflict(error);
      if (isSnapshotChangedError(error)) void refreshSnapshotConflict(error);
      refreshDraft();
    }
  }

  async function handleConfirm() {
    if (!batch || snapshotConflictPending) return;
    setActionError(null);
    setConflictError(null);
    try {
      let saved = batch;
      if (dirty) {
        setSavingForConfirm(true);
        try {
          saved = await saveMutation.mutateAsync({
            rev: batch.rev,
            nodes: treeState.nodes,
            steps: batch.steps,
            includeChildren,
            treeHash: batch.tree_hash,
          });
        } finally {
          setSavingForConfirm(false);
        }
      }
      const treeHash = saved.tree_hash;
      const snapshot = saved.snapshot_hash;
      const signature = `${treeHash}|${snapshot}`;
      const key =
        confirmKeyRef.current?.signature === signature
          ? confirmKeyRef.current.key
          : newSplitIdempotencyKey();
      confirmKeyRef.current = { signature, key };
      const committed = await confirmMutation.mutateAsync({
        rev: saved.rev,
        tree_hash: treeHash,
        snapshot_hash: snapshot,
        idempotencyKey: key,
      });
      confirmKeyRef.current = null;
      setDraft(null);
      setRestoredNotice(false);
      setConflictLocal(null);
      setConflictRefreshed(false);
      onCommitted?.(committed);
    } catch (error) {
      setActionError(error);
      captureConflict(error);
      if (isSnapshotChangedError(error)) void refreshSnapshotConflict(error);
      refreshDraft();
    }
  }

  async function handleGenerate(step: SplitStep, retryOf?: number) {
    if (!batch) return;
    setActionError(null);
    setConflictError(null);
    try {
      // Retrying or regenerating must keep reviewed and edited content: save
      // the local edits first so the server only fills the missing layer.
      let current = batch;
      if (dirty && editableStatus) {
        current = await saveMutation.mutateAsync({
          rev: batch.rev,
          nodes: treeState.nodes,
          steps: batch.steps,
          includeChildren,
          treeHash: batch.tree_hash,
        });
      }
      await generateMutation.mutateAsync({
        rev: current.rev,
        step: step.kind,
        ...(retryOf !== undefined ? { retry_of: retryOf } : {}),
      });
    } catch (error) {
      setActionError(error);
      captureConflict(error);
      refreshDraft();
    }
  }

  /**
   * Switch a failed (or agent-backed) layer to manual prefill: keep the local
   * candidate tree (including edits), stop generation from that layer onward
   * and save the tree so the batch returns to review.
   */
  async function handleSwitchToManual(stepKind: SplitKind) {
    if (!batch) return;
    setSwitchingManual(true);
    setActionError(null);
    setConflictError(null);
    const nextSteps = effectiveSplitSteps(setSplitStepAgent(batch.steps, stepKind, null));
    try {
      await saveMutation.mutateAsync({
        rev: batch.rev,
        nodes: treeState.nodes,
        steps: nextSteps,
        includeChildren,
        treeHash: batch.tree_hash,
      });
      setConflictLocal(null);
      setConflictRefreshed(false);
      refreshDraft();
    } catch (error) {
      setActionError(error);
      captureConflict(error);
      refreshDraft();
    } finally {
      setSwitchingManual(false);
    }
  }

  async function handleCancel() {
    if (!batch) return;
    setActionError(null);
    try {
      await cancelMutation.mutateAsync({ rev: batch.rev });
    } catch (error) {
      setActionError(error);
    }
  }

  function handleRestoreDraft() {
    if (!draft) return;
    setTreeState(createSplitTreeState(draft.nodes));
    setIncludeChildren(draft.includeChildren);
    setSelectedId(draft.nodes[0]?.local_id ?? null);
    setRestoredNotice(true);
    setDiscardedNotice(false);
    setActionError(null);
    setConflictError(null);
    setConflictLocal(null);
    setConflictRefreshed(false);
  }

  async function handleRetryDraft() {
    if (!draft || !batch) return;
    setRetryingDraft(true);
    setActionError(null);
    setConflictError(null);
    try {
      await saveMutation.mutateAsync({
        rev: draft.rev,
        nodes: draft.nodes,
        steps: draft.steps,
        includeChildren: draft.includeChildren,
        treeHash: draft.treeHash,
        idempotencyKey: draft.idempotencyKey,
      });
      setDraft(null);
      setRestoredNotice(false);
      setConflictLocal(null);
      setConflictRefreshed(false);
    } catch (error) {
      setActionError(error);
      captureConflict(error, {
        nodes: draft.nodes,
        includeChildren: draft.includeChildren,
        selectedId: draft.nodes[0]?.local_id ?? null,
      });
      if (isSnapshotChangedError(error)) void refreshSnapshotConflict(error);
      refreshDraft();
    } finally {
      setRetryingDraft(false);
    }
  }

  async function handleReReviewSnapshot() {
    if (!batch || !options || !snapshotConflict || rereviewing || rereviewBlocked) return;
    setRereviewing(true);
    setActionError(null);
    // Re-review uploads the remapped draft instead of regenerating it. When the
    // original draft used agent steps and policy allows manual steps, drop the
    // agent so the new batch lands in review and accepts the uploaded tree.
    const keepDraftEditable =
      hasAgentSteps && options.steps.every((step) => step.manual_allowed);
    const rereviewSteps = keepDraftEditable
      ? batch.steps.map((step) => ({ ...step, agent_id: null }))
      : batch.steps;
    try {
      const created = await createMutation.mutateAsync({
        input: {
          source: { kind: source.kind, id: source.id, rev: options.source_rev },
          snapshot_hash: options.snapshot_hash,
          steps: rereviewSteps,
          include_children: includeChildren,
          ...(existingPrimaryId ? { existing_primary_id: existingPrimaryId } : {}),
        },
      });
      const remapped = remapSplitSolutionNodes(treeState.nodes, {
        refMap: snapshotConflict.refMap,
        currentActiveRefs: snapshotConflict.currentActiveRefs,
        versions: solutionVersions,
      });
      const saved = await collabSplitApi.putTree(
        created.id,
        {
          nodes: toWireNodes(remapped),
          steps: created.steps,
          include_children: includeChildren,
        },
        {
          rev: created.rev,
          tenantId: context.tenantId,
          idempotencyKey: newSplitIdempotencyKey(),
        },
      );
      queryClient.setQueryData(splitKeys.batch(contextRef.current, saved.id), saved);
      clearSplitOfflineDraft(contextRef.current, batch.id);
      startedManifestRef.current.set(saved.id, {
        refs: [...(options.prefill.solution_refs ?? [])],
        baselineId: options.baseline_id ?? null,
        snapshotHash: options.snapshot_hash,
      });
      setOldDraftKept(batch.id);
      setCreatedBatch(saved);
      setOriginalNodes(toEditableNodes(saved.nodes));
      setTreeState(createSplitTreeState(toEditableNodes(saved.nodes)));
      setSelectedId(saved.nodes[0]?.local_id ?? null);
      setIncludeChildren(saved.include_children);
      setConflictLocal(null);
      setConflictRefreshed(false);
      setSnapshotConflictError(null);
      setSnapshotAck(false);
      setBatchId(saved.id);
    } catch (error) {
      setActionError(error);
      if (isSnapshotChangedError(error)) void refreshSnapshotConflict(error);
    } finally {
      setRereviewing(false);
    }
  }

  function handleDiscardSnapshotDraft() {
    if (!batchId) return;
    clearSplitOfflineDraft(contextRef.current, batchId);
    setDraft(null);
    setRestoredNotice(false);
    setConflictLocal(null);
    setConflictRefreshed(false);
    setSnapshotConflictError(null);
    setSnapshotAck(false);
    setActionError(null);
    setCreatedBatch(null);
    setBatchId(null);
  }

  function handleDiscardDraft() {
    if (!batchId) return;
    clearSplitOfflineDraft(contextRef.current, batchId);
    setDraft(null);
    setRestoredNotice(false);
    setDiscardedNotice(true);
  }

  async function handleRefreshConflict() {
    setConflictError(null);
    setActionError(null);
    await Promise.all([
      batchId ? queryClient.invalidateQueries({ queryKey: splitKeys.batch(contextRef.current, batchId) }) : Promise.resolve(),
      optionsQuery.refetch(),
    ]);
    setConflictRefreshed(true);
  }

  function handleKeepLocalConflict() {
    if (!conflictLocal) return;
    setTreeState(createSplitTreeState(conflictLocal.nodes));
    setIncludeChildren(conflictLocal.includeChildren);
    setSelectedId(conflictLocal.selectedId);
    setConflictLocal(null);
    setConflictRefreshed(false);
    setConflictError(null);
    setActionError(null);
    setRestoredNotice(false);
    setDiscardedNotice(false);
  }

  function handleUseServerConflict() {
    setConflictLocal(null);
    setConflictRefreshed(false);
    setConflictError(null);
    setActionError(null);
  }

  const headerTitle = batch
    ? sourceTitle(t, batch.source.kind)
    : sourceTitle(t, source.kind);
  const sourceCode = source.code;
  const sourceTitleText = source.title;
  const baselineText = baselineLabel ?? options?.baseline_id ?? t(($) => $.baseline_none);

  const totalSteps = batch?.steps ?? [];
  const failedAttempt = splitLatestFailedAttempt(batch?.attempts);
  const agentBatchSteps = totalSteps.filter((step) => !!step.agent_id);
  const firstRegenerateStep = agentBatchSteps[0];
  const lastAttemptForFirstStep = firstRegenerateStep
    ? [...(batch?.attempts ?? [])]
        .reverse()
        .find((attempt) => attempt.step === firstRegenerateStep.kind)
    : undefined;
  const batchPausedLayer = splitStepsPausedAt(totalSteps);

  const body = (
    <div className="flex flex-col gap-4" data-testid="split-sidebar-panel">
      <div className="flex flex-col gap-1">
        {breadcrumb.length > 0 ? (
          <nav className="flex flex-wrap items-center gap-1 text-caption text-muted-foreground">
            {breadcrumb.map((item, index) => (
              <React.Fragment key={`${item.label}-${index}`}>
                {index > 0 ? <span>/</span> : null}
                {item.href ? (
                  <a href={item.href} className="underline">
                    {item.label}
                  </a>
                ) : (
                  <span>{item.label}</span>
                )}
              </React.Fragment>
            ))}
          </nav>
        ) : null}
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="text-title font-semibold">{headerTitle}</h2>
          {batch ? (
            <Badge variant="neutral" data-testid="split-status">
              {statusLabel(t, batch.status)}
            </Badge>
          ) : null}
        </div>
        <p className="text-caption text-muted-foreground">
          {sourceLabel(t, source.kind)}
          {sourceCode ? ` · ${sourceCode}` : ""}
          {sourceTitleText ? ` · ${sourceTitleText}` : ""}
        </p>
        <div className="flex flex-wrap gap-3 text-caption text-muted-foreground">
          <span data-testid="split-baseline">
            {t(($) => $.baseline)}: {baselineText}
          </span>
          <span data-testid="split-scope">
            {t(($) => $.scope)}: {scopeLabel(t, context)}
          </span>
        </div>
      </div>

      {solutionLock && (source.kind === "epic" || solutionVersions.length > 0) ? (
        <SplitSolutionLockPanel lock={solutionLock} />
      ) : null}

      {actionError && !isSplitConflictError(actionError) ? (
        <SplitErrorAlert error={actionError} />
      ) : null}

      {snapshotConflictError && !snapshotConflictPending ? (
        <SplitErrorAlert
          error={snapshotConflictError}
          onRetry={() => void refreshSnapshotConflict(snapshotConflictError)}
        />
      ) : null}

      {optionsQuery.isLoading && !batch ? (
        <div className="flex flex-col gap-2" data-testid="split-loading">
          <Skeleton className="h-5 w-40" />
          <Skeleton className="h-16 w-full" />
        </div>
      ) : null}

      {optionsQuery.error && !batch ? (
        <SplitErrorAlert error={optionsQuery.error} onRetry={() => void optionsQuery.refetch()} />
      ) : null}

      {batchQuery.error && !batch ? (
        <SplitErrorAlert error={batchQuery.error} onRetry={() => void batchQuery.refetch()} />
      ) : null}

      {!batch && options ? (
        <div className="flex flex-col gap-4" data-testid="split-start-panel">
          {!options.allowed ? (
            <SplitSection title={t(($) => $.blockers_title)} data-testid="split-blockers">
              {(options.blockers.length > 0
                ? options.blockers
                : [{ code: "GENERIC", field: "" }]
              ).map((blocker) => (
                <div
                  key={`${blocker.code}:${blocker.field}`}
                  className="flex flex-wrap items-center gap-2 rounded-md border border-destructive/40 px-2 py-1.5"
                  data-testid={`split-blocker-${blocker.code}`}
                >
                  <span className="text-caption text-destructive">
                    {blockerLabel(t, blocker.code)}
                  </span>
                  {blocker.code === "REVIEW_PENDING" && onOpenReview ? (
                    <Button type="button" size="sm" variant="outline" onClick={onOpenReview}>
                      {t(($) => $.blocker_action_review)}
                    </Button>
                  ) : null}
                  {blocker.code === "HANDOVER_PENDING" && onOpenHandover ? (
                    <Button type="button" size="sm" variant="outline" onClick={onOpenHandover}>
                      {t(($) => $.blocker_action_handover)}
                    </Button>
                  ) : null}
                </div>
              ))}
            </SplitSection>
          ) : (
            <>
              <SplitSection title={t(($) => $.steps_title)}>
                <p className="text-caption text-muted-foreground">{t(($) => $.step_switch)}</p>
                <div className="flex flex-col gap-1">
                  <Label htmlFor="split-endpoint" className="text-caption">
                    {t(($) => $.endpoint_label)}
                  </Label>
                  <Select
                    items={availableStepOptions.map((step) => ({
                      value: step.kind,
                      label: kindLabel(t, step.kind),
                    }))}
                    value={effectiveEndpoint ?? ""}
                    disabled={createMutation.isPending || availableStepOptions.length === 0}
                    onValueChange={(next) => setEndpointKind(next as SplitKind)}
                  >
                    <SelectTrigger
                      id="split-endpoint"
                      className="w-56"
                      data-testid="split-endpoint"
                      aria-label={t(($) => $.endpoint_label)}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {availableStepOptions.map((step) => (
                        <SelectItem key={step.kind} value={step.kind}>
                          {kindLabel(t, step.kind)}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  <p className="text-caption text-muted-foreground" data-testid="split-endpoint-hint">
                    {t(($) => $.endpoint_hint)}
                  </p>
                </div>
                <ul className="flex flex-col gap-2" data-testid="split-step-list">
                  {chosenSteps.map((step, index) => {
                    const pausedIndex = pausedLayer
                      ? chosenSteps.findIndex((item) => item.kind === pausedLayer)
                      : -1;
                    const forcedManual = pausedIndex >= 0 && index > pausedIndex;
                    const currentAgent = forcedManual
                      ? null
                      : effectiveStepChoices.find((item) => item.kind === step.kind)?.agent_id ?? null;
                    const value = currentAgent ?? "__manual__";
                    const agentIds = agents.map((agent) => agent.id);
                    const selectItems = [
                      ...(manualAllowedFor(step.kind)
                        ? [{ value: "__manual__", label: t(($) => $.step_manual) }]
                        : []),
                      ...agents.map((agent) => ({
                        value: agent.id,
                        label: t(($) => $.step_agent, { name: agent.name }),
                      })),
                      ...(currentAgent && !agentIds.includes(currentAgent)
                        ? [{ value: currentAgent, label: t(($) => $.step_agent, { name: agentName(currentAgent) }) }]
                        : []),
                    ];
                    return (
                      <li key={step.kind} className="flex flex-col gap-1">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <Label htmlFor={`split-step-agent-${step.kind}`} className="text-caption">
                            {kindLabel(t, step.kind)}
                          </Label>
                          <Select
                            items={selectItems}
                            value={value}
                            disabled={createMutation.isPending || forcedManual}
                            onValueChange={(next) =>
                              chooseStepAgent(step.kind, next === "__manual__" ? null : next)
                            }
                          >
                            <SelectTrigger
                              id={`split-step-agent-${step.kind}`}
                              className="w-56"
                              data-testid={`split-step-agent-${step.kind}`}
                              aria-label={t(($) => $.step_choose, { kind: kindLabel(t, step.kind) })}
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {manualAllowedFor(step.kind) ? (
                                <SelectItem value="__manual__">{t(($) => $.step_manual)}</SelectItem>
                              ) : null}
                              {agents.map((agent) => (
                                <SelectItem key={agent.id} value={agent.id}>
                                  {t(($) => $.step_agent, { name: agent.name })}
                                </SelectItem>
                              ))}
                              {currentAgent && !agentIds.includes(currentAgent) ? (
                                <SelectItem value={currentAgent}>
                                  {t(($) => $.step_agent, { name: agentName(currentAgent) })}
                                </SelectItem>
                              ) : null}
                            </SelectContent>
                          </Select>
                        </div>
                        {currentAgent && !agentKnown(currentAgent) ? (
                          <p
                            className="text-caption text-muted-foreground"
                            data-testid={`split-step-unavailable-${step.kind}`}
                          >
                            {t(($) => $.step_unavailable)}
                          </p>
                        ) : null}
                      </li>
                    );
                  })}
                </ul>
                {pausedLayer ? (
                  <p className="text-caption text-muted-foreground" data-testid="split-step-paused-hint">
                    {t(($) => $.step_paused_hint)}
                  </p>
                ) : null}
              </SplitSection>

              <SplitSection title={t(($) => $.existing_title)}>
                {options.existing.length === 0 ? (
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.existing_empty)}
                  </p>
                ) : (
                  <ul className="flex flex-col gap-1">
                    {options.existing.map((item) => (
                      <li key={`${item.kind}:${item.id}`} className="text-caption">
                        {item.title}
                      </li>
                    ))}
                  </ul>
                )}
              </SplitSection>

              <SplitSection title={t(($) => $.start_title)}>
                <p className="text-caption text-muted-foreground">{t(($) => $.start_hint)}</p>
                <label className="flex items-center gap-2 text-caption">
                  <Checkbox
                    checked={includeChildren}
                    onCheckedChange={(checked) => handleIncludeChildrenChange(checked === true)}
                    data-testid="split-start-include-children"
                  />
                  <span>{t(($) => $.tree.children_toggle)}</span>
                </label>
                <div className="flex flex-wrap gap-2">
                  <Button
                    type="button"
                    disabled={createMutation.isPending || !optionsManualAllowed || manualSteps.length === 0}
                    onClick={() => void handleStart(false)}
                    data-testid="split-start-manual"
                  >
                    {t(($) => $.start_manual)}
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    disabled={createMutation.isPending || !canStartAgent}
                    onClick={() => void handleStart(true)}
                    data-testid="split-start-agent"
                  >
                    {t(($) => $.start_agent)}
                  </Button>
                </div>
                {!canStartAgent ? (
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.start_agent_unavailable)}
                  </p>
                ) : null}
              </SplitSection>
            </>
          )}
        </div>
      ) : null}

      {batch ? (
        <div className="flex flex-col gap-4">
          {draft && (batch.status === "review" || batch.status === "failed") ? (
            <SplitOfflineBanner
              draft={draft}
              batch={batch}
              retrying={retryingDraft}
              onRestore={handleRestoreDraft}
              onRetry={() => void handleRetryDraft()}
              onDiscard={handleDiscardDraft}
            />
          ) : null}
          <SplitOfflineRestoredNotice visible={restoredNotice} />
          <SplitOfflineDiscardedNotice visible={discardedNotice} />
          {oldDraftKept ? (
            <p className="text-caption text-muted-foreground" data-testid="split-old-draft-kept">
              {t(($) => $.solution.old_draft_kept, { id: oldDraftKept })}
            </p>
          ) : null}
          {snapshotConflict && batch.status !== "committed" ? (
            <SplitSolutionConflictCompare
              conflict={snapshotConflict}
              acknowledged={snapshotAck}
              onAcknowledgedChange={setSnapshotAck}
              onReReview={() => void handleReReviewSnapshot()}
              onDiscard={handleDiscardSnapshotDraft}
              busy={rereviewing || createMutation.isPending}
              rereviewBlocked={rereviewBlocked}
            />
          ) : null}

          {batch.status === "committed" ? (
            <SplitResultList
              items={batch.result ?? []}
              onOpenTarget={onOpenTarget}
              resolveTargetHref={resolveTargetHref}
            />
          ) : null}

          {batch.status === "generating" ? (
            <SplitSection title={t(($) => $.generate.title)}>
              <p className="text-caption" data-testid="split-polling">
                {t(($) => $.generate.polling)}
              </p>
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={cancelMutation.isPending}
                  onClick={() => void handleCancel()}
                  data-testid="split-cancel"
                >
                  {cancelMutation.isPending ? t(($) => $.generate.cancelling) : t(($) => $.generate.cancel)}
                </Button>
              </div>
            </SplitSection>
          ) : null}

          {(batch.status === "draft" || batch.status === "failed") && agentBatchSteps.length > 0 ? (
            <SplitSection title={t(($) => $.generate.title)}>
              {batch.status === "failed" ? (
                <div
                  className="flex flex-col gap-2 rounded-md border border-destructive/40 px-3 py-2"
                  data-testid="split-generate-failed"
                >
                  <p className="text-caption text-destructive">
                    {t(($) => $.generate.failed, {
                      code: failedAttempt?.error_code || "-",
                    })}
                  </p>
                  <p className="text-caption text-muted-foreground">
                    {splitGenerationErrorMessage(t, failedAttempt?.error_code)}
                  </p>
                  {failedAttempt && runHrefFor(failedAttempt) ? (
                    <CollabLink
                      href={runHrefFor(failedAttempt)!}
                      className="text-caption underline underline-offset-2"
                      data-testid="split-failed-run-link"
                    >
                      {t(($) => $.generate.run_link)}
                    </CollabLink>
                  ) : null}
                </div>
              ) : (
                <p className="text-caption text-muted-foreground">{t(($) => $.generate.timeout_hint)}</p>
              )}
              <div className="flex flex-wrap gap-2">
                {batch.status === "failed" && failedAttempt ? (
                  <>
                    <Button
                      type="button"
                      size="sm"
                      disabled={
                        generateMutation.isPending ||
                        saveMutation.isPending ||
                        switchingManual ||
                        confirmMutation.isPending
                      }
                      onClick={() => void handleGenerate(
                        agentBatchSteps.find((step) => step.kind === failedAttempt.step) ??
                          agentBatchSteps[0]!,
                        failedAttempt.attempt,
                      )}
                      data-testid={`split-generate-${failedAttempt.step}`}
                    >
                      {generateMutation.isPending
                        ? t(($) => $.generate.starting)
                        : t(($) => $.generate.retry)}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={
                        generateMutation.isPending ||
                        saveMutation.isPending ||
                        switchingManual ||
                        confirmMutation.isPending
                      }
                      onClick={() => void handleSwitchToManual(failedAttempt.step)}
                      data-testid="split-switch-manual"
                    >
                      {switchingManual ? t(($) => $.generate.switching_manual) : t(($) => $.generate.manual)}
                    </Button>
                  </>
                ) : (
                  agentBatchSteps.map((step) => (
                    <Button
                      key={step.kind}
                      type="button"
                      size="sm"
                      disabled={generateMutation.isPending || saveMutation.isPending}
                      onClick={() => void handleGenerate(step)}
                      data-testid={`split-generate-${step.kind}`}
                    >
                      {generateMutation.isPending
                        ? t(($) => $.generate.starting)
                        : t(($) => $.generate.start)}
                    </Button>
                  ))
                )}
              </div>
            </SplitSection>
          ) : null}

          {batchPausedLayer && (batch.status === "review" || batch.status === "generating") ? (
            <p className="text-caption text-muted-foreground" data-testid="split-paused-notice">
              {t(($) => $.generate.paused_notice, { step: kindLabel(t, batchPausedLayer) })}
            </p>
          ) : null}

          {(batch.attempts.length > 0) && batch.status !== "committed" ? (
            <SplitSection title={t(($) => $.steps_title)}>
              <ul className="flex flex-col gap-1" data-testid="split-attempts">
                {batch.attempts.map((attempt) => {
                  const runHref = runHrefFor(attempt);
                  return (
                    <li
                      key={`${attempt.step}:${attempt.attempt}:${attempt.run_id ?? ""}`}
                      className="flex flex-wrap items-center gap-2 text-caption"
                    >
                      <span>
                        {t(($) => $.generate.attempt, {
                          step: attempt.step,
                          attempt: attempt.attempt,
                        })}
                      </span>
                      <span className="text-muted-foreground">
                        {attempt.status === "running"
                          ? t(($) => $.generate.attempt_running)
                          : attempt.status === "succeeded"
                            ? t(($) => $.generate.attempt_succeeded)
                            : t(($) => $.generate.attempt_failed, {
                                code: attempt.error_code || "-",
                              })}
                      </span>
                      {attempt.run_id ? (
                        runHref ? (
                          <CollabLink
                            href={runHref}
                            className="underline underline-offset-2"
                            data-testid={`split-run-link-${attempt.step}-${attempt.attempt}`}
                          >
                            {t(($) => $.generate.run_link)}
                          </CollabLink>
                        ) : (
                          <span className="font-mono text-muted-foreground" data-testid={`split-run-id-${attempt.step}-${attempt.attempt}`}>
                            {attempt.run_id}
                          </span>
                        )
                      ) : null}
                    </li>
                  );
                })}
              </ul>
            </SplitSection>
          ) : null}

          {batch.status !== "committed" && batch.status !== "generating" ? (
            <>
              <SplitTreeEditor
                sourceKind={source.kind}
                existingPrimaryId={existingPrimaryId}
                state={treeState}
                onStateChange={(next) => {
                  setTreeState(next);
                  setRestoredNotice(false);
                }}
                selectedId={selectedId}
                onSelect={setSelectedId}
                includeChildren={includeChildren}
                onIncludeChildrenChange={handleIncludeChildrenChange}
                editable={
                  editableStatus &&
                  !savingForConfirm &&
                  !confirmMutation.isPending &&
                  !conflictPending &&
                  !snapshotConflictPending &&
                  !rereviewing
                }
                defaultSolutionRefs={defaultSolutionRefs}
                issues={issues}
                solutionOptions={solutionOptions}
                steps={batch.steps}
                onRegenerate={
                  editableStatus && firstRegenerateStep
                    ? () =>
                        void handleGenerate(
                          firstRegenerateStep,
                          lastAttemptForFirstStep?.status === "failed"
                            ? lastAttemptForFirstStep.attempt
                            : undefined,
                        )
                    : undefined
                }
                regenerating={generateMutation.isPending}
              />

              {conflictPending && conflictLocal ? (
                <SplitConflictCompare
                  serverRev={batch.rev}
                  serverNodes={toEditableNodes(batch.nodes)}
                  localNodes={conflictLocal.nodes}
                  existing={options?.existing ?? []}
                  onKeepLocal={handleKeepLocalConflict}
                  onUseServer={handleUseServerConflict}
                />
              ) : null}

              <div className="flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  disabled={
                    !editableStatus ||
                    !dirty ||
                    saveMutation.isPending ||
                    savingForConfirm ||
                    conflictPending ||
                    snapshotConflictPending ||
                    rereviewing
                  }
                  onClick={() => void handleSave()}
                  data-testid="split-save"
                >
                  {saveMutation.isPending && !savingForConfirm
                    ? t(($) => $.tree.saving)
                    : t(($) => $.tree.save)}
                </Button>
                <span className="text-caption text-muted-foreground" data-testid="split-save-state">
                  {dirty ? t(($) => $.tree.unsaved) : t(($) => $.tree.saved)}
                </span>
              </div>

              <SplitDiffPreview
                sourceKind={source.kind}
                originalNodes={originalNodes}
                nodes={treeState.nodes}
                existing={options?.existing ?? []}
                issues={issues}
                steps={batch.steps}
                includeChildren={includeChildren}
                canConfirm={
                  editableStatus &&
                  !conflictPending &&
                  !snapshotConflictPending &&
                  !rereviewing
                }
                confirming={confirmMutation.isPending || savingForConfirm}
                conflictError={conflictError}
                onRefreshConflict={() => void handleRefreshConflict()}
                onConfirm={() => void handleConfirm()}
              />
            </>
          ) : null}
        </div>
      ) : null}
    </div>
  );

  return body;
}

/**
 * Shared split side sheet. Hosts wire this from requirement/epic/story/issue
 * detail pages; it can also be opened with an existing `batchId`.
 */
export function SplitSidebar(props: SplitSidebarProps) {
  const t = useSplitT();
  const title = sourceTitle(t, props.source.kind);
  return (
    <Sheet
      open={props.open}
      onOpenChange={(next) => {
        props.onOpenChange(next);
        if (!next) props.onClose?.();
      }}
    >
      <SheetContent
        side="right"
        className="w-full overflow-y-auto sm:max-w-3xl"
        data-testid="split-sidebar"
      >
        <SheetHeader>
          <SheetTitle>{title}</SheetTitle>
        </SheetHeader>
        <SplitSidebarPanel {...props} />
      </SheetContent>
    </Sheet>
  );
}

/** Helpers used by integration hosts to resolve the source snapshot hash. */
export function splitSourceSignature(source: SplitSidebarSource, sourceRev?: number): string {
  return `${source.kind}:${source.id}:${sourceRev ?? 0}`;
}

/** Offline errors are expected during disconnected saves; expose the guard. */
export function isSplitOfflineSaveError(error: unknown): boolean {
  return isSplitOfflineError(error);
}

export { splitErrorMessage };
