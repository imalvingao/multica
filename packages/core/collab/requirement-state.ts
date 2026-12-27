import type { CollabRequirement, CollabTemplate, CollabTemplateEdge } from "./types";

/** Closed states the server audits `reopen: true` for (§6.7 / server requirement_http). */
export const CLOSED_REQUIREMENT_STATES = ["closed", "rejected", "cancelled", "canceled", "archived"] as const;

export function isRequirementClosedState(state: string): boolean {
  return (CLOSED_REQUIREMENT_STATES as readonly string[]).includes(state);
}

/**
 * Derive the generic requirement transitions available from the pinned
 * template. The real requirement detail does not carry allowed_transitions or
 * reopen_transitions (§6.7); the UI reads the pinned template edges and
 * filters edges the generic transition endpoint rejects: entering a
 * baseline-confirmed state before a confirmed baseline exists and handover
 * edges handled by the handover flow. Once `current_baseline` points at a
 * confirmed baseline, the server allows entering the baseline-confirmed state
 * through the generic transition endpoint.
 */
export function requirementAllowedTransitions(
  requirement: Pick<CollabRequirement, "state"> & { current_baseline?: string | null },
  template: Pick<CollabTemplate, "edges" | "states"> | null | undefined,
): string[] {
  if (!template) return [];
  const baselineStates = new Set(
    template.states.filter((state) => state.baseline_confirmed).map((state) => state.code),
  );
  const out: string[] = [];
  for (const edge of template.edges as CollabTemplateEdge[]) {
    if (edge.from !== requirement.state) continue;
    if (!edge.to || out.includes(edge.to)) continue;
    if (baselineStates.has(edge.to) && !requirement.current_baseline) continue;
    if (edge.handover_required) continue;
    out.push(edge.to);
  }
  return out;
}

/**
 * Reopen targets are the authorized outgoing edges of a requirement that is
 * currently in one of the closed states the server audits as reopen. The
 * contract does not publish a reopen_transitions field, so this is derived
 * from the closed-state set plus the pinned template edges.
 */
export function requirementReopenTargets(
  requirement: Pick<CollabRequirement, "state">,
  allowedTransitions: string[],
): string[] {
  if (!isRequirementClosedState(requirement.state)) return [];
  return allowedTransitions.filter((to) => to !== requirement.state);
}

export function isRequirementReopenTarget(
  requirement: Pick<CollabRequirement, "state">,
  allowedTransitions: string[],
  to: string,
): boolean {
  return requirementReopenTargets(requirement, allowedTransitions).includes(to);
}
