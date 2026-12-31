import { queryOptions } from "@tanstack/react-query";
import { z } from "zod";

import { api } from "../api";
import { ApiError } from "../api/errors";
import { parseWithFallback } from "../api/schema";
import { tenantApi } from "../tenant/api";

/**
 * Shared data layer for the collab picker controls.
 *
 * Every list endpoint is called through the shared `ApiClient` so auth,
 * tenant/workspace scoping and error envelopes stay identical across web and
 * desktop. Payloads are parsed with lenient Zod schemas before mapping to
 * picker options; unknown fields are tolerated and malformed items degrade to
 * an empty page instead of crashing the picker.
 */

export const PICKER_KINDS = [
  "requirement",
  "epic",
  "story",
  "iteration",
  "release",
  "solution",
  "baseline",
  "change",
  "template",
  "org",
  "binding",
  "user",
  "agent",
  "issue",
  "project",
  "workspace",
  "tenant",
  "event_entity",
  "event_actor",
  "audit_actor",
  "context_task",
] as const;
export type PickerKind = (typeof PICKER_KINDS)[number];

export type PickerScopeKind = "tenant" | "workspace" | "project";

export interface PickerScope {
  kind: PickerScopeKind;
  tenantId: string;
  workspaceId?: string | null;
  projectId?: string | null;
}

export interface PickerOption {
  kind: string;
  id: string;
  label: string;
  hint?: string;
  disabled?: boolean;
}

export interface PickerPage {
  items: PickerOption[];
  nextCursor: string | null;
}

export interface PickerFilters {
  requirementId?: string;
  epicId?: string;
  type?: string;
  state?: string;
  role?: string;
  org?: string;
  owner?: string;
  iterationId?: string;
  releaseId?: string;
  /** Template list view: `effective` (default for new work) or `versions`. */
  view?: "effective" | "versions";
  eventEntityType?: string;
  eventActorType?: string;
  auditActorType?: string;
  asOf?: string;
  /** Restrict user/agent results to these exact ids (receiver allow-list). */
  ids?: string[];
  excludeIds?: string[];
}

export interface PickerLoadInput {
  scope?: PickerScope | null;
  /** Ambient or target workspace used by directory / issue lookups. */
  workspaceId?: string | null;
  q?: string | null;
  cursor?: string | null;
  limit?: number;
  filters?: PickerFilters;
  signal?: AbortSignal;
}

const COLLAB_BASE = "/api/collab/v1";
const UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
export const PICKER_DEFAULT_LIMIT = 20;
export const PICKER_MAX_QUERY_LENGTH = 128;
export const PICKER_DEBOUNCE_MS = 250;

/** Return the compact lowercase UUID when `raw` is a full UUID (whitespace ignored). */
export function exactPickerId(raw: string | null | undefined): string | null {
  const compact = (raw ?? "").trim().replace(/\s+/g, "").toLowerCase();
  return UUID_RE.test(compact) ? compact : null;
}

/**
 * Normalize user input for picker search: trim, collapse a pasted full UUID
 * (whitespace removed, lowercased) and cap free text at 128 Unicode code
 * points. Empty input lists every candidate inside the active scope.
 */
export function normalizePickerQuery(raw: string | null | undefined): string {
  const trimmed = (raw ?? "").trim();
  if (!trimmed) return "";
  const exact = exactPickerId(trimmed);
  if (exact) return exact;
  return Array.from(trimmed).slice(0, PICKER_MAX_QUERY_LENGTH).join("");
}

function scopeQuery(scope?: PickerScope | null): Record<string, string> {
  if (!scope) return {};
  const query: Record<string, string> = { scope_kind: scope.kind };
  if (scope.kind === "tenant") {
    query.tenant_id = scope.tenantId;
  } else if (scope.kind === "workspace") {
    query.tenant_id = scope.tenantId;
    if (scope.workspaceId) query.workspace_id = scope.workspaceId;
  } else {
    query.tenant_id = scope.tenantId;
    if (scope.workspaceId) query.workspace_id = scope.workspaceId;
    if (scope.projectId) query.project_id = scope.projectId;
  }
  return query;
}

