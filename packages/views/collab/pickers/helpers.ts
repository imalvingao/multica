import type { PickerScope } from "@multica/core/collab/pickers";
import type { EntityPickerValue } from "./EntityPicker";

/** Build a picker scope from ambient tenant/workspace/project ids. */
export function pickerScopeFromIds(
  tenantId: string | null | undefined,
  workspaceId?: string | null,
  projectId?: string | null,
): PickerScope | null {
  if (!tenantId) return null;
  if (projectId && workspaceId) {
    return { kind: "project", tenantId, workspaceId, projectId };
  }
  if (workspaceId) {
    return { kind: "workspace", tenantId, workspaceId };
  }
  return { kind: "tenant", tenantId };
}

/** Convert a collab `{tenant_id, workspace_id, project_id}` scope into picker scope. */
export function pickerScopeFromCollab(
  scope:
    | {
        kind: string;
        tenant_id?: string | null;
        workspace_id?: string | null;
        project_id?: string | null;
      }
    | null
    | undefined,
): PickerScope | null {
  if (!scope?.tenant_id) return null;
  return pickerScopeFromIds(scope.tenant_id, scope.workspace_id, scope.project_id);
}

/** Extract a single picker id from `EntityPicker`'s change payload. */
export function pickedId(next: EntityPickerValue | EntityPickerValue[] | null): string {
  if (Array.isArray(next)) return next[0]?.id ?? "";
  return next?.id ?? "";
}

/** Extract ordered, de-duplicated ids from `EntityPicker`'s change payload. */
export function pickedIds(next: EntityPickerValue | EntityPickerValue[] | null): string[] {
  const list = Array.isArray(next) ? next : next ? [next] : [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const item of list) {
    const id = item?.id?.trim();
    if (!id || seen.has(id)) continue;
    seen.add(id);
    out.push(id);
  }
  return out;
}

/** Build single-select picker values from a saved id. */
export function singleValue(kind: string, id: string | null | undefined): EntityPickerValue | null {
  const value = (id ?? "").trim();
  return value ? { kind, id: value } : null;
}

/** Build multi-select picker values from saved ids. */
export function multiValue(kind: string, ids: Array<string | null | undefined>): EntityPickerValue[] {
  const seen = new Set<string>();
  const out: EntityPickerValue[] = [];
  for (const raw of ids) {
    const id = (raw ?? "").trim();
    if (!id || seen.has(id)) continue;
    seen.add(id);
    out.push({ kind, id });
  }
  return out;
}
