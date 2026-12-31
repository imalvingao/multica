import { z } from "zod";
import type { StorageAdapter } from "../../types/storage";
import { splitContextKey, type SplitQueryContext } from "./context";
import {
  SplitNodeSchema,
  SplitStepSchema,
  type SplitBatch,
  type SplitKind,
  type SplitNode,
  type SplitStep,
} from "./schema";
import type { SplitEditableNode } from "./tree";

/**
 * Per-batch offline drafts for split.v1 (§3.1 "断网按批次恢复").
 *
 * A draft is stored under a key that includes the full context (tenant,
 * workspace, project, user, permission version) and the batch id, so drafts
 * from different contexts or batches never overwrite or leak into each other.
 * The draft keeps the Idempotency-Key of the save that failed so the retry is
 * replayed under the same key instead of risking a duplicate write.
 */

export const SPLIT_OFFLINE_PREFIX = "multica_split_draft:";

export interface SplitOfflineDraft {
  batchId: string;
  rev: number;
  /** Server `tree_hash` of the base revision (never a client-computed digest). */
  treeHash: string;
  nodes: SplitEditableNode[];
  steps: SplitStep[];
  includeChildren: boolean;
  savedAt: number;
  idempotencyKey: string;
}

export interface SplitOfflineDraftConflict {
  staleRev: boolean;
  staleHash: boolean;
  stale: boolean;
  serverRev: number;
  serverHash: string;
}

export function splitOfflineStorageKey(ctx: SplitQueryContext, batchId: string): string {
  return `${SPLIT_OFFLINE_PREFIX}${splitContextKey(ctx)}:${batchId}`;
}

const memoryStore = new Map<string, string>();
const memoryStorage: StorageAdapter = {
  getItem: (key) => memoryStore.get(key) ?? null,
  setItem: (key, value) => {
    memoryStore.set(key, value);
  },
  removeItem: (key) => {
    memoryStore.delete(key);
  },
  keys: () => [...memoryStore.keys()],
};

let injectedStorage: StorageAdapter | null = null;

function browserStorage(): StorageAdapter | null {
  try {
    const storage = (globalThis as { localStorage?: StorageAdapter }).localStorage;
    if (!storage) return null;
    // Touch the API once: Safari private mode throws on access.
    const probe = "__multica_split_probe__";
    storage.setItem(probe, "1");
    storage.removeItem(probe);
    return storage;
  } catch {
    return null;
  }
}

/** Override the draft storage (tests) or reset with `null`. */
export function setSplitDraftStorage(storage: StorageAdapter | null): void {
  injectedStorage = storage;
}

export function getSplitDraftStorage(): StorageAdapter {
  return injectedStorage ?? browserStorage() ?? memoryStorage;
}

const SplitOfflineDraftSchema = z.object({
  batchId: z.string(),
  rev: z.number().int().nonnegative(),
  treeHash: z.string().default(""),
  nodes: z.array(SplitNodeSchema).default([]),
  steps: z.array(SplitStepSchema).default([]),
  includeChildren: z.boolean().default(false),
  savedAt: z.number().default(0),
  idempotencyKey: z.string().default(""),
});

function serializeDraft(draft: SplitOfflineDraft): string {
  return JSON.stringify({
    batchId: draft.batchId,
    rev: draft.rev,
    treeHash: draft.treeHash,
    nodes: draft.nodes.map((node) => ({
      ...node,
      review_pending: node.review_pending === true ? true : undefined,
    })),
    steps: draft.steps.map((step) =>
      step.profile_id !== undefined
        ? { kind: step.kind, agent_id: step.agent_id ?? null, profile_id: step.profile_id ?? null }
        : { kind: step.kind, agent_id: step.agent_id ?? null },
    ),
    includeChildren: draft.includeChildren,
    savedAt: draft.savedAt,
    idempotencyKey: draft.idempotencyKey,
  });
}

