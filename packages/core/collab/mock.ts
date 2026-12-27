import { ApiError } from "../api/errors";
import type { CollabScope } from "./types";
import type {
  Receiver,
  Story,
  StoryEvidence,
  StoryLink,
  StoryListResult,
  StoryType,
} from "./schema";
import {
  COLLAB_MISSING_EVIDENCE_KINDS,
  STORY_PERMISSION_ACTIONS,
  EMPTY_DISPATCH,
  StoryEvidenceSchema,
  StoryLinkSchema,
  StorySchema,
} from "./schema";
import { COLLAB_BASE } from "./api";

/**
 * In-memory implementation of the collaboration contract v0.1.1 story slice.
 *
 * It is a contract mock, not a unit test double: it enforces the envelope
 * shape, strict request fields, `Idempotency-Key` replay/`KEY_REUSED`,
 * `If-Match` `REV_CONFLICT`, `DENIED` permission checks, cursor pagination
 * bound to filters, scope validation, and the error catalog. Tests install its
 * `client` through `setApiInstance` so the real API module, Query hooks and
 * pages run against simulated contract responses; no real backend or database
 * is involved.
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

const ALL_STORY_ACTIONS = [...STORY_PERMISSION_ACTIONS];

export const MOCK_COLLAB_IDS = {
  tenant: "11111111-1111-4111-8111-111111111111",
  workspace: "22222222-2222-4222-8222-222222222222",
  epic1: "33333333-3333-4333-8333-333333333333",
  epic2: "33333333-3333-4333-8333-333333333334",
  requirement1: "44444444-4444-4444-8444-444444444441",
  baseline1: "44444444-4444-4444-8444-444444444442",
  solution1: "55555555-5555-4555-8555-555555555551",
  solution0: "55555555-5555-4555-8555-555555555550",
  iteration1: "66666666-6666-4666-8666-666666666661",
  release1: "77777777-7777-4777-8777-777777777771",
  release2: "77777777-7777-4777-8777-777777777772",
  issue101: "88888888-8888-4888-8888-888888888811",
  issue102: "88888888-8888-4888-8888-888888888812",
  issue103: "88888888-8888-4888-8888-888888888813",
  issue201: "88888888-8888-4888-8888-888888888821",
  run101: "99999999-9999-4999-8999-999999999911",
  pr101: "99999999-9999-4999-8999-999999999912",
  user1: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1",
  user2: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2",
  agent1: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb1",
  agent2: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb2",
  story101: "cccccccc-cccc-4ccc-8ccc-cccccccccc01",
  story102: "cccccccc-cccc-4ccc-8ccc-cccccccccc02",
  story103: "cccccccc-cccc-4ccc-8ccc-cccccccccc03",
} as const;

const IDS = MOCK_COLLAB_IDS;

const clone = <T>(value: T): T => JSON.parse(JSON.stringify(value)) as T;

const DEFAULT_SCOPE: CollabScope = {
  kind: "workspace",
  tenant_id: IDS.tenant,
  workspace_id: IDS.workspace,
};

function contractActions(permissions: string[]): string[] {
  const actions: string[] = [];
  if (permissions.includes("story.update")) actions.push("update");
  if (permissions.includes("story.archive")) actions.push("archive");
  if (permissions.includes("story.dispatch")) actions.push("dispatch");
  return actions;
}

const SCOPES = {
  tenant: "tenant",
  workspace: "workspace",
  project: "project",
} as const;

function parseScope(value: unknown, trace: string): CollabScope {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    fail(400, "INVALID_FIELD", "scope is required", trace, "scope");
  }
  const raw = value as Record<string, unknown>;
  if (raw.kind !== "tenant" && raw.kind !== "workspace" && raw.kind !== "project") {
    fail(400, "INVALID_FIELD", "scope.kind is invalid", trace, "scope.kind");
  }
  if (typeof raw.tenant_id !== "string" || raw.tenant_id.trim().length === 0) {
    fail(400, "INVALID_FIELD", "scope.tenant_id is required", trace, "scope.tenant_id");
  }
  if (raw.kind === "workspace" && (typeof raw.workspace_id !== "string" || raw.workspace_id.trim().length === 0)) {
    fail(400, "INVALID_FIELD", "scope.workspace_id is required", trace, "scope.workspace_id");
  }
  if (raw.kind === "project" && (typeof raw.project_id !== "string" || raw.project_id.trim().length === 0)) {
    fail(400, "INVALID_FIELD", "scope.project_id is required", trace, "scope.project_id");
  }
  const workspaceId = typeof raw.workspace_id === "string" ? raw.workspace_id.trim() : "";
  const projectId = typeof raw.project_id === "string" ? raw.project_id.trim() : "";
  return {
    kind: SCOPES[raw.kind],
    tenant_id: raw.tenant_id.trim(),
    ...(workspaceId ? { workspace_id: workspaceId } : {}),
    ...(projectId ? { project_id: projectId } : {}),
  };
}

const makeLink = (seed: Partial<StoryLink>): StoryLink => StoryLinkSchema.parse(seed);
const makeEvidence = (seed: Partial<StoryEvidence>): StoryEvidence => StoryEvidenceSchema.parse(seed);

export function createSeedStories(): Story[] {
  const traceBase = {
    requirement_id: IDS.requirement1,
    requirement_title: "Synthetic baseline requirement",
    baseline_id: IDS.baseline1,
    epic_id: IDS.epic1,
    solution_refs: [IDS.solution1, IDS.solution0],
    iteration: IDS.iteration1,
    release: IDS.release1,
    issues: [IDS.issue101, IDS.issue102, IDS.issue103],
    runs: [IDS.run101],
    pull_requests: [IDS.pr101],
    evidence_ids: ["ev-test-101", "ev-delivery-101", IDS.run101, IDS.pr101],
  };

  return StorySchema.array().parse([
    {
      id: IDS.story101,
      rev: 3,
      scope: clone(DEFAULT_SCOPE),
      code: "ST-CCCCCC01",
      epic_id: IDS.epic1,
      epic: IDS.epic1,
      title: "Export tenant audit log as CSV",
      description: "Auditors can download the filtered audit log as CSV.",
      type: "user_story",
      state: "in_progress",
      owner_type: "user",
      owner_id: IDS.user1,
      followers: [IDS.agent1],
      solution_refs: [IDS.solution1, IDS.solution0],
      criteria: ["CSV includes every filtered row", "Download is audited", "Guests cannot export"],
      custom: { priority: "high" },
      state_linkage: { in_progress: "active", done: "done" },
      baseline_id: IDS.baseline1,
      stale: false,
      stale_reason: null,
      progress: 65,
      dispatch: {
        assignee_type: "agent",
        assignee_id: IDS.agent1,
        stage: "execution",
        dispatched_by: IDS.user1,
        dispatched_at: "2026-12-01T08:00:00Z",
      },
      archived_at: null,
      links: [
        {
          id: "link-101-issue-main",
          kind: "issue",
          issue_id: IDS.issue101,
          primary: true,
          rev: 2,
          unavailable: false,
          target_title: "Export audit log CSV",
          target_state: "in_progress",
          issue_number: 101,
          created_by: IDS.user1,
          updated_by: IDS.user1,
          created_at: "2026-11-28T08:00:00Z",
          updated_at: "2026-12-01T08:00:00Z",
        },
        {
          id: "link-101-issue-sub-1",
          kind: "issue",
          issue_id: IDS.issue102,
          primary: false,
          rev: 1,
          unavailable: false,
          target_title: "Add CSV download endpoint",
          target_state: "done",
          issue_number: 102,
          created_by: IDS.user1,
          updated_by: IDS.user1,
          created_at: "2026-11-29T08:00:00Z",
          updated_at: "2026-11-29T08:00:00Z",
        },
        {
          id: "link-101-issue-sub-2",
          kind: "issue",
          issue_id: IDS.issue103,
          primary: false,
          rev: 1,
          unavailable: false,
          target_title: "Tenant console export button",
          target_state: "in_progress",
          issue_number: 103,
          created_by: IDS.user1,
          updated_by: IDS.user1,
          created_at: "2026-11-30T08:00:00Z",
          updated_at: "2026-11-30T08:00:00Z",
        },
        {
          id: "link-101-iteration",
          kind: "iteration",
          iteration_id: IDS.iteration1,
          primary: false,
          rev: 1,
          unavailable: false,
          target_title: "Sprint 12",
          target_state: "plan",
          created_by: IDS.user1,
          updated_by: IDS.user1,
          created_at: "2026-11-28T08:00:00Z",
          updated_at: "2026-11-28T08:00:00Z",
        },
        {
          id: "link-101-release",
          kind: "release",
          release_id: IDS.release1,
          primary: false,
          rev: 1,
          unavailable: false,
          target_title: "v1.0",
          target_state: "plan",
          created_by: IDS.user1,
          updated_by: IDS.user1,
          created_at: "2026-11-28T08:00:00Z",
          updated_at: "2026-11-28T08:00:00Z",
        },
      ],
      evidence: [
        {
          id: "ev-test-101",
          source: "explicit",
          kind: "test",
          issue_id: IDS.issue101,
          test_ref: "go test ./internal/tenant/...",
          delivery_note: "All pass",
          created_at: "2026-12-01T10:00:00Z",
        },
        {
          id: "ev-delivery-101",
          source: "explicit",
          kind: "delivery",
          issue_id: IDS.issue101,
          delivery_note: "Synthetic delivery note for the CSV story",
          created_at: "2026-12-01T10:05:00Z",
        },
        {
          id: IDS.run101,
          source: "upstream",
          kind: "run",
          issue_id: IDS.issue101,
          run_id: IDS.run101,
          status: "completed",
          title: "run completed",
          created_at: "2026-12-01T09:00:00Z",
        },
        {
          id: IDS.pr101,
          source: "upstream",
          kind: "pr",
          issue_id: IDS.issue101,
          pr_id: IDS.pr101,
          status: "open",
          title: "Add CSV audit export",
          url: "https://example.test/pr/12",
          created_at: "2026-12-01T09:30:00Z",
        },
      ],
      missing_evidence: [],
      trace: clone(traceBase),
      created_by: IDS.user1,
      updated_by: IDS.user1,
      created_at: "2026-11-28T08:00:00Z",
      updated_at: "2026-12-01T10:00:00Z",
      allowed_actions: [],
    },
    {
      id: IDS.story102,
      rev: 1,
      scope: clone(DEFAULT_SCOPE),
      code: "ST-CCCCCC02",
      epic_id: IDS.epic1,
      epic: IDS.epic1,
      title: "Add story evidence lookup endpoint",
      description: "Execution-side projection exposes evidence ids for a story.",
      type: "enabler_story",
      state: "draft",
      owner_type: "agent",
      owner_id: IDS.agent2,
      followers: [IDS.user1],
      solution_refs: [IDS.solution0],
      criteria: ["Projection only carries ids"],
      custom: {},
      state_linkage: {},
      baseline_id: IDS.baseline1,
      stale: true,
      stale_reason: "Referenced solution version is not active",
      progress: 0,
      dispatch: EMPTY_DISPATCH(),
      archived_at: null,
      links: [],
      evidence: [],
      missing_evidence: [...COLLAB_MISSING_EVIDENCE_KINDS],
      trace: {
        requirement_id: IDS.requirement1,
        requirement_title: "Synthetic baseline requirement",
        baseline_id: IDS.baseline1,
        epic_id: IDS.epic1,
        solution_refs: [IDS.solution0],
        iteration: null,
        release: null,
        issues: [],
        runs: [],
        pull_requests: [],
        evidence_ids: [],
      },
      created_by: IDS.user1,
      updated_by: IDS.user1,
      created_at: "2026-12-02T08:00:00Z",
      updated_at: "2026-12-02T08:00:00Z",
      allowed_actions: [],
    },
    {
      id: IDS.story103,
      rev: 2,
      scope: clone(DEFAULT_SCOPE),
      code: "ST-CCCCCC03",
      epic_id: IDS.epic2,
      epic: IDS.epic2,
      title: "Show stale solution reference marker",
      description: null,
      type: "user_story",
      state: "done",
      owner_type: "user",
      owner_id: IDS.user2,
      followers: [],
      solution_refs: [IDS.solution0],
      criteria: ["Stale references are visibly marked"],
      custom: { area: "collab" },
      state_linkage: { done: "done" },
      baseline_id: IDS.baseline1,
      stale: true,
      stale_reason: "Referenced solution version is stale",
      progress: 100,
      dispatch: EMPTY_DISPATCH(),
      archived_at: null,
      links: [
        {
          id: "link-103-issue-main",
          kind: "issue",
          issue_id: IDS.issue201,
          primary: true,
          rev: 1,
          unavailable: false,
          target_title: "Stale reference marker",
          target_state: "done",
          issue_number: 201,
          created_by: IDS.user2,
          updated_by: IDS.user2,
          created_at: "2026-11-20T08:00:00Z",
          updated_at: "2026-11-25T08:00:00Z",
        },
        {
          id: "link-103-release",
          kind: "release",
          release_id: IDS.release2,
          primary: false,
          rev: 1,
          unavailable: false,
          target_title: "v1.1",
          target_state: "done",
          created_by: IDS.user2,
          updated_by: IDS.user2,
          created_at: "2026-11-20T08:00:00Z",
          updated_at: "2026-11-25T08:00:00Z",
        },
      ],
      evidence: [
        {
          id: "ev-text-103",
          source: "explicit",
          kind: "delivery",
          issue_id: IDS.issue201,
          delivery_note: "Verified in story detail review",
          created_at: "2026-11-25T08:00:00Z",
        },
      ],
      missing_evidence: ["run", "pr", "test"],
      trace: {
        requirement_id: IDS.requirement1,
        requirement_title: "Synthetic baseline requirement",
        baseline_id: IDS.baseline1,
        epic_id: IDS.epic2,
        solution_refs: [IDS.solution0],
        iteration: null,
        release: IDS.release2,
        issues: [IDS.issue201],
        runs: [],
        pull_requests: [],
        evidence_ids: ["ev-text-103"],
      },
      created_by: IDS.user2,
      updated_by: IDS.user2,
      created_at: "2026-11-20T08:00:00Z",
      updated_at: "2026-11-25T08:00:00Z",
      allowed_actions: [],
    },
  ]);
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

function rejectUnknown(body: Record<string, unknown>, allowed: string[], trace: string) {
  for (const key of Object.keys(body)) {
    if (!allowed.includes(key)) {
      fail(400, "INVALID_FIELD", `unknown field ${key}`, trace, key);
    }
  }
}

/** Parse the wire `{ type, id }` receiver and map it to the UI receiver shape. */
function asWireReceiver(value: unknown): Receiver | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const raw = value as Record<string, unknown>;
  if (raw.type !== "user" && raw.type !== "agent") return null;
  if (typeof raw.id !== "string" || raw.id.trim().length === 0) return null;
  return { kind: raw.type, id: raw.id.trim(), name: null, email: null };
}

