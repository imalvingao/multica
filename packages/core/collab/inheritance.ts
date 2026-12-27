import {
  COLLAB_SCOPE_KINDS,
  makeCollabScope,
  type CollabScope,
  type CollabScopeKind,
  type CollabTemplateRecord,
} from "./schema";
import { validateTemplateConfig } from "./validation";

/**
 * Template inheritance per REQ-MUL-002 §8.1 and ARCH-MUL-002 §3.4:
 * a project/workspace inherits the nearest complete template from
 * project → workspace → tenant unless the target scope has its own override.
 * An override applies only inside its own scope.
 */

export type InheritanceSource = "own" | "inherited" | "none";

export interface TemplateInheritance {
  targetScope: CollabScope;
  typeCode: string;
  /** Latest non-archived template in the target scope (may be an incomplete draft). */
  own: CollabTemplateRecord | null;
  /** Nearest complete non-archived template in an ancestor scope. */
  inherited: CollabTemplateRecord | null;
  inheritedFrom: CollabScopeKind | null;
  /**
   * The record the runtime would use: a complete own template wins, otherwise
   * the inherited one. An incomplete local draft does not shadow inheritance.
   */
  effective: CollabTemplateRecord | null;
  source: InheritanceSource;
  /** True when the target scope has its own template (overriding any ancestor). */
  overrides: boolean;
}

export function scopeMatches(a: CollabScope, b: CollabScope): boolean {
  if (a.kind !== b.kind || a.tenant_id !== b.tenant_id) return false;
  if (a.kind === "tenant") return true;
  if (a.workspace_id !== b.workspace_id) return false;
  if (a.kind === "workspace") return true;
  return a.project_id === b.project_id;
}

export function scopeChain(target: CollabScope): CollabScope[] {
  const kinds: CollabScopeKind[] =
    target.kind === "project"
      ? ["project", "workspace", "tenant"]
      : target.kind === "workspace"
        ? ["workspace", "tenant"]
        : ["tenant"];
  return kinds.map((kind) =>
    makeCollabScope(kind, target.tenant_id, target.workspace_id, target.project_id),
  );
}

export function scopeKey(scope: CollabScope): string {
  return [scope.kind, scope.tenant_id, scope.workspace_id ?? "", scope.project_id ?? ""].join(":");
}

export function isCompleteTemplate(record: CollabTemplateRecord): boolean {
  if (record.state === "archived") return false;
  return validateTemplateConfig(record).length === 0;
}

function newestFirst(a: CollabTemplateRecord, b: CollabTemplateRecord): number {
  if (b.rev !== a.rev) return b.rev - a.rev;
  return (b.updated_at || "").localeCompare(a.updated_at || "");
}

function latestInScope(
  items: CollabTemplateRecord[],
  scope: CollabScope,
  typeCode: string,
  completeOnly: boolean,
): CollabTemplateRecord | null {
  const matches = items
    .filter((item) => item.state !== "archived")
    .filter((item) => item.type.code.trim() === typeCode)
    .filter((item) => scopeMatches(item.scope, scope))
    .filter((item) => !completeOnly || isCompleteTemplate(item))
    .sort(newestFirst);
  return matches[0] ?? null;
}

export function resolveTemplateInheritance(
  items: CollabTemplateRecord[],
  targetScope: CollabScope,
  typeCode: string,
): TemplateInheritance {
  const code = typeCode.trim();
  const own = latestInScope(items, targetScope, code, false);

  let inherited: CollabTemplateRecord | null = null;
  let inheritedFrom: CollabScopeKind | null = null;
  for (const scope of scopeChain(targetScope).slice(1)) {
    const candidate = latestInScope(items, scope, code, true);
    if (candidate) {
      inherited = candidate;
      inheritedFrom = scope.kind;
      break;
    }
  }

  const ownComplete = own !== null && isCompleteTemplate(own);
  const effective = ownComplete ? own : inherited ?? own;
  return {
    targetScope,
    typeCode: code,
    own,
    inherited,
    inheritedFrom,
    effective,
    source: ownComplete || (own !== null && inherited === null) ? "own" : inherited ? "inherited" : "none",
    overrides: own !== null,
  };
}

/**
 * Every non-archived type code visible in the target scope's inheritance
 * chain, so the page can offer inherited types for override in this scope.
 */
export function listTemplateTypeCodes(
  items: CollabTemplateRecord[],
  targetScope: CollabScope,
): string[] {
  const chain = scopeChain(targetScope);
  const codes = new Set<string>();
  for (const item of items) {
    if (item.state === "archived") continue;
    const code = item.type.code.trim();
    if (!code) continue;
    if (chain.some((scope) => scopeMatches(item.scope, scope))) codes.add(code);
  }
  return [...codes].sort();
}

/** Every template in the target scope's inheritance chain, newest per scope+type. */
export function latestChainTemplates(
  items: CollabTemplateRecord[],
  targetScope: CollabScope,
): CollabTemplateRecord[] {
  const chain = scopeChain(targetScope);
  const result: CollabTemplateRecord[] = [];
  for (const scope of chain) {
    const byType = new Map<string, CollabTemplateRecord[]>();
    for (const item of items) {
      if (item.state === "archived") continue;
      if (!scopeMatches(item.scope, scope)) continue;
      const code = item.type.code.trim();
      if (!code) continue;
      const list = byType.get(code) ?? [];
      list.push(item);
      byType.set(code, list);
    }
    for (const list of byType.values()) {
      list.sort(newestFirst);
      if (list[0]) result.push(list[0]);
    }
  }
  return result;
}

export const ALL_SCOPE_KINDS = COLLAB_SCOPE_KINDS;
