/**
 * In-memory contract simulator for T-00b Collab v1 (docs/collab-v1-contract.md).
 *
 * It is a test double for the server: it implements the slice's endpoint
 * subset (epics, solutions, stories, attachments, baselines) and the contract
 * rules that can be checked client-side — envelopes, error catalog, required
 * Idempotency-Key on writes, If-Match/rev conflict, idempotent replay and key
 * reuse, unknown-field rejection, single active solution per epic+type, stale
 * reference marking, baseline gate, and attachment size/SVG rules.
 *
 * Business payload fields are the same assumed projection documented in
 * `types.ts`; T-08a owns the real server implementation and may correct them.
 */
import { MAX_ATTACHMENT_BYTES } from "./types";

export interface SimRequest {
  method: string;
  path: string;
  headers: Headers;
  query: URLSearchParams;
  body: unknown;
  rawBody: string | null;
  form?: FormData;
}

export interface ContractSimulatorOptions {
  /** Return false to answer 403 DENIED for a permission key. */
  allow?: (permission: string) => boolean;
  /** Override a 403 error code (e.g. HUMAN_REQUIRED) for a permission key. */
  denyCode?: (permission: string) => string | null;
}

interface SimAttachment {
  id: string;
  name: string;
  contentType: string;
  size: number;
  bytes: Uint8Array;
  scope: Record<string, unknown>;
}

interface SimEpic {
  id: string;
  rev: number;
  scope: Record<string, unknown>;
  title: string;
  code: string;
  state: string;
  baseline: string;
  requirement_id: string | null;
  requirement_title: string | null;
  owner: string | null;
  followers: string[];
  progress: number;
  created_at: string;
  updated_at: string;
}

interface SimSolution {
  id: string;
  rev: number;
  scope: Record<string, unknown>;
  epic: string;
  type: "product" | "tech";
  no: string;
  tag: string;
  reason: string;
  file: string | null;
  active: boolean;
  created_by: string;
  created_at: string;
}

interface SimStory {
  id: string;
  rev: number;
  scope: Record<string, unknown>;
  epic: string;
  type: "user_story" | "enabler_story";
  title: string;
  state: string;
  owner_type: string | null;
  owner_id: string | null;
  solution_refs: string[];
  baseline_id: string | null;
  progress: number | null;
}

interface SimBaseline {
  id: string;
  no: string;
  requirement_id: string;
  requirement_title: string;
  state: string;
  scope?: Record<string, unknown>;
}

interface StoredResponse {
  status: number;
  body: unknown;
}

interface ErrorSpec {
  status: number;
  code: string;
  message: string;
  field?: string;
}

const EPIC_WRITE_FIELDS = new Set(["scope", "title", "baseline", "owner", "followers"]);
const EPIC_PATCH_FIELDS = new Set(["title", "owner", "followers"]);
const SOLUTION_WRITE_FIELDS = new Set(["scope", "epic", "type", "no", "tag", "reason", "file"]);
const ACTIVATE_FIELDS = new Set(["reason"]);

function isErr(value: unknown): value is ErrorSpec {
  return !!value && typeof value === "object" && "code" in value && "status" in value;
}

export class CollabContractSimulator {
  private readonly options: ContractSimulatorOptions;
  private readonly epics = new Map<string, SimEpic>();
  private readonly solutions = new Map<string, SimSolution>();
  private readonly stories = new Map<string, SimStory>();
  private readonly attachments = new Map<string, SimAttachment>();
  private readonly baselines = new Map<string, SimBaseline>();
  private readonly idempotency = new Map<string, { fingerprint: string; response: StoredResponse }>();
  private seq = 1000;
  private trace = 0;
  /** Every request the simulator answered, for assertions (headers etc.). */
  readonly requests: Array<{ method: string; path: string; headers: Record<string, string> }> = [];

  constructor(options: ContractSimulatorOptions = {}) {
    this.options = options;
    this.seedBaseline({
      id: "22222222-2222-4222-8222-222222222222",
      no: "BL-001",
      requirement_id: "33333333-3333-4333-8333-333333333333",
      requirement_title: "史诗与方案版本管理",
      state: "confirmed",
    });
    this.seedBaseline({
      id: "22222222-2222-4222-8222-222222222999",
      no: "BL-002",
      requirement_id: "33333333-3333-4333-8333-333333333334",
      requirement_title: "草稿基线（未确认）",
      state: "draft",
    });
  }

