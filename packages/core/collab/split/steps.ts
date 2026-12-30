import type {
  SplitAttempt,
  SplitBatch,
  SplitKind,
  SplitOptions,
  SplitSourceKind,
  SplitStep,
} from "./schema";
import { childKindOf, rootKindForSource } from "./tree";

/**
 * Step selection, layer chaining and generation failure helpers for the split
 * sidebar (ARC-MUL-372 §3.4). `steps` runs contiguously from the layer below
 * the source; an `agent_id` of `null` means manual prefill and generation
 * pauses at that layer, so every later layer is manual too.
 */

export const SPLIT_GENERATION_ERROR_CODES = [
  "AGENT_INVALID_OUTPUT",
  "AGENT_TIMEOUT",
  "AGENT_FAILED",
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

/** Default step choices derived from the server-provided options. */
export function defaultSplitSteps(
  options: Pick<SplitOptions, "steps"> | null | undefined,
): SplitStep[] {
  return (options?.steps ?? []).map((step) => ({
    kind: step.kind,
    agent_id: step.default_agent_id ?? null,
  }));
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
  return steps.map((step) =>
    step.kind === kind ? { ...step, agent_id: agentId ?? null } : { ...step, agent_id: step.agent_id ?? null },
  );
}

/**
 * Resolve what the client sends: once a layer is manual (`agent_id: null`)
 * generation pauses there and every later layer is manual too.
 */
export function effectiveSplitSteps(steps: readonly SplitStep[]): SplitStep[] {
  let paused = false;
  return steps.map((step) => {
    if (paused) return { kind: step.kind, agent_id: null };
    if (!step.agent_id) {
      paused = true;
      return { kind: step.kind, agent_id: null };
    }
    return { kind: step.kind, agent_id: step.agent_id };
  });
}

/** First layer configured for manual prefill, or null when every layer has an agent. */
export function splitStepsPausedAt(steps: readonly SplitStep[]): SplitKind | null {
  const paused = effectiveSplitSteps(steps).find((step) => step.agent_id === null);
  return paused ? paused.kind : null;
}

/** Whether the user can still let agents generate at least the first layer. */
export function canStartWithAgents(steps: readonly SplitStep[]): boolean {
  return effectiveSplitSteps(steps).some((step) => step.agent_id !== null);
}

/** Whether every layer is manual prefill. */
export function isManualOnlySteps(steps: readonly SplitStep[]): boolean {
  return effectiveSplitSteps(steps).every((step) => step.agent_id === null);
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
  return batch.steps.filter(
    (step) => step.agent_id !== null && splitLatestAttempt(batch.attempts, step.kind)?.status !== "succeeded",
  );
}

/**
 * Localization key for a generation failure code. Contract §3.4 names
 * AGENT_INVALID_OUTPUT / AGENT_TIMEOUT / AGENT_FAILED; unknown codes fall back
 * to the generic message that still renders the code.
 */
export function splitGenerationErrorKey(code: string | null | undefined): string {
  const normalized = (code ?? "").trim().toUpperCase();
  if (
    normalized === "AGENT_INVALID_OUTPUT" ||
    normalized === "AGENT_TIMEOUT" ||
    normalized === "AGENT_FAILED" ||
    normalized === "CANCELLED"
  ) {
    return `generate.error.${normalized}`;
  }
  return "generate.error.GENERIC";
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
