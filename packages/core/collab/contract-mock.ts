import {
  COLLAB_BASE_PATH,
  COLLAB_BINDING_MODES,
  collabScopesEqual,
  normalizeBindingMode,
  type CollabBinding,
  type CollabBindingMode,
  type CollabOrg,
  type CollabOrgMember,
  type CollabRequirement,
  type CollabRequirementRole,
  type CollabResolveResult,
  type CollabScope,
} from "./schema";

/**
 * Pure, stateful contract mock for the Collab v1 endpoints used by slice T-04.
 *
 * It implements the wire contract documented in `docs/collab-v1-contract.md`
 * (envelopes, Idempotency-Key replay/conflict, If-Match/REV_CONFLICT, scope
 * validation, cursor binding, error envelopes) without a network or database.
 * Tests wire it into `fetch` through `createCollabFetch` and exercise the real
 * `ApiClient` + TanStack Query layers. It is intentionally NOT a substitute
 * for the T-04a server integration tests.
 */

export interface CollabMockRequest {
  method: string;
  /** Path plus query string, e.g. `/api/collab/v1/orgs?scope_kind=tenant`. */
  path: string;
  headers?: Record<string, string | undefined>;
  body?: string | null;
}

export interface CollabMockResponse {
  status: number;
  body: unknown;
  headers?: Record<string, string>;
}

export interface CollabMockUser {
  id: string;
  name?: string;
  email?: string;
  /** When present, the user only holds these role keys. */
  allowed_roles?: string[];
  /** When present, the user only holds scope RBAC in these scope keys (`*` allows all). */
  allowed_scopes?: string[];
}

export interface CollabMockScopeFixture {
  id: string;
  tenant_id?: string;
  name?: string;
  title?: string;
}

export interface CollabMockProjectFixture {
  id: string;
  tenant_id?: string;
  workspace_id: string;
  title?: string;
}

export interface CollabMockOrgFixture {
  id?: string;
  name: string;
  scope: CollabScope;
  rev?: number;
  state?: string;
}

export interface CollabMockMemberFixture {
  org: string;
  user: string;
  role: string;
  rank?: number;
  primary?: boolean;
}

export interface CollabMockBindingFixture {
  id?: string;
  scope: CollabScope;
  org: string;
  role: string;
  mode: CollabBindingMode | string;
  rev?: number;
}

export interface CollabMockRequirementFixture {
  id: string;
  scope: CollabScope;
  title?: string;
  rev?: number;
  state?: string;
  roles?: CollabRequirementRole[];
}

export interface CollabMockExemptRule {
  stage: string;
  basis: string;
  role?: string;
}

export interface CollabMockSeed {
  tenantId: string;
  caller?: "admin" | "member";
  workspaces?: CollabMockScopeFixture[];
  projects?: CollabMockProjectFixture[];
  users?: CollabMockUser[];
  orgs?: CollabMockOrgFixture[];
  members?: CollabMockMemberFixture[];
  bindings?: CollabMockBindingFixture[];
  requirements?: CollabMockRequirementFixture[];
  exempt?: CollabMockExemptRule[];
  policy_rev?: number;
  /**
   * `error` (default) returns 422 ROLE_UNMAPPED / ROLE_FORBIDDEN envelopes;
   * `data` returns a 200 resolve payload with `blocked_reason` populated.
   */
  resolve_blocked_style?: "error" | "data";
}

interface OrgRow {
  id: string;
  name: string;
  scope: CollabScope;
  rev: number;
  state: string;
  created_at: string | null;
  updated_at: string | null;
}

interface MemberRow {
  org: string;
  user: string;
  role: string;
  rank: number;
  primary: boolean;
  created_at: string | null;
  updated_at: string | null;
}

interface BindingRow {
  id: string;
  scope: CollabScope;
  org: string;
  role: string;
  mode: string;
  rev: number;
  state: string;
  created_at: string | null;
  updated_at: string | null;
}

interface RequirementRow {
  id: string;
  scope: CollabScope;
  rev: number;
  state: string;
  title: string;
  roles: CollabRequirementRole[];
  created_at: string | null;
  updated_at: string | null;
}

interface NominationSetRow {
  role: string;
  users: string[];
  rev: number;
}

interface IdempotencyEntry {
  fingerprint: string;
  response: CollabMockResponse;
}

interface CursorEntry {
  fingerprint: string;
  offset: number;
}

export interface CollabMockSnapshot {
  orgs: OrgRow[];
  members: MemberRow[];
  bindings: BindingRow[];
  requirements: RequirementRow[];
  users: CollabMockUser[];
  policy_rev: number;
}

export interface CollabMockServer {
  handle(req: CollabMockRequest): CollabMockResponse;
  calls(): CollabMockRequest[];
  resetCalls(): void;
  setCaller(role: "admin" | "member"): void;
  getCaller(): "admin" | "member";
  snapshot(): CollabMockSnapshot;
  scopeKey(scope: CollabScope): string;
}

export interface CollabMockFetchInit {
  /** Base URL used when `fetch` receives a relative input. */
  baseUrl?: string;
}

/** Returns a `fetch`-compatible function backed by the contract mock server. */
export function createCollabFetch(server: CollabMockServer, init?: CollabMockFetchInit): typeof fetch {
  const baseUrl = init?.baseUrl ?? "http://collab.test";
  const mockFetch = async (input: RequestInfo | URL, requestInit?: RequestInit): Promise<Response> => {
    const rawUrl =
      typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const url = new URL(rawUrl, baseUrl);
    const headers: Record<string, string> = {};
    const sourceHeaders = requestInit?.headers;
    if (sourceHeaders instanceof Headers) {
      sourceHeaders.forEach((value, key) => {
        headers[key.toLowerCase()] = value;
      });
    } else if (Array.isArray(sourceHeaders)) {
      for (const [key, value] of sourceHeaders) headers[key.toLowerCase()] = value;
    } else if (sourceHeaders) {
      for (const [key, value] of Object.entries(sourceHeaders)) {
        if (typeof value === "string") headers[key.toLowerCase()] = value;
      }
    }
    const body = typeof requestInit?.body === "string" ? requestInit.body : null;
    const response = server.handle({
      method: (requestInit?.method ?? "GET").toUpperCase(),
      path: `${url.pathname}${url.search}`,
      headers,
      body,
    });
    const responseHeaders: Record<string, string> = {
      "Content-Type": "application/json",
      ...(response.headers ?? {}),
    };
    const responseBody = response.status === 204 ? null : JSON.stringify(response.body ?? null);
    return new Response(responseBody, { status: response.status, headers: responseHeaders });
  };
  return mockFetch as typeof fetch;
}

function cloneScope(scope: CollabScope): CollabScope {
  return {
    kind: scope.kind,
    tenant_id: scope.tenant_id,
    workspace_id: scope.workspace_id ?? null,
    project_id: scope.project_id ?? null,
  };
}

