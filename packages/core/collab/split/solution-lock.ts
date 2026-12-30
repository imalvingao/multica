import type { SplitSourceKind } from "./schema";
import type { SplitEditableNode } from "./tree";

/**
 * Solution version locking and version-change conflict review for splits
 * (ARC-MUL-372 §3.1/§3.3, AC2).
 *
 * An epic split fixes the product/tech solution version in the source snapshot
 * (`snapshot_hash` + `prefill.solution_refs`). When a new version is activated
 * the server snapshot hash changes: an old draft conflicts and must be
 * re-reviewed. Old references stay readable — inactive/stale versions are
 * still resolved from the catalog and never silently swapped.
 */

export type SplitSolutionType = "product" | "tech";

export interface SplitSolutionVersionInfo {
  id: string;
  type: string;
  no: string;
  tag?: string | null;
  active?: boolean;
  stale?: boolean;
  staleReason?: string | null;
  state?: string | null;
}

export interface ResolvedSolutionRef {
  id: string;
  type: SplitSolutionType | null;
  no: string | null;
  tag: string | null;
  active: boolean;
  stale: boolean;
  staleReason: string | null;
  /** False when the referenced version is absent from the catalog (shown by id). */
  resolved: boolean;
}

export function isSplitSolutionType(value: unknown): value is SplitSolutionType {
  return value === "product" || value === "tech";
}

function uniqueStrings(values: readonly string[] | undefined): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  for (const value of values ?? []) {
    if (typeof value !== "string" || value.length === 0 || seen.has(value)) continue;
    seen.add(value);
    out.push(value);
  }
  return out;
}

/** Resolve solution references against the epic catalog, keeping stale/old versions readable. */
export function resolveSolutionRefs(
  refs: readonly string[] | undefined,
  versions: readonly SplitSolutionVersionInfo[] | undefined,
): ResolvedSolutionRef[] {
  const byId = new Map<string, SplitSolutionVersionInfo>();
  for (const version of versions ?? []) byId.set(version.id, version);
  return uniqueStrings(refs).map((id) => {
    const version = byId.get(id);
    if (!version) {
      return {
        id,
        type: null,
        no: null,
        tag: null,
        active: false,
        stale: false,
        staleReason: null,
        resolved: false,
      };
    }
    const active = version.active === true;
    const stale =
      version.stale === true ||
      (!active && (version.state === "inactive" || version.state === "archived"));
    return {
      id,
      type: isSplitSolutionType(version.type) ? version.type : null,
      no: version.no || id,
      tag: version.tag ?? null,
      active,
      stale,
      staleReason: version.staleReason ?? null,
      resolved: true,
    };
  });
}

export interface SplitSolutionLock {
  snapshotHash: string;
  baselineId: string | null;
  /** Locked solution references (source prefill refs, or the active versions). */
  refs: string[];
  resolvedRefs: ResolvedSolutionRef[];
  activeVersions: { product: ResolvedSolutionRef | null; tech: ResolvedSolutionRef | null };
}

function activeVersionOf(
  type: SplitSolutionType,
  versions: readonly SplitSolutionVersionInfo[] | undefined,
): ResolvedSolutionRef | null {
  const activeIds = (versions ?? [])
    .filter((version) => version.active === true && version.type === type)
    .map((version) => version.id);
  return resolveSolutionRefs(activeIds, versions)[0] ?? null;
}

