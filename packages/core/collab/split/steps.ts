import type {
  SplitAttempt,
  SplitBatch,
  SplitExecutor,
  SplitKind,
  SplitOptions,
  SplitOptionsStep,
  SplitSourceKind,
  SplitStep,
} from "./schema";
import { childKindOf, rootKindForSource } from "./tree";

/**
 * Step selection, layer chaining and generation failure helpers for the split
 * sidebar (ARC-MUL-372 §3.4, D7). `steps` runs contiguously from the layer
 * below the source. A layer is manual prefill when both binding fields are
 * empty (`agent_id` and, for external executions, `profile_id`); generation
 * pauses at that layer, so every later layer is manual too.
 */

export const SPLIT_GENERATION_ERROR_CODES = [
  "AGENT_INVALID_OUTPUT",
  "AGENT_TIMEOUT",
  "AGENT_FAILED",
  "PROVIDER_NETWORK",
  "PROVIDER_SERVER_ERROR",
  "PROVIDER_CAPACITY_OR_RATE_LIMIT",
] as const;
export type SplitGenerationErrorCode = (typeof SPLIT_GENERATION_ERROR_CODES)[number];

/** Layer kinds offered for a source, in display order. */
export function splitStepKindsForSource(
  sourceKind: SplitSourceKind,
  includeChildren = false,
  existingPrimaryId?: string | null,
): SplitKind[] {
  const kinds: SplitKind[] = [];
  let cursor: SplitKind | null = rootKindForSource(sourceKind, existingPrimaryId);
  while (cursor) {
    if (cursor !== "sub_issue" || includeChildren || existingPrimaryId) {
      kinds.push(cursor);
    }
    cursor = childKindOf(cursor);
  }
  return kinds;
}

/**
 * Layer options a source exposes at start. Server options stop at the primary
 * issue layer; when execution sub-issues are explicitly enabled, the
 * `sub_issue` layer becomes selectable too (contract §3.3 permits it with
 * `include_children: true`).
 */
export function splitAvailableStepOptions(
  options: (Pick<SplitOptions, "steps"> & { executor?: SplitExecutor }) | null | undefined,
  sourceKind: SplitSourceKind,
  includeChildren: boolean,
  existingPrimaryId?: string | null,
): SplitOptions["steps"] {
  const base = options?.steps ?? [];
  // The external executor does not support execution sub-issue generation.
  if (options?.executor === "external") return base;
  if (!includeChildren || existingPrimaryId || base.length === 0) return base;
  if (base.some((step) => step.kind === "sub_issue")) return base;
  const expected = splitStepKindsForSource(sourceKind, false, existingPrimaryId);
  return base[base.length - 1]?.kind === "issue" && expected.includes("issue")
    ? [...base, { kind: "sub_issue", default_agent_id: null, manual_allowed: true }]
    : base;
}

/** Default step choices for every available layer, before endpoint slicing. */
export function splitAvailableSteps(
  options: (Pick<SplitOptions, "steps"> & { executor?: SplitExecutor }) | null | undefined,
  sourceKind: SplitSourceKind,
  includeChildren: boolean,
  existingPrimaryId?: string | null,
): SplitStep[] {
  const steps = splitAvailableStepOptions(options, sourceKind, includeChildren, existingPrimaryId);
  if (options?.executor === "external") {
    return steps.map((step) => externalSplitStepFromOptions(step));
  }
  return steps.map((step) => ({
    kind: step.kind,
    agent_id: step.default_agent_id ?? null,
  }));
}

function externalSplitStepFromOptions(step: SplitOptionsStep): SplitStep {
  return {
    kind: step.kind,
    agent_id: step.default_agent_id ?? null,
    profile_id: step.default_profile_id ?? null,
  };
}

/** Default endpoint is the layer directly below the source (ARC-MUL-372 §3.4). */
export function defaultSplitEndpoint(
  options: Pick<SplitOptions, "steps"> | null | undefined,
): SplitKind | null {
  return options?.steps[0]?.kind ?? null;
}

