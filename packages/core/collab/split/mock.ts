/**
 * In-memory implementation of the split contract for component tests and
 * local preview before the backend routes are available. It mirrors the
 * documented lifecycle (draft/generating/review/failed/committed/cancelled),
 * revision checks, idempotency-key replay and error codes.
 */
import { SplitError } from "./api";
import {
  attemptCountForStep,
  buildManualRootNode,
  defaultStepsFromOptions,
  hydrateNodes,
  nextLocalId,
  toTreePayload,
  prefillFields,
} from "./logic";
import type {
  SplitBatch,
  SplitBatchWriteOptions,
  SplitClient,
  SplitConfirmInput,
  SplitCreateBatchInput,
  SplitCreateBatchOptions,
  SplitErrorInfo,
  SplitFields,
  SplitGenerateInput,
  SplitKind,
  SplitNode,
  SplitOptionStep,
  SplitOptions,
  SplitOptionsParams,
  SplitPolicyConfig,
  SplitPolicyRecord,
  SplitPrefill,
  SplitResultItem,
  SplitRetryEventResult,
  SplitStepConfig,
  SplitTrace,
  SplitTraceParams,
  SplitUpdateTreeInput,
} from "./types";
import { defaultSplitPolicyConfig } from "./schema";

export interface MockGenerationBehavior {
  /** Number of getBatch reads that report `generating` before a terminal state. */
  pendingPolls: number;
  /** How many generate calls fail before succeeding; -1 fails forever. */
  failGenerations: number;
  failingCode: string;
}

export interface MockCall {
  method: keyof SplitClient;
  args: unknown[];
}

export interface MockSplitSeeds {
  epic?: string[];
  story?: string[];
  issue?: string[];
  sub_issue?: string[];
}

export interface MockSplitControls {
  calls: MockCall[];
  batches: Map<string, SplitBatch>;
  traces: Map<string, SplitTrace>;
  policies: Map<string, SplitPolicyRecord>;
  optionsOverrides: Map<string, Partial<SplitOptions>>;
  generation: MockGenerationBehavior;
  seeds: MockSplitSeeds;
  /** One-shot error injection per method; clears after it is thrown. */
  failNext(method: keyof SplitClient, info: Partial<SplitErrorInfo> & { code: string }): void;
  setOptions(sourceKind: string, sourceId: string, partial: Partial<SplitOptions>): void;
  setTrace(kind: string, id: string, trace: SplitTrace): void;
  setPolicy(templateId: string, config: SplitPolicyConfig, rev?: number): void;
  reset(): void;
}

export type MockSplitClient = SplitClient & { mock: MockSplitControls };

const SOURCE_LABEL: Record<string, string> = {
  requirement: "Requirement",
  epic: "Epic",
  story: "Story",
};

function hashCode(value: string): string {
  let hash = 2166136261;
  for (let i = 0; i < value.length; i += 1) {
    hash ^= value.charCodeAt(i);
    hash = Math.imul(hash, 16777619);
  }
  return `h${(hash >>> 0).toString(36)}`;
}

function treeHash(nodes: readonly SplitNode[]): string {
  return hashCode(JSON.stringify(toTreePayload(nodes)));
}

function defaultFieldsForKind(kind: SplitKind, title: string): Partial<SplitFields> {
  return {
    title,
    description: "",
    criteria: kind === "sub_issue" ? ["Delivered and verified"] : ["Outcome is verifiable"],
    type: kind === "story" ? "user_story" : kind === "issue" ? "task" : "",
    priority: kind === "story" ? "medium" : "",
    owner: null,
    followers: [],
    solution_refs: [],
    custom: {},
  };
}

function defaultStepsFor(
  kind: string,
  existingPrimaryId: string | undefined,
): SplitOptionStep[] {
  const append = kind === "story" && !!existingPrimaryId;
  const kinds: SplitKind[] =
    kind === "requirement"
      ? ["epic", "story", "issue"]
      : kind === "epic"
        ? ["story", "issue"]
        : append
          ? ["sub_issue"]
          : ["issue"];
  return kinds.map((stepKind) => ({
    kind: stepKind,
    default_agent_id: null,
    manual_allowed: true,
  }));
}

