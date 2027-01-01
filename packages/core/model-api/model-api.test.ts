// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "../api/client";
import { setApiInstance } from "../api";
import { ApiError } from "../api/errors";
import {
  clearModelApiQuery,
  createModelApiIdempotencyKey,
  formatModelApiIfMatch,
  isModelApiUuid,
  modelApiApi,
  modelApiErrorInfo,
  modelApiKeys,
  tenantModelApiOptions,
  workspaceChoicesIfMatch,
  workspaceModelApiOptions,
  type TenantModelApiSavePayload,
} from "./index";

interface CapturedRequest {
  url: string;
  init: RequestInit;
}

function installFetch(...responses: Response[]) {
  const requests: CapturedRequest[] = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    requests.push({ url: String(input), init: init ?? {} });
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

const TENANT_VIEW = {
  configured: true,
  rev: 3,
  generation: 2,
  enabled: true,
  base_url: "https://models.example.test",
  environment: "production",
  egress_permit: true,
  limits: {
    max_concurrency: 8,
    max_requests_per_minute: 120,
    max_cost_per_call_micros: 5000,
  },
  default_profiles: { issue: "fast", story: "balanced" },
  profiles: [
    {
      id: "fast",
      label: "Fast",
      model: "model-fast",
      steps: ["issue"],
      enabled: true,
      max_input_bytes: 12000,
      max_output_tokens: 2048,
      max_cost_per_call_micros: 3000,
    },
  ],
  secret_configured: true,
  available: true,
  reason: null,
};

const WORKSPACE_VIEW = {
  configured: true,
  rev: 7,
  generation: 4,
  enabled: true,
  base_url: "https://models.example.test",
  environment: "production",
  limits: TENANT_VIEW.limits,
  default_profiles: { issue: "fast" },
  profiles: TENANT_VIEW.profiles,
  available: true,
  reason: null,
  choice_rev: 9,
  choices: { issue: "fast" },
  invalid_steps: [],
};

describe("modelApiApi", () => {
  it("reads the tenant projection from the §3.2 endpoint and forwards the abort signal", async () => {
    const controller = new AbortController();
    const { requests } = installFetch(Response.json(TENANT_VIEW));
    const result = await modelApiApi.getTenant("ten 1", controller.signal);
    expect(result).toMatchObject({
      configured: true,
      rev: 3,
      generation: 2,
      enabled: true,
      base_url: "https://models.example.test",
      environment: "production",
      egress_permit: true,
      secret_configured: true,
      available: true,
      reason: null,
    });
    expect(result.limits).toEqual(TENANT_VIEW.limits);
    expect(result.profiles[0]).toMatchObject({ id: "fast", steps: ["issue"] });
    expect(requests).toHaveLength(1);
    expect(new URL(requests[0]!.url).pathname).toBe(
      "/api/tenants/ten%201/model-api",
    );
    expect(requests[0]!.init.method).toBe("GET");
    expect(requests[0]!.init.signal).toBe(controller.signal);
  });

  it("reads the workspace projection with choices and invalid steps", async () => {
    const { requests } = installFetch(
      Response.json({
        ...WORKSPACE_VIEW,
        choices: { issue: "fast", epic: "" },
        invalid_steps: ["epic"],
      }),
    );
    const result = await modelApiApi.getWorkspace("ws-1");
    expect(result.choice_rev).toBe(9);
    expect(result.choices).toEqual({ issue: "fast", epic: "" });
    expect(result.invalid_steps).toEqual(["epic"]);
    expect(result).not.toHaveProperty("secret_configured");
    expect(result).not.toHaveProperty("egress_permit");
    expect(new URL(requests[0]!.url).pathname).toBe(
      "/api/workspaces/ws-1/model-api",
    );
  });

  it("falls back to the empty unconfigured view when the payload is malformed", async () => {
    installFetch(Response.json(null), Response.json(null));
    const tenant = await modelApiApi.getTenant("t1");
    expect(tenant).toMatchObject({
      configured: false,
      rev: 0,
      generation: 0,
      enabled: false,
      base_url: "",
      environment: "",
      egress_permit: false,
      limits: null,
      default_profiles: {},
      profiles: [],
      secret_configured: false,
      available: false,
      reason: "MISSING",
    });
    const workspace = await modelApiApi.getWorkspace("ws1");
    expect(workspace).toMatchObject({
      configured: false,
      rev: 0,
      generation: 0,
      enabled: false,
      choices: {},
      invalid_steps: [],
      reason: "MISSING",
    });
    expect(workspace).not.toHaveProperty("secret_configured");
  });

  it("tolerates unknown enum values and malformed nested fields without throwing", async () => {
    installFetch(
      Response.json({
        configured: "yes",
        rev: "3",
        profiles: [
          {
            id: "fast",
            steps: ["issue", 42, "unknown-step"],
            enabled: "true",
            max_input_bytes: "large",
          },
        ],
        default_profiles: { issue: "fast", epic: 7 },
        limits: { max_concurrency: "8" },
        reason: "NEW_SERVER_REASON",
      }),
    );
    const view = await modelApiApi.getTenant("t1");
    expect(view.configured).toBe(false);
    expect(view.rev).toBe(0);
    expect(view.profiles).toEqual([
      {
        id: "fast",
        label: "",
        model: "",
        steps: ["issue", "unknown-step"],
        enabled: false,
        max_input_bytes: 0,
        max_output_tokens: 0,
        max_cost_per_call_micros: 0,
      },
    ]);
    expect(view.default_profiles).toEqual({ issue: "fast" });
    expect(view.limits).toEqual({
      max_concurrency: 0,
      max_requests_per_minute: 0,
      max_cost_per_call_micros: 0,
    });
    expect(view.reason).toBeNull();
  });

  it("surfaces the structured API error envelope for denied reads", async () => {
    installFetch(
      Response.json(
        {
          code: "FORBIDDEN",
          reason: "NOT_TENANT_ADMIN",
          request_id: "req-1",
          field: "tenant_id",
        },
        { status: 403 },
      ),
    );
    await expect(modelApiApi.getTenant("t1")).rejects.toBeInstanceOf(ApiError);
  });
});

describe("modelApi writes", () => {
  const SAVE_PAYLOAD: TenantModelApiSavePayload = {
    base_url: "https://models.example.test",
    environment: "production",
    egress_permit: true,
    limits: {
      max_concurrency: 8,
      max_requests_per_minute: 120,
      max_cost_per_call_micros: 5000,
    },
    default_profiles: { issue: "fast" },
    profiles: [
      {
        id: "fast",
        label: "Fast",
        model: "model-fast",
        steps: ["issue"],
        enabled: true,
        max_input_bytes: 12000,
        max_output_tokens: 2048,
        max_cost_per_call_micros: 3000,
      },
    ],
  };

  it("formats If-Match as a quoted revision and Idempotency-Key as a UUID", () => {
    expect(formatModelApiIfMatch(3)).toBe('"3"');
    expect(formatModelApiIfMatch(0)).toBe('"0"');
    const key = createModelApiIdempotencyKey();
    expect(key).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i,
    );
    expect(createModelApiIdempotencyKey()).not.toBe(key);
  });

  it("saves the tenant configuration with PUT, If-Match and Idempotency-Key headers", async () => {
    const controller = new AbortController();
    const { requests } = installFetch(Response.json({ ...TENANT_VIEW, rev: 4 }));
    const result = await modelApiApi.saveTenant("t 1", SAVE_PAYLOAD, {
      ifMatch: formatModelApiIfMatch(3),
      idempotencyKey: "11111111-1111-4111-8111-111111111111",
      signal: controller.signal,
    });
    expect(result.rev).toBe(4);
    expect(requests).toHaveLength(1);
    expect(new URL(requests[0]!.url).pathname).toBe(
      "/api/tenants/t%201/model-api",
    );
    expect(requests[0]!.init.method).toBe("PUT");
    expect(requests[0]!.init.headers).toMatchObject({
      "If-Match": '"3"',
      "Idempotency-Key": "11111111-1111-4111-8111-111111111111",
      "Content-Type": "application/json",
    });
    expect(requests[0]!.init.signal).toBe(controller.signal);
    expect(JSON.parse(String(requests[0]!.init.body))).toEqual(SAVE_PAYLOAD);
  });

  it("toggles tenant state with PUT /state and the same precondition headers", async () => {
    const { requests } = installFetch(
      Response.json({ ...TENANT_VIEW, enabled: false, rev: 5 }),
    );
    const result = await modelApiApi.setTenantState(
      "t1",
      { enabled: false },
      {
        ifMatch: formatModelApiIfMatch(4),
        idempotencyKey: "22222222-2222-4222-8222-222222222222",
      },
    );
    expect(result.enabled).toBe(false);
    expect(new URL(requests[0]!.url).pathname).toBe(
      "/api/tenants/t1/model-api/state",
    );
    expect(requests[0]!.init.method).toBe("PUT");
    expect(requests[0]!.init.headers).toMatchObject({
      "If-Match": '"4"',
      "Idempotency-Key": "22222222-2222-4222-8222-222222222222",
    });
    expect(JSON.parse(String(requests[0]!.init.body))).toEqual({
      enabled: false,
    });
  });

  it("decodes structured write failures with modelApiErrorInfo", async () => {
    const envelope = {
      code: "REV_CONFLICT",
      reason: "STALE_REV",
      request_id: "req-9",
      field: null,
    };
    installFetch(
      Response.json(envelope, { status: 412 }),
      Response.json({ code: "FORBIDDEN", reason: "DENIED", request_id: "req-10" }, { status: 403 }),
      Response.json({ code: "UNAVAILABLE", reason: null, request_id: "req-11" }, { status: 503 }),
      Response.json({ code: "KEY_REUSED", reason: null, request_id: "req-12" }, { status: 409 }),
    );
    const conflict = await modelApiApi
      .saveTenant("t1", SAVE_PAYLOAD, {
        ifMatch: '"3"',
        idempotencyKey: "key-1",
      })
      .catch((error: unknown) => error);
    expect(conflict).toBeInstanceOf(ApiError);
    expect(modelApiErrorInfo(conflict)).toMatchObject({
      status: 412,
      code: "REV_CONFLICT",
      reason: "STALE_REV",
      requestId: "req-9",
      conflict: true,
      denied: false,
    });

    const denied = await modelApiApi
      .setTenantState("t1", { enabled: true }, { ifMatch: '"3"', idempotencyKey: "key-2" })
      .catch((error: unknown) => error);
    expect(modelApiErrorInfo(denied)).toMatchObject({
      status: 403,
      code: "FORBIDDEN",
      denied: true,
      conflict: false,
    });

    const unavailable = await modelApiApi
      .saveTenant("t1", SAVE_PAYLOAD, { ifMatch: '"3"', idempotencyKey: "key-3" })
      .catch((error: unknown) => error);
    expect(modelApiErrorInfo(unavailable)).toMatchObject({
      status: 503,
      code: "UNAVAILABLE",
      transient: true,
      denied: false,
    });

    const keyReused = await modelApiApi
      .saveTenant("t1", SAVE_PAYLOAD, { ifMatch: '"3"', idempotencyKey: "key-4" })
      .catch((error: unknown) => error);
    expect(modelApiErrorInfo(keyReused)).toMatchObject({
      status: 409,
      code: "KEY_REUSED",
      retryableConflict: true,
      conflict: false,
    });

    expect(modelApiErrorInfo(new Error("offline"))).toMatchObject({
      status: 0,
      code: null,
      conflict: false,
      denied: false,
      transient: true,
    });
  });

  it("validates credential version IDs as UUIDs before any request", () => {
    expect(isModelApiUuid("12345678-1234-4123-8123-123456789abc")).toBe(true);
    expect(isModelApiUuid(" 12345678-1234-4123-8123-123456789ABC ")).toBe(true);
    expect(isModelApiUuid("sk-live-secret-value")).toBe(false);
    expect(isModelApiUuid("")).toBe(false);
    expect(isModelApiUuid("12345678-1234-4123-8123-123456789ab")).toBe(false);
    expect(isModelApiUuid("12345678-1234-4123-8123-123456789abc extra")).toBe(false);
  });

  it("binds a credential version with PUT /secret, If-Match, Idempotency-Key and only version_id", async () => {
    const versionId = "12345678-1234-4123-8123-123456789abc";
    const controller = new AbortController();
    const { requests } = installFetch(
      Response.json({ ...TENANT_VIEW, enabled: false, rev: 4, secret_configured: true }),
    );
    const result = await modelApiApi.bindTenantSecret(
      "t 1",
      { version_id: versionId },
      {
        ifMatch: formatModelApiIfMatch(3),
        idempotencyKey: "33333333-3333-4333-8333-333333333333",
        signal: controller.signal,
      },
    );
    expect(result).toMatchObject({
      enabled: false,
      rev: 4,
      secret_configured: true,
    });
    expect(requests).toHaveLength(1);
    expect(new URL(requests[0]!.url).pathname).toBe(
      "/api/tenants/t%201/model-api/secret",
    );
    expect(requests[0]!.init.method).toBe("PUT");
    expect(requests[0]!.init.headers).toMatchObject({
      "If-Match": '"3"',
      "Idempotency-Key": "33333333-3333-4333-8333-333333333333",
      "Content-Type": "application/json",
    });
    expect(requests[0]!.init.signal).toBe(controller.signal);
    const body = JSON.parse(String(requests[0]!.init.body));
    expect(body).toEqual({ version_id: versionId });
    expect(Object.keys(body)).toEqual(["version_id"]);
  });

  it("falls back to an empty tenant projection when the secret binding response is malformed", async () => {
    installFetch(
      Response.json({ unexpected: true }),
      Response.json({ rev: 9, configured: true, secret_configured: true }),
      Response.json({ ...TENANT_VIEW, rev: "4" }),
    );
    const unexpected = await modelApiApi.bindTenantSecret(
      "t1",
      { version_id: "12345678-1234-4123-8123-123456789abc" },
      { ifMatch: '"3"', idempotencyKey: "key-bind-1" },
    );
    expect(unexpected).toMatchObject({
      configured: false,
      rev: 0,
      enabled: false,
      secret_configured: false,
    });
    const partial = await modelApiApi.bindTenantSecret(
      "t1",
      { version_id: "12345678-1234-4123-8123-123456789abc" },
      { ifMatch: '"3"', idempotencyKey: "key-bind-2" },
    );
    expect(partial).toMatchObject({
      configured: false,
      rev: 0,
      secret_configured: false,
    });
    const wrongType = await modelApiApi.bindTenantSecret(
      "t1",
      { version_id: "12345678-1234-4123-8123-123456789abc" },
      { ifMatch: '"3"', idempotencyKey: "key-bind-3" },
    );
    expect(wrongType).toMatchObject({
      configured: false,
      rev: 0,
      secret_configured: false,
    });
  });

  it("tests a saved profile with POST /test and parses the public success result", async () => {
    const controller = new AbortController();
    const { requests } = installFetch(
      Response.json({ ok: true, latency_ms: 142, request_id: "req-probe-1" }),
    );
    const result = await modelApiApi.testTenantProfile(
      "t1",
      { profile_id: "fast" },
      {
        ifMatch: formatModelApiIfMatch(5),
        idempotencyKey: "44444444-4444-4444-8444-444444444444",
        signal: controller.signal,
      },
    );
    expect(result).toEqual({
      ok: true,
      latency_ms: 142,
      request_id: "req-probe-1",
    });
    expect(new URL(requests[0]!.url).pathname).toBe(
      "/api/tenants/t1/model-api/test",
    );
    expect(requests[0]!.init.method).toBe("POST");
    expect(requests[0]!.init.headers).toMatchObject({
      "If-Match": '"5"',
      "Idempotency-Key": "44444444-4444-4444-8444-444444444444",
      "Content-Type": "application/json",
    });
    expect(requests[0]!.init.signal).toBe(controller.signal);
    expect(JSON.parse(String(requests[0]!.init.body))).toEqual({
      profile_id: "fast",
    });
  });

  it("never reports a malformed or missing test result as passing", async () => {
    installFetch(
      Response.json({ ok: "yes", latency_ms: "fast", request_id: 7 }),
      Response.json({ unexpected: true }),
      Response.json({ ok: true }),
      Response.json({ ok: true, latency_ms: "fast", request_id: "req-bad-1" }),
      Response.json({ ok: true, latency_ms: -1, request_id: "req-bad-2" }),
      Response.json({ ok: true, latency_ms: 142 }),
      Response.json({ ok: true, latency_ms: 142, request_id: "" }),
    );
    const malformed = await modelApiApi.testTenantProfile(
      "t1",
      { profile_id: "fast" },
      { ifMatch: '"5"', idempotencyKey: "key-test-1" },
    );
    expect(malformed).toEqual({ ok: false, latency_ms: 0, request_id: "" });
    for (const [index, label] of [
      "missing body",
      "missing fields",
      "invalid latency type",
      "negative latency",
      "missing request id",
      "empty request id",
    ].entries()) {
      const result = await modelApiApi.testTenantProfile(
        "t1",
        { profile_id: "fast" },
        { ifMatch: '"5"', idempotencyKey: `key-test-${index + 2}` },
      );
      expect(result, label).toEqual({
        ok: false,
        latency_ms: 0,
        request_id: "",
      });
    }
  });

  it("classifies probe timeouts and provider failures from the public error envelope", async () => {
    installFetch(
      Response.json(
        { code: "TIMEOUT", reason: "UPSTREAM", request_id: "req-timeout" },
        { status: 504 },
      ),
      Response.json(
        { code: "RATE_LIMITED", reason: "LIMIT", request_id: "req-limit" },
        { status: 429 },
      ),
    );
    const timeout = await modelApiApi
      .testTenantProfile(
        "t1",
        { profile_id: "fast" },
        { ifMatch: '"5"', idempotencyKey: "key-test-3" },
      )
      .catch((error: unknown) => error);
    expect(modelApiErrorInfo(timeout)).toMatchObject({
      status: 504,
      code: "TIMEOUT",
      reason: "UPSTREAM",
      requestId: "req-timeout",
      transient: true,
    });
    const limited = await modelApiApi
      .testTenantProfile(
        "t1",
        { profile_id: "fast" },
        { ifMatch: '"5"', idempotencyKey: "key-test-4" },
      )
      .catch((error: unknown) => error);
    expect(modelApiErrorInfo(limited)).toMatchObject({
      status: 429,
      code: "RATE_LIMITED",
      reason: "LIMIT",
      requestId: "req-limit",
      transient: true,
    });
  });
});

