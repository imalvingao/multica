import type { CollabScope, CollabScopeKind } from "./types";

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

export function isUuid(value: string | null | undefined): value is string {
  return typeof value === "string" && UUID_RE.test(value);
}

export function isScopeKind(value: unknown): value is CollabScopeKind {
  return value === "tenant" || value === "workspace" || value === "project";
}

export type ScopeValidationError =
  | "scope_required"
  | "invalid_kind"
  | "tenant_required"
  | "workspace_required"
  | "project_required"
  | "unexpected_field";

/**
 * Validates a scope against the contract's per-kind required/absent rules
 * (contract §3.2). Returns null when valid.
 */
export function validateScope(scope: CollabScope | null | undefined): ScopeValidationError | null {
  if (!scope) return "scope_required";
  if (!isScopeKind(scope.kind)) return "invalid_kind";
  if (!isUuid(scope.tenant_id)) return "tenant_required";
  if (scope.kind === "tenant") {
    if (scope.workspace_id || scope.project_id) return "unexpected_field";
    return null;
  }
  if (!isUuid(scope.workspace_id)) return "workspace_required";
  if (scope.kind === "workspace") {
    if (scope.project_id) return "unexpected_field";
    return null;
  }
  if (!isUuid(scope.project_id)) return "project_required";
  return null;
}

/** True when the outer scope covers every object inside the inner scope. */
export function scopeCovers(outer: CollabScope, inner: CollabScope): boolean {
  if (outer.tenant_id !== inner.tenant_id) return false;
  if (outer.kind === "tenant") return true;
  if (outer.kind === "workspace") {
    return outer.workspace_id === inner.workspace_id;
  }
  return outer.kind === "project" && inner.kind === "project" && outer.project_id === inner.project_id;
}

export function sameScope(a: CollabScope, b: CollabScope): boolean {
  return (
    a.kind === b.kind &&
    a.tenant_id === b.tenant_id &&
    (a.workspace_id ?? null) === (b.workspace_id ?? null) &&
    (a.project_id ?? null) === (b.project_id ?? null)
  );
}

/** Query parameters for GET list endpoints (contract §3.2). */
export function scopeQueryParams(scope: CollabScope): Record<string, string> {
  const params: Record<string, string> = {
    scope_kind: scope.kind,
    tenant_id: scope.tenant_id,
  };
  if (scope.workspace_id) params.workspace_id = scope.workspace_id;
  if (scope.project_id) params.project_id = scope.project_id;
  return params;
}

/** Stable cache key fragment for a scope. */
export function scopeKey(scope: CollabScope | null): string {
  if (!scope) return "none";
  return [scope.kind, scope.tenant_id, scope.workspace_id ?? "", scope.project_id ?? ""].join("|");
}

/** Human-readable scope path segments for display. */
export function scopeLabel(scope: CollabScope): string {
  switch (scope.kind) {
    case "tenant":
      return "tenant";
    case "workspace":
      return "workspace";
    case "project":
      return "project";
  }
}

/**
 * Builds a scope for the requested kind from the current context. Returns
 * null when the context lacks an id required by that kind.
 */
export function buildScope(
  kind: CollabScopeKind,
  tenantId: string,
  workspaceId?: string | null,
  projectId?: string | null,
): CollabScope | null {
  if (!isUuid(tenantId)) return null;
  if (kind === "tenant") return { kind, tenant_id: tenantId };
  if (!workspaceId || !isUuid(workspaceId)) return null;
  if (kind === "workspace") return { kind, tenant_id: tenantId, workspace_id: workspaceId };
  if (!projectId || !isUuid(projectId)) return null;
  return { kind, tenant_id: tenantId, workspace_id: workspaceId, project_id: projectId };
}

/** A scope change is locked once the master record has been synced. */
export function isScopeChangeLocked(record: { synced_at: string | null }): boolean {
  return record.synced_at !== null;
}

export function scopeChangeErrorMessage(field: string | undefined): "scope_locked" | null {
  return field === "scope" ? "scope_locked" : null;
}
