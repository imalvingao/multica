import type { IterationStatus, ReleaseStatus } from "./types";

export interface TransitionOption<S extends string> {
  to: S;
  /** Reopening a terminal iteration uses the dedicated `iteration.reopen` key. */
  kind: "normal" | "reopen";
  requiresReason: boolean;
}

const ITERATION_FORWARD: Record<IterationStatus, IterationStatus[]> = {
  // REQ §7.4: plan → in_progress → completed; plan/in_progress → cancelled.
  plan: ["in_progress", "cancelled"],
  in_progress: ["completed", "cancelled"],
  completed: [],
  cancelled: [],
};

const ITERATION_REOPEN_TARGETS: IterationStatus[] = ["plan", "in_progress"];

const RELEASE_FORWARD: Record<ReleaseStatus, ReleaseStatus[]> = {
  // REQ §7.4: plan → in_development → pending_publish → published → closed;
  // any non-terminal state may be cancelled.
  plan: ["in_development", "cancelled"],
  in_development: ["pending_publish", "cancelled"],
  pending_publish: ["published", "cancelled"],
  published: ["closed", "cancelled"],
  closed: [],
  cancelled: [],
};

export function isTerminalIterationStatus(state: IterationStatus): boolean {
  return state === "completed" || state === "cancelled";
}

export function isTerminalReleaseStatus(state: ReleaseStatus): boolean {
  return state === "closed" || state === "cancelled";
}

/**
 * Transitions the UI offers from `state`. The backend remains the authority
 * and returns `422 INVALID_EDGE` for any edge it rejects.
 */
export function iterationTransitions(state: IterationStatus): TransitionOption<IterationStatus>[] {
  if (isTerminalIterationStatus(state)) {
    return ITERATION_REOPEN_TARGETS.filter((to) => to !== state).map((to) => ({
      to,
      kind: "reopen" as const,
      requiresReason: true,
    }));
  }
  return (ITERATION_FORWARD[state] ?? []).map((to) => ({
    to,
    kind: "normal" as const,
    requiresReason: false,
  }));
}

export function releaseTransitions(state: ReleaseStatus): TransitionOption<ReleaseStatus>[] {
  return (RELEASE_FORWARD[state] ?? []).map((to) => ({
    to,
    kind: "normal" as const,
    requiresReason: false,
  }));
}

/** Leaving a terminal iteration state for a different state is a reopen. */
export function isIterationReopen(from: IterationStatus, to: IterationStatus): boolean {
  return isTerminalIterationStatus(from) && from !== to;
}

export function iterationTransitionLabelKey(to: IterationStatus): string {
  return `iteration.transitions.${to}`;
}