/** Prefix of step choices ending at the chosen endpoint layer. */
export function splitStepsToEndpoint(
  steps: readonly SplitStep[],
  endpointKind: SplitKind | null,
): SplitStep[] {
  if (steps.length === 0) return [];
  const index = endpointKind ? steps.findIndex((step) => step.kind === endpointKind) : -1;
  return (index >= 0 ? steps.slice(0, index + 1) : steps.slice(0, 1)).map((step) => ({ ...step }));
}

/**
 * Default step choices derived from the server-provided options: only the
 * next layer, so confirming the default tree does not require filling deeper
 * layers the user did not opt into.
 */
export function defaultSplitSteps(
  options: (Pick<SplitOptions, "steps"> & { executor?: SplitExecutor }) | null | undefined,
): SplitStep[] {
  return splitStepsToEndpoint(
    (options?.steps ?? []).map((step) =>
      options?.executor === "external"
        ? externalSplitStepFromOptions(step)
        : { kind: step.kind, agent_id: step.default_agent_id ?? null },
    ),
    defaultSplitEndpoint(options),
  );
}

/** Whether a step is manual prefill (no agent/profile binding, D7 "手工双空"). */
export function splitStepIsManual(step: Pick<SplitStep, "agent_id" | "profile_id">): boolean {
  return !step.agent_id && !step.profile_id;
}

function isExternalStepShape(step: SplitStep): boolean {
  return step.profile_id !== undefined;
}

/** Canonical manual step; external steps keep the double-empty shape. */
export function manualSplitStep(kind: SplitKind, external = false): SplitStep {
  return external ? { kind, agent_id: null, profile_id: null } : { kind, agent_id: null };
}

/**
 * Switching one layer to an agent (or to manual prefill) keeps the rest of
 * the user's choices; callers follow this with `effectiveSplitSteps` to
 * derive what is actually sent.
 */
export function setSplitStepAgent(
  steps: readonly SplitStep[],
  kind: SplitKind,
  agentId: string | null,
): SplitStep[] {
  return steps.map((step) => {
    if (step.kind !== kind) return { ...step, agent_id: step.agent_id ?? null };
    if (agentId === null && isExternalStepShape(step)) {
      return { kind, agent_id: null, profile_id: null };
    }
    return isExternalStepShape(step)
      ? { ...step, agent_id: agentId ?? null, profile_id: null }
      : { ...step, agent_id: agentId ?? null };
  });
}

/** Select a model profile (external executor) or clear it to manual prefill. */
export function setSplitStepProfile(
  steps: readonly SplitStep[],
  kind: SplitKind,
  profileId: string | null,
  agentId: string | null,
): SplitStep[] {
  return steps.map((step) => {
    if (step.kind !== kind) return { ...step };
    if (!profileId) return { kind, agent_id: null, profile_id: null };
    const { generation: _g, model: _m, template_digest: _d, policy_rev: _p, ...rest } = step;
    return { ...rest, kind, agent_id: agentId ?? null, profile_id: profileId };
  });
}

/** Explicitly switch an external step to manual prefill (double-empty). */
export function setSplitStepManual(steps: readonly SplitStep[], kind: SplitKind): SplitStep[] {
  return steps.map((step) => {
    if (step.kind !== kind) return { ...step };
    return isExternalStepShape(step)
      ? { kind, agent_id: null, profile_id: null }
      : { kind, agent_id: null };
  });
}

/**
 * Resolve what the client sends: once a layer is manual (`agent_id: null`)
 * generation pauses there and every later layer is manual too.
 */
export function effectiveSplitSteps(steps: readonly SplitStep[]): SplitStep[] {
  let paused = false;
  return steps.map((step) => {
    if (paused) {
      return manualSplitStep(step.kind, isExternalStepShape(step));
    }
    if (splitStepIsManual(step) || !step.agent_id) {
      paused = true;
      return manualSplitStep(step.kind, isExternalStepShape(step));
    }
    if (isExternalStepShape(step)) {
      return { ...step, kind: step.kind, agent_id: step.agent_id, profile_id: step.profile_id ?? null };
    }
    return { kind: step.kind, agent_id: step.agent_id };
  });
}

