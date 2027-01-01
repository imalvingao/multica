/**
 * In-memory SplitClient for component tests and previews. Batch, options and
 * trace reads fall back to the split.v1 HTTP mock server; template policies,
 * trace overrides, retry events and failure injection are layered on top so
 * tests can drive the client-level contract without real network calls.
 */
import { createSplitClient, type SplitClient } from "./client";
import { SplitError } from "./errors";
import { createSplitMockServer } from "./mock";
import {
  defaultSplitPolicyConfig,
  type SplitErrorInfo,
  type SplitOptions,
  type SplitPolicyConfig,
  type SplitPolicyRecord,
  type SplitTrace,
} from "./schema";

export interface MockCall {
  method: keyof SplitClient;
  args: unknown[];
}

export interface MockSplitControls {
  calls: MockCall[];
  /** One-shot error injection per method; clears after it is thrown. */
  failNext(method: keyof SplitClient, info: Partial<SplitErrorInfo> & { code: string }): void;
  setOptions(sourceKind: string, sourceId: string, partial: Partial<SplitOptions>): void;
  setTrace(kind: string, id: string, trace: SplitTrace): void;
  setPolicy(templateId: string, config: SplitPolicyConfig, rev?: number): void;
  reset(): void;
}

export type MockSplitClient = SplitClient & { mock: MockSplitControls };

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}

export function createMockSplitClient(): MockSplitClient {
  const server = createSplitMockServer();
  const inner = createSplitClient({ request: (path, init) => server.client.request(path, init) });
  const calls: MockCall[] = [];
  const failures = new Map<keyof SplitClient, Partial<SplitErrorInfo> & { code: string }>();
  const traces = new Map<string, SplitTrace>();
  const optionsOverrides = new Map<string, Partial<SplitOptions>>();
  const policies = new Map<string, SplitPolicyRecord>();

  function before(method: keyof SplitClient, args: unknown[]) {
    calls.push({ method, args: args.map((arg) => (arg && typeof arg === "object" ? clone(arg) : arg)) });
    const failure = failures.get(method);
    if (failure) {
      failures.delete(method);
      throw new SplitError({
        code: failure.code,
        message: failure.message ?? failure.code,
        ...(failure.field ? { field: failure.field } : {}),
        ...(failure.traceId ? { traceId: failure.traceId } : {}),
        ...(failure.existingId ? { existingId: failure.existingId } : {}),
        retryable: failure.retryable ?? false,
        status: failure.status ?? 0,
      });
    }
  }

  const client: SplitClient = {
    async getOptions(params) {
      before("getOptions", [params]);
      const override = optionsOverrides.get(`${params.sourceKind}:${params.sourceId}`);
      const base = await inner.getOptions(params);
      return override ? { ...base, ...override } : base;
    },
    async createBatch(input, options) {
      before("createBatch", [input, options]);
      return inner.createBatch(input, options);
    },
    async getBatch(id, options) {
      before("getBatch", [id, options]);
      return inner.getBatch(id, options);
    },
    async updateTree(id, input, options) {
      before("updateTree", [id, input, options]);
      return inner.updateTree(id, input, options);
    },
    async generate(id, input, options) {
      before("generate", [id, input, options]);
      return inner.generate(id, input, options);
    },
    async cancel(id, options) {
      before("cancel", [id, options]);
      return inner.cancel(id, options);
    },
    async confirm(id, input, options) {
      before("confirm", [id, input, options]);
      return inner.confirm(id, input, options);
    },
    async getTrace(params) {
      before("getTrace", [params]);
      const override = traces.get(`${params.kind}:${params.id}`);
      if (override) return clone(override);
      return inner.getTrace(params);
    },
    async listBatchCalls(batchId, options) {
      before("listBatchCalls", [batchId, options]);
      return inner.listBatchCalls(batchId, options);
    },
    async getBatchCall(batchId, callRef, options) {
      before("getBatchCall", [batchId, callRef, options]);
      return inner.getBatchCall(batchId, callRef, options);
    },
    async getPolicy(templateId) {
      before("getPolicy", [templateId]);
      const record = policies.get(templateId);
      if (record) return clone(record);
      return { rev: 1, config: defaultSplitPolicyConfig() };
    },
    async putPolicy(templateId, config, options = {}) {
      before("putPolicy", [templateId, config, options]);
      const current = policies.get(templateId) ?? { rev: 1, config: defaultSplitPolicyConfig() };
      const expected = options.rev ?? current.rev;
      if (expected !== current.rev) {
        throw new SplitError({
          code: "REV_CONFLICT",
          message: "Policy rev changed",
          retryable: false,
          status: 409,
        });
      }
      const saved: SplitPolicyRecord = { rev: current.rev + 1, config: clone(config) };
      policies.set(templateId, saved);
      return clone(saved);
    },
    async retryEvent(eventId, options) {
      before("retryEvent", [eventId, options]);
      return { event_id: eventId, status: "queued" };
    },
  };

  const mock: MockSplitControls = {
    calls,
    failNext(method, info) {
      failures.set(method, info);
    },
    setOptions(sourceKind, sourceId, partial) {
      optionsOverrides.set(`${sourceKind}:${sourceId}`, partial);
    },
    setTrace(kind, id, trace) {
      traces.set(`${kind}:${id}`, trace);
    },
    setPolicy(templateId, config, rev = 1) {
      policies.set(templateId, { rev, config: clone(config) });
    },
    reset() {
      calls.length = 0;
      failures.clear();
      traces.clear();
      optionsOverrides.clear();
      policies.clear();
    },
  };

  return Object.assign(client, { mock });
}