/** Build the locked solution view shown for a source snapshot. */
export function buildSplitSolutionLock(input: {
  snapshotHash?: string | null;
  baselineId?: string | null;
  refs?: readonly string[];
  versions?: readonly SplitSolutionVersionInfo[];
}): SplitSolutionLock {
  const versions = input.versions ?? [];
  const explicitRefs = uniqueStrings(input.refs);
  const activeProduct = activeVersionOf("product", versions);
  const activeTech = activeVersionOf("tech", versions);
  const refs =
    explicitRefs.length > 0
      ? explicitRefs
      : uniqueStrings([activeProduct?.id, activeTech?.id].filter((id): id is string => !!id));
  const resolvedRefs = resolveSolutionRefs(refs, versions);
  const activeVersions = {
    product:
      activeProduct ??
      resolvedRefs.find((ref) => ref.type === "product" && ref.active) ??
      resolvedRefs.find((ref) => ref.type === "product" && ref.resolved) ??
      null,
    tech:
      activeTech ??
      resolvedRefs.find((ref) => ref.type === "tech" && ref.active) ??
      resolvedRefs.find((ref) => ref.type === "tech" && ref.resolved) ??
      null,
  };
  return {
    snapshotHash: input.snapshotHash ?? "",
    baselineId: input.baselineId ?? null,
    refs,
    resolvedRefs,
    activeVersions,
  };
}

export interface SplitSolutionChange {
  kind: "solution" | "baseline" | "snapshot";
  type: SplitSolutionType | null;
  before: ResolvedSolutionRef | null;
  after: ResolvedSolutionRef | null;
  beforeText: string;
  afterText: string;
}

export interface SplitSolutionConflict {
  draftSnapshotHash: string;
  currentSnapshotHash: string;
  changes: SplitSolutionChange[];
  /** Old draft references, resolved from the catalog so they remain readable. */
  draftRefs: ResolvedSolutionRef[];
  /** Current locked references for the refreshed source snapshot. */
  currentRefs: ResolvedSolutionRef[];
  /** Old version id → current active version id for superseded types. */
  refMap: Record<string, string>;
  /** Current active product/tech reference ids. */
  currentActiveRefs: string[];
}

type VersionTypeLookup = (id: string) => SplitSolutionType | null;

function versionTypeLookup(
  versions: readonly SplitSolutionVersionInfo[] | undefined,
): VersionTypeLookup {
  const byId = new Map((versions ?? []).map((version) => [version.id, version]));
  return (id) => {
    const version = byId.get(id);
    return version && isSplitSolutionType(version.type) ? version.type : null;
  };
}

/**
 * Compare a draft's locked snapshot against the refreshed source snapshot.
 * Returns null while both snapshots are identical.
 */
export function detectSplitSolutionConflict(input: {
  draftSnapshotHash?: string | null;
  currentSnapshotHash?: string | null;
  draftRefs?: readonly string[];
  currentRefs?: readonly string[];
  draftBaselineId?: string | null;
  currentBaselineId?: string | null;
  versions?: readonly SplitSolutionVersionInfo[];
}): SplitSolutionConflict | null {
  const draftHash = input.draftSnapshotHash ?? "";
  const currentHash = input.currentSnapshotHash ?? "";
  if (draftHash && currentHash && draftHash === currentHash) return null;

  const versions = input.versions ?? [];
  const currentLock = buildSplitSolutionLock({
    snapshotHash: currentHash,
    baselineId: input.currentBaselineId,
    refs: input.currentRefs,
    versions,
  });
  const draftRefsList = uniqueStrings(input.draftRefs);
  const draftRefs = resolveSolutionRefs(draftRefsList, versions);
  const currentRefs = currentLock.resolvedRefs;
  const refMap: Record<string, string> = {};
  const changes: SplitSolutionChange[] = [];

  const currentActiveByType: Record<SplitSolutionType, ResolvedSolutionRef | null> = {
    product: currentLock.activeVersions.product,
    tech: currentLock.activeVersions.tech,
  };

  if (draftRefsList.length > 0) {
    for (const type of ["product", "tech"] as const) {
      const currentActive = currentActiveByType[type];
      const draftOfType = draftRefs.filter((ref) => ref.type === type);
      const staleDraft = draftOfType.filter(
        (ref) => currentActive !== null && ref.id !== currentActive.id,
      );
      if (currentActive) {
        for (const ref of staleDraft) refMap[ref.id] = currentActive.id;
        if (staleDraft.length > 0) {
          changes.push({
            kind: "solution",
            type,
            before: staleDraft[0] ?? null,
            after: currentActive,
            beforeText: staleDraft[0]?.id ?? "",
            afterText: currentActive.id,
          });
        } else if (draftOfType.length === 0) {
          changes.push({
            kind: "solution",
            type,
            before: null,
            after: currentActive,
            beforeText: "",
            afterText: currentActive.id,
          });
        }
      } else if (draftOfType.length > 0 && staleDraft.length === 0) {
        // Draft referenced a version that is no longer active and no active
        // version exists for this type: surface it so the user can re-review.
        const superseded = draftOfType.find((ref) => !ref.active) ?? null;
        if (superseded) {
          changes.push({
            kind: "solution",
            type,
            before: superseded,
            after: null,
            beforeText: superseded.id,
            afterText: "",
          });
        }
      }
    }
  }

  if (
    input.draftBaselineId &&
    input.currentBaselineId &&
    input.draftBaselineId !== input.currentBaselineId
  ) {
    changes.push({
      kind: "baseline",
      type: null,
      before: null,
      after: null,
      beforeText: input.draftBaselineId,
      afterText: input.currentBaselineId,
    });
  }

  if (changes.length === 0) {
    changes.push({
      kind: "snapshot",
      type: null,
      before: null,
      after: null,
      beforeText: draftHash,
      afterText: currentHash,
    });
  }

  const currentActiveRefs = uniqueStrings(
    [currentActiveByType.product?.id, currentActiveByType.tech?.id].filter(
      (id): id is string => !!id,
    ),
  );

  return {
    draftSnapshotHash: draftHash,
    currentSnapshotHash: currentHash,
    changes,
    draftRefs,
    currentRefs,
    refMap,
    currentActiveRefs,
  };
}