function cloneRoles(roles: CollabRequirementRole[]): CollabRequirementRole[] {
  return roles.map((role) => ({
    role: role.role,
    users: [...role.users],
    mode: role.mode ?? null,
  }));
}

function dedupeUsers(users: string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const user of users) {
    if (!user || seen.has(user)) continue;
    seen.add(user);
    out.push(user);
  }
  return out;
}

function headerValue(req: CollabMockRequest, name: string): string | undefined {
  const lower = name.toLowerCase();
  for (const [key, value] of Object.entries(req.headers ?? {})) {
    if (key.toLowerCase() === lower && typeof value === "string") return value;
  }
  return undefined;
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function createCollabMockServer(seed: CollabMockSeed): CollabMockServer {
  const tenantId = seed.tenantId;
  const workspaces = (seed.workspaces ?? []).map((ws) => ({
    id: ws.id,
    tenant_id: ws.tenant_id ?? tenantId,
    name: ws.name ?? ws.id,
  }));
  const projects = (seed.projects ?? []).map((project) => ({
    id: project.id,
    tenant_id: project.tenant_id ?? tenantId,
    workspace_id: project.workspace_id,
    title: project.title ?? project.id,
  }));
  const users = new Map<string, CollabMockUser>();
  for (const user of seed.users ?? []) users.set(user.id, { ...user });

  const createdAt = "2026-01-01T00:00:00Z";
  const resolveBlockedStyle = seed.resolve_blocked_style ?? "error";
  let caller: "admin" | "member" = seed.caller ?? "admin";
  let idCounter = 0;
  const newId = (): string => {
    idCounter += 1;
    return `d0000000-0000-4000-8000-${idCounter.toString(16).padStart(12, "0")}`;
  };

  let policyRev = seed.policy_rev ?? 1;
  const orgs: OrgRow[] = (seed.orgs ?? []).map((org) => ({
    id: org.id ?? newId(),
    name: org.name,
    scope: cloneScope(org.scope),
    rev: org.rev ?? 1,
    state: org.state ?? "active",
    created_at: createdAt,
    updated_at: createdAt,
  }));
  const members: MemberRow[] = (seed.members ?? []).map((member) => ({
    org: member.org,
    user: member.user,
    role: member.role,
    rank: member.rank ?? 0,
    primary: member.primary ?? false,
    created_at: createdAt,
    updated_at: createdAt,
  }));
  const bindings: BindingRow[] = (seed.bindings ?? []).map((binding) => ({
    id: binding.id ?? newId(),
    scope: cloneScope(binding.scope),
    org: binding.org,
    role: binding.role,
    mode: normalizeBindingMode(binding.mode) || "all",
    rev: binding.rev ?? 1,
    state: "active",
    created_at: createdAt,
    updated_at: createdAt,
  }));
  const requirements: RequirementRow[] = (seed.requirements ?? []).map((req) => ({
    id: req.id,
    scope: cloneScope(req.scope),
    rev: req.rev ?? 1,
    state: req.state ?? "active",
    title: req.title ?? "",
    roles: cloneRoles(req.roles ?? []),
    created_at: createdAt,
    updated_at: createdAt,
  }));
  const nominationSets = new Map<string, NominationSetRow>();
  const nominationKey = (requirementId: string, role: string): string =>
    `${requirementId}:${role.trim()}`;
  const getNominationSet = (requirementId: string, role: string): NominationSetRow => {
    const key = nominationKey(requirementId, role);
    const existing = nominationSets.get(key);
    if (existing) return existing;
    const created: NominationSetRow = { role: role.trim(), users: [], rev: 0 };
    nominationSets.set(key, created);
    return created;
  };
  for (const requirement of requirements) {
    for (const entry of requirement.roles) {
      const users = dedupeUsers(entry.users);
      nominationSets.set(nominationKey(requirement.id, entry.role), {
        role: entry.role,
        users,
        rev: users.length > 0 ? 1 : 0,
      });
    }
  }
  const exemptRules = seed.exempt ?? [];

  const idempotencyStore = new Map<string, IdempotencyEntry>();
  const cursors = new Map<string, CursorEntry>();
  let cursorCounter = 0;
  const callLog: CollabMockRequest[] = [];

  const scopeKey = (scope: CollabScope): string =>
    [scope.kind, scope.tenant_id, scope.workspace_id ?? "", scope.project_id ?? ""].join(":");

  const traceCounter = { value: 0 };
  const nextTraceId = (req: CollabMockRequest): string => {
    const provided = headerValue(req, "x-request-id");
    if (provided) return provided;
    traceCounter.value += 1;
    return `mock-trace-${traceCounter.value}`;
  };

  const errorBody = (
    code: string,
    message: string,
    traceId: string,
    field?: string,
  ): CollabMockResponse => {
    const retryable = code === "RATE_LIMIT" || code === "SYNC_UNAVAILABLE" || code === "INTERNAL";
    const statusByCode: Record<string, number> = {
      INVALID_FIELD: 400,
      UNAUTHENTICATED: 401,
      DENIED: 403,
      HUMAN_REQUIRED: 403,
      NOT_FOUND: 404,
      REV_CONFLICT: 409,
      KEY_REUSED: 409,
      HANDOVER_LOCKED: 409,
      BASELINE_REQUIRED: 409,
      MERGE_REQUIRED: 409,
      GATE_PENDING: 409,
      INVALID_EDGE: 422,
      SCOPE_MISMATCH: 422,
      ROLE_UNMAPPED: 422,
      ROLE_FORBIDDEN: 422,
      EVIDENCE_REQUIRED: 422,
      RATE_LIMIT: 429,
      SYNC_UNAVAILABLE: 503,
      INTERNAL: 500,
    };
    return {
      status: statusByCode[code] ?? 400,
      body: {
        code,
        message,
        ...(field ? { field } : {}),
        trace_id: traceId,
        retryable,
      },
    };
  };

  const okEnvelope = <T>(
    data: T,
    traceId: string,
    allowedActions: string[] = [],
    status = 200,
  ): CollabMockResponse => ({
    status,
    body: { data, allowed_actions: allowedActions, trace_id: traceId },
  });

  const listEnvelope = <T>(items: T[], nextCursor: string | null, traceId: string): CollabMockResponse => ({
    status: 200,
    body: { items, next_cursor: nextCursor, trace_id: traceId },
  });

  const orgView = (row: OrgRow): CollabOrg => ({
    id: row.id,
    name: row.name,
    scope: cloneScope(row.scope),
    rev: row.rev,
    state: row.state,
    created_at: row.created_at,
    updated_at: row.updated_at,
  });

  const memberView = (row: MemberRow): CollabOrgMember => ({
    // T-04a MemberView carries no display fields; the UI resolves names from
    // workspace members. Keep the mock equally lean so tests cover that path.
    user: row.user,
    user_id: row.user,
    name: "",
    email: "",
    role: row.role,
    rank: row.rank,
    primary: row.primary,
    created_at: row.created_at,
    updated_at: row.updated_at,
  });

  const bindingView = (row: BindingRow): CollabBinding => {
    return {
      id: row.id,
      scope: cloneScope(row.scope),
      org: row.org,
      role: row.role,
      mode: row.mode,
      rev: row.rev,
      state: row.state,
      created_at: row.created_at,
      updated_at: row.updated_at,
    };
  };

  const requirementView = (row: RequirementRow): CollabRequirement => ({
    id: row.id,
    scope: cloneScope(row.scope),
    rev: row.rev,
    state: row.state,
    title: row.title,
    roles: row.roles.map((entry) => {
      const set = nominationSets.get(nominationKey(row.id, entry.role));
      return {
        role: entry.role,
        users: set ? [...set.users] : [...entry.users],
        mode: entry.mode ?? null,
      };
    }),
    created_at: row.created_at,
    updated_at: row.updated_at,
  });

  const resolveView = (
    result: Omit<CollabResolveResult, "policy_rev" | "exempt_basis"> & { exempt_basis?: string | null },
  ): CollabResolveResult => ({
    exempt_basis: null,
    ...result,
    policy_rev: policyRev,
  });

  const isScopeOwned = (scope: CollabScope): boolean => {
    if (scope.tenant_id !== tenantId) return false;
    if (scope.kind === "tenant") return !scope.workspace_id && !scope.project_id;
    const workspace = workspaces.find((ws) => ws.id === scope.workspace_id);
    if (!workspace || workspace.tenant_id !== tenantId) return false;
    if (scope.kind === "workspace") return !scope.project_id;
    const project = projects.find((candidate) => candidate.id === scope.project_id);
    return Boolean(project && project.workspace_id === workspace.id && project.tenant_id === tenantId);
  };

  const parseScopeBody = (
    raw: unknown,
    traceId: string,
  ): { scope: CollabScope } | { response: CollabMockResponse } => {
    if (!isPlainObject(raw)) {
      return { response: errorBody("INVALID_FIELD", "scope must be an object", traceId, "scope") };
    }
    for (const key of Object.keys(raw)) {
      if (!["kind", "tenant_id", "workspace_id", "project_id"].includes(key)) {
        return {
          response: errorBody("INVALID_FIELD", `Unknown field scope.${key}`, traceId, `scope.${key}`),
        };
      }
    }
    const kind = raw.kind;
    if (kind !== "tenant" && kind !== "workspace" && kind !== "project") {
      return {
        response: errorBody(
          "INVALID_FIELD",
          "scope.kind must be tenant, workspace or project",
          traceId,
          "scope.kind",
        ),
      };
    }
    const tenant = typeof raw.tenant_id === "string" ? raw.tenant_id : "";
    if (!tenant) {
      return { response: errorBody("INVALID_FIELD", "scope.tenant_id is required", traceId, "scope.tenant_id") };
    }
    const ws = raw.workspace_id == null ? null : raw.workspace_id;
    const project = raw.project_id == null ? null : raw.project_id;
    if (ws !== null && typeof ws !== "string") {
      return {
        response: errorBody("INVALID_FIELD", "scope.workspace_id must be a string", traceId, "scope.workspace_id"),
      };
    }
    if (project !== null && typeof project !== "string") {
      return {
        response: errorBody("INVALID_FIELD", "scope.project_id must be a string", traceId, "scope.project_id"),
      };
    }
    if (kind === "tenant" && (ws || project)) {
      return {
        response: errorBody(
          "INVALID_FIELD",
          "Tenant scope must not include workspace_id or project_id",
          traceId,
          ws ? "scope.workspace_id" : "scope.project_id",
        ),
      };
    }
    if ((kind === "workspace" || kind === "project") && !ws) {
      return {
        response: errorBody("INVALID_FIELD", "scope.workspace_id is required", traceId, "scope.workspace_id"),
      };
    }
    if (kind === "project" && !project) {
      return { response: errorBody("INVALID_FIELD", "scope.project_id is required", traceId, "scope.project_id") };
    }
    if (kind === "workspace" && project) {
      return {
        response: errorBody(
          "INVALID_FIELD",
          "Workspace scope must not include project_id",
          traceId,
          "scope.project_id",
        ),
      };
    }
    const scope: CollabScope = {
      kind,
      tenant_id: tenant,
      workspace_id: kind === "tenant" ? null : ws,
      project_id: kind === "project" ? project : null,
    };
    if (!isScopeOwned(scope)) {
      const field = scope.kind === "project" ? "scope.project_id" : scope.kind === "workspace" ? "scope.workspace_id" : "scope.tenant_id";
      return {
        response: errorBody("SCOPE_MISMATCH", "Scope does not belong to the caller tenant", traceId, field),
      };
    }
    return { scope };
  };

  const parseScopeQuery = (
    query: URLSearchParams,
    traceId: string,
  ): { scope: CollabScope } | { response: CollabMockResponse } => {
    const allowed = new Set([
      "scope_kind",
      "tenant_id",
      "workspace_id",
      "project_id",
      "cursor",
      "limit",
      "state",
      "role",
      "org",
    ]);
    for (const key of query.keys()) {
      if (!allowed.has(key)) {
        return { response: errorBody("INVALID_FIELD", `Unknown query parameter ${key}`, traceId, key) };
      }
    }
    const kind = query.get("scope_kind") ?? "tenant";
    if (kind !== "tenant" && kind !== "workspace" && kind !== "project") {
      return {
        response: errorBody("INVALID_FIELD", "scope_kind must be tenant, workspace or project", traceId, "scope_kind"),
      };
    }
    const tenant = query.get("tenant_id") ?? tenantId;
    if (!tenant) {
      return { response: errorBody("INVALID_FIELD", "tenant_id is required", traceId, "tenant_id") };
    }
    const ws = query.get("workspace_id");
    const project = query.get("project_id");
    if ((kind === "workspace" || kind === "project") && !ws) {
      return { response: errorBody("INVALID_FIELD", "workspace_id is required", traceId, "workspace_id") };
    }
    if (kind === "project" && !project) {
      return { response: errorBody("INVALID_FIELD", "project_id is required", traceId, "project_id") };
    }
    if (kind === "tenant" && (ws || project)) {
      return {
        response: errorBody(
          "INVALID_FIELD",
          "Tenant scope must not include workspace_id or project_id",
          traceId,
          ws ? "workspace_id" : "project_id",
        ),
      };
    }
    if (kind === "workspace" && project) {
      return { response: errorBody("INVALID_FIELD", "Workspace scope must not include project_id", traceId, "project_id") };
    }
    const scope: CollabScope = {
      kind,
      tenant_id: tenant,
      workspace_id: kind === "tenant" ? null : ws,
      project_id: kind === "project" ? project : null,
    };
    if (!isScopeOwned(scope)) {
      return { response: errorBody("SCOPE_MISMATCH", "Scope does not belong to the caller tenant", traceId) };
    }
    return { scope };
  };

  const parseBody = (
    req: CollabMockRequest,
    traceId: string,
  ): { body: Record<string, unknown> } | { response: CollabMockResponse } => {
    if (req.body == null || req.body === "") return { body: {} };
    let parsed: unknown;
    try {
      parsed = JSON.parse(req.body);
    } catch {
      return { response: errorBody("INVALID_FIELD", "Request body must be valid JSON", traceId) };
    }
    if (!isPlainObject(parsed)) {
      return { response: errorBody("INVALID_FIELD", "Request body must be a JSON object", traceId) };
    }
    return { body: parsed };
  };

  const rejectUnknownFields = (
    body: Record<string, unknown>,
    allowed: string[],
    traceId: string,
  ): CollabMockResponse | null => {
    for (const key of Object.keys(body)) {
      if (!allowed.includes(key)) {
        return errorBody("INVALID_FIELD", `Unknown field ${key}`, traceId, key);
      }
    }
    return null;
  };

  const requireIfMatch = (
    req: CollabMockRequest,
    currentRev: number,
    traceId: string,
  ): CollabMockResponse | null => {
    const raw = headerValue(req, "if-match");
    if (raw === undefined || raw.trim() === "") {
      return errorBody("INVALID_FIELD", "If-Match is required", traceId, "If-Match");
    }
    if (!/^\d+$/.test(raw.trim())) {
      return errorBody("INVALID_FIELD", "If-Match must be a current integer rev", traceId, "If-Match");
    }
    if (Number(raw.trim()) !== currentRev) {
      return errorBody("REV_CONFLICT", "Resource rev does not match If-Match", traceId, "If-Match");
    }
    return null;
  };

  const paginate = <T>(
    items: T[],
    query: URLSearchParams,
    fingerprint: string,
    traceId: string,
  ): { items: T[]; nextCursor: string | null } | { response: CollabMockResponse } => {
    const limitRaw = query.get("limit");
    let limit = 50;
    if (limitRaw !== null) {
      if (!/^\d+$/.test(limitRaw) || Number(limitRaw) < 1 || Number(limitRaw) > 500) {
        return { response: errorBody("INVALID_FIELD", "limit must be between 1 and 500", traceId, "limit") };
      }
      limit = Number(limitRaw);
    }
    const cursorRaw = query.get("cursor");
    let offset = 0;
    if (cursorRaw) {
      const entry = cursors.get(cursorRaw);
      if (!entry || entry.fingerprint !== fingerprint) {
        return {
          response: errorBody("INVALID_FIELD", "cursor does not match the current query", traceId, "cursor"),
        };
      }
      offset = entry.offset;
    }
    const slice = items.slice(offset, offset + limit);
    let nextCursor: string | null = null;
    if (offset + limit < items.length) {
      cursorCounter += 1;
      nextCursor = `cur_${cursorCounter}`;
      cursors.set(nextCursor, { fingerprint, offset: offset + limit });
    }
    return { items: slice, nextCursor };
  };

  // T-04a people handlers return an empty allowed_actions array; management
  // affordances stay visible and authority is enforced by the server.
  const noAllowedActions = (): string[] => [];

  const requireWrite = (traceId: string): CollabMockResponse | null =>
    caller === "admin" ? null : errorBody("DENIED", "Caller lacks the required collab permission", traceId);

  const scopeCovers = (requested: CollabScope, target: CollabScope): boolean => {
    if (requested.tenant_id !== target.tenant_id) return false;
    if (requested.kind === "tenant") return true;
    if (requested.workspace_id !== target.workspace_id) return false;
    if (requested.kind === "workspace") return true;
    return requested.project_id === target.project_id;
  };

  const scopeChain = (scope: CollabScope): CollabScope[] => {
    const chain: CollabScope[] = [cloneScope(scope)];
    if (scope.kind === "project" && scope.workspace_id) {
      chain.push({ kind: "workspace", tenant_id: scope.tenant_id, workspace_id: scope.workspace_id, project_id: null });
    }
    if (scope.kind !== "tenant") {
      chain.push({ kind: "tenant", tenant_id: scope.tenant_id, workspace_id: null, project_id: null });
    }
    return chain;
  };

  const isUserForbidden = (userId: string, role: string, scope: CollabScope): boolean => {
    if (users.size === 0) return false;
    const user = users.get(userId);
    if (!user) return true;
    if (user.allowed_roles && !user.allowed_roles.includes(role)) return true;
    if (user.allowed_scopes) {
      const key = scopeKey(scope);
      if (!user.allowed_scopes.includes("*") && !user.allowed_scopes.includes(key)) return true;
    }
    return false;
  };

  const handleResolve = (req: CollabMockRequest, query: URLSearchParams, traceId: string): CollabMockResponse => {
    // Read-only POST: ignore Idempotency-Key and If-Match even when supplied.
    void query;
    const parsedBody = parseBody(req, traceId);
    if ("response" in parsedBody) return parsedBody.response;
    const body = parsedBody.body;
    const unknown = rejectUnknownFields(body, ["scope", "req", "stage", "role", "executors"], traceId);
    if (unknown) return unknown;
    const parsedScope = parseScopeBody(body.scope, traceId);
    if ("response" in parsedScope) return parsedScope.response;
    const scope = parsedScope.scope;
    const reqId = typeof body.req === "string" ? body.req : "";
    if (!reqId) return errorBody("INVALID_FIELD", "req is required", traceId, "req");
    const stage = typeof body.stage === "string" ? body.stage.trim() : "";
    if (!stage) return errorBody("INVALID_FIELD", "stage is required", traceId, "stage");
    const role = typeof body.role === "string" ? body.role.trim() : "";
    if (!role) return errorBody("INVALID_FIELD", "role is required", traceId, "role");
    let executors: string[] = [];
    if (body.executors !== undefined) {
      if (!Array.isArray(body.executors) || body.executors.some((entry) => typeof entry !== "string")) {
        return errorBody("INVALID_FIELD", "executors must be an array of user ids", traceId, "executors");
      }
      executors = body.executors as string[];
    }
    const requirement = requirements.find((candidate) => candidate.id === reqId);
    if (!requirement) return errorBody("NOT_FOUND", "Requirement not found", traceId, "req");
    // T-04a requires the exact requirement scope; broader parent scopes are rejected.
    if (!collabScopesEqual(scope, requirement.scope)) {
      return errorBody("SCOPE_MISMATCH", "Request scope does not match the requirement scope", traceId, "scope");
    }

    const exemptRule = exemptRules.find(
      (rule) => rule.stage === stage && (!rule.role || rule.role === role),
    );
    if (exemptRule) {
      return okEnvelope(
        resolveView({
          users: [],
          source: "exempt",
          mode: "all",
          blocked_reason: null,
          exempt: true,
          allow_basis: "exempt",
        }),
        traceId,
      );
    }

    let candidates: string[] = [];
    let source: string | null = null;
    let resolver: "executors" | "nomination" | "binding" | null = null;
    let mode: string | null = null;
    let permissionScope: CollabScope = requirement.scope;
    let bindingOrgId: string | null = null;

    if (executors.length > 0) {
      candidates = dedupeUsers(executors);
      source = "requirement";
      resolver = "executors";
      mode = "all";
    } else {
      const nomination = nominationSets.get(nominationKey(requirement.id, role));
      if (nomination && nomination.users.length > 0) {
        candidates = dedupeUsers(nomination.users);
        source = "requirement";
        resolver = "nomination";
        mode = "all";
      } else {
        for (const level of scopeChain(scope)) {
          const binding = bindings.find(
            (candidate) =>
              candidate.state === "active" &&
              candidate.role === role &&
              collabScopesEqual(candidate.scope, level),
          );
          if (!binding) continue;
          source = level.kind;
          resolver = "binding";
          permissionScope = level;
          bindingOrgId = binding.org;
          const org = orgs.find((candidate) => candidate.id === binding.org);
          if (org && org.state !== "archived") {
            const rows = members
              .map((row, index) => ({ row, index }))
              .filter(({ row }) => row.org === org.id && row.role === role)
              .sort((a, b) => {
                if (a.row.primary !== b.row.primary) return a.row.primary ? -1 : 1;
                if (a.row.rank !== b.row.rank) return a.row.rank - b.row.rank;
                return a.index - b.index;
              });
            candidates = dedupeUsers(rows.map(({ row }) => row.user));
          }
          mode = normalizeBindingMode(binding.mode) || "all";
          break;
        }
      }
    }

    if (!resolver || candidates.length === 0) {
      if (resolveBlockedStyle === "data") {
        return okEnvelope(
          resolveView({
            users: [],
            source,
            mode,
            blocked_reason: "ROLE_UNMAPPED",
            exempt: false,
            allow_basis: "blocked",
          }),
          traceId,
        );
      }
      return errorBody("ROLE_UNMAPPED", "角色未分配：no resolvable assignee for role", traceId, "role");
    }

    if (mode === "primary") {
      let selected: string[] = [];
      if (resolver === "binding") {
        selected = dedupeUsers(
          members
            .filter((row) => row.org === bindingOrgId && row.role === role && row.primary)
            .map((row) => row.user),
        );
      } else if (candidates.length === 1) {
        selected = candidates;
      }
      if (selected.length !== 1) {
        if (resolveBlockedStyle === "data") {
          return okEnvelope(
            resolveView({
              users: [],
              source,
              mode,
              blocked_reason: "ROLE_UNMAPPED",
              exempt: false,
              allow_basis: "blocked",
            }),
            traceId,
          );
        }
        return errorBody("ROLE_UNMAPPED", "角色未分配：主负责人未唯一指定", traceId, "role");
      }
      candidates = selected;
    }

    const forbidden = candidates.filter((userId) => isUserForbidden(userId, role, permissionScope));
    if (forbidden.length > 0) {
      if (resolveBlockedStyle === "data") {
        return okEnvelope(
          resolveView({
            users: [],
            source,
            mode,
            blocked_reason: "ROLE_FORBIDDEN",
            exempt: false,
            allow_basis: "blocked",
          }),
          traceId,
        );
      }
      return errorBody("ROLE_FORBIDDEN", "候选人员无权限", traceId, "role");
    }

    return okEnvelope(
      resolveView({
        users: candidates,
        source,
        mode,
        blocked_reason: null,
        exempt: false,
        allow_basis: "resolved",
      }),
      traceId,
    );
  };

  const normalizeStateFilter = (raw: string | null, traceId: string): string | CollabMockResponse => {
    const value = (raw ?? "").trim().toLowerCase();
    if (!value) return "active";
    if (value !== "active" && value !== "archived" && value !== "all") {
      return errorBody("INVALID_FIELD", "state must be active, archived or all", traceId, "state");
    }
    return value;
  };

  const dispatchRead = (
    _req: CollabMockRequest,
    rel: string,
    query: URLSearchParams,
    traceId: string,
  ): CollabMockResponse => {
    if (rel === "/orgs") {
      const parsedScope = parseScopeQuery(query, traceId);
      if ("response" in parsedScope) return parsedScope.response;
      const scope = parsedScope.scope;
      const state = normalizeStateFilter(query.get("state"), traceId);
      if (typeof state !== "string") return state;
      const rows = orgs.filter(
        (org) =>
          collabScopesEqual(org.scope, scope) &&
          (state === "all" || org.state === state),
      );
      const page = paginate(rows, query, `orgs|${scopeKey(scope)}|${state}|${tenantId}`, traceId);
      if ("response" in page) return page.response;
      return listEnvelope(page.items.map(orgView), page.nextCursor, traceId);
    }
    if (rel === "/bindings") {
      const parsedScope = parseScopeQuery(query, traceId);
      if ("response" in parsedScope) return parsedScope.response;
      const scope = parsedScope.scope;
      const state = normalizeStateFilter(query.get("state"), traceId);
      if (typeof state !== "string") return state;
      const roleFilter = query.get("role")?.trim() ?? "";
      const orgFilter = query.get("org")?.trim() ?? "";
      const rows = bindings.filter(
        (binding) =>
          collabScopesEqual(binding.scope, scope) &&
          (state === "all" || binding.state === state) &&
          (!roleFilter || binding.role === roleFilter) &&
          (!orgFilter || binding.org === orgFilter),
      );
      const page = paginate(
        rows,
        query,
        `bindings|${scopeKey(scope)}|${state}|${roleFilter}|${orgFilter}|${tenantId}`,
        traceId,
      );
      if ("response" in page) return page.response;
      return listEnvelope(page.items.map(bindingView), page.nextCursor, traceId);
    }
    const orgMatch = /^\/orgs\/([^/]+)$/.exec(rel);
    if (orgMatch) {
      const orgId = decodeURIComponent(orgMatch[1] ?? "");
      const org = orgs.find((candidate) => candidate.id === orgId);
      if (!org) return errorBody("NOT_FOUND", "Organization not found", traceId);
      return okEnvelope(orgView(org), traceId, noAllowedActions());
    }
    const membersMatch = /^\/orgs\/([^/]+)\/members$/.exec(rel);
    if (membersMatch) {
      const orgId = decodeURIComponent(membersMatch[1] ?? "");
      const org = orgs.find((candidate) => candidate.id === orgId);
      if (!org) return errorBody("NOT_FOUND", "Organization not found", traceId);
      for (const key of query.keys()) {
        if (key !== "cursor" && key !== "limit" && key !== "role") {
          return errorBody("INVALID_FIELD", `Unknown query parameter ${key}`, traceId, key);
        }
      }
      const roleFilter = query.get("role")?.trim() ?? "";
      const rows = members.filter(
        (row) => row.org === org.id && (!roleFilter || row.role === roleFilter),
      );
      const page = paginate(rows, query, `members|${org.id}|${roleFilter}|${scopeKey(org.scope)}`, traceId);
      if ("response" in page) return page.response;
      return listEnvelope(page.items.map(memberView), page.nextCursor, traceId);
    }
    const nominationMatch = /^\/requirements\/([^/]+)\/nominations\/([^/]+)$/.exec(rel);
    if (nominationMatch) {
      const requirementId = decodeURIComponent(nominationMatch[1] ?? "");
      const role = decodeURIComponent(nominationMatch[2] ?? "").trim();
      const requirement = requirements.find((candidate) => candidate.id === requirementId);
      if (!requirement) return errorBody("NOT_FOUND", "Requirement not found", traceId);
      if (!role) return errorBody("INVALID_FIELD", "role is required", traceId, "role");
      const set = getNominationSet(requirementId, role);
      return okEnvelope({ role: set.role, users: [...set.users], rev: set.rev }, traceId, noAllowedActions());
    }
    const bindingMatch = /^\/bindings\/([^/]+)$/.exec(rel);
    if (bindingMatch) {
      const bindingId = decodeURIComponent(bindingMatch[1] ?? "");
      const binding = bindings.find((candidate) => candidate.id === bindingId);
      if (!binding) return errorBody("NOT_FOUND", "Binding not found", traceId);
      return okEnvelope(bindingView(binding), traceId, noAllowedActions());
    }
    const requirementMatch = /^\/requirements\/([^/]+)$/.exec(rel);
    if (requirementMatch) {
      const requirementId = decodeURIComponent(requirementMatch[1] ?? "");
      const requirement = requirements.find((candidate) => candidate.id === requirementId);
      if (!requirement) return errorBody("NOT_FOUND", "Requirement not found", traceId);
      return okEnvelope(requirementView(requirement), traceId, noAllowedActions());
    }
    return errorBody("NOT_FOUND", "Endpoint not found", traceId);
  };

  const dispatchWrite = (
    req: CollabMockRequest,
    rel: string,
    query: URLSearchParams,
    traceId: string,
  ): CollabMockResponse => {
    const bodyParsed = parseBody(req, traceId);
    if ("response" in bodyParsed) return bodyParsed.response;
    const body = bodyParsed.body;

    if (rel === "/orgs") {
      const denied = requireWrite(traceId);
      if (denied) return denied;
      const unknown = rejectUnknownFields(body, ["name", "scope"], traceId);
      if (unknown) return unknown;
      const name = typeof body.name === "string" ? body.name.trim() : "";
      if (!name) return errorBody("INVALID_FIELD", "name is required", traceId, "name");
      const parsedScope = parseScopeBody(body.scope, traceId);
      if ("response" in parsedScope) return parsedScope.response;
      const row: OrgRow = {
        id: newId(),
        name,
        scope: parsedScope.scope,
        rev: 1,
        state: "active",
        created_at: createdAt,
        updated_at: createdAt,
      };
      orgs.push(row);
      policyRev += 1;
      return okEnvelope(orgView(row), traceId, noAllowedActions(), 201);
    }

    const orgMatch = /^\/orgs\/([^/]+)$/.exec(rel);
    if (orgMatch) {
      const denied = requireWrite(traceId);
      if (denied) return denied;
      const orgId = decodeURIComponent(orgMatch[1] ?? "");
      const org = orgs.find((candidate) => candidate.id === orgId);
      if (!org) return errorBody("NOT_FOUND", "Organization not found", traceId);
      const conflict = requireIfMatch(req, org.rev, traceId);
      if (conflict) return conflict;
      if (req.method === "PATCH") {
        const unknown = rejectUnknownFields(body, ["name"], traceId);
        if (unknown) return unknown;
        const name = typeof body.name === "string" ? body.name.trim() : "";
        if (!name) return errorBody("INVALID_FIELD", "name is required", traceId, "name");
        org.name = name;
        org.rev += 1;
        org.updated_at = createdAt;
        policyRev += 1;
        return okEnvelope(orgView(org), traceId, noAllowedActions());
      }
      if (req.method === "DELETE") {
        org.state = "archived";
        org.rev += 1;
        org.updated_at = createdAt;
        policyRev += 1;
        return okEnvelope(orgView(org), traceId);
      }
      return errorBody("NOT_FOUND", "Endpoint not found", traceId);
    }

    const membersMatch = /^\/orgs\/([^/]+)\/members$/.exec(rel);
    if (membersMatch && req.method === "POST") {
      const denied = requireWrite(traceId);
      if (denied) return denied;
      const orgId = decodeURIComponent(membersMatch[1] ?? "");
      const org = orgs.find((candidate) => candidate.id === orgId);
      if (!org) return errorBody("NOT_FOUND", "Organization not found", traceId);
      const conflict = requireIfMatch(req, org.rev, traceId);
      if (conflict) return conflict;
      const unknown = rejectUnknownFields(body, ["user", "role", "rank", "primary"], traceId);
      if (unknown) return unknown;
      const user = typeof body.user === "string" ? body.user : "";
      if (!user) return errorBody("INVALID_FIELD", "user is required", traceId, "user");
      if (users.size > 0 && !users.has(user)) {
        return errorBody("INVALID_FIELD", "user does not exist in unified users", traceId, "user");
      }
      const role = typeof body.role === "string" ? body.role.trim() : "";
      if (!role) return errorBody("INVALID_FIELD", "role is required", traceId, "role");
      let rank = 0;
      if (body.rank !== undefined) {
        if (typeof body.rank !== "number" || !Number.isInteger(body.rank) || body.rank < 0) {
          return errorBody("INVALID_FIELD", "rank must be a non-negative integer", traceId, "rank");
        }
        rank = body.rank;
      }
      let primary = false;
      if (body.primary !== undefined) {
        if (typeof body.primary !== "boolean") {
          return errorBody("INVALID_FIELD", "primary must be a boolean", traceId, "primary");
        }
        primary = body.primary;
      }
      if (members.some((row) => row.org === org.id && row.user === user && row.role === role)) {
        return errorBody("INVALID_FIELD", "Member already holds this role", traceId, "role");
      }
      if (primary && members.some((row) => row.org === org.id && row.role === role && row.primary)) {
        return errorBody("INVALID_FIELD", "another member is already primary for this role", traceId, "primary");
      }
      const row: MemberRow = {
        org: org.id,
        user,
        role,
        rank,
        primary,
        created_at: createdAt,
        updated_at: createdAt,
      };
      members.push(row);
      org.rev += 1;
      policyRev += 1;
      return okEnvelope(memberView(row), traceId, noAllowedActions(), 201);
    }

    const memberMatch = /^\/orgs\/([^/]+)\/members\/([^/]+)$/.exec(rel);
    if (memberMatch) {
      const denied = requireWrite(traceId);
      if (denied) return denied;
      const orgId = decodeURIComponent(memberMatch[1] ?? "");
      const userId = decodeURIComponent(memberMatch[2] ?? "");
      const org = orgs.find((candidate) => candidate.id === orgId);
      if (!org) return errorBody("NOT_FOUND", "Organization not found", traceId);
      const conflict = requireIfMatch(req, org.rev, traceId);
      if (conflict) return conflict;
      const rows = members.filter((row) => row.org === org.id && row.user === userId);
      if (rows.length === 0) return errorBody("NOT_FOUND", "Organization member not found", traceId);
      const roleQuery = (query.get("role") ?? "").trim();
      let target: MemberRow | undefined;
      if (roleQuery) {
        target = rows.find((row) => row.role === roleQuery);
        if (!target) return errorBody("NOT_FOUND", "Organization member not found", traceId);
      } else {
        if (rows.length > 1) {
          return errorBody("INVALID_FIELD", "role is required to select one of multiple member roles", traceId, "role");
        }
        target = rows[0];
      }
      if (!target) return errorBody("NOT_FOUND", "Organization member not found", traceId);
      if (req.method === "DELETE") {
        const index = members.indexOf(target);
        if (index >= 0) members.splice(index, 1);
        org.rev += 1;
        policyRev += 1;
        return okEnvelope(orgView(org), traceId, noAllowedActions());
      }
      if (req.method === "PATCH") {
        const unknown = rejectUnknownFields(body, ["role", "rank", "primary"], traceId);
        if (unknown) return unknown;
        if (body.role !== undefined) {
          const nextRole = typeof body.role === "string" ? body.role.trim() : "";
          if (!nextRole) {
            return errorBody("INVALID_FIELD", "role must be a non-empty string", traceId, "role");
          }
          if (nextRole !== target.role) {
            if (members.some((row) => row.org === org.id && row.user === userId && row.role === nextRole)) {
              return errorBody("INVALID_FIELD", "Member already holds this role", traceId, "role");
            }
            target.role = nextRole;
          }
        }
        if (body.rank !== undefined) {
          if (typeof body.rank !== "number" || !Number.isInteger(body.rank) || body.rank < 0) {
            return errorBody("INVALID_FIELD", "rank must be a non-negative integer", traceId, "rank");
          }
          target.rank = body.rank;
        }
        if (body.primary !== undefined) {
          if (typeof body.primary !== "boolean") {
            return errorBody("INVALID_FIELD", "primary must be a boolean", traceId, "primary");
          }
          if (
            body.primary &&
            members.some(
              (row) => row !== target && row.org === org.id && row.role === target.role && row.primary,
            )
          ) {
            return errorBody("INVALID_FIELD", "another member is already primary for this role", traceId, "primary");
          }
          target.primary = body.primary;
        }
        target.updated_at = createdAt;
        org.rev += 1;
        policyRev += 1;
        return okEnvelope(memberView(target), traceId, noAllowedActions());
      }
      return errorBody("NOT_FOUND", "Endpoint not found", traceId);
    }

    if (rel === "/bindings") {
      const denied = requireWrite(traceId);
      if (denied) return denied;
      const unknown = rejectUnknownFields(body, ["scope", "org", "role", "mode"], traceId);
      if (unknown) return unknown;
      const parsedScope = parseScopeBody(body.scope, traceId);
      if ("response" in parsedScope) return parsedScope.response;
      const orgId = typeof body.org === "string" ? body.org : "";
      if (!orgId) return errorBody("INVALID_FIELD", "org is required", traceId, "org");
      const org = orgs.find((candidate) => candidate.id === orgId);
      if (!org) return errorBody("INVALID_FIELD", "org does not exist", traceId, "org");
      if (org.state === "archived") {
        return errorBody("INVALID_FIELD", "org is archived", traceId, "org");
      }
      const scope = parsedScope.scope;
      if (org.scope.tenant_id !== scope.tenant_id) {
        return errorBody("SCOPE_MISMATCH", "Organization belongs to another tenant", traceId, "org");
      }
      // Binding scope must be within the organization scope (org scope covers it).
      if (!scopeCovers(org.scope, scope)) {
        return errorBody("SCOPE_MISMATCH", "binding scope must be within the organization scope", traceId, "org");
      }
      const role = typeof body.role === "string" ? body.role.trim() : "";
      if (!role) return errorBody("INVALID_FIELD", "role is required", traceId, "role");
      const mode = typeof body.mode === "string" ? normalizeBindingMode(body.mode) : "";
      if (!(COLLAB_BINDING_MODES as readonly string[]).includes(mode)) {
        return errorBody("INVALID_FIELD", "mode must be primary, all, any or sequential", traceId, "mode");
      }
      const row: BindingRow = {
        id: newId(),
        scope,
        org: org.id,
        role,
        mode,
        rev: 1,
        state: "active",
        created_at: createdAt,
        updated_at: createdAt,
      };
      bindings.push(row);
      policyRev += 1;
      return okEnvelope(bindingView(row), traceId, noAllowedActions(), 201);
    }

    const bindingMatch = /^\/bindings\/([^/]+)$/.exec(rel);
    if (bindingMatch) {
      const denied = requireWrite(traceId);
      if (denied) return denied;
      const bindingId = decodeURIComponent(bindingMatch[1] ?? "");
      const binding = bindings.find((candidate) => candidate.id === bindingId);
      if (!binding) return errorBody("NOT_FOUND", "Binding not found", traceId);
      const conflict = requireIfMatch(req, binding.rev, traceId);
      if (conflict) return conflict;
      if (req.method === "PATCH") {
        const unknown = rejectUnknownFields(body, ["role", "mode"], traceId);
        if (unknown) return unknown;
        if (body.role !== undefined) {
          const role = typeof body.role === "string" ? body.role.trim() : "";
          if (!role) return errorBody("INVALID_FIELD", "role must be a non-empty string", traceId, "role");
          binding.role = role;
        }
        if (body.mode !== undefined) {
          const mode = typeof body.mode === "string" ? normalizeBindingMode(body.mode) : "";
          if (!(COLLAB_BINDING_MODES as readonly string[]).includes(mode)) {
            return errorBody("INVALID_FIELD", "mode must be primary, all, any or sequential", traceId, "mode");
          }
          binding.mode = mode;
        }
        if (body.role === undefined && body.mode === undefined) {
          return errorBody("INVALID_FIELD", "At least one of role or mode is required", traceId);
        }
        binding.rev += 1;
        binding.updated_at = createdAt;
        policyRev += 1;
        return okEnvelope(bindingView(binding), traceId, noAllowedActions());
      }
      if (req.method === "DELETE") {
        binding.state = "archived";
        binding.rev += 1;
        binding.updated_at = createdAt;
        policyRev += 1;
        return okEnvelope(bindingView(binding), traceId);
      }
      return errorBody("NOT_FOUND", "Endpoint not found", traceId);
    }

    const nominationMatch = /^\/requirements\/([^/]+)\/nominations\/([^/]+)$/.exec(rel);
    if (nominationMatch && req.method === "PUT") {
      const denied = requireWrite(traceId);
      if (denied) return denied;
      const requirementId = decodeURIComponent(nominationMatch[1] ?? "");
      const role = decodeURIComponent(nominationMatch[2] ?? "").trim();
      const requirement = requirements.find((candidate) => candidate.id === requirementId);
      if (!requirement) return errorBody("NOT_FOUND", "Requirement not found", traceId);
      if (!role) return errorBody("INVALID_FIELD", "role is required", traceId, "role");
      const set = getNominationSet(requirementId, role);
      const conflict = requireIfMatch(req, set.rev, traceId);
      if (conflict) return conflict;
      const unknown = rejectUnknownFields(body, ["users"], traceId);
      if (unknown) return unknown;
      if (!Array.isArray(body.users) || body.users.some((entry) => typeof entry !== "string")) {
        return errorBody("INVALID_FIELD", "users must be an array of user ids", traceId, "users");
      }
      const userIds = dedupeUsers(body.users as string[]);
      if (users.size > 0) {
        for (const userId of userIds) {
          if (!users.has(userId)) {
            return errorBody("INVALID_FIELD", "users contains an unknown user", traceId, "users");
          }
        }
      }
      set.users = userIds;
      set.rev += 1;
      const entry = requirement.roles.find((candidate) => candidate.role === role);
      if (entry) {
        entry.users = [...userIds];
      } else {
        requirement.roles.push({ role, users: [...userIds], mode: null });
      }
      requirement.updated_at = createdAt;
      policyRev += 1;
      return okEnvelope({ role, users: [...userIds], rev: set.rev }, traceId, noAllowedActions());
    }

    return errorBody("NOT_FOUND", "Endpoint not found", traceId);
  };

  const handlePlatformFallback = (
    req: CollabMockRequest,
    pathname: string,
    traceId: string,
  ): CollabMockResponse | null => {
    const method = (req.method ?? "GET").toUpperCase();
    if (method === "GET") {
      const membersMatch = /^\/api\/workspaces\/([^/]+)\/members$/.exec(pathname);
      if (membersMatch) {
        const workspaceId = decodeURIComponent(membersMatch[1] ?? "");
        const list = Array.from(users.values()).map((user, index) => ({
          id: `m-${index + 1}`,
          workspace_id: workspaceId,
          user_id: user.id,
          name: user.name ?? "",
          email: user.email ?? "",
          avatar_url: null,
          role: "member",
          created_at: createdAt,
          updated_at: createdAt,
        }));
        return { status: 200, body: list };
      }
      if (pathname === "/api/projects") {
        const projectList = projects.map((project) => ({
          id: project.id,
          title: project.title,
          description: null,
          icon: null,
          status: "planned",
          priority: "none",
          lead_type: null,
          lead_id: null,
          workspace_id: project.workspace_id,
          created_at: createdAt,
          updated_at: createdAt,
        }));
        return { status: 200, body: { projects: projectList, total: projectList.length } };
      }
    }
    void traceId;
    return null;
  };

  const handle = (req: CollabMockRequest): CollabMockResponse => {
    const traceId = nextTraceId(req);
    const url = new URL(req.path, "http://collab.mock");
    const pathname = url.pathname;
    const query = url.searchParams;
    const method = (req.method ?? "GET").toUpperCase();
    callLog.push({
      method,
      path: req.path,
      headers: { ...(req.headers ?? {}) },
      body: req.body ?? null,
    });

    if (!pathname.startsWith(COLLAB_BASE_PATH)) {
      const fallback = handlePlatformFallback(req, pathname, traceId);
      if (fallback) return fallback;
      return errorBody("NOT_FOUND", "Endpoint not found", traceId);
    }

    const tenantHint = headerValue(req, "x-tenant-id");
    if (tenantHint && tenantHint !== tenantId) {
      return errorBody("NOT_FOUND", "Tenant not found", traceId);
    }

    const rel = pathname.slice(COLLAB_BASE_PATH.length) || "/";

    if (method === "POST" && rel === "/resolve") {
      return handleResolve(req, query, traceId);
    }

    if (method === "GET") {
      return dispatchRead(req, rel, query, traceId);
    }

    // All remaining routes are writes: every write requires Idempotency-Key.
    const idemKey = headerValue(req, "idempotency-key");
    if (!idemKey || idemKey.length < 1 || idemKey.length > 255) {
      return errorBody("INVALID_FIELD", "Idempotency-Key is required", traceId, "Idempotency-Key");
    }
    const fingerprint = `${method} ${rel}${url.search} ${req.body ?? ""}`;
    const stored = idempotencyStore.get(idemKey);
    if (stored) {
      if (stored.fingerprint !== fingerprint) {
        return errorBody(
          "KEY_REUSED",
          "Idempotency-Key was reused with a different request",
          traceId,
          "Idempotency-Key",
        );
      }
      return {
        status: stored.response.status,
        body: stored.response.body == null ? null : JSON.parse(JSON.stringify(stored.response.body)),
        headers: { ...(stored.response.headers ?? {}), "Idempotent-Replayed": "true" },
      };
    }
    const response = dispatchWrite(req, rel, query, traceId);
    if (response.status >= 200 && response.status < 300) {
      idempotencyStore.set(idemKey, {
        fingerprint,
        response: {
          status: response.status,
          body: response.body == null ? null : JSON.parse(JSON.stringify(response.body)),
          headers: { ...(response.headers ?? {}) },
        },
      });
    }
    return response;
  };

  return {
    handle,
    calls: () => callLog.map((entry) => ({ ...entry, headers: { ...(entry.headers ?? {}) } })),
    resetCalls: () => {
      callLog.length = 0;
    },
    setCaller: (role) => {
      caller = role;
    },
    getCaller: () => caller,
    scopeKey,
    snapshot: () => ({
      orgs: orgs.map((row) => ({ ...row, scope: cloneScope(row.scope) })),
      members: members.map((row) => ({ ...row })),
      bindings: bindings.map((row) => ({ ...row, scope: cloneScope(row.scope) })),
      requirements: requirements.map((row) => ({
        ...row,
        scope: cloneScope(row.scope),
        roles: cloneRoles(row.roles),
      })),
      nominations: Array.from(nominationSets.values()).map((row) => ({
        ...row,
        users: [...row.users],
      })),
      users: Array.from(users.values()).map((user) => ({ ...user })),
      policy_rev: policyRev,
    }),
  };
}
