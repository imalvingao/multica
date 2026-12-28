// @vitest-environment node
import { createRequire } from "node:module";
import { writeFileSync } from "node:fs";
import { expect } from "vitest";
import { ApiClient } from "../../api/client";
import { setApiInstance } from "../../api";
import { ApiError, errorCode } from "../../api/errors";
import { collabTemplateApi } from "../api";
import { collabGateApi } from "../gates-api";
import type {
  CollabGateList,
  CollabGateListParams,
  CollabGateVoteInput,
  GateProof,
  GateRecord,
  GateVoteResult,
} from "../gates";
import {
  makeCollabScope,
  type CollabScope,
  type CollabTemplateConfig,
  type CollabTemplateRecord,
  type TemplateGate,
} from "../schema";

export const LIVE_BASE_URL = process.env.COLLAB_GATE_INTEGRATION_BASE_URL?.trim() ?? "";
export const LIVE_DATABASE_URL =
  process.env.COLLAB_GATE_INTEGRATION_DATABASE_URL?.trim() ?? "";
export const LIVE_EVIDENCE_PATH = process.env.COLLAB_GATE_EVIDENCE_PATH?.trim() ?? "";
export const LIVE_SERVER_SHA =
  process.env.COLLAB_GATE_SERVER_SHA?.trim() ?? "fc41a53f036191a8aba87de6a53647452139e685";
export const LIVE_FRONTEND_SHA = process.env.COLLAB_GATE_FRONTEND_SHA?.trim() ?? "";

export const IDS = {
  tenantA: "00000000-0000-4000-8000-000000000101",
  wsA1: "00000000-0000-4000-8000-000000001101",
  projA1: "00000000-0000-4000-8000-000000001201",
  adminA: "00000000-0000-4000-8000-000000002101",
  leadA: "00000000-0000-4000-8000-000000002102",
  memberA: "00000000-0000-4000-8000-000000002103",
  agentID: "00000000-0000-4000-8000-000000002777",
  taskID: "00000000-0000-4000-8000-000000002778",
} as const;

export const AGENT_TOKEN = `agent:${IDS.agentID}:${IDS.taskID}:${IDS.memberA}`;

export const PROJECT_SCOPE: CollabScope = makeCollabScope(
  "project",
  IDS.tenantA,
  IDS.wsA1,
  IDS.projA1,
);

interface PgResult {
  rows: Array<Record<string, unknown>>;
}

export interface PgClient {
  connect(): Promise<void>;
  query(text: string, params?: unknown[]): Promise<PgResult>;
  end(): Promise<void>;
}

export type RawResponse = {
  status: number;
  body: Record<string, unknown>;
};

export interface HttpTrace {
  seq: number;
  method: string;
  url: string;
  identity: string;
  request_headers: Record<string, string>;
  request_body?: unknown;
  status: number;
  response_body?: unknown;
}

export interface ScenarioEvidence {
  id: string;
  title: string;
  result: string;
  steps: Array<{ name: string; details?: unknown }>;
  artifacts: Record<string, unknown>;
}

const IDENTITY_LABELS: Record<string, string> = {
  [IDS.adminA]: "user:adminA",
  [IDS.leadA]: "user:leadA",
  [IDS.memberA]: "user:memberA",
};

function identityLabel(authorization: string): string {
  const token = authorization.replace(/^Bearer\s+/i, "").trim();
  if (!token) return "anonymous";
  if (token.startsWith("agent:")) {
    const parts = token.split(":");
    return `agent:${parts[1] ?? ""} effective:${parts[3] ?? ""}`;
  }
  return IDENTITY_LABELS[token] ?? "user:unknown-synthetic";
}

function sanitize(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(sanitize);
  if (value && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const [key, entry] of Object.entries(value as Record<string, unknown>)) {
      if (/authorization|secret|password|credential|^token$/i.test(key)) {
        out[key] = "[REDACTED_SYNTHETIC]";
      } else {
        out[key] = sanitize(entry);
      }
    }
    return out;
  }
  return value;
}

function parseBody(text: string): unknown {
  if (!text) return null;
  try {
    return JSON.parse(text) as unknown;
  } catch {
    return `<non-json:${text.slice(0, 200)}>`;
  }
}

export function proofOf(ref: string, note = ""): GateProof {
  return { type: "text", ref, note };
}

