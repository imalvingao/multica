import { vi } from "vitest";
import { ApiClient, setApiInstance } from "@multica/core/api";

export interface CollabTestRequest {
  method: string;
  url: URL;
  headers: Record<string, string>;
  body: unknown;
  rawBody: BodyInit | null | undefined;
}

export interface CollabTestResponse {
  status?: number;
  body?: unknown;
  headers?: Record<string, string>;
}

export type CollabTestHandler = (
  request: CollabTestRequest,
) => CollabTestResponse | undefined;

const TENANT = "11111111-1111-4111-8111-111111111111";
const WORKSPACE = "22222222-2222-4222-8222-222222222222";
export const TEST_IDS = {
  tenant: TENANT,
  workspace: WORKSPACE,
  owner: "33333333-3333-4333-8333-333333333333",
  reviewer: "44444444-4444-4444-8444-444444444444",
  agent: "55555555-5555-4555-8555-555555555555",
  requirement: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  template: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
};

export const TEST_SCOPE = {
  kind: "workspace" as const,
  tenant_id: TENANT,
  workspace_id: WORKSPACE,
};

export const TEST_TEMPLATE = {
  id: TEST_IDS.template,
  scope: TEST_SCOPE,
  rev: 1,
  state: "published",
  type: "feature",
  name: "Feature request",
  description: "Structured feature intake",
  fields: [
    {
      key: "background",
      label: "Background",
      type: "textarea",
      required: true,
      required_on_transition: false,
      options: [],
    },
    {
      key: "level",
      label: "Level",
      type: "select",
      required: false,
      required_on_transition: false,
      options: [
        { value: "p0", label: "P0" },
        { value: "p1", label: "P1" },
      ],
    },
    {
      key: "budget",
      label: "Budget",
      type: "number",
      required: false,
      required_on_transition: true,
      options: [],
    },
  ],
  states: [
    { code: "draft", label: "Draft", initial: true },
    { code: "clarifying", label: "Clarifying", initial: false },
    { code: "reviewing", label: "In review", initial: false },
    { code: "handing_over", label: "Handing over", initial: false },
    { code: "done", label: "Done", initial: false },
  ],
  edges: [
    { from: "draft", to: "clarifying", label: null, required_fields: [] },
    {
      from: "clarifying",
      to: "reviewing",
      label: null,
      requires_comment: true,
      required_fields: ["level"],
    },
    {
      from: "reviewing",
      to: "handing_over",
      label: null,
      requires_receivers: true,
      required_fields: [],
    },
    { from: "reviewing", to: "done", label: null, required_fields: [] },
  ],
  roles: [{ role: "owner", label: "Owner", required: true }],
  allowed_actions: [],
  created_at: null,
  updated_at: null,
};

export function makeRequirement(
  patch: Record<string, unknown> = {},
): Record<string, unknown> {
  return {
    id: TEST_IDS.requirement,
    scope: TEST_SCOPE,
    rev: 3,
    state: "clarifying",
    type: "feature",
    title: "Collaboration workbench",
    owner: TEST_IDS.owner,
    priority: "high",
    values: { background: "Teams need a shared intake flow", level: "p0", budget: 12 },
    roles: [
      {
        role: "owner",
        user: TEST_IDS.owner,
        users: [],
        name: null,
        kind: null,
      },
    ],
    template_id: TEST_IDS.template,
    created_by: TEST_IDS.owner,
    created_at: "2026-01-02T03:04:05Z",
    updated_at: "2026-01-03T03:04:05Z",
    handover_locked: false,
    in_flight: false,
    attachments: [],
    allowed_actions: ["update", "transition"],
    ...patch,
  };
}

function makeResponse(status: number, body: unknown, headers: Record<string, string>) {
  const headerMap = new Map(
    Object.entries(headers).map(([key, value]) => [key.toLowerCase(), value]),
  );
  const response = {
    ok: status >= 200 && status < 300,
    status,
    statusText: String(status),
    headers: {
      get: (name: string) => headerMap.get(name.toLowerCase()) ?? null,
    },
    json: async () => body,
    blob: async () => new Blob([typeof body === "string" ? body : JSON.stringify(body)]),
    clone: () => response,
  };
  return response as unknown as Response;
}

/**
 * Install an in-memory `/api/collab/v1` contract double behind the real
 * ApiClient and fetch boundary, recording every request for assertions.
 */
export function installCollabServer(handler: CollabTestHandler) {
  const calls: CollabTestRequest[] = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input));
    const headers = (init?.headers ?? {}) as Record<string, string>;
    let body: unknown = init?.body;
    if (typeof init?.body === "string") {
      try {
        body = JSON.parse(init.body);
      } catch {
        body = init.body;
      }
    }
    const request: CollabTestRequest = {
      method: init?.method ?? "GET",
      url,
      headers,
      body,
      rawBody: init?.body,
    };
    calls.push(request);
    const result = handler(request) ?? {
      status: 404,
      body: { code: "NOT_FOUND", message: "no route", trace_id: "test" },
    };
    return makeResponse(result.status ?? 200, result.body ?? {}, result.headers ?? {});
  });
  vi.stubGlobal("fetch", fetchMock);
  setApiInstance(new ApiClient("http://test.local"));
  return { calls, fetchMock };
}

export function findCalls(
  calls: CollabTestRequest[],
  method: string,
  pathname: string,
) {
  return calls.filter(
    (call) => call.method === method && call.url.pathname === pathname,
  );
}
