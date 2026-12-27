import {
  COLLAB_SCOPE_KINDS,
  makeCollabScope,
  type CollabScope,
  type CollabScopeKind,
  type CollabTemplateRecord,
  type ShadowedTemplate,
} from "./schema";

/**
 * Template inheritance per contract §6.6 / T-01a implementation:
 * only `active` versions resolve; within a scope the highest version wins;
 * nearest scope in project → workspace → tenant wins. Draft and archived
 * versions never participate in effective resolution.
 */

export type InheritanceSource = "own" | "inherited" | "none";

export interface TemplateInheritance {
  targetScope: CollabScope;
  typeCode: string;
  /** Highest active version in the target scope. */
  own: CollabTemplateRecord | null;
  /** Highest active version in the nearest wider scope with one. */
  inherited: CollabTemplateRecord | null;
  inheritedFrom: CollabScopeKind | null;
  effective: CollabTemplateRecord | null;
  source: InheritanceSource;
  /** True when the target scope owns an active version overriding its parents. */
  overrides: boolean;
  shadowed: ShadowedTemplate[];
}

export interface ActiveArchiveFallback {
  mode: "unchanged" | "same_scope" | "inherited" | "none";
  /** Same-scope active version that becomes effective (or current effective if unchanged). */
  nextActive: CollabTemplateRecord | null;
  /** Wider-scope active template that becomes effective when no same-scope active remains. */
  inheritedScope: CollabScope | null;
  inheritedVersion: number | null;
}

export function scopeMatches(a: CollabScope, b: CollabScope): boolean {
  if (a.kind !== b.kind || a.tenant_id !== b.tenant_id) return false;
  if (a.kind === "tenant") return true;
  const aw = a.workspace_id ?? "";
  const bw = b.workspace_id ?? "";
  if (aw !== bw) return false;
  if (a.kind === "workspace") return true;
  return (a.project_id ?? "") === (b.project_id ?? "");
}

export function scopeChain(target: CollabScope): CollabScope[] {
  const kinds: CollabScopeKind[] =
    target.kind === "project"
      ? ["project", "workspace", "tenant"]
      : target.kind === "workspace"
        ? ["workspace", "tenant"]
        : ["tenant"];
  return kinds.map((kind) =>
    makeCollabScope(
      kind,
      target.tenant_id,
      target.workspace_id,
      target.project_id,
    ),
  );
}

export function scopeKey(scope: CollabScope): string {
  return [scope.kind, scope.tenant_id, scope.workspace_id ?? "", scope.project_id ?? ""].join(":");
}

export function isActiveTemplate(record: CollabTemplateRecord): boolean {
  return record.state === "active";
}

function newestVersionFirst(a: CollabTemplateRecord, b: CollabTemplateRecord): number {
  if (b.version !== a.version) return b.version - a.version;
  return b.id.localeCompare(a.id);
}

/** Active versions for one exact scope and type, highest version first. */
export function activeVersionsInScope(
  items: CollabTemplateRecord[],
  scope: CollabScope,
  typeCode: string,
): CollabTemplateRecord[] {
  const code = typeCode.trim();
  return items
    .filter((item) => isActiveTemplate(item))
    .filter((item) => scopeMatches(item.scope, scope))
    .filter((item) => item.type.trim() === code)
    .sort(newestVersionFirst);
}

/** All versions for one exact scope and type, highest version first (includes archived). */
export function versionsInScope(
  items: CollabTemplateRecord[],
  scope: CollabScope,
  typeCode: string,
): CollabTemplateRecord[] {
  const code = typeCode.trim();
  return items
    .filter((item) => scopeMatches(item.scope, scope))
    .filter((item) => item.type.trim() === code)
    .sort(newestVersionFirst);
}

export function resolveTemplateInheritance(
  items: CollabTemplateRecord[],
  targetScope: CollabScope,
  typeCode: string,
): TemplateInheritance {
  const code = typeCode.trim();
  const chain = scopeChain(targetScope);
  const levels = chain.map((scope) => activeVersionsInScope(items, scope, code));
  const winnerIndex = levels.findIndex((level) => level.length > 0);
  const own = levels[0]?.[0] ?? null;
  let inherited: CollabTemplateRecord | null = null;
  let inheritedFrom: CollabScopeKind | null = null;
  for (let index = 1; index < levels.length; index += 1) {
    const candidate = levels[index]?.[0];
    if (candidate) {
      inherited = candidate;
      inheritedFrom = chain[index]!.kind;
      break;
    }
  }
  const effective = winnerIndex >= 0 ? levels[winnerIndex]![0]! : null;
  const shadowed: ShadowedTemplate[] = [];
  for (let index = winnerIndex + 1; index < levels.length; index += 1) {
    const candidate = levels[index]?.[0];
    if (!candidate) continue;
    shadowed.push({
      scope: candidate.scope,
      template_id: candidate.id,
      version: candidate.version,
    });
  }
  return {
    targetScope,
    typeCode: code,
    own,
    inherited,
    inheritedFrom,
    effective,
    source: !effective ? "none" : winnerIndex === 0 ? "own" : "inherited",
    overrides: own !== null,
    shadowed,
  };
}