export function baseWorkflowConfig(
  scope: CollabScope,
  type: string,
  name: string,
  gates: TemplateGate[],
): CollabTemplateConfig {
  const emptyReceiverScope = { kinds: [], roles: [], user_ids: [] };
  return {
    scope: { ...scope },
    type,
    name,
    fields: [
      {
        key: "impact",
        label: "Impact",
        type: "select",
        required: true,
        default: "high",
        options: ["high", "low"],
      },
      { key: "summary", label: "Summary", type: "text", required: false, options: [] },
    ],
    states: [
      {
        code: "draft",
        name: "Draft",
        initial: true,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: ["summary"],
        visible_fields: ["summary", "impact"],
      },
      {
        code: "baselined",
        name: "Baselined",
        initial: false,
        terminal: false,
        baseline_confirmed: true,
        editable_fields: [],
        visible_fields: ["summary"],
      },
      {
        code: "done",
        name: "Done",
        initial: false,
        terminal: true,
        baseline_confirmed: false,
        editable_fields: [],
        visible_fields: [],
      },
    ],
    edges: [
      {
        from: "draft",
        to: "baselined",
        label: "Confirm",
        required_fields: ["summary"],
        defaults: { impact: "low" },
        editable_fields: ["summary"],
        comment_required: true,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
      {
        from: "baselined",
        to: "done",
        label: "",
        required_fields: [],
        defaults: {},
        editable_fields: [],
        comment_required: false,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
    ],
    gates,
    acceptances: [],
  };
}

export function jointWorkflowConfig(
  scope: CollabScope,
  type: string,
  name: string,
  gates: TemplateGate[],
): CollabTemplateConfig {
  const emptyReceiverScope = { kinds: [], roles: [], user_ids: [] };
  return {
    scope: { ...scope },
    type,
    name,
    fields: [
      {
        key: "impact",
        label: "Impact",
        type: "select",
        required: false,
        default: "high",
        options: ["high", "low"],
      },
    ],
    states: [
      {
        code: "draft",
        name: "Draft",
        initial: true,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: ["title", "goal", "scope", "impact", "owner", "priority"],
        visible_fields: ["title", "goal", "scope", "impact", "owner", "priority"],
      },
      {
        code: "reviewing",
        name: "Reviewing",
        initial: false,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: ["title", "scope"],
        visible_fields: ["title", "goal", "scope", "impact"],
      },
      {
        code: "approved",
        name: "Approved",
        initial: false,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: ["title"],
        visible_fields: ["title", "scope"],
      },
      {
        code: "baselined",
        name: "Baselined",
        initial: false,
        terminal: false,
        baseline_confirmed: true,
        editable_fields: ["title"],
        visible_fields: ["title"],
      },
      {
        code: "done",
        name: "Done",
        initial: false,
        terminal: true,
        baseline_confirmed: false,
        editable_fields: [],
        visible_fields: ["title"],
      },
    ],
    edges: [
      {
        from: "draft",
        to: "reviewing",
        label: "Start review",
        required_fields: ["owner", "goal"],
        defaults: { scope: "default scope" },
        editable_fields: ["title", "goal", "scope", "impact", "owner"],
        comment_required: false,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
      {
        from: "draft",
        to: "baselined",
        label: "Direct baseline",
        required_fields: [],
        defaults: {},
        editable_fields: ["title"],
        comment_required: false,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
      {
        from: "reviewing",
        to: "approved",
        label: "Approve",
        required_fields: ["scope"],
        defaults: {},
        editable_fields: ["title", "scope"],
        comment_required: true,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
      {
        from: "reviewing",
        to: "draft",
        label: "Return to draft",
        required_fields: [],
        defaults: {},
        editable_fields: ["title", "goal"],
        comment_required: false,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
      {
        from: "approved",
        to: "done",
        label: "Close",
        required_fields: ["title"],
        defaults: {},
        editable_fields: ["title"],
        comment_required: true,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
      {
        from: "baselined",
        to: "done",
        label: "Finish baseline",
        required_fields: [],
        defaults: {},
        editable_fields: ["title"],
        comment_required: false,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
    ],
    gates,
    acceptances: [],
  };
}

export function gateDef(
  stage: string,
  overrides: Partial<TemplateGate> = {},
): TemplateGate {
  return {
    stage,
    name: overrides.name ?? stage.replace(/_/g, " "),
    enabled: true,
    roles: ["tech_manager"],
    countersign_mode: "all",
    evidence_required: false,
    allow_exempt: false,
    separation_of_duties: true,
    handover_required: false,
    return_to: "current",
    ...overrides,
  };
}

export async function expectApiError(
  promise: Promise<unknown>,
  status: number,
  code: string,
  field?: string,
): Promise<ApiError> {
  try {
    await promise;
  } catch (err) {
    expect(err).toBeInstanceOf(ApiError);
    const apiErr = err as ApiError;
    expect(apiErr.status).toBe(status);
    expect(errorCode(apiErr)).toBe(code);
    const body =
      apiErr.body && typeof apiErr.body === "object"
        ? (apiErr.body as Record<string, unknown>)
        : {};
    if (field !== undefined) expect(body.field).toBe(field);
    expect(typeof body.trace_id).toBe("string");
    expect(String(body.trace_id).length).toBeGreaterThan(0);
    if (typeof body.message === "string") {
      apiErr.message = body.message;
    }
    return apiErr;
  }
  throw new Error(`expected ApiError ${status} ${code}, request succeeded`);
}

export function expectRawError(
  res: RawResponse,
  status: number,
  code: string,
  field?: string,
): Record<string, unknown> {
  expect(res.status).toBe(status);
  expect(res.body.code).toBe(code);
  if (field !== undefined) expect(res.body.field).toBe(field);
  expect(typeof res.body.trace_id).toBe("string");
  expect(String(res.body.trace_id).length).toBeGreaterThan(0);
  return res.body;
}

export class LiveGateContext {
  readonly traces: HttpTrace[] = [];
  readonly scenarios: ScenarioEvidence[] = [];
  private readonly db: PgClient;
  private originalFetch: typeof fetch | null = null;
  private counter = 0;

  constructor() {
    const require = createRequire(import.meta.url);
    // eslint-disable-next-line import-x/no-extraneous-dependencies -- optional root devDependency, loaded only for env-gated live integration
    const pg = require("pg") as {
      Client: new (config: { connectionString: string }) => PgClient;
    };
    this.db = new pg.Client({ connectionString: LIVE_DATABASE_URL });
  }

  async start(): Promise<void> {
    const baseFetch = globalThis.fetch.bind(globalThis);
    this.originalFetch = globalThis.fetch;
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url =
        typeof input === "string"
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      const method = (init?.method ?? "GET").toUpperCase();
      const headers = new Headers(init?.headers ?? {});
      const requestBody =
        typeof init?.body === "string" ? parseBody(init.body) : undefined;
      const response = await baseFetch(input as RequestInfo, init);
      const text = await response.clone().text();
      const keptHeaders: Record<string, string> = {};
      for (const name of [
        "content-type",
        "x-tenant-id",
        "if-match",
        "idempotency-key",
      ]) {
        const value = headers.get(name);
        if (value) keptHeaders[name] = value;
      }
      this.traces.push({
        seq: this.traces.length + 1,
        method,
        url: url.replace(LIVE_BASE_URL, ""),
        identity: identityLabel(headers.get("Authorization") ?? ""),
        request_headers: keptHeaders,
        ...(requestBody !== undefined ? { request_body: sanitize(requestBody) } : {}),
        status: response.status,
        response_body: sanitize(parseBody(text)),
      });
      return response;
    }) as typeof fetch;
    await this.db.connect();
  }

  async stop(): Promise<void> {
    if (this.originalFetch) {
      globalThis.fetch = this.originalFetch;
      this.originalFetch = null;
    }
    setApiInstance(null as unknown as ApiClient);
    await this.db.end();
    if (LIVE_EVIDENCE_PATH) {
      writeFileSync(LIVE_EVIDENCE_PATH, JSON.stringify(this.buildEvidence(), null, 2));
    }
  }

  tag(prefix: string): string {
    this.counter += 1;
    return `${prefix}_${Date.now().toString(36)}_${this.counter}_${Math.random()
      .toString(36)
      .slice(2, 6)}`;
  }

  nextKey(prefix: string): string {
    this.counter += 1;
    return `t11b-${prefix}-${this.counter}-${Date.now().toString(36)}`;
  }

  identity(token: string, tenantId: string = IDS.tenantA): void {
    const client = new ApiClient(LIVE_BASE_URL);
    client.setToken(token);
    client.setTenantId(tenantId);
    setApiInstance(client);
  }

  async raw(
    path: string,
    options: {
      method?: string;
      token: string;
      tenant?: string;
      body?: unknown;
      ifMatch?: number;
      idempotencyKey?: string;
    },
  ): Promise<RawResponse> {
    const method = options.method ?? "GET";
    const headers: Record<string, string> = {
      Authorization: `Bearer ${options.token}`,
      "X-Tenant-ID": options.tenant ?? IDS.tenantA,
    };
    if (options.body !== undefined) headers["Content-Type"] = "application/json";
    if (method !== "GET") {
      headers["Idempotency-Key"] = options.idempotencyKey ?? this.nextKey("raw");
    }
    if (options.ifMatch !== undefined) headers["If-Match"] = String(options.ifMatch);
    const response = await fetch(`${LIVE_BASE_URL}/api/collab/v1${path}`, {
      method,
      headers,
      body: options.body === undefined ? undefined : JSON.stringify(options.body),
    });
    const text = await response.text();
    return {
      status: response.status,
      body: text ? (JSON.parse(text) as Record<string, unknown>) : {},
    };
  }

  async harnessRequest(
    method: string,
    path: string,
    body?: unknown,
  ): Promise<RawResponse> {
    const headers: Record<string, string> = {};
    if (body !== undefined) headers["Content-Type"] = "application/json";
    const response = await fetch(`${LIVE_BASE_URL}${path}`, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const text = await response.text();
    return {
      status: response.status,
      body: text ? (JSON.parse(text) as Record<string, unknown>) : {},
    };
  }

  async createActiveTemplate(
    type: string,
    gates: TemplateGate[],
    workflow: "base" | "joint" = "base",
  ): Promise<CollabTemplateRecord> {
    this.identity(IDS.leadA);
    const config =
      workflow === "joint"
        ? jointWorkflowConfig(PROJECT_SCOPE, type, `Live ${type}`, gates)
        : baseWorkflowConfig(PROJECT_SCOPE, type, `Live ${type}`, gates);
    const draft = await collabTemplateApi.createTemplate(config, {
      idempotencyKey: this.nextKey("tpl"),
    });
    expect(draft).toMatchObject({ state: "draft", version: 1, rev: 1 });
    const active = await collabTemplateApi.activateTemplate(draft.id, {
      rev: draft.rev,
      idempotencyKey: this.nextKey("tpl-activate"),
    });
    expect(active).toMatchObject({ state: "active" });
    return active;
  }

  async createRequirement(
    token: string,
    type: string,
    label: string,
    roles: Array<{ role: string; users: string[] }>,
    values: Record<string, unknown> = { impact: "high", summary: "Synthetic requirement" },
  ): Promise<{ id: string; data: Record<string, unknown> }> {
    const title = this.tag(`T11B ${label}`);
    const res = await this.raw("/requirements", {
      method: "POST",
      token,
      body: {
        scope: PROJECT_SCOPE,
        type,
        title,
        owner: IDS.memberA,
        priority: "p1",
        values,
        roles,
      },
    });
    expect(res.status).toBe(201);
    expect(res.body.trace_id).toBeTruthy();
    const data = res.body.data as Record<string, unknown>;
    expect(typeof data.id).toBe("string");
    return { id: data.id as string, data };
  }

  async submit(
    token: string,
    requirementId: string,
    stage: string,
    proofRef?: string,
    actualExecutorUserId?: string,
  ): Promise<GateRecord> {
    this.identity(token);
    return collabGateApi.submitGate(
      {
        scope: PROJECT_SCOPE,
        subject: { kind: "requirement", id: requirementId },
        stage,
        ...(proofRef ? { proof: proofOf(proofRef) } : {}),
        ...(actualExecutorUserId !== undefined ? { actualExecutorUserId } : {}),
      },
      { idempotencyKey: this.nextKey("submit") },
    );
  }

  async get(token: string, gateId: string): Promise<GateRecord> {
    this.identity(token);
    return collabGateApi.getGate(gateId);
  }

  async vote(
    token: string,
    gateId: string,
    rev: number,
    result: GateVoteResult,
    options: Omit<CollabGateVoteInput, "result"> = {},
  ): Promise<GateRecord> {
    this.identity(token);
    return collabGateApi.voteGate(
      gateId,
      { result, ...options },
      { rev, idempotencyKey: this.nextKey(`vote-${result}`) },
    );
  }

  async reopen(token: string, gateId: string, rev: number, proofRef?: string): Promise<GateRecord> {
    this.identity(token);
    return collabGateApi.reopenGate(
      gateId,
      proofRef ? { proof: proofOf(proofRef) } : {},
      { rev, idempotencyKey: this.nextKey("reopen") },
    );
  }

  async list(token: string, params: Omit<CollabGateListParams, "scope">): Promise<CollabGateList> {
    this.identity(token);
    return collabGateApi.listGates({ scope: PROJECT_SCOPE, ...params });
  }

  async gateEvents(requirementId: string): Promise<Array<Record<string, unknown>>> {
    const res = await this.db.query(
      `SELECT id::text AS id, seq, type, actor, refs, payload, at
         FROM collab.event
        WHERE tenant_id = $1::uuid AND stream = $2::text AND type LIKE 'gate.%'
        ORDER BY seq ASC`,
      [IDS.tenantA, `requirement:${requirementId}`],
    );
    return res.rows;
  }

  async snapshotRequirement(requirementId: string): Promise<Record<string, unknown>> {
    const reqRows = await this.db.query(
      `SELECT id::text AS id, rev, state, title, values_json, roles_json,
              template_id::text AS template_id, template_version, template_rev
         FROM collab.requirement
        WHERE tenant_id = $1::uuid AND id = $2::uuid`,
      [IDS.tenantA, requirementId],
    );
    const gateRows = await this.db.query(
      `SELECT id::text AS id, rev, stage, round, status, source, basis,
              template_id::text AS template_id, template_version, template_rev,
              created_by::text AS created_by, created_by_kind,
              submitted_by_user::text AS submitted_by_user,
              actual_executor_user_id::text AS actual_executor_user_id,
              return_to, returned_stage, next_executable_stage, outcome_reason,
              decided_by::text AS decided_by, decided_at, previous_gate_id::text AS previous_gate_id,
              snapshot, roster, proof
         FROM collab.gate
        WHERE tenant_id = $1::uuid AND subject_kind = 'requirement' AND subject_id = $2::uuid
        ORDER BY created_at ASC, id ASC`,
      [IDS.tenantA, requirementId],
    );
    const gateIds = gateRows.rows.map((row) => String(row.id));
    const voteRows =
      gateIds.length > 0
        ? await this.db.query(
            `SELECT id::text AS id, gate_id::text AS gate_id, user_id::text AS user_id,
                    round, result, reason, proof, separation_of_duties, sod_override,
                    sod_override_basis, created_at
               FROM collab.vote
              WHERE tenant_id = $1::uuid AND gate_id = ANY($2::uuid[])
              ORDER BY created_at ASC, id ASC`,
            [IDS.tenantA, gateIds],
          )
        : { rows: [] };
    const events = await this.gateEvents(requirementId);
    return {
      requirement: reqRows.rows[0] ?? null,
      gates: gateRows.rows,
      votes: voteRows.rows,
      gate_events: events,
    };
  }

  async fullCounts(): Promise<Record<string, number>> {
    const res = await this.db.query(
      `SELECT
         (SELECT count(*)::int FROM collab.gate WHERE tenant_id = $1::uuid) AS gates,
         (SELECT count(*)::int FROM collab.vote WHERE tenant_id = $1::uuid) AS votes,
         (SELECT count(*)::int FROM collab.event WHERE tenant_id = $1::uuid) AS events`,
      [IDS.tenantA],
    );
    const row = res.rows[0] ?? {};
    return {
      gates: Number(row.gates ?? 0),
      votes: Number(row.votes ?? 0),
      events: Number(row.events ?? 0),
    };
  }

  beginScenario(id: string, title: string): ScenarioEvidence {
    const scenario: ScenarioEvidence = {
      id,
      title,
      result: "running",
      steps: [],
      artifacts: {},
    };
    this.scenarios.push(scenario);
    return scenario;
  }

  step(scenario: ScenarioEvidence, name: string, details?: unknown): void {
    scenario.steps.push(details === undefined ? { name } : { name, details });
  }

  finish(scenario: ScenarioEvidence): void {
    scenario.result = "passed";
  }

  buildEvidence(): Record<string, unknown> {
    return {
      kind: "t11b-live-integration-evidence",
      generated_at: new Date().toISOString(),
      execution_basis: {
        issue: "T-11b",
        requirement: "REQ-MUL-002 v1.0",
        architecture: "ARCH-MUL-002 v1.0",
        contract:
          "T-11a final delivery fc41a53f036191a8aba87de6a53647452139e685 docs/collab-v1-contract.md §6.11",
      },
      environment: {
        server_sha: LIVE_SERVER_SHA,
        frontend_sha: LIVE_FRONTEND_SHA || "(uncommitted worktree during test run)",
        base_url: LIVE_BASE_URL,
        database:
          "Isolated local PostgreSQL 16 container, synthetic schema and data only; no production database or credentials",
        identities:
          "Simulated bearer identities through the local T-11a harness over real collabv1 HTTP handlers, middleware, PostgreSQL stores and migrations",
        server_harness_note:
          "Standalone test driver built against server commit fc41a53f0; test-only /__test/policies route adds/removes a synthetic gate.vote deny policy for pause/reopen evidence",
      },
      scenarios: this.scenarios,
      http_traces: this.traces,
    };
  }
}
