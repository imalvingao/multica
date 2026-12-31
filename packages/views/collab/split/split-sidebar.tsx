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
  clearSplitStepChoices,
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
  loadSplitStepChoices,
  mergeSplitViolations,
  newSplitIdempotencyKey,
  remapSplitSolutionNodes,
  saveSplitStepChoices,
  setSplitStepAgent,
  setSplitStepManual,
  setSplitStepProfile,
  splitAttemptRun,
  splitAvailableStepOptions,
  splitAvailableSteps,
  splitContextKey,
  splitErrorCode,
  splitKeys,
  splitLatestAttempt,
  splitLatestFailedAttempt,
  splitStepIsManual,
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
  useSplitBatchCalls,
  useSplitOptions,
  validateSplitTree,
  type SplitAttempt,
  type SplitBatch,
  type SplitBatchCreateInput,
  type SplitBindingInput,
  type SplitCallDetail,
  type SplitCallList,
  type SplitEditableNode,
  type SplitKind,
  type SplitOfflineDraft,
  type SplitProfile,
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
  formatSplitTime,
  kindLabel,
  sourceLabel,
  SplitErrorAlert,
  SplitSection,
  splitCallDiscardMessage,
  splitCallEventMessage,
  splitCallReasonMessage,
  splitCallResultMessage,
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
    case "NO_ELIGIBLE_PROFILE":
      return t(($) => $.blocker.NO_ELIGIBLE_PROFILE);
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
  const [rebindProfiles, setRebindProfiles] = React.useState<
    Record<string, { profile_id: string; agent_id: string }>
  >({});
  const [selectedCallKey, setSelectedCallKey] = React.useState<string | null>(null);
  const [serverUpdateNotice, setServerUpdateNotice] = React.useState(false);
  const [callRefreshPending, setCallRefreshPending] = React.useState(false);
  const [callRefreshError, setCallRefreshError] = React.useState<unknown>(null);
  const appliedServerRef = React.useRef<{ batchId: string; hash: string } | null>(null);
  const callsSignatureRef = React.useRef("");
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
    setRebindProfiles({});
    setSelectedCallKey(null);
    setServerUpdateNotice(false);
    setCallRefreshError(null);
    setCallRefreshPending(false);
    appliedServerRef.current = null;
    callsSignatureRef.current = "";
  }, [batchIdProp]);

  const optionsQuery = useSplitOptions(context, source.kind, source.id, { existingPrimaryId });
  const options = optionsQuery.data;
  const batchQuery = useSplitBatch(context, batchId ?? "", { enabled: !!batchId });
  const batch = batchQuery.data ?? createdBatch;
  // A batch locks its executor: legacy/local batches stay local even when the
  // workspace currently enables external execution, so they never egress.
  const externalMode = batch
    ? batch.executor === "external"
    : options?.executor === "external";
  const externalOptionsReady =
    !externalMode || (typeof options?.generation === "number" && options.generation >= 1);
  const callAttempts = (batch?.attempts ?? []).filter((attempt) => !!attempt.call_id);
  const hasCallAttempts = callAttempts.length > 0;
  const callsQuery = useSplitBatchCalls(context, batch?.id ?? "", {
    enabled: externalMode && !!batch && hasCallAttempts,
  });
  const callDetails = callsQuery.data?.calls ?? [];
  const callsSignature = batch && hasCallAttempts
    ? `${batch.id}:${batch.rev}:${batch.status}:${batch.attempts
        .map(
          (attempt) =>
            `${attempt.step}-${attempt.attempt}-${attempt.status}-${attempt.error_code ?? ""}-${attempt.call_id ?? ""}`,
        )
        .join(",")}`
    : "";
  // Refresh the call-detail list when a batch poll reports new attempt state,
  // without firing a duplicate request on the initial mount.
  React.useEffect(() => {
    if (!callsSignature) {
      callsSignatureRef.current = "";
      return;
    }
    if (callsSignatureRef.current && callsSignatureRef.current !== callsSignature && batch) {
      void queryClient.invalidateQueries({
        queryKey: splitKeys.calls(contextRef.current, batch.id),
      });
    }
    callsSignatureRef.current = callsSignature;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [callsSignature]);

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
    !!batch &&
    !!options &&
    hasAgentSteps &&
    (!options.steps.every((step) => step.manual_allowed) ||
      (externalMode && (typeof options.generation !== "number" || options.generation < 1)));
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
    ? `${batch.id}:${batch.rev}:${batch.status}:${batch.nodes.length}:${batch.tree_hash}`
    : "none";

  // Sync the editable tree with each newly persisted server revision. Local
  // edits keep the same reset key, so they are never wiped by polling. When the
  // server revision moves while the editor holds unsynced edits (concurrent
  // edits, late generation results), the local tree wins and the user compares
  // before anything is written back.
  React.useEffect(() => {
    if (!batch) return;
    const editable = toEditableNodes(batch.nodes);
    const serverHash = hashSplitTree(editable, batch.steps, batch.include_children);
    const applied = appliedServerRef.current;
    const localHash = hashSplitTree(treeState.nodes, steps, includeChildren);
    const localUnsynced =
      !!applied &&
      applied.batchId === batch.id &&
      localHash !== applied.hash &&
      localHash !== serverHash &&
      (serverUpdateNotice || !conflictLocal);
    if (localUnsynced) {
      setOriginalNodes(editable);
      setServerUpdateNotice(true);
      setConflictLocal((current) =>
        serverUpdateNotice
          ? { nodes: treeState.nodes, includeChildren, selectedId }
          : current ?? { nodes: treeState.nodes, includeChildren, selectedId },
      );
      setDraft(loadSplitOfflineDraft(contextRef.current, batch.id));
      return;
    }
    setOriginalNodes(editable);
    setTreeState(createSplitTreeState(editable));
    setSelectedId((previous) =>
      previous && editable.some((node) => node.local_id === previous)
        ? previous
        : editable[0]?.local_id ?? null,
    );
    setIncludeChildren(batch.include_children);
    setDraft(loadSplitOfflineDraft(contextRef.current, batch.id));
    appliedServerRef.current = { batchId: batch.id, hash: serverHash };
    setServerUpdateNotice(false);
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

  // Per-step agent/profile choices live in local state so switching one layer
  // keeps the other choices; `effectiveSplitSteps` pauses at the first manual
  // layer. The default endpoint is the layer directly below the source; the
  // user can extend it up to the main issue (and sub-issues when enabled).
  const availableStepOptions = React.useMemo(
    () => splitAvailableStepOptions(options, source.kind, includeChildren, existingPrimaryId),
    [options, source.kind, includeChildren, existingPrimaryId],
  );
  const availableSteps = React.useMemo(
    () => splitAvailableSteps(options, source.kind, includeChildren, existingPrimaryId),
    [options, source.kind, includeChildren, existingPrimaryId],
  );
  const stepOptionsForKind = React.useCallback(
    (kind: SplitKind) =>
      availableStepOptions.find((option) => option.kind === kind) ??
      options?.steps.find((option) => option.kind === kind),
    [availableStepOptions, options],
  );
  const profileInOptions = React.useCallback(
    (kind: SplitKind, profileId: string | null | undefined, agentId: string | null | undefined): SplitProfile | null => {
      if (!profileId) return null;
      const option = stepOptionsForKind(kind);
      return (
        option?.profiles?.find(
          (profile) => profile.id === profileId && profile.agent_id === agentId,
        ) ?? null
      );
    },
    [stepOptionsForKind],
  );
  const stepChoicesKey = `${source.kind}:${source.id}:${options?.source_rev ?? ""}:${options?.snapshot_hash ?? ""}:${options?.executor ?? ""}:${options?.generation ?? ""}:${startSteps ? startSteps.map((s) => `${s.kind}=${s.agent_id ?? ""}:${s.profile_id ?? ""}`).join(",") : ""}`;
  React.useEffect(() => {
    if (stepChoicesKeyRef.current === stepChoicesKey && stepChoices.length > 0) return;
    stepChoicesKeyRef.current = stepChoicesKey;
    if (startSteps) {
      setStepChoices(startSteps.map((step) => ({ ...step })));
      return;
    }
    if (
      options?.executor === "external" &&
      typeof options.generation === "number" &&
      options.generation >= 1 &&
      options.snapshot_hash
    ) {
      const saved = loadSplitStepChoices(
        contextRef.current,
        source.kind,
        source.id,
        snapshotHash ?? options.snapshot_hash,
      );
      if (saved && saved.generation === options.generation) {
        const restored = availableStepOptions.map((option) => {
          const fallback =
            availableSteps.find((step) => step.kind === option.kind) ?? {
              kind: option.kind,
              agent_id: option.default_agent_id ?? null,
              profile_id: option.default_profile_id ?? null,
            };
          const chosen = saved.steps.find((step) => step.kind === option.kind);
          if (!chosen) return { ...fallback };
          if (splitStepIsManual(chosen)) {
            return option.manual_allowed
              ? { kind: option.kind, agent_id: null, profile_id: null }
              : { ...fallback };
          }
          const profile = (option.profiles ?? []).find(
            (item) => item.id === chosen.profile_id && item.agent_id === chosen.agent_id,
          );
          return profile
            ? { kind: option.kind, agent_id: profile.agent_id, profile_id: profile.id }
            : { ...fallback };
        });
        setStepChoices(restored);
        if (saved.endpointKind && availableStepOptions.some((step) => step.kind === saved.endpointKind)) {
          setEndpointKind(saved.endpointKind);
        }
        return;
      }
    }
    setStepChoices(availableSteps);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [stepChoicesKey]);
  const resolvedStepChoices = React.useMemo<SplitStep[]>(() => {
    if (startSteps) return startSteps;
    if (options?.executor === "external") {
      if (availableStepOptions.length === 0) {
        return stepChoices.length > 0 ? stepChoices : defaultSplitSteps(options);
      }
      return availableStepOptions.map((option) => {
        const fallback =
          availableSteps.find((step) => step.kind === option.kind) ?? {
            kind: option.kind,
            agent_id: option.default_agent_id ?? null,
            profile_id: option.default_profile_id ?? null,
          };
        const chosen = stepChoices.find((step) => step.kind === option.kind);
        if (!chosen) return { ...fallback };
        if (splitStepIsManual(chosen)) {
          return option.manual_allowed
            ? { kind: option.kind, agent_id: null, profile_id: null }
            : { ...fallback };
        }
        const profile = (option.profiles ?? []).find(
          (item) => item.id === chosen.profile_id && item.agent_id === chosen.agent_id,
        );
        return profile
          ? { kind: option.kind, agent_id: profile.agent_id, profile_id: profile.id }
          : { ...fallback };
      });
    }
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
  }, [startSteps, options, availableStepOptions, availableSteps, stepChoices]);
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
    () =>
      effectiveStepChoices.map((step) =>
        externalMode
          ? { kind: step.kind, agent_id: null, profile_id: null }
          : { kind: step.kind, agent_id: null },
      ),
    [effectiveStepChoices, externalMode],
  );
  const manualAllowedFor = (kind: SplitKind): boolean =>
    startSteps ? true : options?.steps.find((step) => step.kind === kind)?.manual_allowed ?? true;
  const optionsManualAllowed =
    startSteps ? true : (options?.steps ?? []).every((step) => step.manual_allowed);
  const profileStepReady = (kind: SplitKind): boolean => {
    if (!externalMode) return true;
    const option = stepOptionsForKind(kind);
    if (!option) return false;
    const chosen =
      resolvedStepChoices.find((step) => step.kind === kind) ??
      effectiveStepChoices.find((step) => step.kind === kind);
    if (!chosen) return false;
    if (splitStepIsManual(chosen)) return option.manual_allowed;
    const profile = (option.profiles ?? []).find(
      (item) => item.id === chosen.profile_id && item.agent_id === chosen.agent_id,
    );
    return !!profile && option.agent_available !== false;
  };
  const canStartAgent = externalMode
    ? externalOptionsReady &&
      canStartWithAgents(chosenSteps) &&
      chosenSteps.every((step) => profileStepReady(step.kind))
    : canStartWithAgents(chosenSteps);
  const agentName = (agentId: string | null) => {
    if (!agentId) return t(($) => $.step_unknown);
    return agents.find((agent) => agent.id === agentId)?.name ?? t(($) => $.step_unknown);
  };
  const boundAgentLabel = (agentId: string | null | undefined): string => {
    if (!agentId) return "—";
    return agents.find((agent) => agent.id === agentId)?.name ?? agentId;
  };
  const agentKnown = (agentId: string | null) =>
    !!agentId && agents.some((agent) => agent.id === agentId);

  function persistChoices(nextSteps: SplitStep[], nextEndpoint: SplitKind | null = endpointKind) {
    if (startSteps || options?.executor !== "external") return;
    if (typeof options.generation !== "number" || options.generation < 1) return;
    const hash = snapshotHash ?? options.snapshot_hash;
    if (!hash) return;
    saveSplitStepChoices(contextRef.current, source.kind, source.id, hash, {
      generation: options.generation,
      steps: nextSteps,
      endpointKind: nextEndpoint,
    });
  }

  function chooseStepProfile(kind: SplitKind, profileId: string | null) {
    const option = stepOptionsForKind(kind);
    const profile = profileId ? option?.profiles?.find((item) => item.id === profileId) : null;
    if (profileId && !profile) return;
    const base = resolvedStepChoices.some((step) => step.kind === kind)
      ? resolvedStepChoices
      : [...resolvedStepChoices, { kind, agent_id: null, profile_id: null }];
    const next = profile
      ? setSplitStepProfile(base, kind, profile.id, profile.agent_id)
      : setSplitStepProfile(base, kind, null, null);
    setStepChoices(next);
    persistChoices(next);
  }

  function chooseEndpoint(next: SplitKind) {
    setEndpointKind(next);
    persistChoices(resolvedStepChoices, next);
  }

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
    // External calls have no agent run: their details stay inside the batch.
    if (attempt.call_id) return undefined;
    const step = steps.find((item) => item.kind === attempt.step);
    const custom = resolveRunHref?.(attempt, step);
    if (custom) return custom;
    const run = splitAttemptRun(attempt, steps);
    if (!run || !slug || !run.agentId) return undefined;
    return paths.workspace(slug).agentDetail(run.agentId);
  }

  async function handleStart(useAgents: boolean) {
    if (!options) return;
    if (externalMode && !externalOptionsReady) return;
    const startStepsInput = useAgents ? effectiveStepChoices : manualSteps;
    if (useAgents && !canStartAgent) return;
    const startSnapshotHash = snapshotHash ?? options.snapshot_hash;
    const input: SplitBatchCreateInput = {
      source: {
        kind: source.kind,
        id: source.id,
        rev: sourceRev ?? options.source_rev,
      },
      snapshot_hash: startSnapshotHash,
      steps: startStepsInput,
      include_children: includeChildren,
      ...(existingPrimaryId ? { existing_primary_id: existingPrimaryId } : {}),
      ...(externalMode
        ? { executor: "external" as const, generation: options.generation }
        : {}),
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
      if (externalMode) {
        clearSplitStepChoices(contextRef.current, source.kind, source.id, startSnapshotHash);
      }
    } catch (error) {
      setActionError(error);
      if (isSplitConflictError(error)) setConflictError(error);
      if (isSnapshotChangedError(error)) void optionsQuery.refetch();
    }
  }

  async function handleSave() {
    if (!batch) return;
    // A server revision arrived while local edits were unsynced: compare
    // first instead of silently overwriting the newer server tree.
    if (await blockWriteOnServerUpdate()) return;
    setActionError(null);
    setConflictError(null);
    try {
      await saveMutation.mutateAsync({
        rev: batch.rev,
        nodes: treeState.nodes,
        steps: batch.steps,
        includeChildren,
        executor: externalMode ? "external" : undefined,
        // Store the server baseline hash so an offline draft's staleness can be
        // checked against server revisions without mixing hash algorithms.
        treeHash: batch.tree_hash,
      });
      setConflictLocal(null);
      setConflictRefreshed(false);
      setServerUpdateNotice(false);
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
    if (dirty && (await blockWriteOnServerUpdate())) return;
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
            executor: externalMode ? "external" : undefined,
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

  async function handleGenerate(
    step: SplitStep,
    retryOf?: number,
    generateOptions: { forceBinding?: boolean } = {},
  ) {
    if (!batch) return;
    if (externalMode && !externalOptionsReady) return;
    // Retry, regenerate and per-layer reconfirmation are write paths too: an
    // unresolved late server revision must be compared before overwriting it.
    if (await blockWriteOnServerUpdate()) return;
    setActionError(null);
    setConflictError(null);
    let binding: SplitBindingInput | undefined;
    if (externalMode) {
      const currentStep = batch.steps.find((item) => item.kind === step.kind);
      const staged = rebindProfiles[step.kind];
      const profile = profileInOptions(
        step.kind,
        staged?.profile_id ?? currentStep?.profile_id,
        staged?.agent_id ?? currentStep?.agent_id,
      );
      if (!profile || !profile.agent_id) return;
      const generation = options?.generation ?? 0;
      if (
        generateOptions.forceBinding ||
        profile.id !== currentStep?.profile_id ||
        profile.agent_id !== currentStep?.agent_id ||
        (currentStep?.generation ?? 0) !== generation
      ) {
        binding = { profile_id: profile.id, agent_id: profile.agent_id, generation };
      }
    }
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
          executor: externalMode ? "external" : undefined,
          treeHash: batch.tree_hash,
        });
      }
      await generateMutation.mutateAsync({
        rev: current.rev,
        step: step.kind,
        ...(retryOf !== undefined ? { retry_of: retryOf } : {}),
        ...(binding ? { binding } : {}),
      });
      if (externalMode) {
        setRebindProfiles((current) => {
          if (!(step.kind in current)) return current;
          const next = { ...current };
          delete next[step.kind];
          return next;
        });
      }
      setServerUpdateNotice(false);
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
    if (await blockWriteOnServerUpdate()) return;
    setSwitchingManual(true);
    setActionError(null);
    setConflictError(null);
    const nextSteps = effectiveSplitSteps(
      externalMode
        ? setSplitStepManual(batch.steps, stepKind)
        : setSplitStepAgent(batch.steps, stepKind, null),
    );
    try {
      await saveMutation.mutateAsync({
        rev: batch.rev,
        nodes: treeState.nodes,
        steps: nextSteps,
        includeChildren,
        executor: externalMode ? "external" : undefined,
        treeHash: batch.tree_hash,
      });
      if (externalMode) {
        setRebindProfiles((current) => {
          if (!(stepKind in current)) return current;
          const next = { ...current };
          delete next[stepKind];
          return next;
        });
      }
      setConflictLocal(null);
      setConflictRefreshed(false);
      setServerUpdateNotice(false);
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
        executor: externalMode ? "external" : undefined,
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
    const rereviewSteps = externalMode
      ? batch.steps.map((step) => ({ kind: step.kind, agent_id: null, profile_id: null }))
      : keepDraftEditable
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
          ...(externalMode
            ? { executor: "external" as const, generation: options.generation }
            : {}),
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
          ...(externalMode ? { executor: "external" as const } : {}),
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

  /**
   * Write-path gate shared by save, confirm, retry, regenerate and manual
   * fallback. While a late server revision is pending comparison, enter the
   * compare view instead of writing over it.
   */
  async function blockWriteOnServerUpdate(): Promise<boolean> {
    if (conflictPending) return true;
    if (serverUpdateNotice && conflictLocal && !conflictRefreshed) {
      await handleRefreshConflict();
      return true;
    }
    return false;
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
    setServerUpdateNotice(false);
    setRestoredNotice(false);
    setDiscardedNotice(false);
  }

  function handleUseServerConflict() {
    if (batch) {
      const editable = toEditableNodes(batch.nodes);
      setOriginalNodes(editable);
      setTreeState(createSplitTreeState(editable));
      setSelectedId(
        selectedId && editable.some((node) => node.local_id === selectedId)
          ? selectedId
          : editable[0]?.local_id ?? null,
      );
      setIncludeChildren(batch.include_children);
      appliedServerRef.current = {
        batchId: batch.id,
        hash: hashSplitTree(editable, batch.steps, batch.include_children),
      };
      setServerUpdateNotice(false);
    }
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
  const agentBatchSteps = totalSteps.filter(
    (step) => !!step.agent_id || (externalMode && !!rebindProfiles[step.kind]?.profile_id),
  );
  const failedAgentStep = failedAttempt
    ? agentBatchSteps.find((step) => step.kind === failedAttempt.step) ?? agentBatchSteps[0]
    : undefined;
  // Layers paused after a configuration-generation switch stay unrun in a
  // review batch. They must be reconfirmed one by one with an explicit binding
  // (C-S3); succeeded layers remain locked.
  const reviewReconfirmSteps =
    externalMode &&
    batch?.status === "review" &&
    externalOptionsReady &&
    typeof options?.generation === "number"
      ? agentBatchSteps.filter((step) => {
          if (!step.agent_id || !step.profile_id) return false;
          if (typeof step.generation !== "number") return false;
          if (step.generation === options.generation) return false;
          const latest = splitLatestAttempt(batch.attempts, step.kind);
          if (
            latest &&
            (latest.status === "succeeded" ||
              latest.status === "pending" ||
              latest.status === "running")
          ) {
            return false;
          }
          return true;
        })
      : [];
  // The editor's regenerate action targets the first layer that can actually
  // run again (failed/unrun/paused), never an already succeeded layer.
  const regenerateStep = agentBatchSteps.find((step) => {
    const latest = splitLatestAttempt(batch?.attempts, step.kind);
    return (
      !latest ||
      (latest.status !== "succeeded" &&
        latest.status !== "pending" &&
        latest.status !== "running")
    );
  });
  const regenerateLatestAttempt = regenerateStep
    ? splitLatestAttempt(batch?.attempts, regenerateStep.kind)
    : undefined;
  const regenerateRetryOf =
    regenerateLatestAttempt?.status === "failed" ? regenerateLatestAttempt.attempt : undefined;
  const batchPausedLayer = splitStepsPausedAt(totalSteps);
  const externalAttempts = (batch?.attempts ?? []).filter((attempt) => !!attempt.call_id);
  const selectedCallAttempt = selectedCallKey
    ? externalAttempts.find((attempt) => `${attempt.step}:${attempt.attempt}` === selectedCallKey)
    : undefined;
  const activeCallAttempt = selectedCallAttempt ?? externalAttempts[externalAttempts.length - 1];
  const activeCallStep = activeCallAttempt
    ? totalSteps.find((step) => step.kind === activeCallAttempt.step)
    : undefined;
  const activeCallProfile = activeCallAttempt && activeCallStep
    ? profileInOptions(activeCallAttempt.step, activeCallStep.profile_id, activeCallStep.agent_id) ??
      (activeCallStep.profile_id
        ? (stepOptionsForKind(activeCallAttempt.step)?.profiles ?? []).find(
            (profile) => profile.id === activeCallStep.profile_id,
          ) ?? null
        : null)
    : null;

  function callDetailFor(attempt: SplitAttempt | undefined): SplitCallDetail | null {
    if (!attempt) return null;
    return (
      callDetails.find(
        (call) =>
          (!!attempt.call_id && call.call_id === attempt.call_id) ||
          (call.step === attempt.step && call.attempt === attempt.attempt),
      ) ?? null
    );
  }

  const activeCallDetail = callDetailFor(activeCallAttempt);
  const failedCallDetail = callDetailFor(failedAttempt);
  const failedRejectionCode =
    failedCallDetail?.rejection_reason ||
    failedCallDetail?.reason_code ||
    failedAttempt?.error_code ||
    "";
  const failedDiscardReason = failedCallDetail?.discard_reason || "";
  const activeCallRef =
    activeCallDetail?.call_id ||
    activeCallAttempt?.call_id ||
    activeCallDetail?.attempt_id ||
    "";

  async function handleRefreshCallDetail() {
    if (!batch || !activeCallRef) return;
    setCallRefreshPending(true);
    setCallRefreshError(null);
    try {
      const fresh = await collabSplitApi.getBatchCall(batch.id, activeCallRef, {
        tenantId: context.tenantId,
      });
      queryClient.setQueryData<SplitCallList>(
        splitKeys.calls(contextRef.current, batch.id),
        (current) => {
          const calls = current?.calls ?? [];
          const index = calls.findIndex(
            (call) =>
              (!!fresh.call_id && call.call_id === fresh.call_id) ||
              call.step === fresh.step && call.attempt === fresh.attempt,
          );
          const nextCalls =
            index >= 0
              ? calls.map((call, i) => (i === index ? fresh : call))
              : [...calls, fresh];
          return { batch_id: current?.batch_id || batch.id, calls: nextCalls };
        },
      );
    } catch (error) {
      setCallRefreshError(error);
    } finally {
      setCallRefreshPending(false);
    }
  }

  function externalStepReady(step: SplitStep | undefined): boolean {
    if (!externalMode) return true;
    if (!step || !externalOptionsReady) return false;
    const staged = rebindProfiles[step.kind];
    const profile = profileInOptions(
      step.kind,
      staged?.profile_id ?? step.profile_id,
      staged?.agent_id ?? step.agent_id,
    );
    if (!profile) return false;
    const generation = options?.generation ?? 0;
    return generation >= 1 && generation >= (batch?.generation ?? 0);
  }

  function attemptStatusText(attempt: SplitAttempt): string {
    if (attempt.status === "pending") return t(($) => $.generate.attempt_pending);
    if (attempt.status === "running") return t(($) => $.generate.attempt_running);
    if (attempt.status === "succeeded") return t(($) => $.generate.attempt_succeeded);
    if (attempt.status === "cancelled") return t(($) => $.generate.attempt_cancelled);
    if (attempt.status === "superseded") return t(($) => $.generate.attempt_superseded);
    return t(($) => $.generate.attempt_failed, { code: attempt.error_code || "-" });
  }

  function callStatusText(call: SplitCallDetail | null, attempt: SplitAttempt): string {
    const status = call?.status || attempt.status;
    if (status === "pending") return t(($) => $.generate.attempt_pending);
    if (status === "running") return t(($) => $.generate.attempt_running);
    if (status === "succeeded") return t(($) => $.generate.attempt_succeeded);
    if (status === "cancelled") return t(($) => $.generate.attempt_cancelled);
    if (status === "superseded") return t(($) => $.generate.attempt_superseded);
    return t(($) => $.generate.attempt_failed, {
      code: call?.error_code || attempt.error_code || "-",
    });
  }

  function callErrorText(call: SplitCallDetail | null, attempt: SplitAttempt | undefined): string {
    const code = call?.error_code || attempt?.error_code || "";
    if (code) return splitGenerationErrorMessage(t, code);
    const reason = call?.rejection_reason || call?.reason_code || "";
    if (reason) return splitCallReasonMessage(t, reason);
    return "—";
  }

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
                <p className="text-caption text-muted-foreground">
                  {externalMode ? t(($) => $.step_switch_external) : t(($) => $.step_switch)}
                </p>
                {externalMode ? (
                  <p className="text-caption text-muted-foreground" data-testid="split-egress-hint">
                    {t(($) => $.step_egress_hint)}
                  </p>
                ) : null}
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
                    onValueChange={(next) => chooseEndpoint(next as SplitKind)}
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
                    const effective = effectiveStepChoices.find((item) => item.kind === step.kind);
                    const currentAgent = forcedManual ? null : effective?.agent_id ?? null;
                    const currentProfileId = forcedManual ? null : effective?.profile_id ?? null;
                    const option = stepOptionsForKind(step.kind);
                    const profiles = option?.profiles ?? [];
                    const selectedProfile = profileInOptions(step.kind, currentProfileId, currentAgent);
                    const unavailable = !option || option.agent_available === false || profiles.length === 0;
                    const manualAllowed = manualAllowedFor(step.kind);
                    if (externalMode) {
                      const manualSelected = !currentProfileId;
                      const profileStillListed = profiles.some((profile) => profile.id === currentProfileId);
                      const selectItems = [
                        ...(manualAllowed
                          ? [{ value: "__manual__", label: t(($) => $.step_manual) }]
                          : []),
                        ...profiles.map((profile) => ({
                          value: profile.id,
                          label: t(($) => $.step_profile_option, {
                            label: profile.label || profile.id,
                            model: profile.model || "—",
                            version: profile.template_version || "—",
                          }),
                        })),
                        ...(currentProfileId && !profileStillListed
                          ? [{ value: currentProfileId, label: currentProfileId }]
                          : []),
                      ];
                      return (
                        <li key={step.kind} className="flex flex-col gap-1">
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <Label htmlFor={`split-step-profile-${step.kind}`} className="text-caption">
                              {kindLabel(t, step.kind)}
                            </Label>
                            <Select
                              items={selectItems}
                              value={currentProfileId ?? "__manual__"}
                              disabled={
                                createMutation.isPending ||
                                forcedManual ||
                                (unavailable && manualSelected) ||
                                (unavailable && !manualAllowed)
                              }
                              onValueChange={(next) =>
                                chooseStepProfile(step.kind, next === "__manual__" ? null : next)
                              }
                            >
                              <SelectTrigger
                                id={`split-step-profile-${step.kind}`}
                                className="w-72"
                                data-testid={`split-step-profile-${step.kind}`}
                                aria-label={t(($) => $.step_choose_profile, {
                                  kind: kindLabel(t, step.kind),
                                })}
                              >
                                <SelectValue />
                              </SelectTrigger>
                              <SelectContent>
                                {manualAllowed ? (
                                  <SelectItem value="__manual__">{t(($) => $.step_manual)}</SelectItem>
                                ) : null}
                                {profiles.map((profile) => (
                                  <SelectItem key={profile.id} value={profile.id}>
                                    {t(($) => $.step_profile_option, {
                                      label: profile.label || profile.id,
                                      model: profile.model || "—",
                                      version: profile.template_version || "—",
                                    })}
                                  </SelectItem>
                                ))}
                                {currentProfileId && !profileStillListed ? (
                                  <SelectItem value={currentProfileId}>{currentProfileId}</SelectItem>
                                ) : null}
                              </SelectContent>
                            </Select>
                          </div>
                          {!forcedManual && selectedProfile ? (
                            <div
                              className="flex flex-wrap gap-3 text-caption text-muted-foreground"
                              data-testid={`split-step-profile-meta-${step.kind}`}
                            >
                              <span data-testid={`split-step-profile-model-${step.kind}`}>
                                {t(($) => $.step_profile_model, {
                                  model: selectedProfile.model || "—",
                                })}
                              </span>
                              <span data-testid={`split-step-profile-template-${step.kind}`}>
                                {t(($) => $.step_profile_template, {
                                  version: selectedProfile.template_version || "—",
                                })}
                              </span>
                              <span data-testid={`split-step-profile-agent-${step.kind}`}>
                                {t(($) => $.step_profile_bound_agent, {
                                  agent: boundAgentLabel(selectedProfile.agent_id),
                                })}
                              </span>
                            </div>
                          ) : null}
                          {!forcedManual && !selectedProfile && !unavailable ? (
                            <p
                              className="text-caption text-muted-foreground"
                              data-testid={`split-step-profile-manual-${step.kind}`}
                            >
                              {t(($) => $.step_profile_manual)}
                            </p>
                          ) : null}
                          {unavailable && !forcedManual ? (
                            <p
                              className="text-caption text-muted-foreground"
                              data-testid={`split-step-profile-unavailable-${step.kind}`}
                            >
                              {blockerLabel(t, option?.blocker?.code ?? "NO_ELIGIBLE_PROFILE")}
                            </p>
                          ) : null}
                          {currentProfileId && !profileStillListed ? (
                            <p
                              className="text-caption text-muted-foreground"
                              data-testid={`split-step-profile-stale-${step.kind}`}
                            >
                              {t(($) => $.step_profile_unavailable)}
                            </p>
                          ) : null}
                        </li>
                      );
                    }
                    const value = currentAgent ?? "__manual__";
                    const agentIds = agents.map((agent) => agent.id);
                    const selectItems = [
                      ...(manualAllowed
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
                              {manualAllowed ? (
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
                    disabled={
                      createMutation.isPending ||
                      !optionsManualAllowed ||
                      manualSteps.length === 0 ||
                      !externalOptionsReady
                    }
                    onClick={() => void handleStart(false)}
                    data-testid="split-start-manual"
                  >
                    {t(($) => $.start_manual)}
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    disabled={createMutation.isPending || !canStartAgent || !externalOptionsReady}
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
                {externalMode && !externalOptionsReady ? (
                  <p className="text-caption text-muted-foreground" data-testid="split-start-external-unavailable">
                    {t(($) => $.start_external_unavailable)}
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

          {externalMode ? (
            <SplitSection title={t(($) => $.steps_title)}>
              <p className="text-caption text-muted-foreground" data-testid="split-egress-hint">
                {t(($) => $.step_egress_hint)}
              </p>
              <ul className="flex flex-col gap-2" data-testid="split-batch-steps">
                {totalSteps.map((step) => {
                  const option = stepOptionsForKind(step.kind);
                  const profiles = option?.profiles ?? [];
                  const staged = rebindProfiles[step.kind];
                  const currentProfile =
                    profileInOptions(step.kind, step.profile_id, step.agent_id) ??
                    (step.profile_id
                      ? profiles.find((profile) => profile.id === step.profile_id) ?? null
                      : null);
                  const stagedProfile = staged
                    ? profiles.find(
                        (profile) =>
                          profile.id === staged.profile_id && profile.agent_id === staged.agent_id,
                      ) ?? null
                    : null;
                  const displayProfile = stagedProfile ?? currentProfile;
                  const selectedProfileId = staged?.profile_id ?? step.profile_id ?? null;
                  const manualCurrent = !selectedProfileId;
                  const activeAttempt = !!batch?.attempts.some(
                    (attempt) =>
                      attempt.step === step.kind &&
                      (attempt.status === "pending" || attempt.status === "running"),
                  );
                  const latestStepAttempt = batch
                    ? splitLatestAttempt(batch.attempts, step.kind)
                    : undefined;
                  // External mode only allows changing the profile of a layer
                  // that has not run yet or whose latest attempt failed.
                  const stepSwapAllowed =
                    !latestStepAttempt || latestStepAttempt.status === "failed";
                  // A review batch may hold unrun layers paused by a generation
                  // switch; they are reconfirmed with an explicit new binding.
                  const reviewGenerationPaused =
                    externalMode &&
                    !!batch &&
                    batch.status === "review" &&
                    !!step.agent_id &&
                    !!step.profile_id &&
                    typeof step.generation === "number" &&
                    typeof options?.generation === "number" &&
                    step.generation !== options.generation &&
                    (!latestStepAttempt ||
                      (latestStepAttempt.status !== "succeeded" &&
                        latestStepAttempt.status !== "pending" &&
                        latestStepAttempt.status !== "running"));
                  const unavailable = !!option && (option.agent_available === false || profiles.length === 0);
                  const canEditStep =
                    !!batch &&
                    (batch.status === "failed" ||
                      batch.status === "draft" ||
                      reviewGenerationPaused) &&
                    !activeAttempt &&
                    !generateMutation.isPending &&
                    !saveMutation.isPending &&
                    !switchingManual &&
                    !confirmMutation.isPending &&
                    !snapshotConflictPending &&
                    !rereviewing &&
                    !conflictPending;
                  const selectable =
                    canEditStep &&
                    stepSwapAllowed &&
                    profiles.length > 0 &&
                    !unavailable &&
                    (manualCurrent ? manualAllowedFor(step.kind) : true);
                  const selectItems = [
                    ...profiles.map((profile) => ({
                      value: profile.id,
                      label: t(($) => $.step_profile_option, {
                        label: profile.label || profile.id,
                        model: profile.model || "—",
                        version: profile.template_version || "—",
                      }),
                    })),
                    ...(staged && selectedProfileId
                      ? [{ value: "__manual__", label: t(($) => $.step_manual) }]
                      : []),
                    ...(manualCurrent && manualAllowedFor(step.kind)
                      ? [{ value: "__manual__", label: t(($) => $.step_manual) }]
                      : []),
                    ...(selectedProfileId && !profiles.some((profile) => profile.id === selectedProfileId)
                      ? [{ value: selectedProfileId, label: currentProfile?.label || selectedProfileId }]
                      : []),
                  ];
                  const model = displayProfile?.model || step.model || "—";
                  const templateVersion = displayProfile?.template_version || "—";
                  const agentId = displayProfile?.agent_id ?? step.agent_id;
                  return (
                    <li
                      key={step.kind}
                      className="flex flex-col gap-1"
                      data-testid={`split-batch-step-${step.kind}`}
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="text-caption">{kindLabel(t, step.kind)}</span>
                        {selectable ? (
                          <Select
                            items={selectItems}
                            value={selectedProfileId ?? "__manual__"}
                            onValueChange={(next) => {
                              if (next === "__manual__") {
                                setRebindProfiles((current) => {
                                  if (!(step.kind in current)) return current;
                                  const copy = { ...current };
                                  delete copy[step.kind];
                                  return copy;
                                });
                                return;
                              }
                              const profile = profiles.find((item) => item.id === next);
                              const profileAgentId = profile?.agent_id ?? null;
                              if (!profile || !profileAgentId) return;
                              setRebindProfiles((current) => ({
                                ...current,
                                [step.kind]: { profile_id: profile.id, agent_id: profileAgentId },
                              }));
                            }}
                          >
                            <SelectTrigger
                              id={`split-batch-profile-${step.kind}`}
                              className="w-72"
                              data-testid={`split-batch-profile-${step.kind}`}
                              aria-label={t(($) => $.step_choose_profile, {
                                kind: kindLabel(t, step.kind),
                              })}
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {selectItems.map((item) => (
                                <SelectItem key={item.value} value={item.value}>
                                  {item.label}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        ) : (
                          <span
                            className="text-caption text-muted-foreground"
                            data-testid={`split-batch-profile-current-${step.kind}`}
                          >
                            {displayProfile
                              ? t(($) => $.step_profile_option, {
                                  label: displayProfile.label || displayProfile.id,
                                  model: displayProfile.model || "—",
                                  version: displayProfile.template_version || "—",
                                })
                              : selectedProfileId || t(($) => $.step_manual)}
                          </span>
                        )}
                      </div>
                      {selectedProfileId || displayProfile ? (
                        <div
                          className="flex flex-wrap gap-3 text-caption text-muted-foreground"
                          data-testid={`split-batch-profile-meta-${step.kind}`}
                        >
                          <span data-testid={`split-batch-profile-model-${step.kind}`}>
                            {t(($) => $.step_profile_model, { model })}
                          </span>
                          {displayProfile ? (
                            <span data-testid={`split-batch-profile-template-${step.kind}`}>
                              {t(($) => $.step_profile_template, { version: templateVersion })}
                            </span>
                          ) : null}
                          <span data-testid={`split-batch-profile-agent-${step.kind}`}>
                            {t(($) => $.step_profile_bound_agent, {
                              agent: boundAgentLabel(agentId),
                            })}
                          </span>
                        </div>
                      ) : (
                        <p
                          className="text-caption text-muted-foreground"
                          data-testid={`split-batch-profile-manual-${step.kind}`}
                        >
                          {t(($) => $.step_profile_manual)}
                        </p>
                      )}
                      {stagedProfile ? (
                        <p
                          className="text-caption text-muted-foreground"
                          data-testid={`split-batch-profile-staged-${step.kind}`}
                        >
                          {t(($) => $.generate.reselect_staged)}
                        </p>
                      ) : null}
                      {unavailable ? (
                        <p
                          className="text-caption text-muted-foreground"
                          data-testid={`split-batch-profile-unavailable-${step.kind}`}
                        >
                          {blockerLabel(t, option?.blocker?.code ?? "NO_ELIGIBLE_PROFILE")}
                        </p>
                      ) : null}
                      {canEditStep && !stepSwapAllowed && profiles.length > 0 ? (
                        <p
                          className="text-caption text-muted-foreground"
                          data-testid={`split-batch-profile-locked-${step.kind}`}
                        >
                          {t(($) => $.step_profile_locked)}
                        </p>
                      ) : null}
                      {!!options && step.profile_id && !currentProfile ? (
                        <p
                          className="text-caption text-muted-foreground"
                          data-testid={`split-batch-profile-stale-${step.kind}`}
                        >
                          {t(($) => $.step_profile_unavailable)}
                        </p>
                      ) : null}
                      {!!options &&
                      step.profile_id &&
                      typeof step.generation === "number" &&
                      typeof options.generation === "number" &&
                      step.generation !== options.generation ? (
                        <p
                          className="text-caption text-muted-foreground"
                          data-testid={`split-batch-profile-generation-${step.kind}`}
                        >
                          {t(($) => $.step_profile_generation_changed, {
                            current: step.generation,
                            latest: options.generation,
                          })}
                        </p>
                      ) : null}
                    </li>
                  );
                })}
              </ul>
            </SplitSection>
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
              {externalMode && failedAttempt && (stepOptionsForKind(failedAttempt.step)?.profiles?.length ?? 0) > 0 ? (
                <p
                  className="text-caption text-muted-foreground"
                  data-testid="split-reselect-hint"
                >
                  {t(($) => $.generate.reselect_hint)}
                </p>
              ) : null}
              {batch.status === "failed" ? (
                <div
                  className="flex flex-col gap-2 rounded-md border border-destructive/40 px-3 py-2"
                  data-testid="split-generate-failed"
                >
                  <p className="text-caption text-destructive">
                    {t(($) => $.generate.failed, {
                      code:
                        failedCallDetail?.error_code || failedAttempt?.error_code || "-",
                    })}
                  </p>
                  <p className="text-caption text-muted-foreground">
                    {splitGenerationErrorMessage(
                      t,
                      failedCallDetail?.error_code || failedAttempt?.error_code,
                    )}
                  </p>
                  {failedRejectionCode ? (
                    <p className="text-caption" data-testid="split-rejection-reason">
                      {t(($) => $.generate.call_rejection)}:{" "}
                      {splitCallReasonMessage(t, failedRejectionCode)}
                    </p>
                  ) : null}
                  {failedDiscardReason ? (
                    <p className="text-caption" data-testid="split-rejection-discard">
                      {t(($) => $.generate.call_discard)}:{" "}
                      {splitCallDiscardMessage(t, failedDiscardReason)}
                    </p>
                  ) : null}
                  {failedAttempt && runHrefFor(failedAttempt) ? (
                    <CollabLink
                      href={runHrefFor(failedAttempt)!}
                      className="text-caption underline underline-offset-2"
                      data-testid="split-failed-run-link"
                    >
                      {t(($) => $.generate.run_link)}
                    </CollabLink>
                  ) : null}
                  {failedAttempt?.call_id ? (
                    <div>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() =>
                          setSelectedCallKey(`${failedAttempt.step}:${failedAttempt.attempt}`)
                        }
                        data-testid="split-failed-call-link"
                      >
                        {t(($) => $.generate.call_link)}
                      </Button>
                    </div>
                  ) : null}
                </div>
              ) : (
                <p className="text-caption text-muted-foreground">{t(($) => $.generate.timeout_hint)}</p>
              )}
              {batch.status === "failed" && failedAttempt ? (
                <div className="flex flex-wrap gap-2">
                  <Button
                    type="button"
                    size="sm"
                    disabled={
                      generateMutation.isPending ||
                      saveMutation.isPending ||
                      switchingManual ||
                      confirmMutation.isPending ||
                      conflictPending ||
                      !externalStepReady(failedAgentStep)
                    }
                    onClick={() => void handleGenerate(
                      failedAgentStep ?? agentBatchSteps[0]!,
                      failedAttempt.attempt,
                    )}
                    data-testid={`split-generate-${failedAttempt.step}`}
                  >
                    {generateMutation.isPending
                      ? t(($) => $.generate.starting)
                      : t(($) => $.generate.retry)}
                  </Button>
                </div>
              ) : (
                <div className="flex flex-wrap gap-2">
                  {agentBatchSteps.map((step) => (
                    <Button
                      key={step.kind}
                      type="button"
                      size="sm"
                      disabled={
                        generateMutation.isPending ||
                        saveMutation.isPending ||
                        conflictPending ||
                        !externalStepReady(step)
                      }
                      onClick={() => void handleGenerate(step)}
                      data-testid={`split-generate-${step.kind}`}
                    >
                      {generateMutation.isPending
                        ? t(($) => $.generate.starting)
                        : t(($) => $.generate.start)}
                    </Button>
                  ))}
                </div>
              )}
            </SplitSection>
          ) : null}

          {reviewReconfirmSteps.length > 0 ? (
            <SplitSection title={t(($) => $.generate.reconfirm_title)}>
              <p
                className="text-caption text-muted-foreground"
                data-testid="split-generation-paused-notice"
              >
                {t(($) => $.generate.paused_generation_notice, {
                  step: kindLabel(t, reviewReconfirmSteps[0]!.kind),
                })}
              </p>
              <p
                className="text-caption text-muted-foreground"
                data-testid="split-reconfirm-hint"
              >
                {t(($) => $.generate.reconfirm_hint)}
              </p>
              <div className="flex flex-wrap gap-2">
                {reviewReconfirmSteps.map((step) => (
                  <Button
                    key={step.kind}
                    type="button"
                    size="sm"
                    disabled={
                      generateMutation.isPending ||
                      saveMutation.isPending ||
                      switchingManual ||
                      confirmMutation.isPending ||
                      conflictPending ||
                      !externalStepReady(step)
                    }
                    onClick={() =>
                      void handleGenerate(step, undefined, { forceBinding: true })
                    }
                    data-testid={`split-reconfirm-${step.kind}`}
                  >
                    {generateMutation.isPending
                      ? t(($) => $.generate.starting)
                      : t(($) => $.generate.reconfirm)}
                  </Button>
                ))}
              </div>
            </SplitSection>
          ) : null}

          {batch.status === "failed" && failedAttempt ? (
            <div
              className="flex flex-col gap-1 rounded-md border px-3 py-2"
              data-testid="split-manual-entry"
            >
              <p className="text-caption font-medium">
                {t(($) => $.generate.manual_entry_title)}
              </p>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.generate.manual_entry_hint)}
              </p>
              <div>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={
                    generateMutation.isPending ||
                    saveMutation.isPending ||
                    switchingManual ||
                    confirmMutation.isPending ||
                    conflictPending ||
                    (externalMode && !manualAllowedFor(failedAttempt.step))
                  }
                  onClick={() => void handleSwitchToManual(failedAttempt.step)}
                  data-testid="split-switch-manual"
                >
                  {switchingManual ? t(($) => $.generate.switching_manual) : t(($) => $.generate.manual)}
                </Button>
              </div>
            </div>
          ) : null}

          {batchPausedLayer && (batch.status === "review" || batch.status === "generating") ? (
            <p className="text-caption text-muted-foreground" data-testid="split-paused-notice">
              {t(($) => $.generate.paused_notice, { step: kindLabel(t, batchPausedLayer) })}
            </p>
          ) : null}

          {batch.attempts.length > 0 && batch.status !== "committed" ? (
            <SplitSection title={t(($) => $.steps_title)}>
              <ul className="flex flex-col gap-1" data-testid="split-attempts">
                {batch.attempts.map((attempt) => {
                  const runHref = runHrefFor(attempt);
                  const callKey = `${attempt.step}:${attempt.attempt}`;
                  return (
                    <li
                      key={`${attempt.step}:${attempt.attempt}:${attempt.run_id ?? ""}:${attempt.call_id ?? ""}`}
                      className="flex flex-wrap items-center gap-2 text-caption"
                    >
                      <span>
                        {t(($) => $.generate.attempt, {
                          step: attempt.step,
                          attempt: attempt.attempt,
                        })}
                      </span>
                      <span className="text-muted-foreground">
                        {attemptStatusText(attempt)}
                      </span>
                      {attempt.call_id ? (
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          className="h-6 px-2 text-caption"
                          onClick={() => setSelectedCallKey(callKey)}
                          data-testid={`split-call-link-${attempt.step}-${attempt.attempt}`}
                        >
                          {t(($) => $.generate.call_link)}
                        </Button>
                      ) : attempt.run_id ? (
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

          {externalMode && activeCallAttempt ? (
            <SplitSection title={t(($) => $.generate.call_title)} data-testid="split-call-detail">
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={callRefreshPending || !activeCallRef}
                  onClick={() => void handleRefreshCallDetail()}
                  data-testid="split-call-refresh"
                >
                  {callRefreshPending
                    ? t(($) => $.generate.call_refreshing)
                    : t(($) => $.generate.call_refresh)}
                </Button>
              </div>
              {callRefreshError ? (
                <p className="text-caption text-destructive" data-testid="split-call-refresh-error">
                  {splitErrorMessage(t, callRefreshError)}
                </p>
              ) : null}
              {callsQuery.isError ? (
                <div className="flex flex-wrap items-center gap-2">
                  <p className="text-caption text-destructive" data-testid="split-call-load-error">
                    {t(($) => $.generate.call_load_error)}
                  </p>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => void callsQuery.refetch()}
                    data-testid="split-call-load-retry"
                  >
                    {t(($) => $.generate.call_link)}
                  </Button>
                </div>
              ) : null}
              <dl className="grid gap-1 text-caption sm:grid-cols-[auto_1fr]">
                <dt className="text-muted-foreground">{t(($) => $.generate.attempt_label)}</dt>
                <dd data-testid="split-call-attempt">
                  {t(($) => $.generate.attempt, {
                    step: activeCallAttempt.step,
                    attempt: activeCallAttempt.attempt,
                  })}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_id)}</dt>
                <dd className="font-mono" data-testid="split-call-id">
                  {activeCallDetail?.call_id || activeCallAttempt.call_id}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_status)}</dt>
                <dd data-testid="split-call-status">
                  {callStatusText(activeCallDetail, activeCallAttempt)}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_error)}</dt>
                <dd data-testid="split-call-error">
                  {callErrorText(activeCallDetail, activeCallAttempt)}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_rejection)}</dt>
                <dd data-testid="split-call-rejection">
                  {activeCallDetail?.rejection_reason
                    ? splitCallReasonMessage(t, activeCallDetail.rejection_reason)
                    : activeCallDetail?.reason_code
                      ? splitCallReasonMessage(t, activeCallDetail.reason_code)
                      : "—"}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_discard)}</dt>
                <dd data-testid="split-call-discard">
                  {activeCallDetail?.discard_reason
                    ? splitCallDiscardMessage(t, activeCallDetail.discard_reason)
                    : "—"}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_profile)}</dt>
                <dd data-testid="split-call-profile">
                  {activeCallProfile
                    ? activeCallProfile.label || activeCallProfile.id
                    : activeCallStep?.profile_id || "—"}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_model)}</dt>
                <dd data-testid="split-call-model">
                  {activeCallDetail?.model ||
                    activeCallStep?.model ||
                    activeCallProfile?.model ||
                    "—"}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_template)}</dt>
                <dd data-testid="split-call-template-version">
                  {activeCallProfile?.template_version || "—"}
                </dd>
                <dt className="text-muted-foreground">
                  {t(($) => $.generate.call_template_digest)}
                </dt>
                <dd className="font-mono" data-testid="split-call-template-digest">
                  {activeCallDetail?.template_digest || "—"}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_policy_rev)}</dt>
                <dd data-testid="split-call-policy-rev">
                  {activeCallDetail && activeCallDetail.policy_rev > 0
                    ? activeCallDetail.policy_rev
                    : "—"}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_agent)}</dt>
                <dd data-testid="split-call-agent">
                  {boundAgentLabel(activeCallDetail?.agent_id || activeCallStep?.agent_id)}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_generation)}</dt>
                <dd data-testid="split-call-generation">
                  {activeCallDetail?.generation ||
                    activeCallStep?.generation ||
                    batch.generation ||
                    "—"}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_deadline)}</dt>
                <dd data-testid="split-call-deadline">
                  {formatSplitTime(activeCallDetail?.deadline) || "—"}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_duration)}</dt>
                <dd data-testid="split-call-duration">
                  {activeCallDetail && activeCallDetail.duration_ms > 0
                    ? t(($) => $.generate.call_duration_value, {
                        ms: activeCallDetail.duration_ms,
                      })
                    : "—"}
                </dd>
                <dt className="text-muted-foreground">{t(($) => $.generate.call_usage)}</dt>
                <dd data-testid="split-call-usage">
                  {activeCallDetail?.usage_known
                    ? t(($) => $.generate.call_usage_value, {
                        input: activeCallDetail.input_tokens,
                        output: activeCallDetail.output_tokens,
                      })
                    : "—"}
                </dd>
              </dl>
              {activeCallDetail ? (
                <div className="flex flex-col gap-1" data-testid="split-call-events">
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.generate.call_events)}
                  </p>
                  {activeCallDetail.events.length === 0 ? (
                    <p className="text-caption text-muted-foreground">
                      {t(($) => $.generate.call_events_empty)}
                    </p>
                  ) : (
                    <ol className="flex flex-col gap-1 text-caption">
                      {activeCallDetail.events.map((callEvent, index) => {
                        const parts = [splitCallEventMessage(t, callEvent.event)];
                        if (callEvent.result) {
                          parts.push(splitCallResultMessage(t, callEvent.result));
                        }
                        if (callEvent.disposition) {
                          parts.push(splitCallDiscardMessage(t, callEvent.disposition));
                        }
                        if (callEvent.reason_code) {
                          parts.push(splitCallReasonMessage(t, callEvent.reason_code));
                        }
                        if (callEvent.discard_reason) {
                          parts.push(splitCallDiscardMessage(t, callEvent.discard_reason));
                        }
                        return (
                          <li
                            key={`${callEvent.event}-${index}`}
                            className="flex flex-wrap gap-2"
                            data-testid={`split-call-event-${index}`}
                          >
                            <span>{parts.filter(Boolean).join(" · ")}</span>
                            {callEvent.occurred_at ? (
                              <span className="text-muted-foreground">
                                {formatSplitTime(callEvent.occurred_at)}
                              </span>
                            ) : null}
                          </li>
                        );
                      })}
                    </ol>
                  )}
                </div>
              ) : null}
            </SplitSection>
          ) : null}

          {batch.status !== "committed" && batch.status !== "generating" ? (
            <>
              {serverUpdateNotice && !conflictPending ? (
                <div
                  className="flex flex-wrap items-center gap-2 rounded-md border px-3 py-2 text-caption"
                  data-testid="split-server-update-notice"
                >
                  <span>{t(($) => $.server_update_notice)}</span>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => void handleRefreshConflict()}
                    data-testid="split-server-update-compare"
                  >
                    {t(($) => $.server_update_compare)}
                  </Button>
                </div>
              ) : null}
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
                  editableStatus && regenerateStep
                    ? () =>
                        void handleGenerate(regenerateStep, regenerateRetryOf, {
                          forceBinding:
                            externalMode &&
                            (reviewReconfirmSteps.some(
                              (step) => step.kind === regenerateStep.kind,
                            ) ||
                              (typeof regenerateStep.generation === "number" &&
                                typeof options?.generation === "number" &&
                                regenerateStep.generation !== options.generation)),
                        })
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
                  !rereviewing &&
                  !(serverUpdateNotice && !conflictRefreshed)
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