/** First layer configured for manual prefill, or null when every layer has an agent. */
export function splitStepsPausedAt(steps: readonly SplitStep[]): SplitKind | null {
  const paused = effectiveSplitSteps(steps).find((step) => splitStepIsManual(step));
  return paused ? paused.kind : null;
}

/** Whether the user can still let agents generate at least the first layer. */
export function canStartWithAgents(steps: readonly SplitStep[]): boolean {
  return effectiveSplitSteps(steps).some((step) => !splitStepIsManual(step));
}

/** Whether every layer is manual prefill. */
export function isManualOnlySteps(steps: readonly SplitStep[]): boolean {
  return effectiveSplitSteps(steps).every((step) => splitStepIsManual(step));
}

export function splitStepForKind(
  steps: readonly SplitStep[] | undefined,
  kind: SplitKind,
): SplitStep | undefined {
  return steps?.find((step) => step.kind === kind);
}

export function splitAgentIdForKind(
  steps: readonly SplitStep[] | undefined,
  kind: SplitKind,
): string | null {
  return splitStepForKind(steps, kind)?.agent_id ?? null;
}

export function splitLatestAttempt(
  attempts: readonly SplitAttempt[] | undefined,
  step: SplitKind,
): SplitAttempt | undefined {
  let latest: SplitAttempt | undefined;
  for (const attempt of attempts ?? []) {
    if (attempt.step !== step) continue;
    if (!latest || attempt.attempt >= latest.attempt) latest = attempt;
  }
  return latest;
}

export function splitLatestFailedAttempt(
  attempts: readonly SplitAttempt[] | undefined,
): SplitAttempt | undefined {
  let latest: SplitAttempt | undefined;
  for (const attempt of attempts ?? []) {
    if (attempt.status !== "failed" || attempt.error_code === "CANCELLED") continue;
    if (!latest || attempt.attempt >= latest.attempt) latest = attempt;
  }
  return latest;
}

/** Agent-backed steps that have not completed yet, used to offer generation. */
export function splitPendingAgentSteps(batch: SplitBatch): SplitStep[] {
  return effectiveSplitSteps(batch.steps).filter(
    (step) =>
      !splitStepIsManual(step) &&
      splitLatestAttempt(batch.attempts, step.kind)?.status !== "succeeded",
  );
}

/**
 * Localization key for a generation failure code. Contract §3.4 names
 * AGENT_INVALID_OUTPUT / AGENT_TIMEOUT / AGENT_FAILED; unknown codes fall back
 * to the generic message that still renders the code.
 */
export function splitGenerationErrorKey(code: string | null | undefined): string {
  let normalized = (code ?? "").trim().toUpperCase();
  if (normalized.startsWith("AGENT_ERROR.")) {
    normalized = normalized.slice("AGENT_ERROR.".length);
  }
  if (
    normalized === "AGENT_INVALID_OUTPUT" ||
    normalized === "AGENT_TIMEOUT" ||
    normalized === "AGENT_FAILED" ||
    normalized === "CANCELLED" ||
    normalized === "PROVIDER_NETWORK" ||
    normalized === "PROVIDER_SERVER_ERROR" ||
    normalized === "PROVIDER_CAPACITY_OR_RATE_LIMIT"
  ) {
    return `generate.error.${normalized}`;
  }
  return "generate.error.GENERIC";
}

/** In-batch call reference for external attempts (no agent run exists). */
export function splitAttemptCall(attempt: SplitAttempt): string | null {
  return attempt.call_id ?? null;
}

export function splitBatchExecutor(batch: Pick<SplitBatch, "executor"> | null | undefined): SplitExecutor {
  return batch?.executor === "external" ? "external" : "local";
}

export interface SplitRunLinkTarget {
  runId: string;
  step: SplitKind;
  agentId: string | null;
}

/** Resolve the run a batch attempt points at (null when no run was created). */
export function splitAttemptRun(
  attempt: SplitAttempt,
  steps: readonly SplitStep[] | undefined,
): SplitRunLinkTarget | null {
  if (!attempt.run_id) return null;
  return {
    runId: attempt.run_id,
    step: attempt.step,
    agentId: splitAgentIdForKind(steps, attempt.step),
  };
}