/** Remap draft solution references to the refreshed snapshot's active versions. */
export function remapSplitSolutionRefs(
  refs: readonly string[] | undefined,
  refMap: Record<string, string>,
): string[] {
  return uniqueStrings((refs ?? []).map((id) => refMap[id] ?? id));
}

export interface RemapSplitSolutionNodesOptions {
  refMap: Record<string, string>;
  /** Active product/tech references to bind on stories when a type is missing. */
  currentActiveRefs?: readonly string[];
  versions?: readonly SplitSolutionVersionInfo[];
  fillMissing?: boolean;
}

/**
 * Carry a draft candidate tree onto the refreshed snapshot. Existing
 * references are remapped to the newly active version of their type; story
 * nodes that lack a product/tech reference receive the current active one so
 * the rebuilt draft keeps the fixed solution bindings.
 */
export function remapSplitSolutionNodes<T extends Pick<SplitEditableNode, "kind" | "fields">>(
  nodes: readonly T[],
  options: RemapSplitSolutionNodesOptions,
): T[] {
  const lookup = versionTypeLookup(options.versions);
  const activeRefs = uniqueStrings(options.currentActiveRefs);
  return nodes.map((node) => {
    const original = node.fields.solution_refs ?? [];
    const mapped = remapSplitSolutionRefs(original, options.refMap);
    if (node.kind === "story" && options.fillMissing !== false) {
      for (const ref of activeRefs) {
        const type = lookup(ref);
        if (!type) continue;
        const hasType = mapped.some((id) => lookup(id) === type);
        if (!hasType) mapped.push(ref);
      }
    }
    const changed =
      mapped.length !== original.length || mapped.some((id, index) => id !== original[index]);
    if (!changed) return node;
    return {
      ...node,
      fields: { ...node.fields, solution_refs: mapped },
    };
  });
}

/** Stage label for a change row ("product" | "tech" | "baseline" | "snapshot"). */
export function splitSolutionChangeField(change: SplitSolutionChange): string {
  if (change.kind === "solution") return change.type ?? "product";
  return change.kind;
}

/** Provider hint: which source kinds bind solution versions. */
export function sourceLocksSolutions(sourceKind: SplitSourceKind): boolean {
  return sourceKind === "epic";
}
