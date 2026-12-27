import { ApiError } from "../api/errors";
import type {
  CollabTemplateApi,
  CollabUpdateOptions,
  CollabWriteOptions,
} from "./api";
import { scopeChain, scopeMatches } from "./inheritance";
import {
  cloneTemplateConfig,
  type CollabScope,
  type CollabTemplateConfig,
  type CollabTemplateList,
  type CollabTemplateListParams,
  type CollabTemplateRecord,
} from "./schema";
import { validateTemplateConfig } from "./validation";

/**
 * In-memory contract mock for `docs/collab-v1-contract.md` template endpoints.
 * It implements the documented envelopes, 403/404/409/400 error bodies and
 * inheritance chain listing so frontend contract-mock tests can exercise the
 * real page/query/mutation layers before T-01a's server is available. It is
 * not a substitute for the real integration run.
 */

export interface MockCollabPermissions {
  canRead: boolean;
  canCreate: boolean;
  canUpdate: boolean;
  canArchive: boolean;
}

export interface MockCollabCall {
  method:
    | "listTemplates"
    | "getTemplate"
    | "createTemplate"
    | "updateTemplate"
    | "archiveTemplate";
  params?: CollabTemplateListParams;
  id?: string;
  config?: CollabTemplateConfig;
  options?: CollabUpdateOptions | CollabWriteOptions;
}

export interface MockCollabTemplateApi extends CollabTemplateApi {
  calls: MockCollabCall[];
  templates: CollabTemplateRecord[];
  seed(records: CollabTemplateRecord[]): void;
  setPermissions(permissions: Partial<MockCollabPermissions>): void;
  /** Simulate another actor changing the record so the next write hits 409. */
  applyRemoteChange(id: string, config: CollabTemplateConfig): CollabTemplateRecord;
  reset(): void;
}

function traceId(prefix: string): string {
  return `mock-${prefix}-${Date.now().toString(36)}`;
}

function apiError(
  status: number,
  code: string,
  message: string,
  field?: string,
): ApiError {
  const body = {
    code,
    message,
    ...(field ? { field } : {}),
    trace_id: traceId(code.toLowerCase()),
    retryable: code === "RATE_LIMIT" || code === "SYNC_UNAVAILABLE",
  };
  const statusText =
    status === 403 ? "Forbidden" : status === 404 ? "Not Found" : status === 409 ? "Conflict" : "Bad Request";
  return new ApiError(message, status, statusText, body);
}

function nextRevision(record: CollabTemplateRecord): number {
  return record.rev + 1;
}

