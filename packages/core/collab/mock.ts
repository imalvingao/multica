import { ApiError } from "../api/errors";
import type {
  CollabScope,
  IssueRef,
  Receiver,
  Story,
  StoryListResult,
  StoryType,
} from "./schema";
import { COLLAB_BASE } from "./api";

/**
 * In-memory implementation of the collaboration contract v0.1 story slice.
 *
 * It is a contract mock, not a unit test double: it enforces the envelope
 * shape, `Idempotency-Key` replay/`KEY_REUSED`, `If-Match` `REV_CONFLICT`,
 * `DENIED` permission checks, cursor pagination bound to filters, scope
 * validation, and the error catalog. Tests install its `client` through
 * `setApiInstance` so the real API module, Query hooks and pages run against
 * simulated contract responses; no real backend or database is involved.
 */

export interface MockCollabServerOptions {
  stories?: Story[];
  allowedActions?: string[];
  unauthenticated?: boolean;
  traceIdPrefix?: string;
}

export interface MockCollaboratorRequest {
  method: string;
  path: string;
  idempotencyKey?: string;
  ifMatch?: string;
  body?: unknown;
  status: number;
  code?: string;
  replayed?: boolean;
}

export interface MockCollabServer {
  stories: Story[];
  requests: MockCollaboratorRequest[];
  client: { request(path: string, init?: RequestInit): Promise<unknown> };
  setAllowedActions(actions: string[]): void;
  /** Force the next write's `If-Match` to fail, simulating a concurrent edit. */
  bumpRev(id: string): void;
  setUnauthenticated(value: boolean): void;
  archivedIds: Set<string>;
}

const ALL_STORY_ACTIONS = [
  "story.read",
  "story.create",
  "story.update",
  "story.archive",
  "story.dispatch",
];

const clone = <T>(value: T): T => JSON.parse(JSON.stringify(value)) as T;

const DEFAULT_SCOPE: CollabScope = {
  kind: "workspace",
  tenant_id: "11111111-1111-4111-8111-111111111111",
  workspace_id: "22222222-2222-4222-8222-222222222222",
  project_id: null,
};

const STATE_OPTIONS = [
  { key: "draft", label: "Draft", category: "unstarted" },
  { key: "in_progress", label: "In progress", category: "started" },
  { key: "review", label: "In review", category: "started" },
  { key: "done", label: "Done", category: "completed" },
];

const EPIC_1_REFS = [
  { id: "sol-101", type: "product", no: 1, tag: "v1.0", stale: false },
  { id: "sol-100", type: "tech", no: 2, tag: "v0.9", stale: true },
];

