// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "../api/client";
import { setApiInstance } from "../api";
import { ApiError, errorCode } from "../api/errors";
import { collabTemplateApi, COLLAB_API_BASE } from "./api";
import { isCollabRevConflictError } from "./errors";
import {
  emptyTemplateConfig,
  type CollabTemplateConfig,
  type CollabTemplateRecord,
} from "./schema";
import { mockScope } from "./mock";

function validConfig(scope = mockScope("workspace")): CollabTemplateConfig {
  const config = emptyTemplateConfig(scope);
  config.type = "feature";
  config.name = "Feature";
  config.fields = [
    {
      key: "impact",
      label: "Impact",
      type: "select",
      required: true,
      default: "high",
      options: ["high", "low"],
    },
    {
      key: "summary",
      label: "Summary",
      type: "text",
      required: false,
      options: [],
    },
  ];
  config.states = [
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
  ];
  config.edges = [
    {
      from: "draft",
      to: "baselined",
      label: "Confirm",
      required_fields: ["summary"],
      defaults: { impact: "low" },
      editable_fields: ["summary"],
      comment_required: true,
      handover_required: true,
      receiver_scope: { kinds: ["user", "agent"], roles: ["owner"], user_ids: [] },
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
      receiver_scope: { kinds: [], roles: [], user_ids: [] },
    },
  ];
  config.gates = [
    {
      stage: "baseline_review",
      name: "Baseline review",
      enabled: true,
      roles: ["reviewer"],
      countersign_mode: "all",
      evidence_required: false,
      allow_exempt: true,
      separation_of_duties: true,
      handover_required: false,
      return_to: "current",
    },
  ];
  config.acceptances = [
    {
      key: "final",
      name: "Final acceptance",
      kind: "user_final",
      roles: [],
      assignees: ["44444444-4444-4444-8444-444444444444"],
      criteria: "All acceptance criteria verified with evidence.",
      evidence_required: true,
      return_to: "baseline_review",
    },
  ];
  return config;
}

function record(
  config: CollabTemplateConfig,
  overrides?: Partial<CollabTemplateRecord>,
): CollabTemplateRecord {
  return {
    id: "tpl-1",
    version: 1,
    rev: 3,
    state: "draft",
    created_by: "u1",
    updated_by: "u2",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-02T00:00:00Z",
    allowed_actions: [],
    inherited: false,
    source_scope: null,
    shadowed: [],
    ...config,
    ...overrides,
  };
}

function envelope(data: CollabTemplateRecord, allowed_actions: string[] = []) {
  return { data, allowed_actions, trace_id: "trace-1" };
}

interface CapturedRequest {
  url: string;
  init: RequestInit & { headers?: Record<string, string> };
}

