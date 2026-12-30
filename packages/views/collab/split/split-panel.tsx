"use client";

import * as React from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertCircle,
  ArrowRight,
  CheckCircle2,
  CircleAlert,
  CircleCheck,
  ExternalLink,
  ListTree,
  Loader2,
  RefreshCw,
  Sparkles,
  Undo2,
} from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Label } from "@multica/ui/components/ui/label";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "@multica/ui/components/ui/sheet";
import { createIdempotencyKey } from "@multica/core/collab/t08/api";
import { paths, issueRouteRef, useWorkspaceSlug } from "@multica/core/paths";
import { agentListOptions } from "@multica/core/workspace/queries";
import {
  attemptCountForStep,
  blockingViolations,
  buildManualRootNode,
  clearSplitCache,
  defaultStepsFromOptions,
  errorCodeAction,
  hydrateNodes,
  invalidateSplitAfterCommit,
  isEditableBatch,
  latestAttempt,
  latestFailure,
  plannedStepKinds,
  splitBatchQueryOptions,
  splitKeys,
  splitOptionsQueryOptions,
  toTreePayload,
  validateSplitTree,
  type SplitAttempt,
  type SplitBatch,
  type SplitErrorInfo,
  type SplitKind,
  type SplitNode,
  type SplitPanelTarget,
  type SplitStepConfig,
  type SplitUpdateTreeInput,
} from "@multica/core/collab/split";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { ConfirmPreview } from "./confirm-preview";
import {
  useSplitCacheContext,
  useSplitClient,
  useSplitScope,
  useSplitWorkspaceId,
} from "./context";
import {
  splitBlockerMessage,
  splitErrorMessage,
  splitErrorInfo,
  splitKindLabel,
  type SplitTranslate,
} from "./messages";
import { NativeSelect } from "./native-select";
import { TreeEditor, violationMessage } from "./tree-editor";

type Phase = "setup" | "generating" | "edit" | "confirm" | "result";

export interface SplitPanelProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  target: SplitPanelTarget | null;
  onCommitted?: (batch: SplitBatch) => void;
}

function isSplitKind(value: string): value is SplitKind {
  return value === "epic" || value === "story" || value === "issue" || value === "sub_issue";
}