export function createSeedStories(): Story[] {
  return [
    {
      id: "story-101",
      rev: 3,
      scope: clone(DEFAULT_SCOPE),
      code: "ST-101",
      title: "Export tenant audit log as CSV",
      description: "Auditors can download the filtered audit log as CSV.",
      type: "user_story",
      state: "in_progress",
      state_label: "In progress",
      epic_state: "in_progress",
      state_options: clone(STATE_OPTIONS),
      epic_id: "epic-1",
      epic: { id: "epic-1", title: "Tenant console" },
      owner: { kind: "user", id: "user-1", name: "Ada Lovelace", email: null },
      followers: [{ kind: "agent", id: "agent-1", name: "Backend agent", email: null }],
      iteration_id: "iter-1",
      release_id: "rel-1",
      solution_refs: clone(EPIC_1_REFS),
      criteria: ["CSV includes every filtered row", "Download is audited", "Guests cannot export"],
      custom: { priority: "high" },
      links: {
        issue: { id: "issue-101", identifier: "MUL-101", title: "Export audit log CSV", status: "in_progress", url: null },
        sub_issues: [
          { id: "issue-102", identifier: "MUL-102", title: "Add CSV download endpoint", status: "done", url: null },
          { id: "issue-103", identifier: "MUL-103", title: "Tenant console export button", status: "in_progress", url: null },
        ],
        iteration: { id: "iter-1", title: "Sprint 12" },
        release: { id: "rel-1", title: "v1.0" },
      },
      runs: [
        {
          id: "run-101",
          issue_id: "issue-102",
          issue_identifier: "MUL-102",
          agent_id: "agent-1",
          agent_name: "Backend agent",
          status: "completed",
          started_at: "2026-12-01T09:00:00Z",
          completed_at: "2026-12-01T09:40:00Z",
          url: null,
        },
      ],
      evidence: [
        { type: "pr", ref: "https://example.test/pr/12", note: "Server export endpoint", url: null },
        { type: "test", ref: "go test ./internal/tenant/...", note: "All pass", url: null },
        { type: "run", ref: "run-101", note: "Agent run", url: null },
      ],
      check_records: [
        { id: "check-101", name: "Tenant isolation", status: "passed", note: "Cross-tenant rows hidden", at: "2026-12-01T10:00:00Z", proof: null },
      ],
      dispatch: {
        assignee: { kind: "agent", id: "agent-1", name: "Backend agent", email: null },
        stage: "execution",
        main_issue: { id: "issue-101", identifier: "MUL-101", title: "Export audit log CSV", status: "in_progress", url: null },
        sub_issues: [
          { id: "issue-102", identifier: "MUL-102", title: "Add CSV download endpoint", status: "done", url: null },
        ],
        dispatched_at: "2026-12-01T08:00:00Z",
      },
      allowed_actions: [...ALL_STORY_ACTIONS],
      created_at: "2026-11-28T08:00:00Z",
      updated_at: "2026-12-01T10:00:00Z",
    },
    {
      id: "story-102",
      rev: 1,
      scope: clone(DEFAULT_SCOPE),
      code: "ST-102",
      title: "Add story evidence lookup endpoint",
      description: "Execution-side projection exposes evidence ids for a story.",
      type: "enabler_story",
      state: "draft",
      state_label: "Draft",
      epic_state: "in_progress",
      state_options: clone(STATE_OPTIONS),
      epic_id: "epic-1",
      epic: { id: "epic-1", title: "Tenant console" },
      owner: { kind: "agent", id: "agent-2", name: "Server agent", email: null },
      followers: [{ kind: "user", id: "user-1", name: "Ada Lovelace", email: null }],
      iteration_id: null,
      release_id: null,
      solution_refs: [{ id: "sol-100", type: "tech", no: 2, tag: "v0.9", stale: true }],
      criteria: ["Projection only carries ids"],
      custom: {},
      links: {
        issue: null,
        sub_issues: [],
        iteration: null,
        release: null,
      },
      runs: [],
      evidence: [],
      check_records: [],
      dispatch: null,
      allowed_actions: [...ALL_STORY_ACTIONS],
      created_at: "2026-12-02T08:00:00Z",
      updated_at: "2026-12-02T08:00:00Z",
    },
    {
      id: "story-103",
      rev: 2,
      scope: clone(DEFAULT_SCOPE),
      code: "ST-103",
      title: "Show stale solution reference marker",
      description: null,
      type: "user_story",
      state: "done",
      state_label: "Done",
      epic_state: "done",
      state_options: clone(STATE_OPTIONS),
      epic_id: "epic-2",
      epic: { id: "epic-2", title: "Collaboration stories" },
      owner: { kind: "user", id: "user-2", name: "Grace Hopper", email: null },
      followers: [],
      iteration_id: null,
      release_id: "rel-2",
      solution_refs: [],
      criteria: ["Stale references are visibly marked"],
      custom: { area: "collab" },
      links: {
        issue: { id: "issue-201", identifier: "MUL-201", title: "Stale reference marker", status: "done", url: null },
        sub_issues: [],
        iteration: null,
        release: { id: "rel-2", title: "v1.1" },
      },
      runs: [],
      evidence: [{ type: "text", ref: "Verified in story detail review", note: null, url: null }],
      check_records: [],
      dispatch: null,
      allowed_actions: [...ALL_STORY_ACTIONS],
      created_at: "2026-11-20T08:00:00Z",
      updated_at: "2026-11-25T08:00:00Z",
    },
  ];
}