describe("modelApiQueries", () => {
  it("scopes cache keys by viewer, tenant, workspace, and endpoint", () => {
    expect(modelApiKeys.tenant("u1", "t1")).toEqual([
      "model-api",
      "tenant",
      "view",
      "u1",
      "t1",
    ]);
    expect(modelApiKeys.workspace("u1", "t1", "ws1")).toEqual([
      "model-api",
      "workspace",
      "view",
      "u1",
      "t1",
      "ws1",
    ]);
    expect(tenantModelApiOptions({ userId: "u1", tenantId: "t1" })).toMatchObject({
      queryKey: modelApiKeys.tenant("u1", "t1"),
      enabled: true,
      staleTime: 0,
      refetchOnWindowFocus: true,
      retry: false,
    });
    expect(
      tenantModelApiOptions({ userId: null, tenantId: "t1" }).enabled,
    ).toBe(false);
    expect(
      workspaceModelApiOptions({
        userId: "u1",
        tenantId: "t1",
        workspaceId: "ws1",
      }),
    ).toMatchObject({
      queryKey: modelApiKeys.workspace("u1", "t1", "ws1"),
      enabled: true,
    });
    expect(
      workspaceModelApiOptions({
        userId: "u1",
        tenantId: "t1",
        workspaceId: "ws1",
        enabled: false,
      }).enabled,
    ).toBe(false);
  });

  it("cancels and removes the cached projection when access is revoked", async () => {
    const qc = new QueryClient();
    const key = modelApiKeys.workspace("u1", "t1", "ws1");
    qc.setQueryData(key, WORKSPACE_VIEW);
    qc.setQueryData(modelApiKeys.tenant("u2", "t2"), TENANT_VIEW);
    expect(qc.getQueryData(key)).toEqual(WORKSPACE_VIEW);

    clearModelApiQuery(qc, key);

    expect(qc.getQueryData(key)).toBeUndefined();
    expect(qc.getQueryData(modelApiKeys.tenant("u2", "t2"))).toEqual(TENANT_VIEW);
  });

  it("aborts an in-flight projection request when the cache is cleared", async () => {
    let signal: AbortSignal | undefined;
    vi.stubGlobal(
      "fetch",
      vi.fn((_input: RequestInfo | URL, init?: RequestInit) => {
        signal = init?.signal ?? undefined;
        return new Promise<Response>((_resolve, reject) => {
          signal?.addEventListener("abort", () => {
            reject(new DOMException("Aborted", "AbortError"));
          });
        });
      }),
    );
    const client = new ApiClient("https://api.example.test");
    client.setToken("token-1");
    setApiInstance(client);

    const qc = new QueryClient();
    const key = modelApiKeys.tenant("u1", "t1");
    const pending = qc
      .fetchQuery(tenantModelApiOptions({ userId: "u1", tenantId: "t1" }))
      .catch((error: unknown) => error);
    await vi.waitFor(() => expect(signal).toBeDefined());

    clearModelApiQuery(qc, key);

    await vi.waitFor(() => expect(signal?.aborted).toBe(true));
    expect(qc.getQueryData(key)).toBeUndefined();
    await pending;
    expect(signal?.aborted).toBe(true);
  });
});