/**
 * Server-equivalent effective list for the mock API and local tests: one
 * resolved active template per type visible in the requested scope's chain,
 * ordered by type, with `inherited`, `source_scope`, and `shadowed` metadata.
 */
export function resolveEffectiveTemplates(
  items: CollabTemplateRecord[],
  targetScope: CollabScope,
): CollabTemplateRecord[] {
  const chain = scopeChain(targetScope);
  const codes = new Set<string>();
  for (const item of items) {
    if (!isActiveTemplate(item)) continue;
    if (!chain.some((scope) => scopeMatches(item.scope, scope))) continue;
    const code = item.type.trim();
    if (code) codes.add(code);
  }
  const resolvedItems: CollabTemplateRecord[] = [];
  for (const code of [...codes].sort()) {
    const resolved = resolveTemplateInheritance(items, targetScope, code);
    const winner = resolved.effective;
    if (!winner) continue;
    resolvedItems.push({
      ...winner,
      inherited: resolved.source === "inherited",
      source_scope: winner.scope,
      shadowed: resolved.shadowed,
    });
  }
  return resolvedItems;
}

/** Every non-empty type code visible in the given record lists. */
export function collectTemplateTypeCodes(...groups: CollabTemplateRecord[][]): string[] {
  const codes = new Set<string>();
  for (const group of groups) {
    for (const item of group) {
      const code = item.type.trim();
      if (code) codes.add(code);
    }
  }
  return [...codes].sort();
}

/**
 * Preview what becomes effective if an active version is archived:
 * - another lower active version in the same scope wins first;
 * - otherwise the nearest wider scope's active template (from `shadowed`);
 * - otherwise no template resolves for the type.
 * Archiving a non-top active version leaves the effective winner unchanged.
 */
export function previewActiveArchiveFallback(
  record: CollabTemplateRecord,
  ownVersions: CollabTemplateRecord[],
  effective: CollabTemplateRecord | null | undefined,
): ActiveArchiveFallback {
  const active = ownVersions
    .filter((item) => isActiveTemplate(item))
    .sort(newestVersionFirst);
  if (active.length === 0 || active[0]?.id !== record.id) {
    return {
      mode: "unchanged",
      nextActive: active[0] ?? effective ?? null,
      inheritedScope: null,
      inheritedVersion: null,
    };
  }
  const remaining = active.filter((item) => item.id !== record.id);
  if (remaining.length > 0) {
    return {
      mode: "same_scope",
      nextActive: remaining[0]!,
      inheritedScope: null,
      inheritedVersion: null,
    };
  }
  const wider = effective?.shadowed?.[0];
  if (wider) {
    return {
      mode: "inherited",
      nextActive: null,
      inheritedScope: wider.scope,
      inheritedVersion: wider.version,
    };
  }
  return {
    mode: "none",
    nextActive: null,
    inheritedScope: null,
    inheritedVersion: null,
  };
}

/** Every template in the target scope's inheritance chain, highest active version per scope+type. */
export function latestChainTemplates(
  items: CollabTemplateRecord[],
  targetScope: CollabScope,
): CollabTemplateRecord[] {
  const chain = scopeChain(targetScope);
  const result: CollabTemplateRecord[] = [];
  for (const scope of chain) {
    const byType = new Map<string, CollabTemplateRecord[]>();
    for (const item of items) {
      if (!isActiveTemplate(item)) continue;
      if (!scopeMatches(item.scope, scope)) continue;
      const code = item.type.trim();
      if (!code) continue;
      const list = byType.get(code) ?? [];
      list.push(item);
      byType.set(code, list);
    }
    for (const list of byType.values()) {
      list.sort(newestVersionFirst);
      if (list[0]) result.push(list[0]);
    }
  }
  return result;
}

export const ALL_SCOPE_KINDS = COLLAB_SCOPE_KINDS;