function traceId(prefix: string): string {
  return `${prefix}-${Math.random().toString(16).slice(2, 10)}`;
}

function fail(
  status: number,
  code: string,
  message: string,
  trace: string,
  field?: string,
): never {
  const body: Record<string, unknown> = {
    code,
    message,
    trace_id: trace,
    retryable: code === "RATE_LIMIT" || code === "SYNC_UNAVAILABLE" || code === "INTERNAL",
  };
  if (field) body.field = field;
  throw new ApiError(message, status, code, body);
}

function headersOf(init?: RequestInit): Record<string, string> {
  const headers = init?.headers;
  if (!headers || Array.isArray(headers) || headers instanceof Headers) return {};
  return headers as Record<string, string>;
}

function parseBody(init?: RequestInit): Record<string, unknown> {
  if (typeof init?.body !== "string" || init.body.length === 0) return {};
  try {
    const parsed: unknown = JSON.parse(init.body);
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>;
    }
  } catch {
    // fall through to invalid body
  }
  return {};
}

function isStoryType(value: unknown): value is StoryType {
  return value === "user_story" || value === "enabler_story";
}

function asReceiver(value: unknown): Receiver | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const raw = value as Record<string, unknown>;
  if (raw.kind !== "user" && raw.kind !== "agent") return null;
  if (typeof raw.id !== "string" || raw.id.trim().length === 0) return null;
  return {
    kind: raw.kind,
    id: raw.id,
    name: typeof raw.name === "string" ? raw.name : null,
    email: typeof raw.email === "string" ? raw.email : null,
  };
}

function cursorEncode(offset: number, fingerprint: string): string {
  return btoa(encodeURIComponent(JSON.stringify({ offset, f: fingerprint })));
}

function cursorDecode(cursor: string): { offset: number; f: string } | null {
  try {
    const parsed: unknown = JSON.parse(decodeURIComponent(atob(cursor)));
    if (!parsed || typeof parsed !== "object") return null;
    const raw = parsed as Record<string, unknown>;
    if (typeof raw.offset !== "number" || typeof raw.f !== "string") return null;
    if (!Number.isInteger(raw.offset) || raw.offset < 0) return null;
    return { offset: raw.offset, f: raw.f };
  } catch {
    return null;
  }
}