function requireStringArray(value: unknown, field: string, trace: string): string[] {
  if (!Array.isArray(value) || value.some((item) => typeof item !== "string")) {
    fail(400, "INVALID_FIELD", `${field} must be an array of strings`, trace, field);
  }
  return (value as string[]).map((item) => item.trim()).filter((item) => item.length > 0);
}

function parseStateLinkage(value: unknown, trace: string): Record<string, string> {
  if (value === null) return {};
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    fail(400, "INVALID_FIELD", "state_linkage must be an object", trace, "state_linkage");
  }
  const out: Record<string, string> = {};
  for (const [key, raw] of Object.entries(value as Record<string, unknown>)) {
    if (typeof raw !== "string") {
      fail(400, "INVALID_FIELD", "state_linkage values must be strings", trace, "state_linkage");
    }
    out[key] = raw;
  }
  return out;
}

function parseProgress(value: unknown, trace: string): number {
  if (typeof value !== "number" || !Number.isInteger(value) || value < 0 || value > 100) {
    fail(400, "INVALID_FIELD", "progress must be an integer between 0 and 100", trace, "progress");
  }
  return value;
}

function isProvided(body: Record<string, unknown>, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(body, key) && body[key] !== undefined;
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

const CREATE_FIELDS = [
  "scope",
  "epic",
  "title",
  "description",
  "type",
  "state",
  "owner",
  "followers",
  "solution_refs",
  "criteria",
  "custom",
  "state_linkage",
  "progress",
];

const PATCH_FIELDS = [
  "type",
  "title",
  "description",
  "state",
  "owner",
  "followers",
  "solution_refs",
  "criteria",
  "custom",
  "state_linkage",
  "progress",
];

const LINK_FIELDS = ["issue", "primary", "iteration", "release", "evidence"];
const EVIDENCE_FIELDS = ["issue", "run", "pr", "test", "test_ref", "delivery", "delivery_note"];
const DISPATCH_FIELDS = [
  "issue",
  "sub_issues",
  "assignee",
  "stage",
  "generate_issue",
  "title",
  "description",
];

const DETAIL_ONLY_FIELDS = ["links", "evidence", "missing_evidence", "trace"] as const;

function stripDetailFields(story: Story): Record<string, unknown> {
  const copy = clone(story) as unknown as Record<string, unknown>;
  for (const key of DETAIL_ONLY_FIELDS) delete copy[key];
  delete copy.allowed_actions;
  return copy;
}

export function createCollabMockServer(options: MockCollabServerOptions = {}): MockCollabServer {
  const stories: Story[] = clone(options.stories ?? createSeedStories());
  const requests: MockCollaboratorRequest[] = [];
  const idempotency = new Map<string, { fingerprint: string; response: unknown }>();
  const tracePrefix = options.traceIdPrefix ?? "mock-trace";
  let allowedActions = [...(options.allowedActions ?? ALL_STORY_ACTIONS)];
  let unauthenticated = options.unauthenticated ?? false;
  let sequence = 200;

  const nextId = () => {
    sequence += 1;
    return `00000000-0000-4000-8000-${String(sequence).padStart(12, "0")}`;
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
    if (!story) {
      fail(404, "NOT_FOUND", "Story not found", trace);
    }
    if (story.archived_at) {
      fail(422, "INVALID_EDGE", "story is archived", trace);
    }
    const raw = headers["If-Match"];
    if (typeof raw !== "string" || raw.startsWith("W/")) {
      fail(400, "INVALID_FIELD", "If-Match is required", trace, "If-Match");
    }
    const unquoted = raw.replace(/^"|"$/g, "");
    if (!/^\d+$/.test(unquoted)) {
      fail(400, "INVALID_FIELD", "If-Match must be a revision integer", trace, "If-Match");
    }
    if (Number(unquoted) !== story.rev) {
      fail(409, "REV_CONFLICT", "Revision conflict", trace, "If-Match");
    }
    return story;
  };

  const actionsFor = (story?: Story): string[] => {
    if (story?.archived_at) return [];
    return contractActions(allowedActions);
  };

  const envelope = (story: Story, trace: string, overrideActions?: string[]) => {
    const { allowed_actions: _ignored, ...data } = story;
    return {
      data: clone(data),
      allowed_actions: overrideActions ?? actionsFor(story),
      trace_id: trace,
    };
  };

  const recomputeDerived = (story: Story) => {
    const present = new Set(story.evidence.map((item) => item.kind));
    story.missing_evidence = COLLAB_MISSING_EVIDENCE_KINDS.filter((kind) => !present.has(kind));
    const baseTrace = story.trace;
    story.trace = {
      requirement_id: baseTrace?.requirement_id ?? "",
      requirement_title: baseTrace?.requirement_title ?? null,
      baseline_id: story.baseline_id ?? baseTrace?.baseline_id ?? "",
      epic_id: story.epic_id,
      solution_refs: [...story.solution_refs],
      iteration: story.links.find((link) => link.kind === "iteration")?.iteration_id ?? null,
      release: story.links.find((link) => link.kind === "release")?.release_id ?? null,
      issues: story.links
        .filter((link) => link.kind === "issue" && link.issue_id)
        .map((link) => link.issue_id as string),
      runs: story.evidence
        .filter((item) => item.kind === "run" && item.run_id)
        .map((item) => item.run_id as string),
      pull_requests: story.evidence
        .filter((item) => item.kind === "pr" && item.pr_id)
        .map((item) => item.pr_id as string),
      evidence_ids: story.evidence
        .filter((item) => item.source === "explicit")
        .map((item) => item.id),
    };
  };

  const currentIteration = (story: Story): string | null =>
    story.links.find((link) => link.kind === "iteration")?.iteration_id ?? null;
  const currentRelease = (story: Story): string | null =>
    story.links.find((link) => link.kind === "release")?.release_id ?? null;

  const filteredStories = (params: URLSearchParams): Story[] => {
    const type = params.get("type");
    const owner = params.get("owner");
    const state = params.get("state");
    const epic = params.get("epic_id") ?? params.get("epic");
    const iteration = params.get("iteration_id") ?? params.get("iteration");
    const release = params.get("release_id") ?? params.get("release");
    const baseline = params.get("baseline_id");
    const requirement = params.get("requirement_id");
    const includeArchived = params.get("include_archived") === "true";
    return stories.filter((story) => {
      if (!includeArchived && story.archived_at) return false;
      if (type && story.type !== type) return false;
      if (owner && story.owner_id !== owner) return false;
      if (state && story.state !== state) return false;
      if (epic && story.epic_id !== epic && story.epic !== epic) return false;
      if (iteration && currentIteration(story) !== iteration) return false;
      if (release && currentRelease(story) !== release) return false;
      if (baseline && story.baseline_id !== baseline) return false;
      if (requirement && story.trace?.requirement_id !== requirement) return false;
      return true;
    });
  };

  const listResponse = (url: URL, trace: string): StoryListResult => {
    const params = url.searchParams;
    const fingerprint = [
      "type",
      "owner",
      "state",
      "epic_id",
      "epic",
      "iteration_id",
      "iteration",
      "release_id",
      "release",
      "baseline_id",
      "requirement_id",
      "include_archived",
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
    const next = offset + limit < all.length ? cursorEncode(offset + limit, fingerprint) : "";
    return {
      items: clone(page.map(stripDetailFields)) as unknown as Story[],
      next_cursor: next,
      trace_id: trace,
    };
  };

  const lookupIssue = (issueId: string, storiesList: Story[]): StoryLink | null => {
    for (const item of storiesList) {
      const existing = item.links.find((link) => link.kind === "issue" && link.issue_id === issueId);
      if (existing) return clone(existing);
    }
    return null;
  };

  const saveStory = (index: number, story: Story) => {
    recomputeDerived(story);
    stories[index] = story;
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
        rejectUnknown(body, CREATE_FIELDS, trace);
        const scope = parseScope(body.scope, trace);
        if (typeof body.title !== "string" || body.title.trim().length === 0) {
          fail(400, "INVALID_FIELD", "title is required", trace, "title");
        }
        if (typeof body.epic !== "string" || body.epic.trim().length === 0) {
          fail(400, "INVALID_FIELD", "epic is required", trace, "epic");
        }
        if (!isStoryType(body.type)) {
          fail(400, "INVALID_FIELD", "type is invalid", trace, "type");
        }
        let owner: Receiver | null = null;
        if (body.owner !== undefined && body.owner !== null) {
          owner = asWireReceiver(body.owner);
          if (!owner) fail(400, "INVALID_FIELD", "owner is invalid", trace, "owner");
        }
        if (body.description !== undefined && body.description !== null && typeof body.description !== "string") {
          fail(400, "INVALID_FIELD", "description must be a string", trace, "description");
        }
        if (body.state !== undefined && (typeof body.state !== "string" || body.state.trim().length === 0)) {
          fail(400, "INVALID_FIELD", "state must be a non-empty string", trace, "state");
        }
        const followers = body.followers === undefined ? [] : requireStringArray(body.followers, "followers", trace);
        const solutionRefs =
          body.solution_refs === undefined
            ? []
            : requireStringArray(body.solution_refs, "solution_refs", trace);
        const criteria =
          body.criteria === undefined
            ? []
            : requireStringArray(body.criteria, "criteria", trace);
        let custom: Record<string, unknown> = {};
        if (body.custom !== undefined) {
          if (!body.custom || typeof body.custom !== "object" || Array.isArray(body.custom)) {
            fail(400, "INVALID_FIELD", "custom must be an object", trace, "custom");
          }
          custom = body.custom as Record<string, unknown>;
        }
        const stateLinkage = body.state_linkage === undefined ? {} : parseStateLinkage(body.state_linkage, trace);
        const progress = body.progress === undefined ? 0 : parseProgress(body.progress, trace);
        const now = new Date().toISOString();
        const id = nextId();
        const story: Story = {
          id,
          rev: 1,
          scope: {
            ...scope,
            workspace_id: scope.workspace_id ?? null,
            project_id: scope.project_id ?? null,
          },
          code: `ST-${sequence}`,
          epic_id: body.epic.trim(),
          epic: body.epic.trim(),
          title: body.title.trim(),
          description: typeof body.description === "string" ? body.description : null,
          type: body.type,
          state: typeof body.state === "string" ? body.state.trim() : "draft",
          owner_type: owner?.kind ?? null,
          owner_id: owner?.id ?? null,
          followers,
          solution_refs: solutionRefs,
          criteria,
          custom,
          state_linkage: stateLinkage,
          baseline_id: IDS.baseline1,
          stale: false,
          stale_reason: null,
          progress,
          dispatch: EMPTY_DISPATCH(),
          archived_at: null,
          links: [],
          evidence: [],
          missing_evidence: [...COLLAB_MISSING_EVIDENCE_KINDS],
          trace: {
            requirement_id: IDS.requirement1,
            requirement_title: "Synthetic baseline requirement",
            baseline_id: IDS.baseline1,
            epic_id: body.epic.trim(),
            solution_refs: [...solutionRefs],
            iteration: null,
            release: null,
            issues: [],
            runs: [],
            pull_requests: [],
            evidence_ids: [],
          },
          created_by: IDS.user1,
          updated_by: IDS.user1,
          created_at: now,
          updated_at: now,
          allowed_actions: [],
        };
        recomputeDerived(story);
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
          if (!story) {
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
          rejectUnknown(body, PATCH_FIELDS, trace);
          const target = requireIfMatch(headers, story, trace);
          if (isProvided(body, "title") && (typeof body.title !== "string" || body.title.trim().length === 0)) {
            fail(400, "INVALID_FIELD", "title must not be empty", trace, "title");
          }
          if (isProvided(body, "type") && !isStoryType(body.type)) {
            fail(400, "INVALID_FIELD", "type is invalid", trace, "type");
          }
          if (isProvided(body, "description") && typeof body.description !== "string") {
            fail(400, "INVALID_FIELD", "description must be a string", trace, "description");
          }
          if (isProvided(body, "state") && (typeof body.state !== "string" || body.state.trim().length === 0)) {
            fail(400, "INVALID_FIELD", "state must be a non-empty string", trace, "state");
          }
          let owner: Receiver | null | undefined;
          if (isProvided(body, "owner")) {
            owner = body.owner === null ? null : asWireReceiver(body.owner);
            if (body.owner !== null && !owner) {
              fail(400, "INVALID_FIELD", "owner is invalid", trace, "owner");
            }
          }
          const followers =
            isProvided(body, "followers") ? requireStringArray(body.followers, "followers", trace) : undefined;
          const solutionRefs =
            isProvided(body, "solution_refs")
              ? requireStringArray(body.solution_refs, "solution_refs", trace)
              : undefined;
          const criteria =
            isProvided(body, "criteria") ? requireStringArray(body.criteria, "criteria", trace) : undefined;
          let custom: Record<string, unknown> | undefined;
          if (isProvided(body, "custom")) {
            if (!body.custom || typeof body.custom !== "object" || Array.isArray(body.custom)) {
              fail(400, "INVALID_FIELD", "custom must be an object", trace, "custom");
            }
            custom = body.custom as Record<string, unknown>;
          }
          const stateLinkage =
            isProvided(body, "state_linkage")
              ? parseStateLinkage(body.state_linkage, trace)
              : undefined;
          const progress = isProvided(body, "progress") ? parseProgress(body.progress, trace) : undefined;
          const updated: Story = {
            ...target,
            ...(typeof body.title === "string" ? { title: body.title.trim() } : {}),
            ...(typeof body.description === "string" ? { description: body.description } : {}),
            ...(isStoryType(body.type) ? { type: body.type } : {}),
            ...(typeof body.state === "string" ? { state: body.state.trim() } : {}),
            ...(owner !== undefined
              ? { owner_type: owner?.kind ?? null, owner_id: owner?.id ?? null }
              : {}),
            ...(followers !== undefined ? { followers } : {}),
            ...(solutionRefs !== undefined ? { solution_refs: solutionRefs } : {}),
            ...(criteria !== undefined ? { criteria } : {}),
            ...(custom !== undefined ? { custom } : {}),
            ...(stateLinkage !== undefined ? { state_linkage: stateLinkage } : {}),
            ...(progress !== undefined ? { progress } : {}),
            rev: target.rev + 1,
            updated_by: IDS.user1,
            updated_at: new Date().toISOString(),
          };
          const index = stories.findIndex((item) => item.id === id);
          saveStory(index, updated);
          const response = envelope(updated, trace);
          idempotency.set(key, { fingerprint, response });
          return clone(response);
        }

        if (method === "DELETE" && !action) {
          requirePermission("story.archive", trace);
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
          const now = new Date().toISOString();
          const archived: Story = {
            ...target,
            archived_at: now,
            rev: target.rev + 1,
            updated_by: IDS.user1,
            updated_at: now,
          };
          const index = stories.findIndex((item) => item.id === id);
          saveStory(index, archived);
          const response = envelope(archived, trace, []);
          idempotency.set(key, { fingerprint, response });
          return clone(response);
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
          rejectUnknown(body, LINK_FIELDS, trace);
          const target = requireIfMatch(headers, story, trace);
          const hasIssue = isProvided(body, "issue");
          const hasIteration = isProvided(body, "iteration");
          const hasRelease = isProvided(body, "release");
          const hasEvidence = isProvided(body, "evidence");
          if (!hasIssue && !hasIteration && !hasRelease && !hasEvidence) {
            fail(400, "INVALID_FIELD", "One of issue, iteration, release, or evidence is required", trace, "issue");
          }
          if (hasIssue && body.issue !== null && (typeof body.issue !== "string" || body.issue.trim().length === 0)) {
            fail(400, "INVALID_FIELD", "issue must be a UUID or null", trace, "issue");
          }
          if (isProvided(body, "primary") && typeof body.primary !== "boolean") {
            fail(400, "INVALID_FIELD", "primary must be a boolean", trace, "primary");
          }
          if (body.primary === true && (!hasIssue || body.issue === null)) {
            fail(400, "INVALID_FIELD", "primary requires a non-null issue", trace, "primary");
          }
          if (hasIteration && body.iteration !== null && (typeof body.iteration !== "string" || body.iteration.trim().length === 0)) {
            fail(400, "INVALID_FIELD", "iteration must be a UUID or null", trace, "iteration");
          }
          if (hasRelease && body.release !== null && (typeof body.release !== "string" || body.release.trim().length === 0)) {
            fail(400, "INVALID_FIELD", "release must be a UUID or null", trace, "release");
          }

          const links = clone(target.links);
          const now = new Date().toISOString();
          if (hasIssue) {
            const issue = typeof body.issue === "string" ? body.issue.trim() : null;
            if (issue === null) {
              links.splice(0, links.length, ...links.filter((link) => link.kind !== "issue"));
            } else {
              const existing = links.find((link) => link.kind === "issue" && link.issue_id === issue);
              const seedLink = existing ?? lookupIssue(issue, stories);
              if (body.primary === true) {
                for (const link of links) {
                  if (link.kind === "issue" && link.issue_id !== issue) link.primary = false;
                }
              }
              if (existing) {
                existing.primary = body.primary === true ? true : existing.primary;
                existing.rev += 1;
                existing.updated_at = now;
              } else {
                links.push(makeLink({
                  id: nextId(),
                  kind: "issue",
                  issue_id: issue,
                  primary: body.primary === true,
                  rev: 1,
                  unavailable: false,
                  target_title: seedLink?.target_title ?? null,
                  target_state: seedLink?.target_state ?? null,
                  issue_number: seedLink?.issue_number ?? null,
                  created_by: IDS.user1,
                  updated_by: IDS.user1,
                  created_at: now,
                  updated_at: now,
                }));
              }
            }
          }
          if (hasIteration) {
            const iteration = typeof body.iteration === "string" ? body.iteration.trim() : null;
            const others = links.filter((link) => link.kind !== "iteration");
            if (iteration) {
              others.push(makeLink({
                id: nextId(),
                kind: "iteration",
                iteration_id: iteration,
                primary: false,
                rev: 1,
                unavailable: false,
                target_title: null,
                target_state: null,
                created_by: IDS.user1,
                updated_by: IDS.user1,
                created_at: now,
                updated_at: now,
              }));
            }
            links.splice(0, links.length, ...others);
          }
          if (hasRelease) {
            const release = typeof body.release === "string" ? body.release.trim() : null;
            const others = links.filter((link) => link.kind !== "release");
            if (release) {
              others.push(makeLink({
                id: nextId(),
                kind: "release",
                release_id: release,
                primary: false,
                rev: 1,
                unavailable: false,
                target_title: null,
                target_state: null,
                created_by: IDS.user1,
                updated_by: IDS.user1,
                created_at: now,
                updated_at: now,
              }));
            }
            links.splice(0, links.length, ...others);
          }

          const evidence = clone(target.evidence);
          if (hasEvidence) {
            if (!body.evidence || typeof body.evidence !== "object" || Array.isArray(body.evidence)) {
              fail(400, "INVALID_FIELD", "evidence must be an object", trace, "evidence");
            }
            const raw = body.evidence as Record<string, unknown>;
            rejectUnknown(raw, EVIDENCE_FIELDS, trace);
            const evidenceIssue = typeof raw.issue === "string" ? raw.issue.trim() : null;
            if (raw.issue !== undefined && raw.issue !== null && !evidenceIssue) {
              fail(400, "INVALID_FIELD", "evidence.issue must be a UUID or null", trace, "evidence.issue");
            }
            if (evidenceIssue) {
              const linked = links.some((link) => link.kind === "issue" && link.issue_id === evidenceIssue);
              if (!linked) {
                fail(
                  422,
                  "INVALID_EDGE",
                  "evidence issue must be linked to the story",
                  trace,
                  "evidence.issue",
                );
              }
            }
            const cleanString = (value: unknown): string | null => {
              if (value === undefined || value === null) return null;
              if (typeof value !== "string" || value.trim().length === 0) {
                fail(400, "INVALID_FIELD", "evidence field must be a non-empty string", trace, "evidence");
              }
              return value.trim();
            };
            const run = cleanString(raw.run);
            const pr = cleanString(raw.pr);
            const test = cleanString(raw.test) ?? cleanString(raw.test_ref);
            const delivery = cleanString(raw.delivery) ?? cleanString(raw.delivery_note);
            if (!run && !pr && !test && !delivery) {
              fail(400, "INVALID_FIELD", "evidence needs run, pr, test, or delivery", trace, "evidence");
            }
            const kind = run ? "run" : pr ? "pr" : test ? "test" : "delivery";
            const record: StoryEvidence = makeEvidence({
              id: nextId(),
              source: "explicit",
              kind,
              issue_id:
                evidenceIssue ??
                links.find((link) => link.kind === "issue" && link.primary)?.issue_id ??
                null,
              run_id: run,
              pr_id: pr,
              test_ref: test,
              delivery_note: delivery,
              created_at: now,
            });
            evidence.push(record);
          }

          const linkedIssueIds = new Set(
            links.filter((link) => link.kind === "issue" && link.issue_id).map((link) => link.issue_id),
          );
          const retainedEvidence = evidence.filter(
            (item) =>
              item.source === "explicit" ||
              (item.issue_id !== null && linkedIssueIds.has(item.issue_id)),
          );

          const updated: Story = {
            ...target,
            links,
            evidence: retainedEvidence,
            rev: target.rev + 1,
            updated_by: IDS.user1,
            updated_at: now,
          };
          const index = stories.findIndex((item) => item.id === id);
          saveStory(index, updated);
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
          rejectUnknown(body, DISPATCH_FIELDS, trace);
          const target = requireIfMatch(headers, story, trace);
          if (body.generate_issue === true) {
            fail(400, "INVALID_FIELD", "generate_issue is unsupported in association mode", trace, "generate_issue");
          }
          if (!DISPATCH_FIELDS.some((field) => isProvided(body, field))) {
            fail(400, "INVALID_FIELD", "At least one dispatch field is required", trace, "issue");
          }
          if (isProvided(body, "issue") && (typeof body.issue !== "string" || body.issue.trim().length === 0)) {
            fail(400, "INVALID_FIELD", "issue must be a UUID", trace, "issue");
          }
          let subIssues: string[] | undefined;
          if (isProvided(body, "sub_issues")) {
            subIssues = requireStringArray(body.sub_issues, "sub_issues", trace);
          }
          let assignee: Receiver | null | undefined;
          if (isProvided(body, "assignee")) {
            assignee = body.assignee === null ? null : asWireReceiver(body.assignee);
            if (body.assignee !== null && !assignee) {
              fail(400, "INVALID_FIELD", "assignee is invalid", trace, "assignee");
            }
          }
          let stage: string | null | undefined;
          if (isProvided(body, "stage")) {
            if (body.stage === null) stage = null;
            else if (typeof body.stage === "string") stage = body.stage.trim();
            else fail(400, "INVALID_FIELD", "stage must be a string or null", trace, "stage");
          }

          const links = clone(target.links);
          const now = new Date().toISOString();
          const issue = typeof body.issue === "string" ? body.issue.trim() : null;
          if (issue) {
            for (const link of links) {
              if (link.kind === "issue" && link.issue_id !== issue) link.primary = false;
            }
            const existing = links.find((link) => link.kind === "issue" && link.issue_id === issue);
            if (existing) {
              existing.primary = true;
              existing.rev += 1;
              existing.updated_at = now;
            } else {
              const seedLink = lookupIssue(issue, stories);
              links.push(makeLink({
                id: nextId(),
                kind: "issue",
                issue_id: issue,
                primary: true,
                rev: 1,
                unavailable: false,
                target_title: seedLink?.target_title ?? null,
                target_state: seedLink?.target_state ?? null,
                issue_number: seedLink?.issue_number ?? null,
                created_by: IDS.user1,
                updated_by: IDS.user1,
                created_at: now,
                updated_at: now,
              }));
            }
          }
          for (const subIssue of subIssues ?? []) {
            if (subIssue === issue) continue;
            const existing = links.find((link) => link.kind === "issue" && link.issue_id === subIssue);
            if (existing) continue;
            const seedLink = lookupIssue(subIssue, stories);
            links.push(makeLink({
              id: nextId(),
              kind: "issue",
              issue_id: subIssue,
              primary: false,
              rev: 1,
              unavailable: false,
              target_title: seedLink?.target_title ?? null,
              target_state: seedLink?.target_state ?? null,
              issue_number: seedLink?.issue_number ?? null,
              created_by: IDS.user1,
              updated_by: IDS.user1,
              created_at: now,
              updated_at: now,
            }));
          }

          const dispatch = {
            ...target.dispatch,
            ...(assignee !== undefined
              ? {
                  assignee_type: assignee?.kind ?? null,
                  assignee_id: assignee?.id ?? null,
                }
              : {}),
            ...(stage !== undefined ? { stage: stage ?? "" } : {}),
            dispatched_by: IDS.user1,
            dispatched_at: now,
          };
          const updated: Story = {
            ...target,
            links,
            dispatch,
            rev: target.rev + 1,
            updated_by: IDS.user1,
            updated_at: now,
          };
          const index = stories.findIndex((item) => item.id === id);
          saveStory(index, updated);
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
    get archivedIds() {
      return new Set(stories.filter((story) => !!story.archived_at).map((story) => story.id));
    },
  };
}

export const MOCK_COLLAB_TRACE_PREFIX = "mock-trace";
export const MOCK_STORY_PERMISSIONS = ALL_STORY_ACTIONS;