  private nextId(prefix: string): string {
    this.seq += 1;
    return `${prefix}-${this.seq}`;
  }

  private now(): string {
    return new Date(Date.UTC(2026, 11, 27, 8, 0, this.seq % 60)).toISOString();
  }

  seedBaseline(seed: Partial<SimBaseline> & { id: string }): void {
    this.baselines.set(seed.id, {
      id: seed.id,
      no: seed.no ?? "BL-000",
      requirement_id: seed.requirement_id ?? "33333333-3333-4333-8333-333333333333",
      requirement_title: seed.requirement_title ?? "需求",
      state: seed.state ?? "confirmed",
      scope: seed.scope,
    });
  }

  seedStory(story: {
    id?: string;
    epic: string;
    title: string;
    solution_refs?: string[];
    type?: "user_story" | "enabler_story";
    state?: string;
    progress?: number | null;
    scope?: Record<string, unknown>;
  }): SimStory {
    const id = story.id ?? this.nextId("story");
    const epic = this.epics.get(story.epic);
    const sim: SimStory = {
      id,
      rev: 1,
      scope: story.scope ?? epic?.scope ?? { kind: "workspace", workspace_id: "ws-1" },
      epic: story.epic,
      type: story.type ?? "user_story",
      title: story.title,
      state: story.state ?? "draft",
      owner_type: "member",
      owner_id: "user-1",
      solution_refs: story.solution_refs ?? [],
      baseline_id: epic?.baseline ?? null,
      progress: story.progress ?? null,
    };
    this.stories.set(id, sim);
    return sim;
  }

