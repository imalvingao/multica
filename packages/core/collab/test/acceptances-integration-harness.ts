// @vitest-environment node
import { createRequire } from "node:module";
import { writeFileSync } from "node:fs";
import { expect } from "vitest";
import { ApiClient } from "../../api/client";
import { setApiInstance } from "../../api";
import { ApiError, errorCode } from "../../api/errors";
import { collabAcceptanceApi } from "../acceptances-api";
import type {
  AcceptanceDecisionResult,
  AcceptanceList,
  AcceptanceProof,
  AcceptanceRecord,
  CollabAcceptanceCreateInput,
  CollabAcceptanceListParams,
} from "../acceptances";
import { collabTemplateApi } from "../api";
import { collabGateApi } from "../gates-api";
import type {
  CollabGateList,
  CollabGateListParams,
  CollabGateVoteInput,
  GateRecord,
  GateVoteResult,
} from "../gates";
import {
  makeCollabScope,
  type CollabScope,
  type CollabTemplateConfig,
  type CollabTemplateRecord,
  type TemplateAcceptance,
  type TemplateGate,
} from "../schema";
import {
  baseWorkflowConfig,
  type HttpTrace,
  type PgClient,
  type RawResponse,
  type ScenarioEvidence,
} from "./gates-integration-harness";

export const LIVE_BASE_URL =
  process.env.COLLAB_ACCEPTANCE_INTEGRATION_BASE_URL?.trim() ?? "";
export const LIVE_DATABASE_URL =
  process.env.COLLAB_ACCEPTANCE_INTEGRATION_DATABASE_URL?.trim() ?? "";
export const LIVE_EVIDENCE_PATH =
  process.env.COLLAB_ACCEPTANCE_EVIDENCE_PATH?.trim() ?? "";
export const LIVE_SERVER_SHA =
  process.env.COLLAB_ACCEPTANCE_SERVER_SHA?.trim() ??
  "256a3c15cbfada0e1375e897d48a15095231b855";
export const LIVE_FRONTEND_SHA =
  process.env.COLLAB_ACCEPTANCE_FRONTEND_SHA?.trim() ?? "";

export const IDS = {
  tenantA: "00000000-0000-4000-8000-000000000101",
  wsA1: "00000000-0000-4000-8000-000000001101",
  projA1: "00000000-0000-4000-8000-000000001201",
  projNoLead: "00000000-0000-4000-8000-000000001202",
  projGuestLead: "00000000-0000-4000-8000-000000001203",
  projDynamic: "00000000-0000-4000-8000-000000001204",
  adminA: "00000000-0000-4000-8000-000000002101",
  leadA: "00000000-0000-4000-8000-000000002102",
  ownerA: "00000000-0000-4000-8000-000000002103",
  creatorA: "00000000-0000-4000-8000-000000002104",
  memberA: "00000000-0000-4000-8000-000000002105",
  reviewerA: "00000000-0000-4000-8000-000000002106",
  guestA: "00000000-0000-4000-8000-000000002107",
  agentID: "00000000-0000-4000-8000-000000002777",
  taskID: "00000000-0000-4000-8000-000000002778",
} as const;

export const AGENT_TOKEN = `agent:${IDS.agentID}:${IDS.taskID}:${IDS.memberA}`;

export function projectScope(projectId: string = IDS.projA1): CollabScope {
  return makeCollabScope("project", IDS.tenantA, IDS.wsA1, projectId);
}

export const PROJECT_SCOPE: CollabScope = projectScope(IDS.projA1);