export function createMockCollabTemplateApi(options?: {
  templates?: CollabTemplateRecord[];
  permissions?: Partial<MockCollabPermissions>;
}): MockCollabTemplateApi {
  let permissions: MockCollabPermissions = {
    canRead: true,
    canCreate: true,
    canUpdate: true,
    canArchive: true,
    ...options?.permissions,
  };
  let templates: CollabTemplateRecord[] = (options?.templates ?? []).map((record) => ({
    ...record,
    ...cloneTemplateConfig(record),
  }));
  let counter = templates.length;
  const calls: MockCollabCall[] = [];

  function requirePermission(action: keyof MockCollabPermissions) {
    if (!permissions[action]) {
      throw apiError(403, "DENIED", "You do not have permission for this template action.");
    }
  }

  function find(id: string): CollabTemplateRecord {
    const record = templates.find((item) => item.id === id);
    if (!record) throw apiError(404, "NOT_FOUND", "Template not found.");
    return record;
  }

  function validateOrThrow(config: CollabTemplateConfig) {
    const issues = validateTemplateConfig(config);
    if (issues.length > 0) {
      throw apiError(400, "INVALID_FIELD", "Template configuration is invalid.", issues[0]!.path);
    }
  }

  const mock: MockCollabTemplateApi = {
    calls,
    get templates() {
      return templates;
    },
    seed(records) {
      templates = records.map((record) => ({ ...record, ...cloneTemplateConfig(record) }));
    },
    setPermissions(next) {
      permissions = { ...permissions, ...next };
    },
    applyRemoteChange(id, config) {
      const record = find(id);
      const updated: CollabTemplateRecord = {
        ...record,
        ...cloneTemplateConfig(config),
        rev: nextRevision(record),
        updated_at: new Date().toISOString(),
      };
      templates = templates.map((item) => (item.id === id ? updated : item));
      return updated;
    },
    reset() {
      templates = [];
      calls.length = 0;
      counter = 0;
      permissions = { canRead: true, canCreate: true, canUpdate: true, canArchive: true };
    },

    async listTemplates(params): Promise<CollabTemplateList> {
      calls.push({ method: "listTemplates", params });
      requirePermission("canRead");
      const chain = scopeChain(params.scope);
      const items = templates
        .filter((item) => item.state !== "archived")
        .filter((item) => chain.some((scope) => scopeMatches(item.scope, scope)))
        .filter((item) => !params.type || item.type.code === params.type)
        .map((item) => ({ ...item, ...cloneTemplateConfig(item) }));
      return { items, next_cursor: null, trace_id: traceId("list") };
    },

    async getTemplate(id): Promise<CollabTemplateRecord> {
      calls.push({ method: "getTemplate", id });
      requirePermission("canRead");
      const record = find(id);
      return { ...record, ...cloneTemplateConfig(record), allowed_actions: [...record.allowed_actions] };
    },

    async createTemplate(config, writeOptions) {
      calls.push({ method: "createTemplate", config, options: writeOptions });
      requirePermission("canCreate");
      validateOrThrow(config);
      counter += 1;
      const now = new Date().toISOString();
      const record: CollabTemplateRecord = {
        id: `tpl-${counter}`,
        rev: 1,
        state: "draft",
        created_at: now,
        updated_at: now,
        allowed_actions: permissions.canUpdate ? ["template.update"] : [],
        ...cloneTemplateConfig(config),
      };
      templates = [...templates, record];
      return { ...record, ...cloneTemplateConfig(record) };
    },

    async updateTemplate(id, config, updateOptions) {
      calls.push({ method: "updateTemplate", id, config, options: updateOptions });
      requirePermission("canUpdate");
      const record = find(id);
      if (record.rev !== updateOptions.rev) {
        throw apiError(
          409,
          "REV_CONFLICT",
          "The template was changed by someone else.",
          "If-Match",
        );
      }
      validateOrThrow(config);
      const updated: CollabTemplateRecord = {
        ...record,
        ...cloneTemplateConfig(config),
        rev: nextRevision(record),
        updated_at: new Date().toISOString(),
      };
      templates = templates.map((item) => (item.id === id ? updated : item));
      return { ...updated, ...cloneTemplateConfig(updated) };
    },

    async archiveTemplate(id, updateOptions) {
      calls.push({ method: "archiveTemplate", id, options: updateOptions });
      requirePermission("canArchive");
      const record = find(id);
      if (record.rev !== updateOptions.rev) {
        throw apiError(
          409,
          "REV_CONFLICT",
          "The template was changed by someone else.",
          "If-Match",
        );
      }
      const archived: CollabTemplateRecord = {
        ...record,
        state: "archived",
        rev: nextRevision(record),
        updated_at: new Date().toISOString(),
      };
      templates = templates.map((item) => (item.id === id ? archived : item));
      return { ...archived, ...cloneTemplateConfig(archived) };
    },
  };

  return mock;
}

/** Build a record from a config for seeding mocks; not used in production paths. */
export function mockTemplateRecord(
  id: string,
  config: CollabTemplateConfig,
  overrides?: Partial<Pick<CollabTemplateRecord, "rev" | "state" | "updated_at" | "allowed_actions">>,
): CollabTemplateRecord {
  return {
    id,
    rev: overrides?.rev ?? 1,
    state: overrides?.state ?? "published",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: overrides?.updated_at ?? "2026-01-01T00:00:00Z",
    allowed_actions: overrides?.allowed_actions ?? ["template.read", "template.update"],
    ...cloneTemplateConfig(config),
  };
}

export function mockScope(kind: "tenant" | "workspace" | "project", tenantId = "t1", workspaceId?: string, projectId?: string): CollabScope {
  return {
    kind,
    tenant_id: tenantId,
    workspace_id: kind === "tenant" ? null : workspaceId ?? "ws1",
    project_id: kind === "project" ? projectId ?? "p1" : null,
  };
}