function decodeDraft(raw: string | null, batchId: string): SplitOfflineDraft | null {
  if (!raw) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return null;
  }
  const result = SplitOfflineDraftSchema.safeParse(parsed);
  if (!result.success) return null;
  const data = result.data;
  if (data.batchId !== batchId) return null;
  const rawNodes =
    parsed && typeof parsed === "object" && Array.isArray((parsed as { nodes?: unknown }).nodes)
      ? ((parsed as { nodes: unknown[] }).nodes ?? [])
      : [];
  const nodes: SplitEditableNode[] = data.nodes.map((node, index) => {
    const rawNode = rawNodes[index];
    const pending =
      rawNode && typeof rawNode === "object" && (rawNode as { review_pending?: unknown }).review_pending === true;
    return pending ? { ...node, review_pending: true } : node;
  });
  return {
    batchId: data.batchId,
    rev: data.rev,
    treeHash: data.treeHash,
    nodes,
    steps: data.steps as SplitStep[],
    includeChildren: data.includeChildren,
    savedAt: data.savedAt,
    idempotencyKey: data.idempotencyKey,
  };
}

export function saveSplitOfflineDraft(
  ctx: SplitQueryContext,
  draft: Omit<SplitOfflineDraft, "savedAt"> & { savedAt?: number },
  storage: StorageAdapter = getSplitDraftStorage(),
): SplitOfflineDraft {
  const stored: SplitOfflineDraft = {
    ...draft,
    steps: draft.steps.map((step) =>
      step.profile_id !== undefined
        ? { kind: step.kind, agent_id: step.agent_id ?? null, profile_id: step.profile_id ?? null }
        : { kind: step.kind, agent_id: step.agent_id ?? null },
    ),
    savedAt: draft.savedAt ?? Date.now(),
  };
  try {
    storage.setItem(splitOfflineStorageKey(ctx, draft.batchId), serializeDraft(stored));
  } catch {
    // Storage full or unavailable: the caller still keeps the in-memory tree.
  }
  return stored;
}

export function loadSplitOfflineDraft(
  ctx: SplitQueryContext,
  batchId: string,
  storage: StorageAdapter = getSplitDraftStorage(),
): SplitOfflineDraft | null {
  try {
    return decodeDraft(storage.getItem(splitOfflineStorageKey(ctx, batchId)), batchId);
  } catch {
    return null;
  }
}

export function listSplitOfflineDrafts(
  ctx: SplitQueryContext,
  storage: StorageAdapter = getSplitDraftStorage(),
): SplitOfflineDraft[] {
  const prefix = `${SPLIT_OFFLINE_PREFIX}${splitContextKey(ctx)}:`;
  let keys: string[] = [];
  try {
    keys = storage.keys?.() ?? [];
  } catch {
    return [];
  }
  const drafts: SplitOfflineDraft[] = [];
  for (const key of keys) {
    if (!key.startsWith(prefix)) continue;
    const batchId = key.slice(prefix.length);
    if (!batchId) continue;
    const draft = loadSplitOfflineDraft(ctx, batchId, storage);
    if (draft) drafts.push(draft);
  }
  return drafts.sort((a, b) => b.savedAt - a.savedAt);
}

export function clearSplitOfflineDraft(
  ctx: SplitQueryContext,
  batchId: string,
  storage: StorageAdapter = getSplitDraftStorage(),
): void {
  try {
    storage.removeItem(splitOfflineStorageKey(ctx, batchId));
  } catch {
    // ignore storage failures
  }
}

export function clearSplitOfflineDrafts(
  ctx: SplitQueryContext,
  storage: StorageAdapter = getSplitDraftStorage(),
): void {
  const prefix = `${SPLIT_OFFLINE_PREFIX}${splitContextKey(ctx)}:`;
  try {
    for (const key of storage.keys?.() ?? []) {
      if (key.startsWith(prefix)) storage.removeItem(key);
    }
  } catch {
    // ignore storage failures
  }
}

/** Compare an offline draft with the server batch to flag a stale base. */
export function compareSplitOfflineDraft(
  draft: SplitOfflineDraft,
  batch: Pick<SplitBatch, "rev" | "tree_hash" | "status">,
): SplitOfflineDraftConflict {
  const staleRev = draft.rev !== batch.rev;
  const staleHash =
    draft.treeHash.length > 0 && batch.tree_hash.length > 0 && draft.treeHash !== batch.tree_hash;
  return {
    staleRev,
    staleHash,
    stale: staleRev || staleHash,
    serverRev: batch.rev,
    serverHash: batch.tree_hash,
  };
}

