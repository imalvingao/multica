/**
 * Collab v1 HTTP client for the epic / solution / attachment endpoints.
 *
 * Every call goes through the app's ApiClient (auth, tenant/workspace
 * headers, 401 recovery, CSRF, ApiError). This module adds the contract's
 * `/api/collab/v1` base path, query serialization, Idempotency-Key on every
 * write, If-Match on resource writes, and typed Collab failures.
 */
import { ApiError, errorCode } from "../../api/errors";
import type { ApiClient } from "../../api/client";
import {
  parseAttachmentEnvelope,
  parseBaselineList,
  parseEpicEnvelope,
  parseEpicList,
  parseSolutionEnvelope,
  parseSolutionList,
  parseStoryList,
} from "./schema";
import {
  MAX_ATTACHMENT_BYTES,
  type AttachmentInfo,
  type BaselineOption,
  type CollabErrorInfo,
  type CollabList,
  type CollabScope,
  type CollabScopeQuery,
  type CreateEpicInput,
  type CreateSolutionInput,
  type Epic,
  type ListSolutionsParams,
  type ListStoriesParams,
  type SolutionVersion,
  type StorySummary,
  type UpdateEpicInput,
} from "./types";

export const COLLAB_API_BASE = "/api/collab/v1";

/** Minimal ApiClient surface the collab client needs (keeps tests simple). */
export type CollabHttpClient = Pick<ApiClient, "request" | "fetchBlob" | "requestMultipart">;

export class CollabError extends Error {
  readonly info: CollabErrorInfo;
  constructor(info: CollabErrorInfo) {
    super(info.message);
    this.name = "CollabError";
    this.info = info;
  }
}

/** Map an unknown thrown value to the collab error shape. */
export function toCollabError(err: unknown): CollabErrorInfo {
  if (err instanceof CollabError) return err.info;
  if (err instanceof ApiError) {
    const body = err.body && typeof err.body === "object" ? err.body as Record<string, unknown> : {};
    const code = typeof body.code === "string" && body.code
      ? body.code
      : errorCode(err) ?? `HTTP_${err.status}`;
    const message = typeof body.message === "string" && body.message ? body.message : err.message;
    const field = typeof body.field === "string" && body.field ? body.field : undefined;
    const traceId = typeof body.trace_id === "string" && body.trace_id ? body.trace_id : undefined;
    const retryable = typeof body.retryable === "boolean" ? body.retryable : err.status >= 500 || err.status === 429;
    return {
      code,
      message,
      ...(field ? { field } : {}),
      ...(traceId ? { traceId } : {}),
      retryable,
      status: err.status,
    };
  }
  if (err instanceof Error) {
    return { code: "NETWORK", message: err.message, retryable: true, status: 0 };
  }
  return { code: "NETWORK", message: String(err), retryable: true, status: 0 };
}

function normalizeError(err: unknown): never {
  const info = toCollabError(err);
  throw new CollabError(info);
}

/** Query string from a scope/pagination/filter bag; empty values are omitted. */
export function collabQuery(params?: object | null): string {
  if (!params) return "";
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params as Record<string, unknown>)) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const query = search.toString();
  return query ? `?${query}` : "";
}