const IDENTITY_LABELS: Record<string, string> = {
  [IDS.adminA]: "user:adminA",
  [IDS.leadA]: "user:leadA",
  [IDS.ownerA]: "user:ownerA",
  [IDS.creatorA]: "user:creatorA",
  [IDS.memberA]: "user:memberA",
  [IDS.reviewerA]: "user:reviewerA",
  [IDS.guestA]: "user:guestA",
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

export function proofOf(ref: string, note = ""): AcceptanceProof {
  return { type: "text", ref, note };
}

export function acceptanceDef(
  key: string,
  kind: TemplateAcceptance["kind"],
  overrides: Partial<TemplateAcceptance> = {},
): TemplateAcceptance {
  return {
    key,
    name: key.replace(/_/g, " "),
    kind,
    roles: [],
    assignees: [],
    criteria: `${key} criteria`,
    evidence_required: false,
    return_to: "resubmit",
    ...overrides,
  };
}

export async function expectAcceptanceError(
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

export interface AcceptanceCreateFields {
  key?: string;
  kind?: CollabAcceptanceCreateInput["kind"];
  name?: string;
  criteria?: string;
  assignee?: string;
  assignees?: string[];
  roles?: string[];
  proof?: AcceptanceProof | null;
}

export interface CreateRequirementInput {
  token: string;
  scope?: CollabScope;
  type: string;
  title?: string;
  owner?: string;
  roles?: Array<{ role: string; users: string[] }>;
  values?: Record<string, unknown>;
}

export class LiveAcceptanceContext {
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
    return `t12b-${prefix}-${this.counter}-${Date.now().toString(36)}`;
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

  async test(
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
    scope: CollabScope,
    templateType: string,
    name: string,
    gates: TemplateGate[] = [],
    acceptances: TemplateAcceptance[] = [],
  ): Promise<CollabTemplateRecord> {
    this.identity(IDS.adminA);
    const config: CollabTemplateConfig = {
      ...baseWorkflowConfig(scope, templateType, name, gates),
      acceptances,
    };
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
    input: CreateRequirementInput,
  ): Promise<{ id: string; data: Record<string, unknown> }> {
    const scope = input.scope ?? PROJECT_SCOPE;
    const title = this.tag(`T12B ${input.title ?? input.type}`);
    const body: Record<string, unknown> = {
      scope,
      type: input.type,
      title,
      priority: "p1",
      values: input.values ?? {},
    };
    if (input.owner) body.owner = input.owner;
    if (input.roles && input.roles.length > 0) body.roles = input.roles;
    const res = await this.raw("/requirements", {
      method: "POST",
      token: input.token,
      body,
    });
    expect(res.status).toBe(201);
    expect(res.body.trace_id).toBeTruthy();
    const data = res.body.data as Record<string, unknown>;
    expect(typeof data.id).toBe("string");
    return { id: data.id as string, data };
  }

  async submitGate(
    scope: CollabScope,
    token: string,
    requirementId: string,
    stage: string,
    proofRef?: string,
  ): Promise<GateRecord> {
    this.identity(token);
    return collabGateApi.submitGate(
      {
        scope,
        subject: { kind: "requirement", id: requirementId },
        stage,
        ...(proofRef ? { proof: { type: "text", ref: proofRef, note: "" } } : {}),
      },
      { idempotencyKey: this.nextKey("gate-submit") },
    );
  }

  async voteGate(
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
      { rev, idempotencyKey: this.nextKey(`gate-vote-${result}`) },
    );
  }

  async listGates(
    token: string,
    params: Omit<CollabGateListParams, "scope"> & { scope?: CollabScope },
  ): Promise<CollabGateList> {
    this.identity(token);
    return collabGateApi.listGates({ ...params, scope: params.scope ?? PROJECT_SCOPE });
  }

  async createAcceptance(
    token: string,
    scope: CollabScope,
    requirementId: string,
    fields: AcceptanceCreateFields,
    idempotencyKey?: string,
  ): Promise<AcceptanceRecord> {
    this.identity(token);
    return collabAcceptanceApi.createAcceptance(
      {
        scope,
        subject: { kind: "requirement", id: requirementId },
        ...fields,
      },
      { idempotencyKey: idempotencyKey ?? this.nextKey("acc-create") },
    );
  }

  async decideAcceptance(
    token: string,
    acceptanceId: string,
    rev: number,
    result: AcceptanceDecisionResult,
    options: {
      reason?: string;
      opinion?: string;
      proof?: AcceptanceProof | null;
    } = {},
    idempotencyKey?: string,
  ): Promise<AcceptanceRecord> {
    this.identity(token);
    return collabAcceptanceApi.decideAcceptance(
      acceptanceId,
      { result, ...options },
      { rev, idempotencyKey: idempotencyKey ?? this.nextKey("acc-decide") },
    );
  }

  async getAcceptance(token: string, acceptanceId: string): Promise<AcceptanceRecord> {
    this.identity(token);
    return collabAcceptanceApi.getAcceptance(acceptanceId);
  }

  async listAcceptances(
    token: string,
    params: Omit<CollabAcceptanceListParams, "scope"> & { scope?: CollabScope },
  ): Promise<AcceptanceList> {
    this.identity(token);
    return collabAcceptanceApi.listAcceptances({
      ...params,
      scope: params.scope ?? PROJECT_SCOPE,
    });
  }

  async addDenyPolicy(input: {
    id: string;
    projectId: string;
    userId: string;
    action: string;
  }): Promise<void> {
    const res = await this.test("POST", "/__test/policies/deny", {
      id: input.id,
      project_id: input.projectId,
      user_id: input.userId,
      action: input.action,
    });
    expect(res.status).toBe(201);
  }

  async removePolicy(id: string): Promise<void> {
    const res = await this.test("DELETE", `/__test/policies/${id}`);
    expect(res.status).toBe(200);
  }

  async audit(targetId: string): Promise<Array<Record<string, unknown>>> {
    const res = await this.test(
      "GET",
      `/__test/audit?target_id=${encodeURIComponent(targetId)}`,
    );
    expect(res.status).toBe(200);
    const records = res.body.records;
    expect(Array.isArray(records)).toBe(true);
    return records as Array<Record<string, unknown>>;
  }

  async requirementRow(requirementId: string): Promise<Record<string, unknown> | null> {
    const res = await this.db.query(
      `SELECT id::text AS id, rev, state, title, owner::text AS owner,
              created_by::text AS created_by, template_id::text AS template_id,
              template_version, template_rev
         FROM collab.requirement
        WHERE tenant_id = $1::uuid AND id = $2::uuid`,
      [IDS.tenantA, requirementId],
    );
    return res.rows[0] ?? null;
  }

  async gateRows(requirementId: string): Promise<Array<Record<string, unknown>>> {
    const res = await this.db.query(
      `SELECT id::text AS id, rev, stage, round, status, source, basis,
              template_id::text AS template_id, template_version, template_rev,
              return_to, returned_stage, next_executable_stage, outcome_reason,
              decided_by::text AS decided_by, previous_gate_id::text AS previous_gate_id,
              proof
         FROM collab.gate
        WHERE tenant_id = $1::uuid AND subject_kind = 'requirement' AND subject_id = $2::uuid
        ORDER BY created_at ASC, id ASC`,
      [IDS.tenantA, requirementId],
    );
    return res.rows;
  }

  async acceptanceRows(requirementId: string): Promise<Array<Record<string, unknown>>> {
    const res = await this.db.query(
      `SELECT id::text AS id, rev, subject_id::text AS subject_id, key, name, kind, round,
              template_id::text AS template_id, template_version, template_rev,
              status, source, assignee::text AS assignee, assignees, roles,
              criteria, evidence_required, proof, return_to, reason,
              decided_by::text AS decided_by, decided_at,
              previous_acceptance_id::text AS previous_acceptance_id,
              created_by::text AS created_by, created_by_kind, created_at, updated_at
         FROM collab.acceptance
        WHERE tenant_id = $1::uuid AND subject_kind = 'requirement' AND subject_id = $2::uuid
        ORDER BY created_at ASC, id ASC`,
      [IDS.tenantA, requirementId],
    );
    return res.rows;
  }

  async acceptanceEvents(
    requirementId: string,
  ): Promise<Array<Record<string, unknown>>> {
    const res = await this.db.query(
      `SELECT id::text AS id, seq, type, actor, source, refs, payload, at
         FROM collab.event
        WHERE tenant_id = $1::uuid AND stream = $2::text AND type LIKE 'acceptance.%'
        ORDER BY seq ASC`,
      [IDS.tenantA, `requirement:${requirementId}`],
    );
    return res.rows;
  }

  async outboxRows(eventIds: string[]): Promise<Array<Record<string, unknown>>> {
    if (eventIds.length === 0) return [];
    const res = await this.db.query(
      `SELECT id::text AS id, event_id::text AS event_id, destination, status
         FROM collab.outbox
        WHERE tenant_id = $1::uuid AND event_id = ANY($2::uuid[])
        ORDER BY created_at ASC, id ASC`,
      [IDS.tenantA, eventIds],
    );
    return res.rows;
  }

  async noticeRows(eventIds: string[]): Promise<Array<Record<string, unknown>>> {
    if (eventIds.length === 0) return [];
    const res = await this.db.query(
      `SELECT id::text AS id, event_id::text AS event_id, user_id::text AS user_id, read_at
         FROM collab.notice
        WHERE tenant_id = $1::uuid AND event_id = ANY($2::uuid[])
        ORDER BY created_at ASC, id ASC`,
      [IDS.tenantA, eventIds],
    );
    return res.rows;
  }

  async snapshotRequirement(requirementId: string): Promise<Record<string, unknown>> {
    const [requirement, gates, acceptances, events] = await Promise.all([
      this.requirementRow(requirementId),
      this.gateRows(requirementId),
      this.acceptanceRows(requirementId),
      this.acceptanceEvents(requirementId),
    ]);
    const eventIds = events.map((event) => String(event.id));
    const [outbox, notices] = await Promise.all([
      this.outboxRows(eventIds),
      this.noticeRows(eventIds),
    ]);
    return {
      requirement,
      gates,
      acceptances,
      acceptance_events: events,
      acceptance_outbox: outbox,
      acceptance_notices: notices,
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
      kind: "t12b-live-integration-evidence",
      generated_at: new Date().toISOString(),
      execution_basis: {
        issue: "T-12b",
        requirement: "REQ-MUL-002 v1.0",
        architecture: "ARCH-MUL-002 v1.0",
        contract:
          "T-12a final delivery 256a3c15cbfada0e1375e897d48a15095231b855 docs/collab-v1-contract.md §6.12",
      },
      environment: {
        server_sha: LIVE_SERVER_SHA,
        frontend_sha: LIVE_FRONTEND_SHA || "(uncommitted worktree during test run)",
        base_url: LIVE_BASE_URL,
        database:
          "Isolated local PostgreSQL 16 container, synthetic schema and data only; no production database or credentials",
        identities:
          "Simulated bearer identities through the local T-12a harness over real collabv1 HTTP handlers, middleware, PostgreSQL stores and migrations",
        server_harness_note:
          "Standalone test driver built against server commit 256a3c15c; test-only /__test/policies and /__test/audit routes add synthetic deny policies and read synthetic audit rows for dynamic-permission and audit evidence",
        data_note:
          "All UUIDs, titles, proof references and reasons are synthetic test fixtures; authorization headers and credential-like fields are redacted from HTTP traces",
      },
      scenarios: this.scenarios,
      http_traces: this.traces,
    };
  }
}