export function createCollabMockServer(options: MockCollabServerOptions = {}): MockCollabServer {
  const stories: Story[] = clone(options.stories ?? createSeedStories());
  const requests: MockCollaboratorRequest[] = [];
  const idempotency = new Map<string, { fingerprint: string; response: unknown }>();
  const archivedIds = new Set<string>();
  const tracePrefix = options.traceIdPrefix ?? "mock-trace";
  let allowedActions = [...(options.allowedActions ?? ALL_STORY_ACTIONS)];
  let unauthenticated = options.unauthenticated ?? false;
  let sequence = 200;

  const nextId = (prefix: string) => {
    sequence += 1;
    return `${prefix}-${sequence}`;
  };

  const requireAuth = (trace: string) => {
    if (unauthenticated) fail(401, "UNAUTHENTICATED", "Authentication required", trace);
  };

  const requirePermission = (action: string, trace: string) => {
    if (!allowedActions.includes(action)) {
      fail(403, "DENIED", "Permission denied", trace);
    }
  };

  const requireIdempotency = (headers: Record<string, string>, trace: string): string => {
    const key = headers["Idempotency-Key"];
    if (typeof key !== "string" || key.trim().length === 0 || key.length > 255) {
      fail(400, "INVALID_FIELD", "Idempotency-Key is required", trace, "Idempotency-Key");
    }
    return key;
  };

  const requireIfMatch = (
    headers: Record<string, string>,
    story: Story | undefined,
    trace: string,
  ): Story => {
    const raw = headers["If-Match"];
    if (typeof raw !== "string" || raw.startsWith("W/")) {
      fail(400, "INVALID_FIELD", "If-Match is required", trace, "If-Match");
    }
    const unquoted = raw.replace(/^"|"$/g, "");
    if (!/^\d+$/.test(unquoted)) {
      fail(400, "INVALID_FIELD", "If-Match must be a revision integer", trace, "If-Match");
    }
    if (!story || archivedIds.has(story.id)) {
      fail(404, "NOT_FOUND", "Story not found", trace);
    }
    if (Number(unquoted) !== story.rev) {
      fail(409, "REV_CONFLICT", "Revision conflict", trace, "If-Match");
    }
    return story;
  };

  const envelope = (story: Story, trace: string) => ({
    data: clone({ ...story, allowed_actions: allowedActions }),
    allowed_actions: [...allowedActions],
    trace_id: trace,
  });

  const filteredStories = (params: URLSearchParams): Story[] => {
    const type = params.get("type");
    const ownerKind = params.get("owner_kind");
    const ownerId = params.get("owner_id");
    const state = params.get("state");
    const epicId = params.get("epic_id");
    const iterationId = params.get("iteration_id");
    const releaseId = params.get("release_id");
    return stories.filter((story) => {
      if (archivedIds.has(story.id)) return false;
      if (type && story.type !== type) return false;
      if (ownerKind && story.owner.kind !== ownerKind) return false;
      if (ownerId && story.owner.id !== ownerId) return false;
      if (state && story.state !== state) return false;
      if (epicId && story.epic_id !== epicId) return false;
      if (iterationId && story.iteration_id !== iterationId) return false;
      if (releaseId && story.release_id !== releaseId) return false;
      return true;
    });
  };

  const listResponse = (url: URL, trace: string): StoryListResult => {
    const params = url.searchParams;
    const fingerprint = [
      "type",
      "owner_kind",
      "owner_id",
      "state",
      "epic_id",
      "iteration_id",
      "release_id",
      "scope_kind",
      "tenant_id",
      "workspace_id",
      "project_id",
    ]
      .map((key) => `${key}=${params.get(key) ?? ""}`)
      .join("&");
    const limitRaw = params.get("limit");
    const limit = limitRaw == null || limitRaw === "" ? 50 : Number(limitRaw);
    if (!Number.isInteger(limit) || limit < 1 || limit > 500) {
      fail(400, "INVALID_FIELD", "limit must be between 1 and 500", trace, "limit");
    }
    let offset = 0;
    const cursor = params.get("cursor");
    if (cursor) {
      const decoded = cursorDecode(cursor);
      if (!decoded) fail(400, "INVALID_FIELD", "Malformed cursor", trace, "cursor");
      if (decoded.f !== fingerprint) {
        fail(400, "INVALID_FIELD", "Cursor does not match the current filters", trace, "cursor");
      }
      offset = decoded.offset;
    }
    const all = filteredStories(params);
    const page = all.slice(offset, offset + limit);
    const next = offset + limit < all.length ? cursorEncode(offset + limit, fingerprint) : null;
    return {
      items: clone(page.map((story) => ({ ...story, allowed_actions: allowedActions }))),
      next_cursor: next,
      allowed_actions: [...allowedActions],
      trace_id: trace,
    };
  };

  const request = async (rawPath: string, init?: RequestInit): Promise<unknown> => {
    const method = (init?.method ?? "GET").toUpperCase();
    const url = new URL(rawPath, "https://mock.collab.test");
    const path = url.pathname;
    const trace = traceId(tracePrefix);
    const headers = headersOf(init);
    const body = parseBody(init);
    const record: MockCollaboratorRequest = { method, path, status: 200 };
    if (headers["Idempotency-Key"]) record.idempotencyKey = headers["Idempotency-Key"];
    if (headers["If-Match"]) record.ifMatch = headers["If-Match"];
    if (Object.keys(body).length > 0) record.body = clone(body);
    requests.push(record);

    try {
      requireAuth(trace);
      const storyMatch = new RegExp(`^${COLLAB_BASE}/stories/([^/]+)(?:/(links|dispatch))?$`).exec(path);

      if (method === "GET" && path === `${COLLAB_BASE}/stories`) {
        requirePermission("story.read", trace);
        return listResponse(url, trace);
      }
      if (method === "GET" && path === `${COLLAB_BASE}/execution/stories`) {
        requirePermission("story.read", trace);
        return listResponse(url, trace);
      }
      if (method === "POST" && path === `${COLLAB_BASE}/stories`) {
        requirePermission("story.create", trace);
        const key = requireIdempotency(headers, trace);
        const fingerprint = `${method} ${path} ${JSON.stringify(body)}`;
        const prior = idempotency.get(key);
        if (prior) {
          if (prior.fingerprint !== fingerprint) {
            fail(409, "KEY_REUSED", "Idempotency key reused with a different request", trace, "Idempotency-Key");
          }
          record.replayed = true;
          return clone(prior.response);
        }
        if (typeof body.title !== "string" || body.title.trim().length === 0) {
          fail(400, "INVALID_FIELD", "title is required", trace, "title");
        }
        if (typeof body.epic_id !== "string" || body.epic_id.trim().length === 0) {
          fail(400, "INVALID_FIELD", "epic_id is required", trace, "epic_id");
        }
        if (!isStoryType(body.type)) {
          fail(400, "INVALID_FIELD", "type is invalid", trace, "type");
        }
        const owner = asReceiver(body.owner);
        if (!owner) fail(400, "INVALID_FIELD", "owner is invalid", trace, "owner");
        const now = new Date().toISOString();
        const id = nextId("story");
        const story: Story = {
          id,
          rev: 1,
          scope: (body.scope as CollabScope | undefined) ?? clone(DEFAULT_SCOPE),
          code: `ST-${sequence}`,
          title: body.title.trim(),
          description: typeof body.description === "string" ? body.description : null,
          type: body.type,
          state: "draft",
          state_label: "Draft",
          epic_state: "in_progress",
          state_options: clone(STATE_OPTIONS),
          epic_id: body.epic_id.trim(),
          epic: { id: body.epic_id.trim(), title: null },
          owner,
          followers: Array.isArray(body.followers) ? (body.followers as Receiver[]) : [],
          iteration_id: typeof body.iteration_id === "string" ? body.iteration_id : null,
          release_id: typeof body.release_id === "string" ? body.release_id : null,
          solution_refs: Array.isArray(body.solution_refs)
            ? (body.solution_refs as Story["solution_refs"])
            : [],
          criteria: Array.isArray(body.criteria)
            ? body.criteria.filter((item): item is string => typeof item === "string")
            : [],
          custom:
            body.custom && typeof body.custom === "object" && !Array.isArray(body.custom)
              ? (body.custom as Record<string, unknown>)
              : {},
          links: { issue: null, sub_issues: [], iteration: null, release: null },
          runs: [],
          evidence: [],
          check_records: [],
          dispatch: null,
          allowed_actions: [...allowedActions],
          created_at: now,
          updated_at: now,
        };
        stories.unshift(story);
        const response = envelope(story, trace);
        idempotency.set(key, { fingerprint, response });
        return clone(response);
      }

      if (storyMatch) {
        const id = decodeURIComponent(storyMatch[1]!);
        const action = storyMatch[2];
        const story = stories.find((item) => item.id === id);

        if (method === "GET" && !action) {
          requirePermission("story.read", trace);
          if (!story || archivedIds.has(id)) {
            fail(404, "NOT_FOUND", "Story not found", trace);
          }
          return envelope(story, trace);
        }

        if (method === "PATCH" && !action) {
          requirePermission("story.update", trace);
          const key = requireIdempotency(headers, trace);
          const fingerprint = `${method} ${path} ${JSON.stringify(body)}`;
          const prior = idempotency.get(key);
          if (prior) {
            if (prior.fingerprint !== fingerprint) {
              fail(409, "KEY_REUSED", "Idempotency key reused with a different request", trace, "Idempotency-Key");
            }
            record.replayed = true;
            return clone(prior.response);
          }
          const target = requireIfMatch(headers, story, trace);
          if (typeof body.title === "string" && body.title.trim().length === 0) {
            fail(400, "INVALID_FIELD", "title must not be empty", trace, "title");
          }
          if (body.type !== undefined && !isStoryType(body.type)) {
            fail(400, "INVALID_FIELD", "type is invalid", trace, "type");
          }
          if (body.owner !== undefined && !asReceiver(body.owner)) {
            fail(400, "INVALID_FIELD", "owner is invalid", trace, "owner");
          }
          const updated: Story = {
            ...target,
            ...(typeof body.title === "string" ? { title: body.title.trim() } : {}),
            ...(body.description !== undefined
              ? { description: typeof body.description === "string" ? body.description : null }
              : {}),
            ...(isStoryType(body.type) ? { type: body.type } : {}),
            ...(typeof body.epic_id === "string" && body.epic_id.trim().length > 0
              ? { epic_id: body.epic_id.trim() }
              : {}),
            ...(asReceiver(body.owner) ? { owner: asReceiver(body.owner)! } : {}),
            ...(Array.isArray(body.followers) ? { followers: body.followers as Receiver[] } : {}),
            ...(body.iteration_id !== undefined
              ? { iteration_id: typeof body.iteration_id === "string" ? body.iteration_id : null }
              : {}),
            ...(body.release_id !== undefined
              ? { release_id: typeof body.release_id === "string" ? body.release_id : null }
              : {}),
            ...(Array.isArray(body.solution_refs)
              ? { solution_refs: body.solution_refs as Story["solution_refs"] }
              : {}),
            ...(Array.isArray(body.criteria)
              ? { criteria: body.criteria.filter((item): item is string => typeof item === "string") }
              : {}),
            ...(body.custom && typeof body.custom === "object" && !Array.isArray(body.custom)
              ? { custom: body.custom as Record<string, unknown> }
              : {}),
            ...(typeof body.state === "string" ? { state: body.state } : {}),
            rev: target.rev + 1,
            updated_at: new Date().toISOString(),
          };
          const index = stories.findIndex((item) => item.id === id);
          stories[index] = updated;
          const response = envelope(updated, trace);
          idempotency.set(key, { fingerprint, response });
          return clone(response);
        }

        if (method === "DELETE" && !action) {
          requirePermission("story.archive", trace);
          const key = requireIdempotency(headers, trace);
          const fingerprint = `${method} ${path} `;
          const prior = idempotency.get(key);
          if (prior) {
            if (prior.fingerprint !== fingerprint) {
              fail(409, "KEY_REUSED", "Idempotency key reused with a different request", trace, "Idempotency-Key");
            }
            record.replayed = true;
            return undefined;
          }
          requireIfMatch(headers, story, trace);
          archivedIds.add(id);
          idempotency.set(key, { fingerprint, response: undefined });
          record.status = 204;
          return undefined;
        }

        if (method === "POST" && action === "links") {
          requirePermission("story.update", trace);
          const key = requireIdempotency(headers, trace);
          const fingerprint = `${method} ${path} ${JSON.stringify(body)}`;
          const prior = idempotency.get(key);
          if (prior) {
            if (prior.fingerprint !== fingerprint) {
              fail(409, "KEY_REUSED", "Idempotency key reused with a different request", trace, "Idempotency-Key");
            }
            record.replayed = true;
            return clone(prior.response);
          }
          const target = requireIfMatch(headers, story, trace);
          const issue = typeof body.issue === "string" ? body.issue.trim() : "";
          const iteration = typeof body.iteration === "string" ? body.iteration.trim() : "";
          const release = typeof body.release === "string" ? body.release.trim() : "";
          if (!issue && !iteration && !release) {
            fail(400, "INVALID_FIELD", "One of issue, iteration, or release is required", trace, "issue");
          }
          const links = clone(target.links);
          if (issue) {
            const issueRef: IssueRef = {
              id: issue,
              identifier: issue,
              title: null,
              status: null,
              url: null,
            };
            if (body.primary === true || !links.issue) links.issue = issueRef;
            else if (!links.sub_issues.some((item) => item.id === issue)) links.sub_issues.push(issueRef);
          }
          let iterationId = target.iteration_id;
          if (iteration) {
            iterationId = iteration;
            links.iteration = { id: iteration, title: null };
          }
          let releaseId = target.release_id;
          if (release) {
            releaseId = release;
            links.release = { id: release, title: null };
          }
          const updated: Story = {
            ...target,
            links,
            iteration_id: iterationId,
            release_id: releaseId,
            rev: target.rev + 1,
            updated_at: new Date().toISOString(),
          };
          const index = stories.findIndex((item) => item.id === id);
          stories[index] = updated;
          const response = envelope(updated, trace);
          idempotency.set(key, { fingerprint, response });
          return clone(response);
        }

        if (method === "POST" && action === "dispatch") {
          requirePermission("story.dispatch", trace);
          const key = requireIdempotency(headers, trace);
          const fingerprint = `${method} ${path} ${JSON.stringify(body)}`;
          const prior = idempotency.get(key);
          if (prior) {
            if (prior.fingerprint !== fingerprint) {
              fail(409, "KEY_REUSED", "Idempotency key reused with a different request", trace, "Idempotency-Key");
            }
            record.replayed = true;
            return clone(prior.response);
          }
          const target = requireIfMatch(headers, story, trace);
          const assignee = asReceiver(body.assignee);
          if (!assignee) fail(400, "INVALID_FIELD", "assignee is invalid", trace, "assignee");
          if (typeof body.stage !== "string" || body.stage.trim().length === 0) {
            fail(400, "INVALID_FIELD", "stage is required", trace, "stage");
          }
          const links = clone(target.links);
          if (!links.issue) {
            links.issue = {
              id: nextId("issue"),
              identifier: `ST-${sequence}`,
              title: target.title,
              status: "todo",
              url: null,
            };
          }
          const now = new Date().toISOString();
          const updated: Story = {
            ...target,
            links,
            dispatch: {
              assignee,
              stage: body.stage.trim(),
              main_issue: links.issue,
              sub_issues: clone(links.sub_issues),
              dispatched_at: now,
            },
            rev: target.rev + 1,
            updated_at: now,
          };
          const index = stories.findIndex((item) => item.id === id);
          stories[index] = updated;
          const response = envelope(updated, trace);
          idempotency.set(key, { fingerprint, response });
          return clone(response);
        }
      }

      fail(404, "NOT_FOUND", "Route not found", trace);
    } catch (error) {
      if (error instanceof ApiError) {
        record.status = error.status;
        const bodyObj = error.body as { code?: string } | undefined;
        if (bodyObj?.code) record.code = bodyObj.code;
      }
      throw error;
    }
  };

  return {
    stories,
    requests,
    client: { request },
    setAllowedActions(actions: string[]) {
      allowedActions = [...actions];
    },
    bumpRev(id: string) {
      const story = stories.find((item) => item.id === id);
      if (story) story.rev += 1;
    },
    setUnauthenticated(value: boolean) {
      unauthenticated = value;
    },
    archivedIds,
  };
}

export const MOCK_COLLAB_TRACE_PREFIX = "mock-trace";
export const MOCK_STORY_PERMISSIONS = ALL_STORY_ACTIONS;