function scopeHeaders(
  scope?: PickerScope | null,
  workspaceId?: string | null,
  tenantId?: string | null,
): Record<string, string> | undefined {
  const headers: Record<string, string> = {};
  const tenant = scope?.tenantId || tenantId;
  if (tenant) headers["X-Tenant-ID"] = tenant;
  const ws = scope?.workspaceId || workspaceId;
  if (ws && scope?.kind !== "tenant") {
    // An explicit workspace must win over the ambient route slug.
    headers["X-Workspace-Slug"] = "";
    headers["X-Workspace-ID"] = ws;
  }
  return Object.keys(headers).length > 0 ? headers : undefined;
}

function buildPath(path: string, params: Record<string, string | number | undefined | null>): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null) continue;
    search.set(key, String(value));
  }
  const query = search.toString();
  return query ? `${path}?${query}` : path;
}

const EnvelopeSchema = z
  .object({
    items: z.preprocess((value) => (Array.isArray(value) ? value : []), z.array(z.unknown())),
    next_cursor: z
      .preprocess(
        (value) => (typeof value === "string" && value.trim() ? value : null),
        z.string().nullable(),
      )
      .default(null),
    trace_id: z.preprocess((value) => (typeof value === "string" ? value : ""), z.string()).default(""),
  })
  .loose();

const EMPTY_ENVELOPE = { items: [] as unknown[], next_cursor: null as string | null, trace_id: "" };

const OptionsEnvelopeSchema = z
  .object({
    items: z.preprocess((value) => (Array.isArray(value) ? value : []), z.array(z.unknown())),
    next_cursor: z
      .preprocess(
        (value) => (typeof value === "string" && value.trim() ? value : null),
        z.string().nullable(),
      )
      .default(null),
    trace_id: z.preprocess((value) => (typeof value === "string" ? value : ""), z.string()).default(""),
  })
  .loose();