export function SplitPanel({ open, onOpenChange, target, onCommitted }: SplitPanelProps) {
  const { t } = useT("collab_split");
  const client = useSplitClient();
  const queryClient = useQueryClient();
  const wsId = useSplitWorkspaceId();
  const slug = useWorkspaceSlug();
  const p = React.useMemo(() => paths.workspace(slug ?? ""), [slug]);

  const kind = target?.kind ?? "requirement";
  const sourceId = target?.id ?? "";
  const appendMode = target?.kind === "story" && !!target.existingPrimary?.id;
  const existingPrimaryId = appendMode ? target?.existingPrimary?.id : undefined;
  const scope = useSplitScope(target?.projectId ?? null);
  const cacheCtx = useSplitCacheContext(target?.projectId ?? null);

  const [phase, setPhase] = React.useState<Phase>("setup");
  const [steps, setSteps] = React.useState<SplitStepConfig[] | null>(null);
  const [includeChildren, setIncludeChildren] = React.useState(false);
  const [batchId, setBatchId] = React.useState<string | null>(null);
  const [batch, setBatch] = React.useState<SplitBatch | null>(null);
  const [nodes, setNodes] = React.useState<SplitNode[]>([]);
  const [baselineNodes, setBaselineNodes] = React.useState<SplitNode[]>([]);
  const [serverViolations, setServerViolations] = React.useState<
    SplitBatch["violations"]
  >([]);
  const [generationActive, setGenerationActive] = React.useState(false);
  const [busy, setBusy] = React.useState<"create" | "manual" | "save" | "next" | "confirm" | "cancel" | "retry" | "reload" | null>(null);
  const [panelError, setPanelError] = React.useState<SplitErrorInfo | null>(null);
  const [nextBlocked, setNextBlocked] = React.useState(false);
  const [resultBatch, setResultBatch] = React.useState<SplitBatch | null>(null);
  const [switchHint, setSwitchHint] = React.useState(false);

  const generatingRef = React.useRef(false);
  const genKeysRef = React.useRef(new Map<string, string>());
  const confirmKeyRef = React.useRef<string | null>(null);
  const lastTargetKeyRef = React.useRef("");
  const targetKey = target ? `${target.kind}:${target.id}:${target.existingPrimary?.id ?? ""}` : "";

  const applyBatch = React.useCallback(
    (next: SplitBatch) => {
      setBatch(next);
      queryClient.setQueryData(splitKeys.batch(cacheCtx, next.id), next);
    },
    [queryClient, cacheCtx],
  );

  const getGenKey = React.useCallback((id: string, step: string, attempt: number) => {
    const key = `${id}:${step}:${attempt}`;
    let value = genKeysRef.current.get(key);
    if (!value) {
      value = createIdempotencyKey();
      genKeysRef.current.set(key, value);
    }
    return value;
  }, []);

  const resetPanel = React.useCallback(() => {
    setPhase("setup");
    setSteps(null);
    setIncludeChildren(false);
    setBatchId(null);
    setBatch(null);
    setNodes([]);
    setBaselineNodes([]);
    setServerViolations([]);
    setGenerationActive(false);
    setBusy(null);
    setPanelError(null);
    setNextBlocked(false);
    setResultBatch(null);
    setSwitchHint(false);
    generatingRef.current = false;
    genKeysRef.current.clear();
    confirmKeyRef.current = null;
  }, []);

  const handleClose = React.useCallback(
    (nextOpen: boolean) => {
      if (!nextOpen) {
        resetPanel();
        clearSplitCache(queryClient, cacheCtx);
      }
      onOpenChange(nextOpen);
    },
    [onOpenChange, resetPanel, queryClient, cacheCtx],
  );

  React.useEffect(() => {
    if (!open) {
      lastTargetKeyRef.current = "";
      return;
    }
    if (targetKey && lastTargetKeyRef.current !== targetKey) {
      lastTargetKeyRef.current = targetKey;
      resetPanel();
    }
  }, [open, targetKey, resetPanel]);

  const optionsQuery = useQuery({
    ...splitOptionsQueryOptions(client, cacheCtx, {
      sourceKind: kind,
      sourceId,
      existingPrimaryId,
      scope,
    }),
    enabled: open && !!target && sourceId.length > 0,
  });
  const options = optionsQuery.data;

  const agentsQuery = useQuery({
    ...agentListOptions(wsId),
    enabled: open && !!target && wsId.length > 0,
  });
  const agents = React.useMemo(
    () => (agentsQuery.data ?? []).filter((agent) => !agent.archived_at),
    [agentsQuery.data],
  );
  const agentName = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const agent of agentsQuery.data ?? []) map.set(agent.id, agent.name);
    return map;
  }, [agentsQuery.data]);

  const planned = React.useMemo<SplitStepConfig[]>(() => {
    if (!options) return steps ?? [];
    return steps ?? defaultStepsFromOptions(kind, includeChildren, appendMode, options.steps);
  }, [options, steps, kind, includeChildren, appendMode]);

  React.useEffect(() => {
    if (!open || !options) return;
    setSteps((prev) => prev ?? defaultStepsFromOptions(kind, includeChildren, appendMode, options.steps));
  }, [open, options, kind, includeChildren, appendMode]);

  const batchQuery = useQuery({
    ...splitBatchQueryOptions(client, cacheCtx, batchId ?? "", {
      poll: true,
      scope,
      enabled: open && !!batchId && batch?.status !== "draft",
    }),
    // Do not query the batch while it is still a fresh draft: the batch
    // creation and the first generate call are in flight, and a stale draft
    // response would overwrite the generating state and stop polling.
    enabled: open && !!batchId && batch?.status !== "draft",
  });

  React.useEffect(() => {
    const data = batchQuery.data;
    if (!data || !batchId || data.id !== batchId) return;
    setBatch((prev) => (prev && prev.rev > data.rev ? prev : data));
  }, [batchQuery.data, batchId]);

  const makeManualRoot = React.useCallback((): SplitNode => {
    const prefill = options?.prefill ?? null;
    const title = target?.title ?? null;
    const fields = { ...(prefill?.fields ?? {}) };
    if (!fields.title && title) fields.title = title;
    return buildManualRootNode({
      sourceKind: kind,
      includeChildren,
      appendToExisting: appendMode,
      prefill: {
        fields,
        ...(prefill?.custom ? { custom: prefill.custom } : {}),
        ...(prefill?.unmapped_custom ? { unmapped_custom: prefill.unmapped_custom } : {}),
      },
    });
  }, [options, target, kind, includeChildren, appendMode]);

  const enterEditFromBatch = React.useCallback(
    (source: SplitBatch) => {
      const hydrated = hydrateNodes(source.nodes ?? [], "ai");
      const seeded = hydrated.length > 0 ? hydrated : [makeManualRoot()];
      setBaselineNodes(seeded);
      setNodes(seeded);
      setServerViolations(source.violations ?? []);
      setPanelError(null);
      setNextBlocked(false);
      setPhase("edit");
    },
    [makeManualRoot],
  );

  // AI orchestration: call generate layer by layer, waiting for each settled
  // attempt before requesting the next layer.
  React.useEffect(() => {
    if (!open || !generationActive || phase !== "generating" || !batch || !batchId) return;
    if (batch.id !== batchId) return;
    if (generatingRef.current) return;
    if (batch.status === "generating") return;
    if (batch.status === "failed") {
      setGenerationActive(false);
      return;
    }
    if (batch.status === "committed" || batch.status === "cancelled") return;

    const stepOrder = plannedStepKinds(kind, includeChildren, appendMode, batch.steps ?? []);
    const configByKind = new Map<string, SplitStepConfig>();
    for (const step of batch.steps ?? []) configByKind.set(step.kind, step);
    for (const step of steps ?? []) configByKind.set(step.kind, step);

    const nextStep = stepOrder.find((stepKind) => {
      const attempt = latestAttempt(batch, stepKind);
      return !attempt || attempt.status !== "succeeded";
    });
    if (!nextStep) {
      setGenerationActive(false);
      enterEditFromBatch(batch);
      return;
    }
    const agentId = configByKind.get(nextStep)?.agent_id ?? null;
    if (!agentId) {
      // Remaining layer is assigned to manual editing: hand over the draft.
      setGenerationActive(false);
      enterEditFromBatch(batch);
      return;
    }
    generatingRef.current = true;
    const attempt = attemptCountForStep(batch, nextStep) + 1;
    client
      .generate(batchId, { step: nextStep }, {
        rev: batch.rev,
        scope,
        idempotencyKey: getGenKey(batchId, nextStep, attempt),
      })
      .then((res) => {
        applyBatch(res);
        if (res.status === "failed") setGenerationActive(false);
      })
      .catch((err) => {
        setGenerationActive(false);
        setPanelError(splitErrorInfo(err));
      })
      .finally(() => {
        generatingRef.current = false;
      });
  }, [
    open,
    generationActive,
    phase,
    batch,
    batchId,
    kind,
    includeChildren,
    appendMode,
    steps,
    scope,
    client,
    applyBatch,
    enterEditFromBatch,
    getGenKey,
  ]);

  const handleStepAgentChange = (stepKind: SplitKind, value: string) => {
    setSteps((prev) => {
      const current =
        prev ?? (options ? defaultStepsFromOptions(kind, includeChildren, appendMode, options.steps) : []);
      return current.map((step) =>
        step.kind === stepKind ? { ...step, agent_id: value ? value : null } : step,
      );
    });
  };

  const handleToggleIncludeChildren = (checked: boolean) => {
    setIncludeChildren(checked);
    setSteps((prev) => {
      if (!options) return prev;
      const defaults = defaultStepsFromOptions(kind, checked, appendMode, options.steps);
      if (!prev) return defaults;
      const previous = new Map(prev.map((step) => [step.kind, step.agent_id]));
      return defaults.map((step) =>
        previous.has(step.kind) ? { ...step, agent_id: previous.get(step.kind) ?? null } : step,
      );
    });
  };

  const handleStartAi = async () => {
    if (!target || !options) return;
    if (busy) return;
    setBusy("create");
    setPanelError(null);
    setSwitchHint(false);
    try {
      const chosen = planned;
      const created = await client.createBatch(
        {
          source: { kind, id: target.id, rev: options.source_rev },
          snapshot_hash: options.snapshot_hash,
          steps: chosen.map((step) => ({ kind: step.kind, agent_id: step.agent_id ?? null })),
          include_children: includeChildren,
          ...(existingPrimaryId ? { existing_primary_id: existingPrimaryId } : {}),
        },
        { scope, idempotencyKey: createIdempotencyKey() },
      );
      applyBatch(created);
      setBatchId(created.id);
      setNodes([]);
      setBaselineNodes([]);
      setServerViolations([]);
      setPhase("generating");
      setGenerationActive(true);
    } catch (err) {
      setPanelError(splitErrorInfo(err));
    } finally {
      setBusy(null);
    }
  };

  const handleStartManual = async () => {
    if (!target || !options) return;
    if (busy) return;
    setBusy("manual");
    setPanelError(null);
    setSwitchHint(false);
    const manualSteps: SplitStepConfig[] = planned.map((step) => ({
      ...step,
      agent_id: null,
    }));
    const root = makeManualRoot();
    let createdBatch: SplitBatch | null = null;
    try {
      const created = await client.createBatch(
        {
          source: { kind, id: target.id, rev: options.source_rev },
          snapshot_hash: options.snapshot_hash,
          steps: manualSteps.map((step) => ({ kind: step.kind, agent_id: null })),
          include_children: includeChildren,
          ...(existingPrimaryId ? { existing_primary_id: existingPrimaryId } : {}),
        },
        { scope, idempotencyKey: createIdempotencyKey() },
      );
      createdBatch = created;
      applyBatch(created);
      setBatchId(created.id);
      setSteps(manualSteps);
      const saved = await client.updateTree(
        created.id,
        {
          nodes: toTreePayload([root]),
          steps: manualSteps.map((step) => ({ kind: step.kind, agent_id: null })),
          include_children: includeChildren,
        },
        { rev: created.rev, scope, idempotencyKey: createIdempotencyKey() },
      );
      applyBatch(saved);
      setBaselineNodes([root]);
      setNodes([root]);
      setServerViolations(saved.violations ?? []);
      setPhase("edit");
    } catch (err) {
      setPanelError(splitErrorInfo(err));
      if (createdBatch) {
        setBaselineNodes([root]);
        setNodes([root]);
        setPhase("edit");
      }
    } finally {
      setBusy(null);
    }
  };

  const saveTree = async (goConfirm: boolean) => {
    if (!batchId || !batch) return;
    if (busy) return;
    const localViolations = validateSplitTree({
      nodes,
      sourceKind: kind,
      existingPrimaryId,
      includeChildren,
    });
    if (goConfirm && (nodes.length === 0 || blockingViolations(localViolations).length > 0)) {
      setNextBlocked(true);
      setPanelError(null);
      return;
    }
    if (!isEditableBatch(batch.status) && batch.status !== "draft") {
      setPanelError({
        code: "INVALID_TREE",
        message: "Batch is not editable",
        retryable: false,
        status: 409,
      });
      return;
    }
    setBusy(goConfirm ? "next" : "save");
    setPanelError(null);
    setNextBlocked(false);
    const payloadSteps = (batch.steps && batch.steps.length > 0
      ? batch.steps
      : steps ?? []
    ).map((step) => ({ kind: step.kind, agent_id: step.agent_id ?? null }));
    const input: SplitUpdateTreeInput = {
      nodes: toTreePayload(nodes),
      steps: payloadSteps,
      include_children: includeChildren,
    };
    try {
      const saved = await client.updateTree(batchId, input, {
        rev: batch.rev,
        scope,
        idempotencyKey: createIdempotencyKey(),
      });
      applyBatch(saved);
      setServerViolations(saved.violations ?? []);
      if (goConfirm) {
        if (saved.nodes.length === 0 || blockingViolations(saved.violations ?? []).length > 0) {
          setNextBlocked(true);
          return;
        }
        setPhase("confirm");
      }
    } catch (err) {
      const info = splitErrorInfo(err);
      setPanelError(info);
      if (info.code === "REV_CONFLICT") {
        // Keep the user's draft; the banner offers to reload the latest batch.
      }
    } finally {
      setBusy(null);
    }
  };

  const handleConfirm = async () => {
    if (!batchId || !batch || busy === "confirm") return;
    if (!confirmKeyRef.current) confirmKeyRef.current = createIdempotencyKey();
    setBusy("confirm");
    setPanelError(null);
    try {
      const committed = await client.confirm(
        batchId,
        { tree_hash: batch.tree_hash, snapshot_hash: batch.snapshot_hash },
        { rev: batch.rev, scope, idempotencyKey: confirmKeyRef.current },
      );
      confirmKeyRef.current = null;
      applyBatch(committed);
      setResultBatch(committed);
      setPhase("result");
      await invalidateSplitAfterCommit(queryClient, cacheCtx);
      onCommitted?.(committed);
    } catch (err) {
      confirmKeyRef.current = null;
      setPanelError(splitErrorInfo(err));
    } finally {
      setBusy(null);
    }
  };

  const handleCancelBatch = async () => {
    if (!batchId || !batch) {
      handleClose(false);
      return;
    }
    if (busy) return;
    setBusy("cancel");
    setPanelError(null);
    setGenerationActive(false);
    try {
      await client.cancel(batchId, {
        rev: batch.rev,
        scope,
        idempotencyKey: createIdempotencyKey(),
      });
      queryClient.removeQueries({ queryKey: splitKeys.batch(cacheCtx, batchId) });
      handleClose(false);
    } catch (err) {
      setPanelError(splitErrorInfo(err));
      setBusy(null);
    }
  };

  const handleRetryGeneration = async () => {
    if (!batchId || !batch || busy) return;
    const failure = latestFailure(batch);
    const stepOrder = plannedStepKinds(kind, includeChildren, appendMode, batch.steps ?? []);
    const stepKind =
      failure && isSplitKind(failure.step)
        ? failure.step
        : stepOrder.find((candidate) => {
            const attempt = latestAttempt(batch, candidate);
            return !attempt || attempt.status !== "succeeded";
          }) ?? stepOrder[0];
    if (!stepKind) return;
    setBusy("retry");
    setPanelError(null);
    const nextAttempt = attemptCountForStep(batch, stepKind) + 1;
    try {
      const res = await client.generate(
        batchId,
        { step: stepKind, retry_of: attemptCountForStep(batch, stepKind) || undefined },
        { rev: batch.rev, scope, idempotencyKey: getGenKey(batchId, stepKind, nextAttempt) },
      );
      applyBatch(res);
      setGenerationActive(true);
      setPhase("generating");
    } catch (err) {
      setPanelError(splitErrorInfo(err));
    } finally {
      setBusy(null);
    }
  };

  const handleSwitchToManual = () => {
    if (!batch) return;
    setGenerationActive(false);
    setPanelError(null);
    setSwitchHint(false);
    enterEditFromBatch(batch);
  };

  const handleRefreshOptions = async () => {
    setBusy("reload");
    setPanelError(null);
    setPhase("setup");
    setBatchId(null);
    setBatch(null);
    setNodes([]);
    setBaselineNodes([]);
    setServerViolations([]);
    setGenerationActive(false);
    setSteps(null);
    confirmKeyRef.current = null;
    genKeysRef.current.clear();
    await optionsQuery.refetch();
    setBusy(null);
  };

  const handleReloadBatch = async () => {
    if (!batchId) return;
    setBusy("reload");
    setPanelError(null);
    confirmKeyRef.current = null;
    try {
      const res = await batchQuery.refetch();
      if (res.error) {
        setPanelError(splitErrorInfo(res.error));
        return;
      }
      if (res.data) {
        applyBatch(res.data);
        const hydrated = hydrateNodes(res.data.nodes ?? [], "human");
        setBaselineNodes(hydrated);
        setNodes(hydrated);
        setServerViolations(res.data.violations ?? []);
        setNextBlocked(false);
        setPhase("edit");
      }
    } catch (err) {
      setPanelError(splitErrorInfo(err));
    } finally {
      setBusy(null);
    }
  };

  const plannedForRender = planned;
  const manualAllowed =
    appendMode ||
    plannedForRender.every((step) => {
      const option = options?.steps.find((item) => item.kind === step.kind);
      return !option || option.manual_allowed !== false;
    });
  const allManual = plannedForRender.length === 0 || plannedForRender.every((step) => !step.agent_id);
  const blockers = options?.blockers ?? [];
  const optionsBlocked = !!options && (!options.allowed || blockers.length > 0);

  const title = appendMode
    ? t(($) => $.panel.titleAppend)
    : kind === "requirement"
      ? t(($) => $.panel.titleRequirement)
      : kind === "epic"
        ? t(($) => $.panel.titleEpic)
        : t(($) => $.panel.titleStory);

  const failure = batch ? latestFailure(batch) : null;
  const savedPayload = React.useMemo(
    () => (batch ? JSON.stringify(toTreePayload(batch.nodes ?? [])) : ""),
    [batch],
  );
  const localPayload = React.useMemo(() => JSON.stringify(toTreePayload(nodes)), [nodes]);
  const dirty = localPayload !== savedPayload;

  const localEditViolations = React.useMemo(
    () =>
      validateSplitTree({
        nodes,
        sourceKind: kind,
        existingPrimaryId,
        includeChildren,
      }),
    [nodes, kind, existingPrimaryId, includeChildren],
  );

  const errorBanner = panelError ? (
    <Alert variant="destructive" data-testid="split-error">
      <AlertCircle />
      <AlertTitle>{t(($) => $.errors.title)}</AlertTitle>
      <AlertDescription className="flex flex-col gap-2">
        <span>{splitErrorMessage(t, panelError)}</span>
        {panelError.traceId ? (
          <span className="text-caption text-muted-foreground">
            {t(($) => $.errors.traceId, { traceId: panelError.traceId })}
          </span>
        ) : null}
      </AlertDescription>
    </Alert>
  ) : null;

  const confirmErrorExtra = panelError ? (
    <div className="flex flex-col gap-2" data-testid="split-confirm-error">
      <Alert variant="destructive">
        <AlertCircle />
        <AlertTitle>{t(($) => $.errors.confirmFailed)}</AlertTitle>
        <AlertDescription className="flex flex-col gap-2">
          <span>{splitErrorMessage(t, panelError)}</span>
          {panelError.traceId ? (
            <span className="text-caption text-muted-foreground">
              {t(($) => $.errors.traceId, { traceId: panelError.traceId })}
            </span>
          ) : null}
          <div className="flex flex-wrap gap-2">
            {panelError.code === "BASELINE_CHANGED" ||
            panelError.code === "HANDOVER_PENDING" ||
            panelError.code === "BASELINE_REQUIRED" ||
            panelError.code === "SOLUTION_REQUIRED" ||
            panelError.code === "ROLE_UNMAPPED" ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => void handleRefreshOptions()}
                disabled={busy !== null}
                data-testid="split-refresh-options"
              >
                <RefreshCw className="size-3.5" />
                {t(($) => $.errors.refreshOptions)}
              </Button>
            ) : null}
            {panelError.code === "REV_CONFLICT" || panelError.code === "KEY_REUSED" ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => void handleReloadBatch()}
                disabled={busy !== null}
                data-testid="split-reload-batch"
              >
                <RefreshCw className="size-3.5" />
                {t(($) => $.errors.reloadLatest)}
              </Button>
            ) : null}
            {panelError.code === "ALREADY_LINKED" && panelError.existingId ? (
              <AppLink
                href={p.issueDetail(
                  issueRouteRef({ id: panelError.existingId, identifier: null }),
                )}
                className="inline-flex items-center gap-1 text-body text-primary underline underline-offset-4"
                data-testid="split-open-existing"
              >
                <ExternalLink className="size-3.5" />
                {t(($) => $.errors.openExisting)}
              </AppLink>
            ) : null}
          </div>
        </AlertDescription>
      </Alert>
    </div>
  ) : null;

  const renderStepStatus = (attempt: SplitAttempt | null) => {
    if (!attempt) {
      return (
        <Badge variant="neutral" size="sm" data-testid="split-step-pending">
          {t(($) => $.panel.statusPending)}
        </Badge>
      );
    }
    if (attempt.status === "succeeded") {
      return (
        <Badge variant="success" size="sm" data-testid="split-step-succeeded">
          <CircleCheck className="size-3" />
          {t(($) => $.panel.statusSucceeded)}
        </Badge>
      );
    }
    if (attempt.status === "failed") {
      return (
        <Badge variant="destructive" size="sm" data-testid="split-step-failed">
          <CircleAlert className="size-3" />
          {t(($) => $.panel.statusFailed)}
        </Badge>
      );
    }
    return (
      <Badge variant="info" size="sm" data-testid="split-step-running">
        <Loader2 className="size-3 animate-spin" />
        {t(($) => $.panel.statusRunning)}
      </Badge>
    );
  };

  const resultHref = (itemKind: string, id: string, code?: string | null): string | null => {
    if (itemKind === "epic") return p.collabEpicDetail(id);
    if (itemKind === "story") return p.collabStoryDetail(id);
    if (itemKind === "issue" || itemKind === "sub_issue") {
      return p.issueDetail(issueRouteRef({ id, identifier: code ?? null }));
    }
    return null;
  };

  return (
    <Sheet open={open && !!target} onOpenChange={handleClose}>
      {target ? (
        <SheetContent
          side="right"
          className="w-full gap-0 sm:max-w-3xl"
          data-testid="split-panel"
        >
          <SheetHeader className="border-b border-border">
            <SheetTitle className="flex items-center gap-2">
              <Sparkles className="size-4" />
              {title}
            </SheetTitle>
            <SheetDescription className="flex flex-wrap items-center gap-1.5 text-caption">
              <Badge variant="outline" size="sm">
                {splitKindLabel(t, target.kind)}
              </Badge>
              {target.code ? <span className="font-medium">{target.code}</span> : null}
              {target.title ? <span>{target.title}</span> : null}
            </SheetDescription>
          </SheetHeader>

          <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-4">
            {errorBanner && phase !== "confirm" ? errorBanner : null}

            {phase === "setup" ? (
              <div className="flex flex-col gap-4" data-testid="split-setup">
                {optionsQuery.isLoading ? (
                  <div className="flex flex-col gap-2">
                    <Skeleton className="h-16 w-full" />
                    <Skeleton className="h-24 w-full" />
                  </div>
                ) : optionsQuery.isError ? (
                  <Alert variant="destructive">
                    <AlertCircle />
                    <AlertTitle>{t(($) => $.panel.optionsErrorTitle)}</AlertTitle>
                    <AlertDescription className="flex flex-col gap-2">
                      <span>{splitErrorMessage(t, splitErrorInfo(optionsQuery.error))}</span>
                      <div>
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={() => void optionsQuery.refetch()}
                          data-testid="split-options-retry"
                        >
                          <RefreshCw className="size-3.5" />
                          {t(($) => $.panel.retry)}
                        </Button>
                      </div>
                    </AlertDescription>
                  </Alert>
                ) : options ? (
                  <>
                    {optionsBlocked ? (
                      <Alert variant="destructive" data-testid="split-blockers">
                        <CircleAlert />
                        <AlertTitle>{t(($) => $.panel.blockedTitle)}</AlertTitle>
                        <AlertDescription>
                          <ul className="flex flex-col gap-0.5">
                            {blockers.length === 0 ? (
                              <li>{t(($) => $.panel.blockedGeneric)}</li>
                            ) : (
                              blockers.map((blocker, index) => (
                                <li key={`${blocker.code}-${index}`}>
                                  {splitBlockerMessage(t, blocker)}
                                </li>
                              ))
                            )}
                          </ul>
                        </AlertDescription>
                      </Alert>
                    ) : null}

                    {options.existing.length > 0 ? (
                      <Card>
                        <CardHeader>
                          <CardTitle className="text-body">
                            {t(($) => $.panel.existingTitle)}
                          </CardTitle>
                        </CardHeader>
                        <CardContent className="flex flex-col gap-1.5">
                          {options.existing.map((item) => (
                            <div
                              key={`${item.kind}-${item.id}`}
                              className="flex flex-wrap items-center gap-2 text-body"
                            >
                              <Badge variant="outline" size="sm">
                                {splitKindLabel(t, item.kind)}
                              </Badge>
                              <span>{item.title || item.id}</span>
                              {item.code ? (
                                <span className="text-caption text-muted-foreground">
                                  {item.code}
                                </span>
                              ) : null}
                            </div>
                          ))}
                        </CardContent>
                      </Card>
                    ) : null}

                    {appendMode ? (
                      <Alert data-testid="split-append-notice">
                        <ListTree />
                        <AlertTitle>{t(($) => $.panel.appendTitle)}</AlertTitle>
                        <AlertDescription>{t(($) => $.panel.appendDesc)}</AlertDescription>
                      </Alert>
                    ) : null}

                    <Card>
                      <CardHeader>
                        <CardTitle className="text-body">{t(($) => $.steps.title)}</CardTitle>
                      </CardHeader>
                      <CardContent className="flex flex-col gap-3">
                        {plannedForRender.map((step) => (
                          <div
                            key={step.kind}
                            className="flex flex-col gap-1.5 sm:flex-row sm:items-end sm:gap-3"
                          >
                            <div className="flex-1">
                              <Label htmlFor={`split-step-agent-${step.kind}`}>
                                {splitKindLabel(t, step.kind)}
                              </Label>
                            </div>
                            <div className="sm:w-72">
                              <NativeSelect
                                id={`split-step-agent-${step.kind}`}
                                data-testid={`split-step-agent-${step.kind}`}
                                value={step.agent_id ?? ""}
                                disabled={busy !== null || optionsBlocked}
                                onChange={(event) =>
                                  handleStepAgentChange(step.kind, event.target.value)
                                }
                              >
                                <option value="">
                                  {step.manual_allowed === false
                                    ? t(($) => $.steps.noAgent)
                                    : t(($) => $.steps.manual)}
                                </option>
                                {step.agent_id && !agents.some((agent) => agent.id === step.agent_id) ? (
                                  <option value={step.agent_id}>
                                    {agentName.get(step.agent_id) ?? step.agent_id}
                                  </option>
                                ) : null}
                                {agents.map((agent) => (
                                  <option key={agent.id} value={agent.id}>
                                    {agent.name}
                                  </option>
                                ))}
                              </NativeSelect>
                            </div>
                          </div>
                        ))}
                        {plannedForRender.some((step) => step.kind === "epic") ? (
                          <p className="text-caption text-muted-foreground">
                            {t(($) => $.steps.agentHint)}
                          </p>
                        ) : null}
                        {!appendMode ? (
                          <div className="flex items-start gap-2 pt-1">
                            <Checkbox
                              id="split-include-children"
                              data-testid="split-include-children"
                              checked={includeChildren}
                              disabled={busy !== null || optionsBlocked}
                              onCheckedChange={(checked) =>
                                handleToggleIncludeChildren(checked === true)
                              }
                            />
                            <div className="flex flex-col gap-0.5">
                              <Label htmlFor="split-include-children">
                                {t(($) => $.steps.includeChildren)}
                              </Label>
                              <p className="text-caption text-muted-foreground">
                                {t(($) => $.steps.includeChildrenDesc)}
                              </p>
                            </div>
                          </div>
                        ) : null}
                      </CardContent>
                    </Card>
                  </>
                ) : null}
              </div>
            ) : null}

            {phase === "generating" && batch ? (
              <div className="flex flex-col gap-4" data-testid="split-generating">
                <Card>
                  <CardHeader>
                    <CardTitle className="flex items-center gap-2 text-body">
                      <Loader2 className="size-4 animate-spin" />
                      {t(($) => $.panel.generatingTitle)}
                    </CardTitle>
                  </CardHeader>
                  <CardContent className="flex flex-col gap-2">
                    <p className="text-caption text-muted-foreground">
                      {t(($) => $.panel.generatingDesc)}
                    </p>
                    <ul className="flex flex-col gap-1.5">
                      {plannedStepKinds(kind, includeChildren, appendMode, batch.steps ?? []).map(
                        (stepKind) => {
                          const config =
                            (batch.steps ?? []).find((step) => step.kind === stepKind) ??
                            (steps ?? []).find((step) => step.kind === stepKind);
                          const agentId = config?.agent_id ?? null;
                          return (
                            <li
                              key={stepKind}
                              className="flex items-center justify-between gap-2 rounded-md border border-border px-3 py-2"
                              data-testid={`split-progress-${stepKind}`}
                            >
                              <div className="flex flex-col">
                                <span className="text-body">{splitKindLabel(t, stepKind)}</span>
                                <span className="text-caption text-muted-foreground">
                                  {agentId
                                    ? agentName.get(agentId) ?? agentId
                                    : t(($) => $.steps.manual)}
                                </span>
                              </div>
                              {renderStepStatus(latestAttempt(batch, stepKind))}
                            </li>
                          );
                        },
                      )}
                    </ul>
                    {batch.nodes.length > 0 ? (
                      <p className="text-caption text-muted-foreground">
                        {t(($) => $.panel.partialNodes, { count: batch.nodes.length })}
                      </p>
                    ) : null}
                  </CardContent>
                </Card>

                {failure ? (
                  <Alert variant="destructive" data-testid="split-generation-failed">
                    <CircleAlert />
                    <AlertTitle>{t(($) => $.panel.failedTitle)}</AlertTitle>
                    <AlertDescription className="flex flex-col gap-1">
                      <span>
                        {t(($) => $.panel.failedStep, {
                          step: isSplitKind(failure.step)
                            ? splitKindLabel(t, failure.step)
                            : failure.step,
                        })}
                      </span>
                      <span>
                        {splitErrorMessage(t, {
                          code: failure.error_code ?? "AGENT_FAILED",
                          message: "",
                          retryable: errorCodeAction(failure.error_code ?? "AGENT_FAILED") === "retry",
                          status: 0,
                        })}
                      </span>
                    </AlertDescription>
                  </Alert>
                ) : null}

                {batchQuery.isError ? (
                  <Alert variant="destructive">
                    <AlertCircle />
                    <AlertTitle>{t(($) => $.panel.pollErrorTitle)}</AlertTitle>
                    <AlertDescription className="flex flex-col gap-2">
                      <span>{splitErrorMessage(t, splitErrorInfo(batchQuery.error))}</span>
                      <div>
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={() => void batchQuery.refetch()}
                          data-testid="split-poll-retry"
                        >
                          <RefreshCw className="size-3.5" />
                          {t(($) => $.panel.retry)}
                        </Button>
                      </div>
                    </AlertDescription>
                  </Alert>
                ) : null}

                {switchHint ? (
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.panel.switchManualHint)}
                  </p>
                ) : null}
              </div>
            ) : null}

            {phase === "edit" ? (
              <div className="flex flex-col gap-3">
                {nextBlocked ? (
                  <Alert variant="destructive" data-testid="split-edit-blocked">
                    <CircleAlert />
                    <AlertTitle>{t(($) => $.validation.title)}</AlertTitle>
                    <AlertDescription>
                      <ul className="flex flex-col gap-0.5">
                        {(nodes.length === 0
                          ? [{ code: "TREE_EMPTY" }]
                          : blockingViolations(localEditViolations)
                        ).map((violation, index) => (
                          <li key={`${violation.code}-${index}`}>
                            {violation.local_id ? `${violation.local_id}: ` : ""}
                            {violationMessage(violation, t)}
                          </li>
                        ))}
                      </ul>
                    </AlertDescription>
                  </Alert>
                ) : null}
                {serverViolations.length > 0 ? (
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.validation.serverCount, { count: serverViolations.length })}
                  </p>
                ) : null}
                <TreeEditor
                  nodes={nodes}
                  onChange={(next) => {
                    setNodes(next);
                    setNextBlocked(false);
                  }}
                  sourceKind={kind}
                  existingPrimaryId={existingPrimaryId}
                  includeChildren={includeChildren}
                  violations={serverViolations}
                  prefill={options?.prefill ?? null}
                  disabled={busy !== null}
                />
              </div>
            ) : null}

            {phase === "confirm" && batch ? (
              <ConfirmPreview
                sourceKind={kind}
                baselineNodes={baselineNodes}
                nodes={nodes}
                existing={options?.existing ?? []}
                existingPrimaryId={existingPrimaryId}
                includeChildren={includeChildren}
                serverViolations={serverViolations}
                hasAiNodes={baselineNodes.some(
                  (node) => node.meta?.origin === "ai" || node.meta?.origin === "prefill",
                )}
                confirming={busy === "confirm"}
                onBack={() => {
                  setPanelError(null);
                  setPhase("edit");
                }}
                onConfirm={() => void handleConfirm()}
                extraErrors={confirmErrorExtra}
              />
            ) : null}

            {phase === "result" && resultBatch ? (
              <div className="flex flex-col gap-4" data-testid="split-result">
                <Alert>
                  <CheckCircle2 />
                  <AlertTitle>{t(($) => $.result.title)}</AlertTitle>
                  <AlertDescription>{t(($) => $.result.desc)}</AlertDescription>
                </Alert>
                <Card>
                  <CardHeader>
                    <CardTitle className="text-body">
                      {t(($) => $.result.createdTitle)}
                    </CardTitle>
                  </CardHeader>
                  <CardContent className="flex flex-col gap-2">
                    <p className="text-caption text-muted-foreground">
                      {t(($) => $.result.createdCount, {
                        count: resultBatch.result?.length ?? 0,
                      })}
                    </p>
                    <ul className="flex flex-col gap-1.5">
                      {(resultBatch.result ?? []).map((item) => {
                        const href = resultHref(item.kind, item.id, item.code);
                        return (
                          <li
                            key={item.local_id}
                            className="flex flex-wrap items-center gap-2 rounded-md border border-border px-3 py-2 text-body"
                            data-testid={`split-result-item-${item.local_id}`}
                          >
                            <Badge variant="outline" size="sm">
                              {splitKindLabel(t, item.kind)}
                            </Badge>
                            {item.code ? (
                              <span className="font-medium">{item.code}</span>
                            ) : null}
                            <span className="text-caption text-muted-foreground">
                              {item.id}
                            </span>
                            {href ? (
                              <AppLink
                                href={href}
                                className="ml-auto inline-flex items-center gap-1 text-primary underline underline-offset-4"
                              >
                                <ExternalLink className="size-3.5" />
                                {t(($) => $.result.open)}
                              </AppLink>
                            ) : null}
                          </li>
                        );
                      })}
                    </ul>
                    <p className="text-caption text-muted-foreground">
                      {t(($) => $.result.syncNote)}
                    </p>
                  </CardContent>
                </Card>
              </div>
            ) : null}
          </div>

          <SheetFooter className="border-t border-border p-4">
            {phase === "setup" ? (
              <div className="flex flex-wrap items-center justify-end gap-2">
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => handleClose(false)}
                  disabled={busy !== null}
                  data-testid="split-close"
                >
                  {t(($) => $.panel.close)}
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => void handleStartManual()}
                  disabled={!options || optionsBlocked || busy !== null || !manualAllowed}
                  data-testid="split-start-manual"
                >
                  <ListTree className="size-4" />
                  {t(($) => $.panel.startManual)}
                </Button>
                <Button
                  type="button"
                  onClick={() => void handleStartAi()}
                  disabled={!options || optionsBlocked || busy !== null || allManual}
                  data-testid="split-start-ai"
                >
                  <Sparkles className="size-4" />
                  {t(($) => $.panel.startAi)}
                </Button>
              </div>
            ) : null}

            {phase === "generating" && batch ? (
              <div className="flex flex-wrap items-center justify-end gap-2">
                {failure ? (
                  <>
                    <Button
                      type="button"
                      variant="outline"
                      onClick={handleCancelBatch}
                      disabled={busy !== null}
                      data-testid="split-cancel-batch"
                    >
                      {t(($) => $.panel.cancelBatch)}
                    </Button>
                    <Button
                      type="button"
                      variant="outline"
                      onClick={handleSwitchToManual}
                      disabled={busy !== null}
                      data-testid="split-switch-manual"
                    >
                      <Undo2 className="size-4" />
                      {t(($) => $.panel.switchManual)}
                    </Button>
                    <Button
                      type="button"
                      onClick={() => void handleRetryGeneration()}
                      disabled={busy !== null}
                      data-testid="split-retry"
                    >
                      <RefreshCw className="size-4" />
                      {t(($) => $.panel.retryStep)}
                    </Button>
                  </>
                ) : (
                  <Button
                    type="button"
                    variant="outline"
                    onClick={handleCancelBatch}
                    disabled={busy !== null}
                    data-testid="split-cancel-batch"
                  >
                    {t(($) => $.panel.cancelBatch)}
                  </Button>
                )}
              </div>
            ) : null}

            {phase === "edit" && batch ? (
              <div className="flex flex-wrap items-center justify-end gap-2">
                <Button
                  type="button"
                  variant="outline"
                  onClick={handleCancelBatch}
                  disabled={busy !== null}
                  data-testid="split-cancel-batch"
                >
                  {t(($) => $.panel.cancelBatch)}
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => void saveTree(false)}
                  disabled={!dirty || busy !== null}
                  data-testid="split-save-draft"
                >
                  {busy === "save" ? (
                    <Loader2 className="size-4 animate-spin" />
                  ) : (
                    <ListTree className="size-4" />
                  )}
                  {t(($) => $.edit.saveDraft)}
                </Button>
                <Button
                  type="button"
                  onClick={() => void saveTree(true)}
                  disabled={busy !== null}
                  data-testid="split-next"
                >
                  {t(($) => $.edit.next)}
                  <ArrowRight className="size-4" />
                </Button>
              </div>
            ) : null}

            {phase === "confirm" ? (
              <div className="flex items-center justify-end">
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => handleClose(false)}
                  disabled={busy !== null}
                  data-testid="split-close"
                >
                  {t(($) => $.panel.close)}
                </Button>
              </div>
            ) : null}

            {phase === "result" ? (
              <div className="flex items-center justify-end">
                <Button
                  type="button"
                  onClick={() => handleClose(false)}
                  data-testid="split-close"
                >
                  {t(($) => $.panel.close)}
                </Button>
              </div>
            ) : null}
          </SheetFooter>
        </SheetContent>
      ) : null}
    </Sheet>
  );
}

export function splitStepStatusKey(attempt: SplitAttempt | null): string {
  return attempt ? attempt.status : "pending";
}

export type { SplitTranslate };
