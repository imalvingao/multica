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
  config.type = { code: "feature", name: "Feature", description: "", enabled: true };
  config.fields = [
    { key: "summary", label: "Summary", type: "text", required: true, options: [], default_value: "" },
  ];
  config.edges = [
    {
      from: "draft",
      to: "clarifying",
      required_fields: ["summary"],
      default_values: {},
      comment_required: true,
      receiver_scope: "creator",
      receiver_roles: [],
      handover_required: false,
      editable_fields: ["summary"],
      visible_fields: ["summary"],
    },
  ];
  return config;
}

function record(config: CollabTemplateConfig, overrides?: Partial<CollabTemplateRecord>): CollabTemplateRecord {
  return {
    id: "tpl-1",
    rev: 3,
    state: "draft",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-02T00:00:00Z",
    allowed_actions: [],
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
  it("lists templates with scope query params and parses the list envelope", async () => {
    const config = validConfig();
    const { requests } = installFetch(
      Response.json({
        items: [record(config)],
        next_cursor: "next-1",
        trace_id: "trace-list",
      }),
    );
    const scope = mockScope("workspace", "t1", "ws1");
    const result = await collabTemplateApi.listTemplates({
      scope,
      type: "feature",
      limit: 20,
    });

    expect(result.items).toHaveLength(1);
    expect(result.items[0]?.id).toBe("tpl-1");
    expect(result.items[0]?.scope).toEqual(scope);
    expect(result.next_cursor).toBe("next-1");

    const request = requests[0]!;
    const url = new URL(request.url);
    expect(url.pathname).toBe(`${COLLAB_API_BASE}/templates`);
    expect(url.searchParams.get("scope_kind")).toBe("workspace");
    expect(url.searchParams.get("tenant_id")).toBe("t1");
    expect(url.searchParams.get("workspace_id")).toBe("ws1");
    expect(url.searchParams.get("project_id")).toBeNull();
    expect(url.searchParams.get("type")).toBe("feature");
    expect(url.searchParams.get("limit")).toBe("20");
    expect(request.init.method).toBe("GET");
    expect(request.init.headers?.Authorization).toBe("Bearer token-1");
  });

  it("passes an abort signal and returns a safe fallback for malformed list bodies", async () => {
    const { requests } = installFetch(Response.json({ items: "not-an-array" }));
    const controller = new AbortController();
    const scope = mockScope("tenant", "t1");
    const result = await collabTemplateApi.listTemplates({ scope }, controller.signal);
    expect(result.items).toEqual([]);
    expect(result.next_cursor).toBeNull();
    expect(requests[0]!.init.signal).toBe(controller.signal);
  });

  it("creates a template with Idempotency-Key, the documented body fields and envelope parsing", async () => {
    const config = validConfig();
    const { requests } = installFetch(
      Response.json(envelope(record(config, { id: "tpl-new", rev: 1 }), ["template.update"])),
    );
    const result = await collabTemplateApi.createTemplate(config, {
      idempotencyKey: "idem-create-1",
    });

    expect(result.id).toBe("tpl-new");
    expect(result.rev).toBe(1);
    expect(result.allowed_actions).toEqual(["template.update"]);

    const request = requests[0]!;
    expect(request.url).toContain(`${COLLAB_API_BASE}/templates`);
    expect(request.init.method).toBe("POST");
    expect(request.init.headers?.["Idempotency-Key"]).toBe("idem-create-1");
    expect(request.init.headers?.["If-Match"]).toBeUndefined();
    expect(JSON.parse(String(request.init.body))).toEqual({
      scope: config.scope,
      type: config.type,
      fields: config.fields,
      states: config.states,
      edges: config.edges,
      gates: config.gates,
      acceptances: config.acceptances,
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

  it("updates with If-Match rev and Idempotency-Key and returns the new revision", async () => {
    const config = validConfig();
    const { requests } = installFetch(
      Response.json(envelope(record(config, { rev: 4 }))),
    );
    const result = await collabTemplateApi.updateTemplate("tpl/1", config, {
      rev: 3,
      idempotencyKey: "idem-update-1",
    });
    expect(result.rev).toBe(4);

    const request = requests[0]!;
    expect(new URL(request.url).pathname).toBe(`${COLLAB_API_BASE}/templates/tpl%2F1`);
    expect(request.init.method).toBe("PATCH");
    expect(request.init.headers?.["If-Match"]).toBe("3");
    expect(request.init.headers?.["Idempotency-Key"]).toBe("idem-update-1");
    expect(JSON.parse(String(request.init.body))).toMatchObject({
      scope: config.scope,
      type: config.type,
    });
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

  it("archives with If-Match and handles both 204 and envelope responses", async () => {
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

  it("fetches a single template and fills an empty fallback on malformed data", async () => {
    const config = validConfig();
    installFetch(
      Response.json(envelope(record(config, { rev: 7 }), ["template.update"])),
      Response.json({ nonsense: true }),
    );
    const loaded = await collabTemplateApi.getTemplate("tpl-1");
    expect(loaded.rev).toBe(7);
    expect(loaded.allowed_actions).toEqual(["template.update"]);

    const fallback = await collabTemplateApi.getTemplate("tpl-missing");
    expect(fallback.id).toBe("tpl-missing");
    expect(fallback.rev).toBe(0);
    expect(fallback.allowed_actions).toEqual([]);
  });
});