/** Structural comparison of nodes for showing what the draft changes. */
export function diffOfflineDraftNodes(
  draftNodes: SplitEditableNode[],
  serverNodes: SplitNode[],
): Array<{ local_id: string; title: string; kind: SplitKind }> {
  const serverById = new Map(serverNodes.map((node) => [node.local_id, node]));
  const changed: Array<{ local_id: string; title: string; kind: SplitKind }> = [];
  for (const node of draftNodes) {
    const server = serverById.get(node.local_id);
    if (!server) {
      changed.push({ local_id: node.local_id, title: node.fields.title, kind: node.kind });
      continue;
    }
    const same =
      server.parent_local_id === (node.parent_local_id ?? null) &&
      server.kind === node.kind &&
      server.fields.title === node.fields.title &&
      server.fields.description === node.fields.description &&
      JSON.stringify(server.fields) === JSON.stringify(node.fields);
    if (!same) {
      changed.push({ local_id: node.local_id, title: node.fields.title, kind: node.kind });
    }
  }
  return changed;
}

/**
 * External executor per-step profile choices (D7 K1): persisted before the
 * batch is created so a page refresh restores the selections. Keyed by context,
 * source and snapshot hash; the server generation is validated on load.
 */
export const SPLIT_CHOICES_PREFIX = "multica_split_choices:";

export interface SplitStepChoicesDraft {
  generation: number;
  steps: SplitStep[];
  endpointKind?: SplitKind | null;
}

export function splitStepChoicesStorageKey(
  ctx: SplitQueryContext,
  sourceKind: string,
  sourceId: string,
  snapshotHash: string,
): string {
  return `${SPLIT_CHOICES_PREFIX}${splitContextKey(ctx)}:${sourceKind}:${sourceId}:${snapshotHash}`;
}

function serializeChoiceSteps(steps: readonly SplitStep[]): SplitStep[] {
  return steps.map((step) =>
    step.profile_id !== undefined
      ? { kind: step.kind, agent_id: step.agent_id ?? null, profile_id: step.profile_id ?? null }
      : { kind: step.kind, agent_id: step.agent_id ?? null },
  );
}

const SplitStepChoicesDraftSchema = z.object({
  generation: z.number().int().nonnegative().default(0),
  steps: z.array(SplitStepSchema).default([]),
  endpointKind: z.string().nullable().optional(),
});

export function saveSplitStepChoices(
  ctx: SplitQueryContext,
  sourceKind: string,
  sourceId: string,
  snapshotHash: string,
  draft: SplitStepChoicesDraft,
  storage: StorageAdapter = getSplitDraftStorage(),
): void {
  try {
    storage.setItem(
      splitStepChoicesStorageKey(ctx, sourceKind, sourceId, snapshotHash),
      JSON.stringify({
        generation: draft.generation,
        steps: serializeChoiceSteps(draft.steps),
        ...(draft.endpointKind !== undefined ? { endpointKind: draft.endpointKind } : {}),
      }),
    );
  } catch {
    // Storage unavailable: selections still live in component state.
  }
}

export function loadSplitStepChoices(
  ctx: SplitQueryContext,
  sourceKind: string,
  sourceId: string,
  snapshotHash: string,
  storage: StorageAdapter = getSplitDraftStorage(),
): SplitStepChoicesDraft | null {
  try {
    const raw = storage.getItem(
      splitStepChoicesStorageKey(ctx, sourceKind, sourceId, snapshotHash),
    );
    if (!raw) return null;
    const parsed = SplitStepChoicesDraftSchema.safeParse(JSON.parse(raw));
    if (!parsed.success) return null;
    const endpointKind =
      parsed.data.endpointKind && (["epic", "story", "issue", "sub_issue"] as string[]).includes(parsed.data.endpointKind)
        ? (parsed.data.endpointKind as SplitKind)
        : null;
    return {
      generation: parsed.data.generation,
      steps: parsed.data.steps,
      endpointKind: parsed.data.endpointKind === undefined ? undefined : endpointKind,
    };
  } catch {
    return null;
  }
}

export function clearSplitStepChoices(
  ctx: SplitQueryContext,
  sourceKind: string,
  sourceId: string,
  snapshotHash: string,
  storage: StorageAdapter = getSplitDraftStorage(),
): void {
  try {
    storage.removeItem(splitStepChoicesStorageKey(ctx, sourceKind, sourceId, snapshotHash));
  } catch {
    // ignore storage failures
  }
}