describe("workspace choices write (ARC-MUL-430 §3.2 PUT W/choices)", () => {
  function headersOf(init: RequestInit): Record<string, string> {
    return (init.headers ?? {}) as Record<string, string>;
  }

  it("quotes the workspace ETag as rev-choice_rev for If-Match", () => {
    expect(workspaceChoicesIfMatch({ rev: 7, choice_rev: 9 })).toBe('"7-9"');
    expect(workspaceChoicesIfMatch({ rev: 0, choice_rev: 0 })).toBe('"0-0"');
  });

  it("sends a complete choices replacement with If-Match and Idempotency-Key", async () => {
    const controller = new AbortController();
    const updated = {
      ...WORKSPACE_VIEW,
      choice_rev: 10,
      choices: { epic: "p1" },
      invalid_steps: [],
    };
    const { requests } = installFetch(Response.json(updated));
    const result = await modelApiApi.updateWorkspaceChoices(
      "ws 1",
      {
        choices: { epic: "p1" },
        ifMatch: '"7-9"',
        idempotencyKey: "11111111-2222-4333-8444-555555555555",
      },
      controller.signal,
    );
    expect(result).toMatchObject({ choice_rev: 10, choices: { epic: "p1" } });
    expect(requests).toHaveLength(1);
    expect(requests[0]!.url).toContain("/api/workspaces/ws%201/model-api/choices");
    expect(requests[0]!.init.method).toBe("PUT");
    expect(requests[0]!.init.signal).toBe(controller.signal);
    const headers = headersOf(requests[0]!.init);
    expect(headers["If-Match"]).toBe('"7-9"');
    expect(headers["Idempotency-Key"]).toBe(
      "11111111-2222-4333-8444-555555555555",
    );
    expect(headers["Content-Type"]).toBe("application/json");
    // The body carries only `choices`: no workspace-level override fields.
    expect(JSON.parse(String(requests[0]!.init.body))).toEqual({
      choices: { epic: "p1" },
    });
    expect(Object.keys(JSON.parse(String(requests[0]!.init.body)))).toEqual([
      "choices",
    ]);
  });

  it("restores inheritance by sending an empty choices object", async () => {
    const { requests } = installFetch(
      Response.json({ ...WORKSPACE_VIEW, choice_rev: 11, choices: {}, invalid_steps: [] }),
    );
    const result = await modelApiApi.updateWorkspaceChoices("ws1", {
      choices: {},
      ifMatch: '"7-10"',
      idempotencyKey: "key-1",
    });
    expect(result.choices).toEqual({});
    expect(JSON.parse(String(requests[0]!.init.body))).toEqual({ choices: {} });
  });

  it("generates a distinct UUID idempotency key when none is supplied", () => {
    const uuidV4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
    const first = createModelApiIdempotencyKey();
    const second = createModelApiIdempotencyKey();
    expect(first).toMatch(uuidV4);
    expect(second).toMatch(uuidV4);
    expect(first).not.toBe(second);
  });

  it("still generates a UUID idempotency key when randomUUID is unavailable", () => {
    vi.stubGlobal("crypto", {});
    const key = createModelApiIdempotencyKey();
    expect(key).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/,
    );
  });

  it("falls back to an empty workspace projection on a malformed response", async () => {
    installFetch(Response.json({ unexpected: true }));
    const result = await modelApiApi.updateWorkspaceChoices("ws1", {
      choices: { issue: "fast" },
      ifMatch: '"7-9"',
      idempotencyKey: "key-2",
    });
    expect(result).toMatchObject({
      configured: false,
      choices: {},
      choice_rev: 0,
      invalid_steps: [],
    });
  });
});