function defaultPrefill(sourceKind: string, sourceId: string): SplitPrefill {
  const label = SOURCE_LABEL[sourceKind] ?? "Source";
  return {
    fields: {
      title: `${label} ${sourceId.slice(0, 8)}`,
      description: "",
      criteria: [],
      type: sourceKind === "story" ? "user_story" : "",
      priority: "medium",
      owner: null,
      followers: [],
      solution_refs: [],
      custom: {},
    },
  };
}

function emptyBatch(
  id: string,
  input: SplitCreateBatchInput,
  snapshotHashOverride?: string,
): SplitBatch {
  return {
    id,
    rev: 1,
    status: "draft",
    source: { kind: input.source.kind, id: input.source.id, rev: input.source.rev },
    snapshot_hash: snapshotHashOverride ?? `snap-${input.source.kind}-${input.source.id}`,
    steps: input.steps.map((step) => ({ kind: step.kind, agent_id: step.agent_id ?? null })),
    include_children: input.include_children,
    existing_primary_id: input.existing_primary_id ?? null,
    baseline_id: null,
    nodes: [],
    attempts: [],
    violations: [],
    tree_hash: treeHash([]),
    result: null,
  };
}

function generateStepNodes(
  sourceKind: string,
  stepKind: SplitKind,
  includeChildren: boolean,
  prefill: SplitPrefill | null,
  seeds: MockSplitSeeds,
  existing: readonly SplitNode[],
  existingPrimaryId?: string | null,
  agentId: string | null = null,
): SplitNode[] {
  const appendMode = sourceKind === "story" && !!existingPrimaryId;
  const fields = prefillFields(prefill);
  const baseTitle = fields.title || "Generated item";
  const nodes: SplitNode[] = [...existing];
  const origin = { origin: "ai" as const };

  const titlesFor = (kind: SplitKind): string[] => {
    const seeded = seeds[kind];
    if (seeded && seeded.length > 0) return seeded;
    if (kind === "sub_issue") return ["Execution sub-task"];
    return [baseTitle];
  };

  const push = (kind: SplitKind, parentLocalId: string | null, title: string, extra: Partial<SplitFields> = {}) => {
    const node: SplitNode = {
      local_id: nextLocalId(nodes, kind),
      parent_local_id: parentLocalId,
      kind,
      reason: `Derived from ${sourceKind}`,
      fields: (() => {
        const base = defaultFieldsForKind(kind, title);
        const merged: SplitFields = {
          title,
          description: base.description ?? "",
          criteria: base.criteria ?? [],
          type: base.type ?? "",
          priority: base.priority ?? "",
          owner: base.owner ?? null,
          followers: base.followers ?? [],
          solution_refs: base.solution_refs ?? [],
          custom: base.custom ?? {},
          ...(parentLocalId ? {} : fields),
          ...extra,
        };
        merged.title = title;
        return merged;
      })(),
      meta: { ...origin, agent_id: agentId },
    };
    nodes.push(node);
    return node;
  };

  const ofKind = (kind: SplitKind) => nodes.filter((node) => node.kind === kind);

  if (stepKind === "epic") {
    for (const title of titlesFor("epic")) push("epic", null, title);
    return nodes.slice(existing.length);
  }
  if (stepKind === "story") {
    const epics = ofKind("epic");
    const parentId = sourceKind === "requirement" && epics.length > 0 ? epics[0]!.local_id : null;
    for (const title of titlesFor("story")) push("story", parentId, title);
    return nodes.slice(existing.length);
  }
  if (stepKind === "issue") {
    if (appendMode) return [];
    if (sourceKind === "story") {
      for (const title of titlesFor("issue").slice(0, 1)) push("issue", null, title);
      return nodes.slice(existing.length);
    }
    const stories = ofKind("story");
    if (stories.length > 0) {
      for (const story of stories) {
        for (const title of titlesFor("issue")) push("issue", story.local_id, title);
      }
    } else {
      for (const title of titlesFor("issue")) push("issue", null, title);
    }
    return nodes.slice(existing.length);
  }
  if (stepKind === "sub_issue") {
    if (appendMode) {
      for (const title of titlesFor("sub_issue")) push("sub_issue", null, title);
      return nodes.slice(existing.length);
    }
    const issues = ofKind("issue");
    const stories = ofKind("story");
    if (includeChildren && issues.length > 0) {
      for (const issue of issues) {
        for (const title of titlesFor("sub_issue")) push("sub_issue", issue.local_id, title);
      }
    } else if (includeChildren && sourceKind === "story" && stories.length > 0) {
      for (const story of stories) {
        for (const title of titlesFor("sub_issue")) push("sub_issue", story.local_id, title);
      }
    }
    return nodes.slice(existing.length);
  }
  return [];
}

