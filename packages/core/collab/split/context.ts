/**
 * Split cache/session context: tenant, workspace, project, user and
 * permission version all participate in cache keys and offline draft keys.
 */
export interface SplitQueryContext {
  tenantId?: string | null;
  workspaceId?: string | null;
  projectId?: string | null;
  userId?: string | null;
  /** Bumped when permission projections change (e.g. revocation) to drop cached batches. */
  permissionVersion?: string | number | null;
  /** Legacy per-context version marker; kept for compatibility, not part of the key. */
  version?: string | number | null;
}

export function splitContextKey(ctx: SplitQueryContext = {}): string {
  return [
    ctx.tenantId ?? "",
    ctx.workspaceId ?? "",
    ctx.projectId ?? "",
    ctx.userId ?? "",
    ctx.permissionVersion === undefined || ctx.permissionVersion === null
      ? ""
      : String(ctx.permissionVersion),
  ].join(":");
}
