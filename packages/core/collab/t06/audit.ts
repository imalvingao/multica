/**
 * Audit action coverage mirrored from the server coverage manifest
 * (`trace/coverage.go`) so the frontend filter vocabulary and tests stay in
 * sync with the backend. Actions are exact keys; prefixes are matching rules
 * only (used by the server `action_prefix` filter), never vocabulary entries.
 */
export const COLLAB_AUDIT_ACTIONS = [
  // status transitions
  "requirement.transition",
  "handover.decide",
  "gate.vote",
  "acceptance.decide",
  "acceptance.user_confirm",
  "iteration.update",
  "iteration.reopen",
  "release.update",
  "status.transition",
  // configuration changes
  "template.create",
  "template.update",
  "template.archive",
  "config.change",
  // permission changes
  "policy.manage",
  "binding.create",
  "binding.update",
  "binding.archive",
  "org.member_manage",
  "iteration.scope_change",
  "release.scope_change",
  "permission.change",
  // sync actions
  "sync.retry",
  "sync.failed",
  "sync.success",
  "sync.dispatch",
  "sync.skipped_stale",
  // audit export
  "audit.export",
] as const;

export const COLLAB_AUDIT_ACTION_PREFIXES = ["status.", "config.", "permission.", "sync."] as const;

/** Match an audit action against the server's exact-or-prefix filter rules. */
export function auditActionMatches(
  action: string,
  filter: { action?: string; actionPrefix?: string },
): boolean {
  const value = action ?? "";
  const exact = filter.action?.trim();
  if (exact && value !== exact) return false;
  const prefix = filter.actionPrefix?.trim();
  if (prefix && !value.startsWith(prefix)) return false;
  return true;
}