export function createMockSplitClient(): MockSplitClient {
  const calls: MockCall[] = [];
  const batches = new Map<string, SplitBatch>();
  const batchOptions = new Map<string, { prefill: SplitPrefill | null; sourceKind: string; existingPrimaryId?: string | null }>();
  const traces = new Map<string, SplitTrace>();
  const policies = new Map<string, SplitPolicyRecord>();
  const optionsOverrides = new Map<string, Partial<SplitOptions>>();
  const idempotency = new Map<string, SplitBatch>();
  const pendingPolls = new Map<string, number>();
  const activeStep = new Map<string, SplitKind>();
  const failNextErrors = new Map<keyof SplitClient, Partial<SplitErrorInfo> & { code: string }>();
  const generation: MockGenerationBehavior = {
    pendingPolls: 1,
    failGenerations: 0,
    failingCode: "AGENT_TIMEOUT",
  };
  const seeds: MockSplitSeeds = {};
  let counter = 0;

  const record = <K extends keyof SplitClient>(method: K, args: unknown[]) => {
    calls.push({ method, args });
    const injected = failNextErrors.get(method);
    if (injected) {
      failNextErrors.delete(method);
      throw new SplitError({
        code: injected.code,
        message: injected.message ?? injected.code,
        retryable: injected.retryable ?? false,
        status: injected.status ?? 400,
        ...(injected.field ? { field: injected.field } : {}),
        ...(injected.existingId ? { existingId: injected.existingId } : {}),
      });
    }
  };

  const requireBatch = (id: string): SplitBatch => {
    const batch = batches.get(id);
    if (!batch) {
      throw new SplitError({ code: "NOT_FOUND", message: "Batch not found", retryable: false, status: 404 });
    }
    return batch;
  };

  const checkRev = (batch: SplitBatch, rev?: number | null) => {
    if (rev !== undefined && rev !== null && rev !== batch.rev) {
      throw new SplitError({
        code: "REV_CONFLICT",
        message: "Batch revision changed",
        retryable: false,
        status: 409,
      });
    }
  };

  const replace = (batch: SplitBatch): SplitBatch => {
    batches.set(batch.id, batch);
    return batch;
  };

  const settleGeneration = (batch: SplitBatch): SplitBatch => {
    const remaining = pendingPolls.get(batch.id) ?? 0;
    if (remaining > 0) {
      pendingPolls.set(batch.id, remaining - 1);
      return batch;
    }
    const failing = generation.failGenerations !== 0;
    if (failing) {
      if (generation.failGenerations > 0) generation.failGenerations -= 1;
      const attempts = batch.attempts.map((attempt, index) =>
        index === batch.attempts.length - 1
          ? { ...attempt, status: "failed", error_code: generation.failingCode }
          : { ...attempt, status: attempt.status === "running" ? "succeeded" : attempt.status },
      );
      return replace({ ...batch, rev: batch.rev + 1, status: "failed", attempts });
    }
    const ctx = batchOptions.get(batch.id);
    const step = activeStep.get(batch.id) ?? batch.steps[batch.steps.length - 1]?.kind ?? "epic";
    const added = generateStepNodes(
      batch.source.kind,
      step,
      batch.include_children,
      ctx?.prefill ?? null,
      seeds,
      batch.nodes,
      batch.existing_primary_id,
      batch.steps.find((config) => config.kind === step)?.agent_id ?? null,
    );
    const nodes = [...batch.nodes, ...added];
    const attempts = batch.attempts.map((attempt, index) =>
      index === batch.attempts.length - 1
        ? { ...attempt, status: "succeeded", run_id: `run-${index + 1}` }
        : { ...attempt, status: attempt.status === "running" ? "succeeded" : attempt.status },
    );
    return replace({
      ...batch,
      rev: batch.rev + 1,
      status: "review",
      nodes,
      attempts,
      tree_hash: treeHash(nodes),
      violations: [],
    });
  };

  const client: MockSplitClient = {
    mock: {
      calls,
      batches,
      traces,
      policies,
      optionsOverrides,
      generation,
      seeds,
      failNext(method, info) {
        failNextErrors.set(method, info);
      },
      setOptions(sourceKind, sourceId, partial) {
        const key = `${sourceKind}:${sourceId}`;
        optionsOverrides.set(key, { ...(optionsOverrides.get(key) ?? {}), ...partial });
      },
      setTrace(kind, id, trace) {
        traces.set(`${kind}:${id}`, trace);
      },
      setPolicy(templateId, config, rev = 1) {
        policies.set(templateId, { rev, config });
      },
      reset() {
        calls.length = 0;
        batches.clear();
        batchOptions.clear();
        traces.clear();
        policies.clear();
        optionsOverrides.clear();
        idempotency.clear();
        pendingPolls.clear();
        activeStep.clear();
        failNextErrors.clear();
        generation.pendingPolls = 1;
        generation.failGenerations = 0;
        generation.failingCode = "AGENT_TIMEOUT";
        for (const key of Object.keys(seeds) as Array<keyof MockSplitSeeds>) delete seeds[key];
        counter = 0;
      },
    },

    async getOptions(params: SplitOptionsParams): Promise<SplitOptions> {
      record("getOptions", [params]);
      const existingPrimaryId = params.existingPrimaryId ?? undefined;
      const append = params.sourceKind === "story" && !!existingPrimaryId;
      const base: SplitOptions = {
        allowed: true,
        blockers: [],
        source_rev: 1,
        baseline_id: null,
        snapshot_hash: `snap-${params.sourceKind}-${params.sourceId}`,
        policy_rev: 1,
        steps: defaultStepsFor(params.sourceKind, existingPrimaryId),
        prefill: defaultPrefill(params.sourceKind, params.sourceId),
        existing: existingPrimaryId
          ? [{ kind: "issue", id: existingPrimaryId, title: "Existing main issue" }]
          : [],
      };
      const override = optionsOverrides.get(`${params.sourceKind}:${params.sourceId}`) ?? {};
      const merged: SplitOptions = { ...base, ...override };
      if (override.steps) merged.steps = override.steps;
      if (append && !override.steps) merged.steps = defaultStepsFor(params.sourceKind, existingPrimaryId);
      return merged;
    },

    async createBatch(
      input: SplitCreateBatchInput,
      options: SplitCreateBatchOptions = {},
    ): Promise<SplitBatch> {
      record("createBatch", [input, options]);
      const key = options.idempotencyKey;
      if (key && idempotency.has(key)) return idempotency.get(key)!;
      counter += 1;
      const id = `batch-${counter}`;
      const batch = emptyBatch(id, input);
      const override = optionsOverrides.get(`${input.source.kind}:${input.source.id}`);
      if (override?.snapshot_hash) batch.snapshot_hash = override.snapshot_hash;
      const existingPrimaryId = input.existing_primary_id;
      const generatedPrefill =
        override?.prefill ?? defaultPrefill(input.source.kind, input.source.id);
      batchOptions.set(id, {
        prefill: generatedPrefill,
        sourceKind: input.source.kind,
        existingPrimaryId,
      });
      const stored = replace(batch);
      if (key) idempotency.set(key, stored);
      return stored;
    },

    async getBatch(id: string): Promise<SplitBatch> {
      record("getBatch", [id]);
      const batch = requireBatch(id);
      if (batch.status === "generating") {
        return settleGeneration(batch);
      }
      return batch;
    },

    async updateTree(
      id: string,
      input: SplitUpdateTreeInput,
      options: SplitBatchWriteOptions = {},
    ): Promise<SplitBatch> {
      record("updateTree", [id, input, options]);
      const batch = requireBatch(id);
      checkRev(batch, options.rev);
      if (batch.status !== "review" && batch.status !== "failed" && batch.status !== "draft") {
        throw new SplitError({
          code: "INVALID_TREE",
          message: "Batch is not editable",
          retryable: false,
          status: 409,
        });
      }
      const nodes = hydrateNodes(input.nodes);
      const steps: SplitStepConfig[] = input.steps.map((step) => ({
        kind: step.kind,
        agent_id: step.agent_id ?? null,
      }));
      return replace({
        ...batch,
        rev: batch.rev + 1,
        nodes,
        steps,
        include_children: input.include_children,
        tree_hash: treeHash(nodes),
        violations: [],
      });
    },

    async generate(
      id: string,
      input: SplitGenerateInput,
      options: SplitBatchWriteOptions = {},
    ): Promise<SplitBatch> {
      record("generate", [id, input, options]);
      const batch = requireBatch(id);
      checkRev(batch, options.rev);
      const attempts = [...batch.attempts];
      const previous = Math.max(
        attemptCountForStep({ attempts }, input.step),
        input.retry_of ?? 0,
      );
      attempts.push({
        step: input.step,
        attempt: previous + 1,
        status: "running",
        run_id: null,
      });
      activeStep.set(id, input.step);
      const updated = replace({
        ...batch,
        rev: batch.rev + 1,
        status: "generating",
        attempts,
        violations: [],
      });
      if (generation.pendingPolls <= 0) {
        return settleGeneration(updated);
      }
      pendingPolls.set(id, generation.pendingPolls);
      return updated;
    },

    async cancel(
      id: string,
      options: SplitBatchWriteOptions = {},
    ): Promise<SplitBatch> {
      record("cancel", [id, options]);
      const batch = requireBatch(id);
      checkRev(batch, options.rev);
      pendingPolls.delete(id);
      return replace({ ...batch, rev: batch.rev + 1, status: "cancelled" });
    },

    async confirm(
      id: string,
      input: SplitConfirmInput,
      options: SplitBatchWriteOptions = {},
    ): Promise<SplitBatch> {
      record("confirm", [id, input, options]);
      const batch = requireBatch(id);
      checkRev(batch, options.rev);
      if (input.snapshot_hash !== batch.snapshot_hash) {
        throw new SplitError({
          code: "BASELINE_CHANGED",
          message: "Baseline changed before confirmation",
          retryable: false,
          status: 409,
        });
      }
      if (input.tree_hash !== treeHash(batch.nodes)) {
        throw new SplitError({
          code: "REV_CONFLICT",
          message: "Tree changed before confirmation",
          retryable: false,
          status: 409,
        });
      }
      const result: SplitResultItem[] = batch.nodes.map((node, index) => ({
        local_id: node.local_id,
        kind: node.kind,
        id: `created-${node.kind}-${index + 1}`,
        code: `MUL-${900 + index + 1}`,
        parent_id: node.parent_local_id ? `created-${node.parent_local_id}` : batch.existing_primary_id ?? null,
      }));
      return replace({ ...batch, rev: batch.rev + 1, status: "committed", result });
    },

    async getTrace(params: SplitTraceParams): Promise<SplitTrace> {
      record("getTrace", [params]);
      const found = traces.get(`${params.kind}:${params.id}`);
      return found ?? { nodes: [], edges: [], progress: null, next_cursor: null };
    },

    async getPolicy(templateId: string): Promise<SplitPolicyRecord> {
      record("getPolicy", [templateId]);
      return policies.get(templateId) ?? { rev: 1, config: defaultSplitPolicyConfig() };
    },

    async putPolicy(
      templateId: string,
      config: SplitPolicyConfig,
      options: { rev?: number | null; idempotencyKey?: string } = {},
    ): Promise<SplitPolicyRecord> {
      record("putPolicy", [templateId, config, options]);
      const current = policies.get(templateId) ?? { rev: 1, config: defaultSplitPolicyConfig() };
      if (options.rev !== undefined && options.rev !== null && options.rev !== current.rev) {
        throw new SplitError({
          code: "REV_CONFLICT",
          message: "Policy revision changed",
          retryable: false,
          status: 409,
        });
      }
      const next: SplitPolicyRecord = { rev: current.rev + 1, config };
      policies.set(templateId, next);
      return next;
    },

    async retryEvent(
      eventId: string,
      options: { idempotencyKey?: string } = {},
    ): Promise<SplitRetryEventResult> {
      record("retryEvent", [eventId, options]);
      return { event_id: eventId, status: "pending" };
    },
  };

  return client;
}

/** Build a manual draft node for tests that start from an empty tree. */
export function mockManualNode(
  sourceKind: "requirement" | "epic" | "story",
  prefill: SplitPrefill | null,
  append = false,
): SplitNode {
  return buildManualRootNode({
    sourceKind,
    includeChildren: false,
    appendToExisting: append,
    prefill,
  });
}

export { defaultStepsFromOptions };