function normalizeListRaw(raw: unknown): unknown {
  if (Array.isArray(raw)) return { items: raw };
  if (raw && typeof raw === "object") {
    const record = raw as Record<string, unknown>;
    const data = record.data;
    if (data && typeof data === "object" && !Array.isArray(data)) {
      const inner = data as Record<string, unknown>;
      if (Array.isArray(inner.items)) {
        return {
          items: inner.items,
          next_cursor: inner.next_cursor ?? null,
          trace_id: inner.trace_id ?? record.trace_id ?? "",
        };
      }
    }
  }
  return raw;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

function str(value: unknown): string {
  if (typeof value === "string") return value;
  if (typeof value === "number" && Number.isFinite(value)) return String(value);
  return "";
}

function shortId(id: string): string {
  return id ? id.slice(0, 8) : "";
}

function joinHint(parts: Array<string | null | undefined>): string | undefined {
  const text = parts.map((part) => (part ?? "").trim()).filter(Boolean).join(" · ");
  return text || undefined;
}

function option(kind: string, id: string, label: string, hint?: string): PickerOption {
  return hint ? { kind, id, label: label || id, hint } : { kind, id, label: label || id };
}

function mapOption(kind: PickerKind, raw: unknown, fallbackKind = kind): PickerOption | null {
  const record = asRecord(raw);
  if (!record) return null;
  if (kind === "event_entity" || kind === "event_actor" || kind === "audit_actor" || kind === "context_task") {
    const id = str(record.id);
    if (!id) return null;
    const label = str(record.label) || str(record.name) || str(record.title) || id;
    const hint = str(record.hint) || undefined;
    const itemKind = str(record.kind) || fallbackKind;
    return option(itemKind, id, label, hint);
  }
  const id = str(record.id);
  if (!id) return null;
  const state = str(record.state);
  const type = str(record.type);
  switch (kind) {
    case "requirement": {
      const title = str(record.title);
      return option(kind, id, title, joinHint([type, state, shortId(id)]));
    }
    case "epic": {
      const title = str(record.title);
      const code = str(record.code);
      return option(kind, id, title, joinHint([code || shortId(id), state]));
    }
    case "story": {
      const title = str(record.title);
      return option(kind, id, title, joinHint([type, state, shortId(id)]));
    }
    case "iteration": {
      const name = str(record.name);
      return option(kind, id, name, joinHint([state, shortId(id)]));
    }
    case "release": {
      const name = str(record.name);
      const number = str(record.number);
      const label = name || (number ? `#${number}` : "");
      return option(kind, id, label, joinHint([number ? `#${number}` : "", state, shortId(id)]));
    }
    case "solution": {
      const no = str(record.no);
      const tag = str(record.tag);
      const label = tag || (no ? `#${no}` : "") || shortId(id);
      return option(kind, id, label, joinHint([no ? `#${no}` : "", type, state, shortId(id)]));
    }
    case "baseline": {
      const no = record.no;
      const title = str(record.title);
      const label = [typeof no === "number" ? `#${no}` : str(no), title].filter(Boolean).join(" ");
      return option(kind, id, label || shortId(id), joinHint([state, shortId(id)]));
    }
    case "change": {
      const reason = str(record.reason);
      return option(kind, id, reason || shortId(id), joinHint([str(record.kind), state, shortId(id)]));
    }
    case "template": {
      const name = str(record.name);
      const rev = record.rev ?? record.version;
      return option(kind, id, name || id, joinHint([type, rev != null ? `v${str(rev)}` : "", state]));
    }
    case "org": {
      const name = str(record.name);
      return option(kind, id, name || id, shortId(id));
    }
    case "binding": {
      const role = str(record.role);
      const orgName = str(record.org_name) || str(record.org);
      return option(kind, id, role || orgName || shortId(id), joinHint([orgName, state]));
    }
    case "issue": {
      const title = str(record.title);
      const identifier = str(record.identifier);
      return option(kind, id, title || identifier || id, joinHint([identifier, str(record.status)]));
    }
    case "project": {
      const title = str(record.title);
      return option(kind, id, title || id, shortId(id));
    }
    case "workspace": {
      const name = str(record.name);
      return option(kind, id, name || str(record.slug) || id, joinHint([str(record.slug)]));
    }
    case "tenant": {
      const name = str(record.name);
      return option(kind, id, name || id, str(record.role) || undefined);
    }
    case "user": {
      const name = str(record.name) || str(record.email);
      return option(kind, id, name || id, str(record.email) || undefined);
    }
    case "agent": {
      const name = str(record.name);
      return option(kind, id, name || id, joinHint([str(record.description)]));
    }
    default:
      return null;
  }
}

function mapEnvelope(
  kind: PickerKind,
  raw: unknown,
  fallbackKind = kind,
  accept?: (record: Record<string, unknown>) => boolean,
): PickerPage {
  const envelope = parseWithFallback(
    normalizeListRaw(raw),
    EnvelopeSchema,
    EMPTY_ENVELOPE,
    { endpoint: `/api/collab/v1 picker ${kind}` },
  );
  const items = envelope.items
    .filter((item) => {
      if (!accept) return true;
      const record = asRecord(item);
      return record ? accept(record) : false;
    })
    .map((item) => mapOption(kind, item, fallbackKind))
    .filter((item): item is PickerOption => item !== null);
  return { items, nextCursor: envelope.next_cursor };
}

function mapOptionsEnvelope(kind: PickerKind, raw: unknown, fallbackKind = kind): PickerPage {
  const envelope = parseWithFallback(raw, OptionsEnvelopeSchema, EMPTY_ENVELOPE, {
    endpoint: `/api/collab/v1 ${kind} options`,
  });
  const items = envelope.items
    .map((item) => {
      const record = asRecord(item);
      if (!record) return null;
      const id = str(record.id);
      if (!id) return null;
      return option(
        str(record.kind) || fallbackKind,
        id,
        str(record.label) || str(record.name) || id,
        str(record.hint) || undefined,
      );
    })
    .filter((item): item is PickerOption => item !== null);
  return { items, nextCursor: envelope.next_cursor };
}

function appendIf(params: Record<string, string | number | undefined>, key: string, value: string | undefined): void {
  if (value && value.trim()) params[key] = value.trim();
}

function collabListParams(
  kind: PickerKind,
  input: PickerLoadInput,
  query: string,
): Record<string, string | number | undefined> {
  const filters = input.filters ?? {};
  const params: Record<string, string | number | undefined> = {
    ...scopeQuery(input.scope),
    cursor: input.cursor ?? undefined,
    limit: input.limit ?? PICKER_DEFAULT_LIMIT,
  };
  switch (kind) {
    case "requirement":
      params.view = "all";
      if (query) params.q = query;
      appendIf(params, "type", filters.type);
      appendIf(params, "state", filters.state);
      break;
    case "epic":
      if (query) params.q = query;
      break;
    case "story":
      if (query) params.q = query;
      appendIf(params, "epic", filters.epicId);
      appendIf(params, "type", filters.type);
      appendIf(params, "owner", filters.owner);
      appendIf(params, "state", filters.state);
      appendIf(params, "iteration_id", filters.iterationId);
      appendIf(params, "release_id", filters.releaseId);
      break;
    case "iteration":
      if (query) params.q = query;
      appendIf(params, "state", filters.state);
      break;
    case "release":
      if (query) params.q = query;
      appendIf(params, "state", filters.state);
      break;
    case "solution":
      if (query) params.q = query;
      appendIf(params, "epic", filters.epicId);
      appendIf(params, "type", filters.type);
      break;
    case "baseline":
      // Always send q for `/baselines` and `/changes`: the contract only
      // enables cursor pagination when the query carries `q` (even empty).
      params.q = query;
      appendIf(params, "requirement_id", filters.requirementId);
      appendIf(params, "state", filters.state);
      break;
    case "change":
      params.q = query;
      appendIf(params, "requirement_id", filters.requirementId);
      appendIf(params, "state", filters.state);
      break;
    default:
      break;
  }
  return params;
}

const COLLAB_LIST_PATHS: Partial<Record<PickerKind, string>> = {
  requirement: "requirements",
  epic: "epics",
  story: "stories",
  iteration: "iterations",
  release: "releases",
  solution: "solutions",
  baseline: "baselines",
  change: "changes",
  template: "templates",
  org: "orgs",
  binding: "bindings",
};

const LOCAL_KINDS: ReadonlySet<PickerKind> = new Set<PickerKind>([
  "template",
  "org",
  "binding",
  "user",
  "agent",
  "project",
  "workspace",
  "tenant",
]);

const OPTIONS_KINDS: ReadonlySet<PickerKind> = new Set<PickerKind>([
  "event_entity",
  "event_actor",
  "audit_actor",
  "context_task",
]);

function localMatch(option: PickerOption, query: string): boolean {
  if (!query) return true;
  const needle = query.toLowerCase();
  return (
    option.label.toLowerCase().includes(needle) ||
    (option.hint ?? "").toLowerCase().includes(needle) ||
    option.id.toLowerCase().includes(needle)
  );
}

function filterExcluded(items: PickerOption[], filters: PickerFilters | undefined): PickerOption[] {
  const exclude = new Set((filters?.excludeIds ?? []).map((id) => id.toLowerCase()));
  if (exclude.size === 0) return items;
  return items.filter((item) => !exclude.has(item.id.toLowerCase()));
}

function restrictionIds(filters: PickerFilters | undefined): Set<string> | null {
  const ids = filters?.ids;
  if (!ids) return null;
  return new Set(ids.map((id) => id.toLowerCase()));
}

async function loadUserPage(input: PickerLoadInput, query: string): Promise<PickerPage> {
  const workspaceId = input.scope?.workspaceId || input.workspaceId;
  if (!workspaceId) return { items: [], nextCursor: null };
  const members = await api.listMembers(workspaceId);
  if (input.signal?.aborted) return { items: [], nextCursor: null };
  const allow = restrictionIds(input.filters);
  const items = members
    .map((member) => ({
      member,
      option: option(
        "user",
        member.user_id,
        member.name || member.email || member.user_id,
        member.email || undefined,
      ),
    }))
    .filter(({ member }) => !allow || allow.has(member.user_id.toLowerCase()))
    .map(({ option: item }) => item)
    .filter((item) => localMatch(item, query));
  return { items: filterExcluded(items, input.filters), nextCursor: null };
}

async function loadAgentPage(input: PickerLoadInput, query: string): Promise<PickerPage> {
  const workspaceId = input.scope?.workspaceId || input.workspaceId;
  if (!workspaceId) return { items: [], nextCursor: null };
  const agents = await api.listAgents({ workspace_id: workspaceId });
  if (input.signal?.aborted) return { items: [], nextCursor: null };
  const allow = restrictionIds(input.filters);
  const items = agents
    .filter((agent) => !agent.archived_at)
    .map((agent) => option("agent", agent.id, agent.name || agent.id))
    .filter((item) => !allow || allow.has(item.id.toLowerCase()))
    .filter((item) => localMatch(item, query));
  return { items: filterExcluded(items, input.filters), nextCursor: null };
}

async function loadProjectPage(input: PickerLoadInput, query: string): Promise<PickerPage> {
  const workspaceId = input.scope?.workspaceId || input.workspaceId;
  const response = await api.listProjects(
    workspaceId ? { workspace: { workspaceId } } : undefined,
  );
  if (input.signal?.aborted) return { items: [], nextCursor: null };
  const items = response.projects
    .map((project) => mapOption("project", project))
    .filter((item): item is PickerOption => item !== null)
    .filter((item) => localMatch(item, query));
  return { items: filterExcluded(items, input.filters), nextCursor: null };
}

async function loadWorkspacePage(input: PickerLoadInput, query: string): Promise<PickerPage> {
  const workspaces = await api.listWorkspaces();
  if (input.signal?.aborted) return { items: [], nextCursor: null };
  const tenantId = input.scope?.tenantId;
  const items = workspaces
    .filter((workspace) => !tenantId || !workspace.tenant_id || workspace.tenant_id === tenantId)
    .map((workspace) => mapOption("workspace", workspace))
    .filter((item): item is PickerOption => item !== null)
    .filter((item) => localMatch(item, query));
  return { items: filterExcluded(items, input.filters), nextCursor: null };
}

async function loadTenantPage(input: PickerLoadInput, query: string): Promise<PickerPage> {
  const response = await tenantApi.listMine();
  if (input.signal?.aborted) return { items: [], nextCursor: null };
  const items = response.items
    .filter((tenant) => !tenant.pending)
    .map((tenant) => mapOption("tenant", tenant))
    .filter((item): item is PickerOption => item !== null)
    .filter((item) => localMatch(item, query));
  return { items: filterExcluded(items, input.filters), nextCursor: null };
}

async function loadCollabLocalPage(
  kind: PickerKind,
  input: PickerLoadInput,
  query: string,
): Promise<PickerPage> {
  const path = COLLAB_LIST_PATHS[kind];
  if (!path) return { items: [], nextCursor: null };
  const filters = input.filters ?? {};
  const params: Record<string, string | number | undefined> = {
    ...scopeQuery(input.scope),
    cursor: input.cursor ?? undefined,
    limit: input.limit ?? PICKER_DEFAULT_LIMIT,
  };
  if (kind === "template") {
    appendIf(params, "type", filters.type);
    params.view = filters.view ?? "effective";
  } else if (kind === "org") {
    appendIf(params, "state", filters.state);
  } else if (kind === "binding") {
    appendIf(params, "role", filters.role);
    appendIf(params, "org", filters.org);
    appendIf(params, "state", filters.state);
  }
  const raw = await api.request(buildPath(`${COLLAB_BASE}/${path}`, params), {
    signal: input.signal,
    headers: scopeHeaders(input.scope, input.workspaceId),
  });
  const effective = kind === "template" && (filters.view ?? "effective") === "effective";
  const page = mapEnvelope(kind, raw, kind, effective
    ? (record) => {
        // Only active templates may seed new work; history stays under `versions`.
        const state = str(record.state);
        return !state || state === "active";
      }
    : undefined);
  const items = page.items.filter((item) => localMatch(item, query));
  return { items: filterExcluded(items, input.filters), nextCursor: page.nextCursor };
}

async function loadOptionsPage(
  kind: PickerKind,
  input: PickerLoadInput,
  query: string,
): Promise<PickerPage> {
  const filters = input.filters ?? {};
  const params: Record<string, string | number | undefined> = {
    ...scopeQuery(input.scope),
    cursor: input.cursor ?? undefined,
    limit: input.limit ?? PICKER_DEFAULT_LIMIT,
  };
  if (query) params.q = query;
  let path = "";
  if (kind === "event_entity") {
    path = "events/options";
    params.field = "entity";
    appendIf(params, "entity_type", filters.eventEntityType);
  } else if (kind === "event_actor") {
    path = "events/options";
    params.field = "actor";
    appendIf(params, "actor_type", filters.eventActorType);
  } else if (kind === "audit_actor") {
    path = "audit/options";
    params.field = "actor";
    appendIf(params, "actor_type", filters.auditActorType);
  } else {
    path = "context/options";
    appendIf(params, "as_of", filters.asOf);
  }
  const raw = await api.request(buildPath(`${COLLAB_BASE}/${path}`, params), {
    signal: input.signal,
    headers: scopeHeaders(input.scope, input.workspaceId),
  });
  return mapOptionsEnvelope(kind, raw);
}

function issueOption(issue: {
  id: string;
  title?: string | null;
  identifier?: string | null;
  status?: string | null;
}): PickerOption {
  const label = issue.title || issue.identifier || issue.id;
  return option("issue", issue.id, label ?? issue.id, joinHint([issue.identifier, issue.status]));
}

async function loadIssuePage(input: PickerLoadInput, query: string): Promise<PickerPage> {
  const workspaceId = input.scope?.workspaceId || input.workspaceId;
  const workspace = workspaceId ? { workspaceId } : undefined;
  const exact = exactPickerId(query);
  if (exact) {
    try {
      const issue = await api.getIssue(exact, { signal: input.signal, workspace });
      if (issue?.id) return { items: [issueOption(issue)], nextCursor: null };
    } catch (err) {
      if (err instanceof ApiError && (err.status === 404 || err.status === 403)) {
        return { items: [], nextCursor: null };
      }
      throw err;
    }
    return { items: [], nextCursor: null };
  }
  const limit = input.limit ?? PICKER_DEFAULT_LIMIT;
  const offset = parseOffsetCursor(input.cursor);
  if (query) {
    const response = await api.searchIssues({
      q: query,
      limit,
      offset,
      include_closed: true,
      allow_partial: true,
      signal: input.signal,
      workspace,
    });
    const issues = response.issues ?? [];
    const items = issues
      .map((issue) => issueOption(issue))
      .filter((item) => filterExcluded([item], input.filters).length > 0);
    return {
      items,
      nextCursor: issues.length >= limit ? `offset:${offset + limit}` : null,
    };
  }
  const response = await api.listIssues({
    workspace_id: workspaceId ?? undefined,
    limit,
    offset,
  });
  const issues = response.issues ?? [];
  const items = issues
    .map((issue) => issueOption(issue))
    .filter((item) => filterExcluded([item], input.filters).length > 0);
  return {
    items,
    nextCursor: issues.length >= limit ? `offset:${offset + limit}` : null,
  };
}

function parseOffsetCursor(cursor: string | null | undefined): number {
  if (!cursor) return 0;
  const match = /^offset:(\d+)$/.exec(cursor);
  const parsed = match ? Number(match[1]) : 0;
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : 0;
}

/**
 * Load one picker page for `kind`. `q` is normalized before the request
 * (trimmed, pasted UUID compacted, 128 code point cap). Pass `cursor: null`
 * to fetch the first page; page requests are cancellable through `signal`.
 */
export async function loadPickerPage(
  kind: PickerKind,
  input: PickerLoadInput = {},
): Promise<PickerPage> {
  const query = normalizePickerQuery(input.q);
  if (OPTIONS_KINDS.has(kind)) {
    return loadOptionsPage(kind, input, query);
  }
  if (kind === "user") return loadUserPage(input, query);
  if (kind === "agent") return loadAgentPage(input, query);
  if (kind === "project") return loadProjectPage(input, query);
  if (kind === "workspace") return loadWorkspacePage(input, query);
  if (kind === "tenant") return loadTenantPage(input, query);
  if (kind === "issue") return loadIssuePage(input, query);
  if (LOCAL_KINDS.has(kind)) return loadCollabLocalPage(kind, input, query);
  const path = COLLAB_LIST_PATHS[kind];
  if (!path) return { items: [], nextCursor: null };
  const params = collabListParams(kind, input, query);
  const raw = await api.request(buildPath(`${COLLAB_BASE}/${path}`, params), {
    signal: input.signal,
    headers: scopeHeaders(input.scope, input.workspaceId),
  });
  return mapEnvelope(kind, raw);
}

/**
 * Resolve an already-saved id to its current option (`label`/`hint`). Returns
 * `null` when the object no longer exists or is not visible to the caller;
 * callers must keep the raw id and show an "unavailable" affordance instead of
 * silently dropping the saved value.
 */
export async function resolvePickerOption(
  kind: PickerKind,
  id: string,
  input: PickerLoadInput = {},
): Promise<PickerOption | null> {
  const cleanId = id.trim();
  if (!cleanId) return null;
  if (kind === "issue") {
    const page = await loadIssuePage({ ...input, q: cleanId, cursor: null }, exactPickerId(cleanId) ?? cleanId);
    return findExact(page.items, cleanId);
  }
  const maxPages = kind === "user" || kind === "agent" || kind === "project" || kind === "workspace" || kind === "tenant" ? 1 : 5;
  let cursor: string | null = null;
  for (let pageIndex = 0; pageIndex < maxPages; pageIndex += 1) {
    const page = await loadPickerPage(kind, {
      ...input,
      q: cleanId,
      cursor,
      limit: LOCAL_KINDS.has(kind) ? 100 : 50,
    });
    const found = findExact(page.items, cleanId);
    if (found) return found;
    if (!page.nextCursor || page.items.length === 0) return null;
    cursor = page.nextCursor;
  }
  return null;
}

function findExact(items: PickerOption[], id: string): PickerOption | null {
  const needle = id.toLowerCase();
  return items.find((item) => item.id.toLowerCase() === needle) ?? null;
}

export interface PickerQueryKeyContext {
  accountId?: string | null;
  tenantId?: string | null;
  workspaceId?: string | null;
  kind: PickerKind;
  scope?: PickerScope | null;
  filters?: PickerFilters;
  q?: string | null;
  limit?: number;
  /** Fingerprint of an override data source; changing contents must invalidate. */
  cacheKey?: string | null;
}

function stableFilters(filters?: PickerFilters): Record<string, unknown> | undefined {
  if (!filters) return undefined;
  const entries = Object.entries(filters)
    .filter(([, value]) => value !== undefined && value !== null && value !== "")
    .map(([key, value]) => [key, Array.isArray(value) ? [...value].map(String).sort() : value])
    .sort(([a], [b]) => String(a).localeCompare(String(b)));
  return entries.length > 0 ? Object.fromEntries(entries) : undefined;
}

export function pickerScopeKey(scope?: PickerScope | null): string {
  if (!scope) return "none";
  return [scope.kind, scope.tenantId || "-", scope.workspaceId || "-", scope.projectId || "-"].join(":");
}

/**
 * Query key for a picker page. Account, tenant, workspace, scope, kind,
 * filters and normalized query are all folded in so switching account/scope or
 * losing permissions never serves another actor's cached candidates.
 */
export function pickerQueryKey(ctx: PickerQueryKeyContext): readonly unknown[] {
  return [
    "collab-picker",
    ctx.accountId ?? "anonymous",
    ctx.tenantId ?? ctx.scope?.tenantId ?? "auto",
    ctx.workspaceId ?? ctx.scope?.workspaceId ?? "auto",
    pickerScopeKey(ctx.scope),
    ctx.kind,
    stableFilters(ctx.filters) ?? null,
    normalizePickerQuery(ctx.q),
    ctx.limit ?? PICKER_DEFAULT_LIMIT,
    ctx.cacheKey ?? "",
  ] as const;
}

/** TanStack Query options for a single picker page. */
export function pickerPageQueryOptions(
  ctx: PickerQueryKeyContext,
  input: Omit<PickerLoadInput, "q" | "limit" | "scope" | "workspaceId"> = {},
) {
  const limit = ctx.limit ?? PICKER_DEFAULT_LIMIT;
  return queryOptions<PickerPage>({
    queryKey: pickerQueryKey(ctx),
    queryFn: ({ signal }) =>
      loadPickerPage(ctx.kind, {
        scope: ctx.scope,
        workspaceId: ctx.workspaceId,
        q: ctx.q,
        limit,
        filters: ctx.filters,
        signal,
        ...input,
      }),
    staleTime: 30_000,
  });
}

export type PickerErrorKind =
  | "forbidden"
  | "not_found"
  | "rate_limited"
  | "invalid"
  | "scope_mismatch"
  | "server"
  | "network"
  | "unknown";

export interface PickerErrorInfo {
  kind: PickerErrorKind;
  status?: number;
  retryable: boolean;
  retryAfterMs?: number;
  code?: string;
}

function errorCodeFrom(body: unknown): string | undefined {
  const record = asRecord(body);
  return record && typeof record.code === "string" ? record.code : undefined;
}

/**
 * Classify a picker request failure for the UI: permission, rate limit (with
 * Retry-After), validation and transient network/server errors each render a
 * distinct message; only transient failures offer a retry button.
 */
export function pickerErrorInfo(error: unknown): PickerErrorInfo {
  if (error instanceof ApiError) {
    const code = errorCodeFrom(error.body);
    const status = error.status;
    if (status === 429 || code === "RATE_LIMIT") {
      return {
        kind: "rate_limited",
        status,
        retryable: true,
        retryAfterMs: error.retryAfterMs ?? undefined,
        code,
      };
    }
    if (status === 403 || code === "DENIED") {
      return { kind: "forbidden", status, retryable: false, code };
    }
    if (status === 404 || code === "NOT_FOUND") {
      return { kind: "not_found", status, retryable: false, code };
    }
    if (status === 422 || code === "SCOPE_MISMATCH") {
      return { kind: "scope_mismatch", status, retryable: false, code };
    }
    if (status === 400 || code === "INVALID_FIELD") {
      return { kind: "invalid", status, retryable: false, code };
    }
    if (status >= 500) {
      return { kind: "server", status, retryable: true, code };
    }
    return { kind: "unknown", status, retryable: false, code };
  }
  if (error instanceof TypeError) {
    return { kind: "network", retryable: true };
  }
  return { kind: "unknown", retryable: true };
}

/** True when the error is an AbortController cancellation, not a failure. */
export function isPickerAbortError(error: unknown): boolean {
  return (
    (error instanceof DOMException && error.name === "AbortError") ||
    (error instanceof Error && error.name === "AbortError")
  );
}