function installFetch(...responses: Response[]) {
  const requests: CapturedRequest[] = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    requests.push({ url: String(input), init: (init ?? {}) as CapturedRequest["init"] });
    const next = responses.shift();
    if (!next) throw new Error("unexpected fetch call");
    return next;
  });
  vi.stubGlobal("fetch", fetchMock);
  const client = new ApiClient("https://api.example.test");
  client.setToken("token-1");
  setApiInstance(client);
  return { requests, fetchMock };
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("collab template API contract (mock fetch)", () => {
  it("lists templates with scope and view params and parses effective metadata", async () => {
    const config = validConfig();
    const source = record(config, {
      id: "tpl-tenant",
      version: 2,
      state: "active",
      inherited: true,
      source_scope: mockScope("tenant", "t1"),
      shadowed: [
        { scope: mockScope("tenant", "t1"), template_id: "tpl-old", version: 1 },
      ],
    });
    const { requests } = installFetch(
      Response.json({
        items: [source],
        next_cursor: "next-1",
        trace_id: "trace-list",
      }),
    );
    const scope = mockScope("workspace", "t1", "ws1");
    const result = await collabTemplateApi.listTemplates({
      scope,
      view: "effective",
      type: "feature",
      state: "active",
      limit: 20,
      cursor: "cursor-0",
    });

    expect(result.items).toHaveLength(1);
    expect(result.items[0]?.id).toBe("tpl-tenant");
    expect(result.items[0]?.inherited).toBe(true);
    expect(result.items[0]?.source_scope).toEqual(mockScope("tenant", "t1"));
    expect(result.items[0]?.shadowed).toEqual([
      { scope: mockScope("tenant", "t1"), template_id: "tpl-old", version: 1 },
    ]);
    expect(result.next_cursor).toBe("next-1");

    const request = requests[0]!;
    const url = new URL(request.url);
    expect(url.pathname).toBe(`${COLLAB_API_BASE}/templates`);
    expect(url.searchParams.get("scope_kind")).toBe("workspace");
    expect(url.searchParams.get("tenant_id")).toBe("t1");
    expect(url.searchParams.get("workspace_id")).toBe("ws1");
    expect(url.searchParams.get("project_id")).toBeNull();
    expect(url.searchParams.get("view")).toBe("effective");
    expect(url.searchParams.get("type")).toBe("feature");
    expect(url.searchParams.get("state")).toBe("active");
    expect(url.searchParams.get("limit")).toBe("20");
    expect(url.searchParams.get("cursor")).toBe("cursor-0");
    expect(request.init.method).toBe("GET");
    expect(request.init.headers?.Authorization).toBe("Bearer token-1");
  });

  it("passes an abort signal and returns a safe fallback for malformed list bodies", async () => {
    const { requests } = installFetch(Response.json({ items: "not-an-array" }));
    const controller = new AbortController();
    const scope = mockScope("tenant", "t1");
    const result = await collabTemplateApi.listTemplates({ scope }, controller.signal);
    expect(result.items).toEqual([]);
    expect(result.next_cursor).toBe("");
    expect(result.trace_id).toBe("");
    expect(requests[0]!.init.signal).toBe(controller.signal);
  });

  it("creates a template with the documented body, Idempotency-Key, and envelope parsing", async () => {
    const config = validConfig();
    const { requests } = installFetch(
      Response.json(
        envelope(record(config, { id: "tpl-new", rev: 1 }), ["update", "activate", "archive"]),
        { status: 201 },
      ),
    );
    const result = await collabTemplateApi.createTemplate(config, {
      idempotencyKey: "idem-create-1",
    });

    expect(result.id).toBe("tpl-new");
    expect(result.rev).toBe(1);
    expect(result.allowed_actions).toEqual(["update", "activate", "archive"]);

    const request = requests[0]!;
    expect(request.url).toContain(`${COLLAB_API_BASE}/templates`);
    expect(request.init.method).toBe("POST");
    expect(request.init.headers?.["Idempotency-Key"]).toBe("idem-create-1");
    expect(request.init.headers?.["If-Match"]).toBeUndefined();
    expect(JSON.parse(String(request.init.body))).toEqual({
      scope: {
        kind: "workspace",
        tenant_id: "t1",
        workspace_id: "ws1",
      },
      type: "feature",
      name: "Feature",
      fields: [
        {
          key: "impact",
          label: "Impact",
          type: "select",
          required: true,
          default: "high",
          options: ["high", "low"],
        },
        {
          key: "summary",
          label: "Summary",
          type: "text",
          required: false,
        },
      ],
      states: config.states,
      edges: [
        {
          from: "draft",
          to: "baselined",
          label: "Confirm",
          required_fields: ["summary"],
          defaults: { impact: "low" },
          editable_fields: ["summary"],
          comment_required: true,
          handover_required: true,
          receiver_scope: { kinds: ["user", "agent"], roles: ["owner"] },
        },
        {
          from: "baselined",
          to: "done",
          required_fields: [],
          defaults: {},
          editable_fields: [],
          comment_required: false,
          handover_required: false,
        },
      ],
      gates: config.gates,
      acceptances: config.acceptances,
    });
  });

  it("creates or gets the default S1–S5 workflow template with scope body", async () => {
    const scope = mockScope("project", "t1", "ws1", "p1");
    const config = { ...validConfig(scope), type: "requirement", name: "默认需求流程" };
    const { requests } = installFetch(
      Response.json(envelope(record(config, { id: "tpl-default", state: "active", version: 1, rev: 2 }))),
    );
    const result = await collabTemplateApi.createDefaultTemplate(scope, {
      idempotencyKey: "idem-default-1",
    });
    expect(result).toMatchObject({
      id: "tpl-default",
      type: "requirement",
      state: "active",
      version: 1,
      rev: 2,
    });
    const request = requests[0]!;
    expect(new URL(request.url).pathname).toBe(`${COLLAB_API_BASE}/templates/default`);
    expect(request.init.method).toBe("POST");
    expect(request.init.headers?.["Idempotency-Key"]).toBe("idem-default-1");
    expect(request.init.headers?.["If-Match"]).toBeUndefined();
    expect(JSON.parse(String(request.init.body))).toEqual({
      scope: {
        kind: "project",
        tenant_id: "t1",
        workspace_id: "ws1",
        project_id: "p1",
      },
    });
  });

  it("encodes project scope ids and omits irrelevant scope ids", async () => {
    const scope = mockScope("project", "t1", "ws1", "p1");
    const config = validConfig(scope);
    const { requests } = installFetch(
      Response.json(envelope(record(config, { id: "tpl-proj" })), { status: 201 }),
    );
    await collabTemplateApi.createTemplate(config, { idempotencyKey: "idem-project" });
    expect(JSON.parse(String(requests[0]!.init.body)).scope).toEqual({
      kind: "project",
      tenant_id: "t1",
      workspace_id: "ws1",
      project_id: "p1",
    });
  });

  it("generates a fresh Idempotency-Key when the caller does not provide one", async () => {
    const config = validConfig();
    const { requests } = installFetch(
      Response.json(envelope(record(config, { id: "tpl-new", rev: 1 }))),
      Response.json(envelope(record(config, { id: "tpl-new-2", rev: 1 }))),
    );
    await collabTemplateApi.createTemplate(config);
    await collabTemplateApi.createTemplate(config);
    const first = requests[0]!.init.headers?.["Idempotency-Key"];
    const second = requests[1]!.init.headers?.["Idempotency-Key"];
    expect(first).toBeTruthy();
    expect(second).toBeTruthy();
    expect(first).not.toBe(second);
  });

  it("updates with If-Match rev, Idempotency-Key, and no immutable scope or type", async () => {
    const config = validConfig();
    const { requests } = installFetch(
      Response.json(envelope(record(config, { rev: 4 }), ["update", "activate", "archive"])),
    );
    const result = await collabTemplateApi.updateTemplate("tpl/1", config, {
      rev: 3,
      idempotencyKey: "idem-update-1",
    });
    expect(result.rev).toBe(4);
    expect(result.allowed_actions).toEqual(["update", "activate", "archive"]);

    const request = requests[0]!;
    expect(new URL(request.url).pathname).toBe(`${COLLAB_API_BASE}/templates/tpl%2F1`);
    expect(request.init.method).toBe("PATCH");
    expect(request.init.headers?.["If-Match"]).toBe("3");
    expect(request.init.headers?.["Idempotency-Key"]).toBe("idem-update-1");
    const body = JSON.parse(String(request.init.body)) as Record<string, unknown>;
    expect(body).not.toHaveProperty("scope");
    expect(body).not.toHaveProperty("type");
    expect(body).toMatchObject({
      name: "Feature",
      fields: config.fields.map((field) => ({
        key: field.key,
        label: field.label,
        type: field.type,
        required: field.required,
        ...(field.key === "impact" ? { default: "high", options: ["high", "low"] } : {}),
      })),
      states: config.states,
      gates: config.gates,
      acceptances: config.acceptances,
    });
    const edges = body.edges as Array<Record<string, unknown>>;
    expect(edges[0]?.receiver_scope).toEqual({
      kinds: ["user", "agent"],
      roles: ["owner"],
    });
    expect(edges[1]?.receiver_scope).toBeUndefined();
  });

  it("activates a draft with an empty body, If-Match, and Idempotency-Key", async () => {
    const config = validConfig();
    const { requests } = installFetch(
      Response.json(envelope(record(config, { state: "active", rev: 5 }), ["archive"])),
    );
    const result = await collabTemplateApi.activateTemplate("tpl-1", {
      rev: 4,
      idempotencyKey: "idem-activate-1",
    });
    expect(result.state).toBe("active");
    expect(result.rev).toBe(5);
    expect(result.allowed_actions).toEqual(["archive"]);
    const request = requests[0]!;
    expect(new URL(request.url).pathname).toBe(`${COLLAB_API_BASE}/templates/tpl-1/activate`);
    expect(request.init.method).toBe("POST");
    expect(request.init.headers?.["If-Match"]).toBe("4");
    expect(request.init.headers?.["Idempotency-Key"]).toBe("idem-activate-1");
    expect(request.init.body).toBeUndefined();
  });

  it("surfaces a 409 REV_CONFLICT as a structured ApiError the UI can branch on", async () => {
    const config = validConfig();
    installFetch(
      Response.json(
        {
          code: "REV_CONFLICT",
          message: "Template was modified concurrently",
          field: "If-Match",
          trace_id: "trace-409",
          retryable: false,
        },
        { status: 409 },
      ),
    );
    let caught: unknown;
    try {
      await collabTemplateApi.updateTemplate("tpl-1", config, { rev: 2 });
    } catch (err) {
      caught = err;
    }
    expect(caught).toBeInstanceOf(ApiError);
    expect((caught as ApiError).status).toBe(409);
    expect(errorCode(caught)).toBe("REV_CONFLICT");
    expect(isCollabRevConflictError(caught)).toBe(true);
    expect((caught as ApiError).body).toMatchObject({ field: "If-Match", trace_id: "trace-409" });
  });

  it("rejects malformed write responses instead of rendering partial data", async () => {
    const config = validConfig();
    installFetch(Response.json({ unexpected: true }));
    await expect(
      collabTemplateApi.updateTemplate("tpl-1", config, { rev: 1 }),
    ).rejects.toThrow(/Malformed response from PATCH \/api\/collab\/v1\/templates\/tpl-1/);
  });

  it("archives a draft with DELETE, If-Match, and handles both 204 and envelope responses", async () => {
    const config = validConfig();
    const { requests } = installFetch(
      new Response(null, { status: 204 }),
      Response.json(envelope(record(config, { state: "archived", rev: 5 }))),
    );
    const empty = await collabTemplateApi.archiveTemplate("tpl-1", {
      rev: 4,
      idempotencyKey: "idem-archive-1",
    });
    expect(empty).toBeNull();
    expect(requests[0]!.init.method).toBe("DELETE");
    expect(requests[0]!.init.headers?.["If-Match"]).toBe("4");
    expect(requests[0]!.init.headers?.["Idempotency-Key"]).toBe("idem-archive-1");

    const archived = await collabTemplateApi.archiveTemplate("tpl-1", { rev: 4 });
    expect(archived?.state).toBe("archived");
    expect(archived?.rev).toBe(5);
  });

  it("archives an active version with POST /archive and handles 204 or envelope responses", async () => {
    const config = validConfig();
    const { requests } = installFetch(
      Response.json(envelope(record(config, { state: "archived", rev: 6 }))),
      new Response(null, { status: 204 }),
    );
    const archived = await collabTemplateApi.archiveActiveTemplate("tpl-1", {
      rev: 5,
      idempotencyKey: "idem-deactivate-1",
    });
    expect(archived?.state).toBe("archived");
    expect(archived?.rev).toBe(6);
    expect(new URL(requests[0]!.url).pathname).toBe(`${COLLAB_API_BASE}/templates/tpl-1/archive`);
    expect(requests[0]!.init.method).toBe("POST");
    expect(requests[0]!.init.headers?.["If-Match"]).toBe("5");
    expect(requests[0]!.init.headers?.["Idempotency-Key"]).toBe("idem-deactivate-1");
    expect(requests[0]!.init.body).toBeUndefined();

    const empty = await collabTemplateApi.archiveActiveTemplate("tpl-1", { rev: 6 });
    expect(empty).toBeNull();
  });

  it("fetches a single template and fills an empty fallback on malformed data", async () => {
    const config = validConfig();
    installFetch(
      Response.json(envelope(record(config, { rev: 7 }), ["update", "activate"])),
      Response.json({ nonsense: true }),
    );
    const loaded = await collabTemplateApi.getTemplate("tpl-1");
    expect(loaded.rev).toBe(7);
    expect(loaded.version).toBe(1);
    expect(loaded.allowed_actions).toEqual(["update", "activate"]);

    const fallback = await collabTemplateApi.getTemplate("tpl-missing");
    expect(fallback.id).toBe("tpl-missing");
    expect(fallback.rev).toBe(0);
    expect(fallback.state).toBe("draft");
    expect(fallback.allowed_actions).toEqual([]);
    expect(fallback.shadowed).toEqual([]);
  });
});