  /** Build a fetch implementation bound to this simulator. */
  fetch = async (input: string | URL | Request, init?: RequestInit): Promise<Response> => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const parsed = new URL(url, "http://sim.local");
    const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
    const method = (init?.method ?? (input instanceof Request ? input.method : "GET")).toUpperCase();
    let rawBody: string | null = null;
    let body: unknown = undefined;
    let form: FormData | undefined;
    if (init?.body !== undefined && init.body !== null) {
      if (typeof init.body === "string") {
        rawBody = init.body;
        try {
          body = JSON.parse(init.body);
        } catch {
          body = init.body;
        }
      } else if (typeof FormData !== "undefined" && init.body instanceof FormData) {
        form = init.body;
        body = form;
      }
    }
    const prefix = "/api/collab/v1";
    const path = parsed.pathname.startsWith(prefix) ? parsed.pathname.slice(prefix.length) : parsed.pathname;
    const req: SimRequest = { method, path, headers, query: parsed.searchParams, body, rawBody, form };
    const resp = await this.handle(req);
    const traceId = `sim-trace-${++this.trace}`;
    this.requests.push({ method, path, headers: Object.fromEntries(headers.entries()) });
    const payload = typeof resp.body === "string" ? resp.body : JSON.stringify(resp.body);
    const responseHeaders = new Headers(resp.headers);
    if (resp.status !== 204 && resp.status !== 205) {
      responseHeaders.set("Content-Type", typeof resp.body === "string" ? "application/octet-stream" : "application/json");
    }
    responseHeaders.set("X-Trace-ID", traceId);
    const noBody = resp.status === 204 || resp.status === 205;
    const responseBody: BodyInit | null = noBody
      ? null
      : resp.body instanceof Uint8Array
        ? (resp.body as unknown as BodyInit)
        : payload;
    return new Response(responseBody, {
      status: resp.status,
      headers: responseHeaders,
    });
  };

  private error(spec: ErrorSpec): { status: number; body: unknown; headers?: Record<string, string> } {
    return {
      status: spec.status,
      body: {
        code: spec.code,
        message: spec.message,
        ...(spec.field ? { field: spec.field } : {}),
        trace_id: `sim-trace-${this.trace + 1}`,
        retryable: spec.status >= 500 || spec.status === 429,
      },
    };
  }

  private ok(data: unknown, allowedActions: string[] = []): { status: number; body: unknown } {
    return {
      status: 200,
      body: { data, allowed_actions: allowedActions, trace_id: `sim-trace-${this.trace + 1}` },
    };
  }

  private list(items: unknown[]): { status: number; body: unknown } {
    return {
      status: 200,
      body: { items, next_cursor: null, trace_id: `sim-trace-${this.trace + 1}` },
    };
  }

  private authorize(permission: string): ErrorSpec | null {
    if (this.options.allow && !this.options.allow(permission)) {
      const code = this.options.denyCode?.(permission) ?? "DENIED";
      return { status: 403, code, message: "permission denied" };
    }
    return null;
  }

  private unknownFields(body: unknown, allowed: Set<string>): ErrorSpec | null {
    if (!body || typeof body !== "object" || Array.isArray(body)) {
      return { status: 400, code: "INVALID_FIELD", message: "body must be a JSON object" };
    }
    for (const key of Object.keys(body as Record<string, unknown>)) {
      if (!allowed.has(key)) {
        return { status: 400, code: "INVALID_FIELD", message: `unknown field: ${key}`, field: key };
      }
    }
    return null;
  }

  private writeGuard(req: SimRequest): { idemKey: string | null; error?: ErrorSpec } {
    const key = (req.headers.get("Idempotency-Key") ?? "").trim();
    if (!key) {
      return { idemKey: null, error: { status: 400, code: "INVALID_FIELD", message: "Idempotency-Key is required on writes", field: "Idempotency-Key" } };
    }
    if (key.length > 255) {
      return { idemKey: null, error: { status: 400, code: "INVALID_FIELD", message: "Idempotency-Key exceeds 255 characters", field: "Idempotency-Key" } };
    }
    const fingerprint = `${req.method} ${req.path} ${req.rawBody ?? ""}`;
    const stored = this.idempotency.get(key);
    if (stored) {
      if (stored.fingerprint !== fingerprint) {
        return { idemKey: null, error: { status: 409, code: "KEY_REUSED", message: "Idempotency-Key reused with a different request", field: "Idempotency-Key" } };
      }
      return { idemKey: key };
    }
    return { idemKey: key };
  }

  private replay(idemKey: string): { status: number; body: unknown; headers: Record<string, string> } | null {
    const stored = this.idempotency.get(idemKey);
    if (!stored) return null;
    return { status: stored.response.status, body: stored.response.body, headers: { "Idempotent-Replayed": "true" } };
  }

  private store(idemKey: string, req: SimRequest, resp: { status: number; body: unknown }): void {
    if (resp.status >= 200 && resp.status < 300) {
      const fingerprint = `${req.method} ${req.path} ${req.rawBody ?? ""}`;
      this.idempotency.set(idemKey, { fingerprint, response: { status: resp.status, body: resp.body } });
    }
  }

  private ifMatch(req: SimRequest, currentRev: number): ErrorSpec | null {
    const raw = req.headers.get("If-Match");
    if (raw === null || raw.trim() === "") {
      return { status: 400, code: "INVALID_FIELD", message: "If-Match is required on resource writes", field: "If-Match" };
    }
    const value = raw.trim();
    if (value.startsWith("W/") || !/^"?\d+"?$/.test(value)) {
      return { status: 400, code: "INVALID_FIELD", message: "If-Match must be an integer rev", field: "If-Match" };
    }
    const rev = Number(value.replace(/"/g, ""));
    if (rev !== currentRev) {
      return { status: 409, code: "REV_CONFLICT", message: "rev precondition failed; reload the resource and retry" };
    }
    return null;
  }

  private scopeOf(value: unknown): Record<string, unknown> | null {
    if (!value || typeof value !== "object" || Array.isArray(value)) return null;
    const scope = value as Record<string, unknown>;
    if (scope.kind === "workspace" && typeof scope.workspace_id === "string" && scope.workspace_id) return scope;
    if (scope.kind === "project" && typeof scope.project_id === "string" && scope.project_id) return scope;
    if (scope.kind === "tenant" && typeof scope.tenant_id === "string" && scope.tenant_id) return scope;
    return null;
  }

  private scopeMatches(scope: Record<string, unknown>, query: URLSearchParams): boolean {
    if (query.get("workspace_id") && scope.workspace_id !== query.get("workspace_id")) return false;
    if (query.get("project_id") && scope.project_id !== query.get("project_id")) return false;
    if (query.get("tenant_id") && scope.tenant_id !== query.get("tenant_id")) return false;
    return true;
  }

  private referencedSolutionIds(): Set<string> {
    const refs = new Set<string>();
    for (const story of this.stories.values()) {
      for (const id of story.solution_refs) refs.add(id);
    }
    return refs;
  }

  private solutionView(s: SimSolution): Record<string, unknown> {
    const referenced = this.referencedSolutionIds().has(s.id);
    const currentActive = [...this.solutions.values()].find((v) => v.epic === s.epic && v.type === s.type && v.active);
    const stale = referenced && !s.active && !!currentActive;
    const file = s.file ? this.attachments.get(s.file) : null;
    return {
      id: s.id,
      scope: s.scope,
      rev: s.rev,
      epic: s.epic,
      type: s.type,
      no: s.no,
      tag: s.tag,
      reason: s.reason,
      file: s.file,
      file_id: s.file,
      file_name: file?.name ?? null,
      file_size: file?.size ?? null,
      active: s.active,
      stale,
      stale_reason: stale ? "non_current_reference" : null,
      created_by: s.created_by,
      created_at: s.created_at,
    };
  }

  private epicView(e: SimEpic, includeRefs: boolean): Record<string, unknown> {
    const baseline = this.baselines.get(e.baseline);
    return {
      id: e.id,
      scope: e.scope,
      rev: e.rev,
      code: e.code,
      title: e.title,
      state: e.state,
      baseline: e.baseline,
      baseline_id: e.baseline,
      requirement_id: e.requirement_id,
      requirement_title: baseline?.requirement_title ?? e.requirement_title,
      owner: e.owner,
      followers: e.followers,
      progress: e.progress,
      created_at: e.created_at,
      updated_at: e.updated_at,
      ...(includeRefs
        ? {
            solutions: [...this.solutions.values()].filter((s) => s.epic === e.id).map((s) => s.id),
            stories: [...this.stories.values()].filter((s) => s.epic === e.id).map((s) => s.id),
          }
        : {}),
    };
  }

  private epicPermissions(): string[] {
    return ["epic.read", "epic.create", "epic.update", "epic.archive"];
  }

  async handle(req: SimRequest): Promise<{ status: number; body: unknown; headers?: Record<string, string> }> {
    const fullPath = req.path;
    // Authorization runs before idempotency (contract section 4).
    const segments = fullPath.split("/").filter(Boolean);
    const [resource, id, action] = segments;
    const method = req.method;

    // ------------------------------------------------------------- Epics
    if (resource === "epics") {
      if (method === "GET" && !id) {
        const denied = this.authorize("epic.read");
        if (denied) return this.error(denied);
        const items = [...this.epics.values()]
          .filter((e) => this.scopeMatches(e.scope, req.query))
          .sort((a, b) => b.created_at.localeCompare(a.created_at) || b.id.localeCompare(a.id))
          .map((e) => this.epicView(e, false));
        return this.list(items);
      }
      if (method === "GET" && id) {
        const denied = this.authorize("epic.read");
        if (denied) return this.error(denied);
        const epic = this.epics.get(id);
        if (!epic) return this.error({ status: 404, code: "NOT_FOUND", message: "epic not found" });
        return this.ok(this.epicView(epic, true), this.epicPermissions());
      }
      if (method === "POST" && !id) {
        const denied = this.authorize("epic.create");
        if (denied) return this.error(denied);
        const guard = this.writeGuard(req);
        if (guard.error) return this.error(guard.error);
        const replay = this.replay(guard.idemKey!);
        if (replay) return replay;
        const unknown = this.unknownFields(req.body, EPIC_WRITE_FIELDS);
        if (unknown) return this.error(unknown);
        const body = req.body as Record<string, unknown>;
        const scope = this.scopeOf(body.scope);
        if (!scope) return this.error({ status: 400, code: "INVALID_FIELD", message: "scope is required", field: "scope" });
        if (typeof body.title !== "string" || !body.title.trim()) {
          return this.error({ status: 400, code: "INVALID_FIELD", message: "title is required", field: "title" });
        }
        if (typeof body.baseline !== "string" || !body.baseline) {
          return this.error({ status: 400, code: "INVALID_FIELD", message: "baseline is required", field: "baseline" });
        }
        const baseline = this.baselines.get(body.baseline);
        if (!baseline || baseline.state !== "confirmed") {
          return this.error({ status: 409, code: "BASELINE_REQUIRED", message: "baseline must be confirmed", field: "baseline" });
        }
        if (body.followers !== undefined && (!Array.isArray(body.followers) || body.followers.some((f) => typeof f !== "string"))) {
          return this.error({ status: 400, code: "INVALID_FIELD", message: "followers must be a string array", field: "followers" });
        }
        const epic: SimEpic = {
          id: this.nextId("epic"),
          rev: 1,
          scope,
          title: body.title.trim(),
          code: `EP-${String(this.epics.size + 1).padStart(3, "0")}`,
          state: "draft",
          baseline: baseline.id,
          requirement_id: baseline.requirement_id,
          requirement_title: baseline.requirement_title,
          owner: typeof body.owner === "string" ? body.owner : null,
          followers: (body.followers as string[] | undefined) ?? [],
          progress: 0,
          created_at: this.now(),
          updated_at: this.now(),
        };
        this.epics.set(epic.id, epic);
        const resp = this.ok(this.epicView(epic, true), this.epicPermissions());
        this.store(guard.idemKey!, req, resp);
        return resp;
      }
      if ((method === "PATCH" || method === "DELETE") && id) {
        const permission = method === "PATCH" ? "epic.update" : "epic.archive";
        const denied = this.authorize(permission);
        if (denied) return this.error(denied);
        const guard = this.writeGuard(req);
        if (guard.error) return this.error(guard.error);
        const replay = this.replay(guard.idemKey!);
        if (replay) return replay;
        const epic = this.epics.get(id);
        if (!epic) return this.error({ status: 404, code: "NOT_FOUND", message: "epic not found" });
        const conflict = this.ifMatch(req, epic.rev);
        if (conflict) return this.error(conflict);
        if (method === "DELETE") {
          this.epics.delete(id);
          const resp = { status: 204, body: "" };
          this.store(guard.idemKey!, req, resp);
          return resp;
        }
        const unknown = this.unknownFields(req.body, EPIC_PATCH_FIELDS);
        if (unknown) return this.error(unknown);
        const body = req.body as Record<string, unknown>;
        if (body.title !== undefined) {
          if (typeof body.title !== "string" || !body.title.trim()) {
            return this.error({ status: 400, code: "INVALID_FIELD", message: "title must be a non-empty string", field: "title" });
          }
          epic.title = body.title.trim();
        }
        if (body.owner !== undefined) epic.owner = typeof body.owner === "string" ? body.owner : null;
        if (body.followers !== undefined) {
          if (!Array.isArray(body.followers)) return this.error({ status: 400, code: "INVALID_FIELD", message: "followers must be an array", field: "followers" });
          epic.followers = body.followers as string[];
        }
        epic.rev += 1;
        epic.updated_at = this.now();
        const resp = this.ok(this.epicView(epic, true), this.epicPermissions());
        this.store(guard.idemKey!, req, resp);
        return resp;
      }
    }

    // --------------------------------------------------------- Solutions
    if (resource === "solutions") {
      if (method === "GET" && !id) {
        const denied = this.authorize("solution.read");
        if (denied) return this.error(denied);
        const epicFilter = req.query.get("epic");
        const typeFilter = req.query.get("type");
        const items = [...this.solutions.values()]
          .filter((s) => this.scopeMatches(s.scope, req.query))
          .filter((s) => !epicFilter || s.epic === epicFilter)
          .filter((s) => !typeFilter || s.type === typeFilter)
          .sort((a, b) => (b.created_at > a.created_at ? 1 : -1))
          .map((s) => this.solutionView(s));
        return this.list(items);
      }
      if (method === "GET" && id && !action) {
        const denied = this.authorize("solution.read");
        if (denied) return this.error(denied);
        const solution = this.solutions.get(id);
        if (!solution) return this.error({ status: 404, code: "NOT_FOUND", message: "solution not found" });
        return this.ok(this.solutionView(solution), ["solution.read", "solution.update", "solution.archive"]);
      }
      if (method === "POST" && !id) {
        const denied = this.authorize("solution.create");
        if (denied) return this.error(denied);
        const guard = this.writeGuard(req);
        if (guard.error) return this.error(guard.error);
        const replay = this.replay(guard.idemKey!);
        if (replay) return replay;
        const unknown = this.unknownFields(req.body, SOLUTION_WRITE_FIELDS);
        if (unknown) return this.error(unknown);
        const body = req.body as Record<string, unknown>;
        const scope = this.scopeOf(body.scope);
        if (!scope) return this.error({ status: 400, code: "INVALID_FIELD", message: "scope is required", field: "scope" });
        if (typeof body.epic !== "string" || !this.epics.has(body.epic)) {
          return this.error({ status: 404, code: "NOT_FOUND", message: "epic not found", field: "epic" });
        }
        if (body.type !== "product" && body.type !== "tech") {
          return this.error({ status: 400, code: "INVALID_FIELD", message: "type must be product or tech", field: "type" });
        }
        for (const field of ["no", "tag", "reason"] as const) {
          if (typeof body[field] !== "string" || !(body[field] as string).trim()) {
            return this.error({ status: 400, code: "INVALID_FIELD", message: `${field} is required`, field });
          }
        }
        let fileId: string | null = null;
        if (body.file !== undefined && body.file !== null) {
          if (typeof body.file !== "string" || !this.attachments.has(body.file)) {
            return this.error({ status: 400, code: "INVALID_FIELD", message: "file must reference an uploaded attachment", field: "file" });
          }
          fileId = body.file;
        }
        const solution: SimSolution = {
          id: this.nextId("sol"),
          rev: 1,
          scope,
          epic: body.epic,
          type: body.type,
          no: (body.no as string).trim(),
          tag: (body.tag as string).trim(),
          reason: (body.reason as string).trim(),
          file: fileId,
          active: false,
          created_by: "user-1",
          created_at: this.now(),
        };
        this.solutions.set(solution.id, solution);
        const resp = this.ok(this.solutionView(solution), ["solution.read", "solution.update", "solution.archive"]);
        this.store(guard.idemKey!, req, resp);
        return resp;
      }
      if (method === "POST" && id && action === "activate") {
        const denied = this.authorize("solution.update");
        if (denied) return this.error(denied);
        const guard = this.writeGuard(req);
        if (guard.error) return this.error(guard.error);
        const replay = this.replay(guard.idemKey!);
        if (replay) return replay;
        const solution = this.solutions.get(id);
        if (!solution) return this.error({ status: 404, code: "NOT_FOUND", message: "solution not found" });
        const conflict = this.ifMatch(req, solution.rev);
        if (conflict) return this.error(conflict);
        const unknown = this.unknownFields(req.body, ACTIVATE_FIELDS);
        if (unknown) return this.error(unknown);
        const body = req.body as Record<string, unknown>;
        if (typeof body.reason !== "string" || !body.reason.trim()) {
          return this.error({ status: 400, code: "INVALID_FIELD", message: "reason is required", field: "reason" });
        }
        for (const other of this.solutions.values()) {
          if (other.epic === solution.epic && other.type === solution.type && other.active && other.id !== solution.id) {
            other.active = false;
            other.rev += 1;
          }
        }
        solution.active = true;
        solution.rev += 1;
        const resp = this.ok(this.solutionView(solution), ["solution.read", "solution.update", "solution.archive"]);
        this.store(guard.idemKey!, req, resp);
        return resp;
      }
      if (method === "DELETE" && id && !action) {
        const denied = this.authorize("solution.archive");
        if (denied) return this.error(denied);
        const guard = this.writeGuard(req);
        if (guard.error) return this.error(guard.error);
        const replay = this.replay(guard.idemKey!);
        if (replay) return replay;
        const solution = this.solutions.get(id);
        if (!solution) return this.error({ status: 404, code: "NOT_FOUND", message: "solution not found" });
        const conflict = this.ifMatch(req, solution.rev);
        if (conflict) return this.error(conflict);
        if (this.referencedSolutionIds().has(id)) {
          // Assumption: the contract says only unreferenced versions may be
          // archived but names no dedicated code; T-08a/architect to confirm.
          return this.error({ status: 409, code: "SOLUTION_REFERENCED", message: "solution version is referenced by a story" });
        }
        this.solutions.delete(id);
        const resp = { status: 204, body: "" };
        this.store(guard.idemKey!, req, resp);
        return resp;
      }
    }

    // ----------------------------------------------------------- Stories
    if (resource === "stories" && method === "GET" && !id) {
      const denied = this.authorize("story.read");
      if (denied) return this.error(denied);
      const epicFilter = req.query.get("epic");
      const items = [...this.stories.values()]
        .filter((s) => this.scopeMatches(s.scope, req.query))
        .filter((s) => !epicFilter || s.epic === epicFilter)
        .map((s) => {
          const staleRefs = s.solution_refs.some((refId) => {
            const sol = this.solutions.get(refId);
            if (!sol) return false;
            const current = [...this.solutions.values()].find((v) => v.epic === sol.epic && v.type === sol.type && v.active);
            return !sol.active && !!current;
          });
          const missingRef = s.solution_refs.some((refId) => !this.solutions.has(refId));
          const stale = staleRefs || missingRef;
          return {
            id: s.id,
            scope: s.scope,
            rev: s.rev,
            epic_id: s.epic,
            type: s.type,
            title: s.title,
            state: s.state,
            owner_type: s.owner_type,
            owner_id: s.owner_id,
            solution_refs: s.solution_refs,
            baseline_id: s.baseline_id,
            stale,
            stale_reason: stale ? "non_current_reference" : null,
            progress: s.progress,
          };
        });
      return this.list(items);
    }

    // -------------------------------------------------------- Baselines
    if (resource === "baselines" && method === "GET" && !id) {
      const denied = this.authorize("baseline.read");
      if (denied) return this.error(denied);
      const items = [...this.baselines.values()]
        .filter((b) => !b.scope || this.scopeMatches(b.scope, req.query))
        .map((b) => ({
          id: b.id,
          no: b.no,
          requirement_id: b.requirement_id,
          requirement_title: b.requirement_title,
          state: b.state,
          confirmed: b.state === "confirmed",
          scope: b.scope,
        }));
      return this.list(items);
    }

    // ------------------------------------------------------ Attachments
    if (resource === "attachments") {
      if (method === "POST" && !id) {
        const denied = this.authorize("attachment.create");
        if (denied) return this.error(denied);
        const guard = this.writeGuard(req);
        if (guard.error) return this.error(guard.error);
        // Multipart uploads cannot be fingerprinted from a JSON body string;
        // store once per key (replay returns the original attachment).
        const replay = this.replay(guard.idemKey!);
        if (replay) return replay;
        const form = req.form;
        const file = form?.get("file");
        if (!form || !file || typeof file === "string") {
          return this.error({ status: 400, code: "INVALID_FIELD", message: "file is required", field: "file" });
        }
        const name = "name" in file && typeof (file as File).name === "string" ? (file as File).name : "file";
        const type = file.type || "application/octet-stream";
        if (file.size > MAX_ATTACHMENT_BYTES) {
          return this.error({ status: 400, code: "INVALID_FIELD", message: "file exceeds 50 MB", field: "file" });
        }
        if (file.size <= 0) {
          return this.error({ status: 400, code: "INVALID_FIELD", message: "file is empty", field: "file" });
        }
        if (type.toLowerCase() === "image/svg+xml" || name.toLowerCase().endsWith(".svg")) {
          return this.error({ status: 400, code: "INVALID_FIELD", message: "SVG files are rejected", field: "file" });
        }
        const bytes = new Uint8Array(await file.arrayBuffer());
        const id = this.nextId("att");
        const attachment: SimAttachment = { id, name, contentType: type, size: file.size, bytes, scope: {} };
        this.attachments.set(id, attachment);
        const resp = this.ok({ id, name, content_type: type, size: file.size }, ["attachment.read"]);
        this.store(guard.idemKey!, req, resp);
        return resp;
      }
      if (method === "GET" && id && action === "download") {
        const denied = this.authorize("attachment.read");
        if (denied) return this.error(denied);
        const attachment = this.attachments.get(id);
        if (!attachment) return this.error({ status: 404, code: "NOT_FOUND", message: "attachment not found" });
        return {
          status: 200,
          body: attachment.bytes,
          headers: { "Content-Type": attachment.contentType, "Content-Disposition": `attachment; filename="${attachment.name}"` },
        };
      }
      if (method === "GET" && id && !action) {
        const denied = this.authorize("attachment.read");
        if (denied) return this.error(denied);
        const attachment = this.attachments.get(id);
        if (!attachment) return this.error({ status: 404, code: "NOT_FOUND", message: "attachment not found" });
        return this.ok({ id, name: attachment.name, content_type: attachment.contentType, size: attachment.size }, ["attachment.read"]);
      }
    }

    return this.error({ status: 404, code: "NOT_FOUND", message: `unmatched route: ${method} ${fullPath}` });
  }
}

export { isErr as isSimError };
