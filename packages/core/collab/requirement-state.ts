import type { CollabRequirement } from "./types";

/**
 * Reopen transitions are designated by the requirement template and returned by
 * the server on the requirement detail (`reopen_transitions`). Clients intersect
 * them with the server-authorized `allowed_transitions`; they never infer reopen
 * semantics from a private list of state codes.
 */
export function requirementReopenTargets(
  requirement: Pick<CollabRequirement, "allowed_transitions" | "reopen_transitions">,
): string[] {
  const allowed = new Set(requirement.allowed_transitions ?? []);
  return (requirement.reopen_transitions ?? []).filter((to) => allowed.has(to));
}

export function isRequirementReopenTarget(
  requirement: Pick<CollabRequirement, "allowed_transitions" | "reopen_transitions">,
  to: string,
): boolean {
  return requirementReopenTargets(requirement).includes(to);
}