let keyCounter = 0;
/** Opaque 1–255 char write key; crypto.randomUUID when available. */
export function createIdempotencyKey(): string {
  const cryptoObj = (globalThis as { crypto?: { randomUUID?: () => string } }).crypto;
  if (cryptoObj?.randomUUID) return cryptoObj.randomUUID();
  keyCounter += 1;
  return `collab-${Date.now().toString(36)}-${keyCounter.toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

function jsonInit(method: string, body: unknown, headers: Record<string, string>): RequestInit {
  return {
    method,
    headers: { "Content-Type": "application/json", ...headers },
    body: JSON.stringify(body),
  };
}

/** Client-side guards mirroring the attachment contract rules. */
export function validateAttachmentFile(file: File): { ok: true } | { ok: false; reason: "too_large" | "svg" | "empty" } {
  if (file.size <= 0) return { ok: false, reason: "empty" };
  if (file.size > MAX_ATTACHMENT_BYTES) return { ok: false, reason: "too_large" };
  const name = file.name.toLowerCase();
  const type = (file.type || "").toLowerCase();
  if (type === "image/svg+xml" || name.endsWith(".svg")) return { ok: false, reason: "svg" };
  return { ok: true };
}

export class CollabClient {
  private readonly http: CollabHttpClient;

  constructor(http: CollabHttpClient) {
    this.http = http;
  }

  /**
   * Scope fields the contract expects both as query params and inside write
   * bodies. The workspace scope is resolved by the platform shell.
   */
  private scopeQuery(scope?: CollabScopeQuery | null): Record<string, unknown> {
    if (!scope) return {};
    return {
      scope_kind: scope.scope_kind,
      tenant_id: scope.tenant_id,
      workspace_id: scope.workspace_id,
      project_id: scope.project_id,
    };
  }

  // ------------------------------------------------------------------ Epics

  async listEpics(params?: CollabScopeQuery): Promise<CollabList<Epic>> {
    const query = collabQuery({
      scope_kind: params?.scope_kind ?? "workspace",
      ...this.scopeQuery(params),
      q: params?.q?.trim() ? params.q.trim() : undefined,
      cursor: params?.cursor,
      limit: params?.limit,
    });
    try {
      const raw = await this.http.request(`${COLLAB_API_BASE}/epics${query}`);
      return parseEpicList(raw, "GET /epics");
    } catch (err) {
      normalizeError(err);
    }
  }

  async getEpic(id: string): Promise<Epic> {
    try {
      const raw = await this.http.request(`${COLLAB_API_BASE}/epics/${encodeURIComponent(id)}`);
      return parseEpicEnvelope(raw, "GET /epics/:id");
    } catch (err) {
      normalizeError(err);
    }
  }

  async createEpic(input: CreateEpicInput): Promise<Epic> {
    const body: Record<string, unknown> = {
      scope: input.scope,
      title: input.title,
      baseline: input.baseline,
      owner: input.owner ?? null,
      followers: input.followers ?? [],
    };
    try {
      const raw = await this.http.request(
        `${COLLAB_API_BASE}/epics`,
        jsonInit("POST", body, { "Idempotency-Key": createIdempotencyKey() }),
      );
      return parseEpicEnvelope(raw, "POST /epics");
    } catch (err) {
      normalizeError(err);
    }
  }

  async updateEpic(id: string, rev: number, input: UpdateEpicInput): Promise<Epic> {
    try {
      const raw = await this.http.request(
        `${COLLAB_API_BASE}/epics/${encodeURIComponent(id)}`,
        jsonInit("PATCH", input, {
          "Idempotency-Key": createIdempotencyKey(),
          "If-Match": String(rev),
        }),
      );
      return parseEpicEnvelope(raw, "PATCH /epics/:id");
    } catch (err) {
      normalizeError(err);
    }
  }

  async archiveEpic(id: string, rev: number): Promise<void> {
    try {
      await this.http.request(
        `${COLLAB_API_BASE}/epics/${encodeURIComponent(id)}`,
        jsonInit("DELETE", undefined, {
          "Idempotency-Key": createIdempotencyKey(),
          "If-Match": String(rev),
        }),
      );
    } catch (err) {
      normalizeError(err);
    }
  }

  // -------------------------------------------------------------- Solutions

  async listSolutions(params: ListSolutionsParams): Promise<CollabList<SolutionVersion>> {
    const query = collabQuery({
      scope_kind: params.scope_kind ?? "workspace",
      ...this.scopeQuery(params),
      epic: params.epic,
      type: params.type,
      q: params.q?.trim() ? params.q.trim() : undefined,
      cursor: params.cursor,
      limit: params.limit,
    });
    try {
      const raw = await this.http.request(`${COLLAB_API_BASE}/solutions${query}`);
      return parseSolutionList(raw, "GET /solutions");
    } catch (err) {
      normalizeError(err);
    }
  }

  async getSolution(id: string): Promise<SolutionVersion | null> {
    try {
      const raw = await this.http.request(`${COLLAB_API_BASE}/solutions/${encodeURIComponent(id)}`);
      return parseSolutionEnvelope(raw, "GET /solutions/:id");
    } catch (err) {
      normalizeError(err);
    }
  }

  async createSolution(input: CreateSolutionInput): Promise<SolutionVersion> {
    const body: Record<string, unknown> = {
      scope: input.scope,
      epic: input.epic,
      type: input.type,
      no: input.no,
      tag: input.tag,
      reason: input.reason,
      file: input.file ?? null,
    };
    try {
      const raw = await this.http.request(
        `${COLLAB_API_BASE}/solutions`,
        jsonInit("POST", body, { "Idempotency-Key": createIdempotencyKey() }),
      );
      const parsed = parseSolutionEnvelope(raw, "POST /solutions");
      if (!parsed) throw new CollabError({ code: "MALFORMED_RESPONSE", message: "Unexpected solution response", retryable: false, status: 200 });
      return parsed;
    } catch (err) {
      normalizeError(err);
    }
  }

  async activateSolution(id: string, rev: number, reason: string): Promise<SolutionVersion> {
    try {
      const raw = await this.http.request(
        `${COLLAB_API_BASE}/solutions/${encodeURIComponent(id)}/activate`,
        jsonInit("POST", { reason }, {
          "Idempotency-Key": createIdempotencyKey(),
          "If-Match": String(rev),
        }),
      );
      const parsed = parseSolutionEnvelope(raw, "POST /solutions/:id/activate");
      if (!parsed) throw new CollabError({ code: "MALFORMED_RESPONSE", message: "Unexpected solution response", retryable: false, status: 200 });
      return parsed;
    } catch (err) {
      normalizeError(err);
    }
  }

  async archiveSolution(id: string, rev: number): Promise<void> {
    try {
      await this.http.request(
        `${COLLAB_API_BASE}/solutions/${encodeURIComponent(id)}`,
        jsonInit("DELETE", undefined, {
          "Idempotency-Key": createIdempotencyKey(),
          "If-Match": String(rev),
        }),
      );
    } catch (err) {
      normalizeError(err);
    }
  }

  // ---------------------------------------------------------------- Stories

  async listStories(params?: ListStoriesParams): Promise<CollabList<StorySummary>> {
    const query = collabQuery({
      scope_kind: params?.scope_kind ?? "workspace",
      ...this.scopeQuery(params),
      epic: params?.epic,
      type: params?.type,
      owner: params?.owner,
      state: params?.state,
      iteration_id: params?.iteration_id,
      release_id: params?.release_id,
      q: params?.q?.trim() ? params.q.trim() : undefined,
      cursor: params?.cursor,
      limit: params?.limit,
    });
    try {
      const raw = await this.http.request(`${COLLAB_API_BASE}/stories${query}`);
      return parseStoryList(raw, "GET /stories");
    } catch (err) {
      normalizeError(err);
    }
  }

  // ------------------------------------------------------------- Baselines

  async listBaselines(params?: CollabScopeQuery): Promise<CollabList<BaselineOption>> {
    const query = collabQuery({
      scope_kind: params?.scope_kind ?? "workspace",
      ...this.scopeQuery(params),
      q: params?.q?.trim() ? params.q.trim() : undefined,
      cursor: params?.cursor,
      limit: params?.limit,
    });
    try {
      const raw = await this.http.request(`${COLLAB_API_BASE}/baselines${query}`);
      return parseBaselineList(raw, "GET /baselines");
    } catch (err) {
      normalizeError(err);
    }
  }

  // ----------------------------------------------------------- Attachments

  async uploadAttachment(file: File, scope: CollabScope, requirementId: string): Promise<AttachmentInfo> {
    const check = validateAttachmentFile(file);
    if (!check.ok) {
      throw new CollabError({
        code: "INVALID_FIELD",
        message: check.reason === "too_large"
          ? "File exceeds the 50 MB attachment limit"
          : check.reason === "svg" ? "SVG files are not accepted" : "File is empty",
        field: "file",
        retryable: false,
        status: 400,
      });
    }
    const requirement = requirementId.trim();
    if (!requirement) {
      throw new CollabError({
        code: "INVALID_FIELD",
        message: "requirement_id is required for attachment uploads",
        field: "requirement_id",
        retryable: false,
        status: 400,
      });
    }
    // The contract parses flat multipart fields (not a JSON `scope` part) and
    // requires the owning requirement so the attachment can back its solutions.
    const form = new FormData();
    form.append("scope_kind", scope.kind);
    if (scope.tenant_id) form.append("tenant_id", scope.tenant_id);
    if (scope.workspace_id) form.append("workspace_id", scope.workspace_id);
    if (scope.project_id) form.append("project_id", scope.project_id);
    form.append("requirement_id", requirement);
    form.append("file", file, file.name);
    try {
      const raw = await this.http.requestMultipart(`${COLLAB_API_BASE}/attachments`, {
        method: "POST",
        headers: { "Idempotency-Key": createIdempotencyKey() },
        body: form,
      });
      const parsed = parseAttachmentEnvelope(raw, "POST /attachments");
      if (!parsed) throw new CollabError({ code: "MALFORMED_RESPONSE", message: "Unexpected attachment response", retryable: false, status: 200 });
      return parsed;
    } catch (err) {
      normalizeError(err);
    }
  }

  async downloadAttachment(id: string): Promise<Blob> {
    try {
      return await this.http.fetchBlob(`${COLLAB_API_BASE}/attachments/${encodeURIComponent(id)}/download`);
    } catch (err) {
      normalizeError(err);
    }
  }
}

/** Build a collab client over any ApiClient-compatible instance. */
export function createCollabClient(http: Pick<CollabHttpClient, "request" | "fetchBlob"> & Partial<Pick<CollabHttpClient, "requestMultipart">>): CollabClient {
  // Fallback for lightweight fakes that only implement request/fetchBlob.
  // Lightweight test doubles may stub the app API with `{}`; keep client
  // construction safe and fail only if a collab request actually runs.
  const unconfigured = () => Promise.reject(new Error("Collab API client is not configured"));
  const request =
    typeof http.request === "function" ? http.request.bind(http) : unconfigured;
  const fetchBlob =
    typeof http.fetchBlob === "function" ? http.fetchBlob.bind(http) : unconfigured;
  const adapter: CollabHttpClient = {
    request,
    fetchBlob,
    requestMultipart:
      typeof http.requestMultipart === "function"
        ? http.requestMultipart.bind(http)
        : (path, init) => request(path, init),
  };
  return new CollabClient(adapter);
}
