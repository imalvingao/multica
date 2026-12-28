import { ApiError } from "../api/errors";
import type {
  CollabTemplateApi,
  CollabUpdateOptions,
  CollabWriteOptions,
} from "./api";
import {
  resolveEffectiveTemplates,
  scopeMatches,
} from "./inheritance";
import {
  cloneTemplateConfig,
  emptyTemplateConfig,
  type CollabScope,
  type CollabTemplateConfig,
  type CollabTemplateList,
  type CollabTemplateListParams,
  type CollabTemplateRecord,
} from "./schema";
import { DEFAULT_FLOW_ACCEPTANCES, DEFAULT_FLOW_GATES } from "./acceptances";
import { validateTemplateConfig } from "./validation";

/**
 * In-memory contract mock for `docs/collab-v1-contract.md` template endpoints
 * (aligned with T-01a commit c66752103). It implements the documented
 * envelopes, lifecycle (`draft`/`active`/`archived`), allowed_actions
 * intersection, active-only inheritance resolution, 403/404/409/422/400 error
 * bodies and effective/versions list views so frontend contract-mock tests can
 * exercise the page/query/mutation layers. It is not a substitute for the real
 * T-01a integration run.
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
    | "createDefaultTemplate"
    | "updateTemplate"
    | "activateTemplate"
    | "archiveTemplate"
    | "archiveActiveTemplate";
  params?: CollabTemplateListParams;
  scope?: CollabScope;
  id?: string;
  config?: CollabTemplateConfig;
  options?: CollabUpdateOptions | CollabWriteOptions;
}

export interface MockCollabTemplateApi extends CollabTemplateApi {
  calls: MockCollabCall[];
  templates: CollabTemplateRecord[];
  seed(records: CollabTemplateRecord[]): void;
  setPermissions(permissions: Partial<MockCollabPermissions>): void;
  /** Simulate another actor changing the draft so the next write hits 409. */
  applyRemoteChange(id: string, config: CollabTemplateConfig): CollabTemplateRecord;
  reset(): void;
}

const MOCK_ACTOR = "00000000-0000-4000-8000-000000000001";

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
    status === 403
      ? "Forbidden"
      : status === 404
        ? "Not Found"
        : status === 409
          ? "Conflict"
          : status === 422
            ? "Unprocessable Entity"
            : "Bad Request";
  return new ApiError(message, status, statusText, body);
}

function serverFieldPath(path: string): string {
  return path.replace(/\.(\d+)(?=\.|$)/g, "[$1]");
}

function cloneRecord(record: CollabTemplateRecord): CollabTemplateRecord {
  return JSON.parse(JSON.stringify(record)) as CollabTemplateRecord;
}

function exactScopeMatches(left: CollabScope, right: CollabScope): boolean {
  return (
    left.kind === right.kind &&
    left.tenant_id === right.tenant_id &&
    (left.workspace_id ?? "") === (right.workspace_id ?? "") &&
    (left.project_id ?? "") === (right.project_id ?? "")
  );
}

/**
 * The default S1–S5 requirement workflow configuration mirroring the default
 * template seeded by `POST /api/collab/v1/templates/default`.
 */
function defaultRequirementTemplateConfig(scope: CollabScope): CollabTemplateConfig {
  const config = emptyTemplateConfig(scope);
  const chain = [
    "draft",
    "clarifying",
    "reviewing",
    "to_baseline_confirm",
    "baselined",
    "handing_over",
    "in_development",
    "accepting",
    "done",
    "closed",
  ];
  const allFields = [
    "title",
    "goal",
    "scope",
    "acceptance_criteria",
    "constraints",
    "priority",
    "owner",
    "expected_at",
  ];
  config.type = "requirement";
  config.name = "默认需求流程";
  config.fields = [
    { key: "target", label: "目标", type: "text", required: false, options: [] },
    { key: "scope_boundary", label: "范围边界", type: "textarea", required: false, options: [] },
  ];
  config.states = config.states.map((state) => ({
    ...state,
    terminal: state.code === "closed",
    editable_fields: state.code === "closed" ? [] : [...allFields],
    visible_fields: [...allFields],
  }));
  config.edges = chain.slice(0, -1).map((from, index) => ({
    from,
    to: chain[index + 1]!,
    label: "",
    required_fields: ["title"],
    defaults: {},
    editable_fields: [...allFields],
    comment_required: false,
    handover_required: false,
    receiver_scope: { kinds: [], roles: [], user_ids: [] },
  }));
  config.gates = DEFAULT_FLOW_GATES.map((gate) => ({
    stage: gate.stage,
    name: gate.name,
    enabled: true,
    roles: [...gate.roles],
    countersign_mode: "all",
    evidence_required: true,
    allow_exempt: false,
    separation_of_duties: true,
    handover_required: false,
    return_to: "current",
  }));
  config.acceptances = DEFAULT_FLOW_ACCEPTANCES.map((acceptance) => ({
    key: acceptance.key,
    name: acceptance.name,
    kind: acceptance.kind,
    roles: [...acceptance.roles],
    assignees: [...acceptance.assignees],
    criteria:
      acceptance.criteria ||
      (acceptance.kind === "final_acceptance"
        ? "整体验收标准全部满足且证据齐全。"
        : "用户基于原始验收记录完成最终确认。"),
    evidence_required: acceptance.evidence_required,
    return_to: acceptance.return_to,
  }));
  return normalizeConfig(config);
}

function nextTimestamp(offsetMs = 0): string {
  return new Date(Date.now() + offsetMs).toISOString();
}

function normalizeConfig(config: CollabTemplateConfig): CollabTemplateConfig {
  const next = cloneTemplateConfig(config);
  next.type = next.type.trim();
  next.name = next.name.trim();
  next.fields = next.fields.map((field) => {
    const key = field.key.trim();
    const type = field.type;
    const options =
      type === "select" || type === "multiselect"
        ? [...new Set(field.options.map((option) => option.trim()).filter(Boolean))]
        : [];
    const out: typeof field = {
      key,
      label: field.label.trim() || key,
      type,
      required: field.required,
      options,
    };
    if (field.default !== undefined && field.default !== null) out.default = field.default;
    return out;
  });
  next.states = next.states.map((state) => ({
    ...state,
    code: state.code.trim(),
    name: state.name.trim(),
    editable_fields: [...new Set(state.editable_fields)],
    visible_fields: [...new Set(state.visible_fields)],
  }));
  next.edges = next.edges.map((edge) => {
    const receiver = edge.receiver_scope
      ? {
          kinds: [...new Set(edge.receiver_scope.kinds)],
          roles: [...new Set(edge.receiver_scope.roles.map((role) => role.trim()).filter(Boolean))],
          user_ids: [...new Set(edge.receiver_scope.user_ids.map((id) => id.trim()).filter(Boolean))],
        }
      : null;
    const hasReceiver =
      receiver !== null &&
      (receiver.kinds.length > 0 || receiver.roles.length > 0 || receiver.user_ids.length > 0);
    const out: typeof edge = {
      from: edge.from.trim(),
      to: edge.to.trim(),
      label: edge.label.trim(),
      required_fields: [...new Set(edge.required_fields)],
      defaults: { ...edge.defaults },
      editable_fields: [...new Set(edge.editable_fields)],
      comment_required: edge.comment_required,
      handover_required: edge.handover_required,
      receiver_scope: null,
    };
    if (hasReceiver && edge.handover_required) {
      out.receiver_scope = receiver;
    } else if (hasReceiver) {
      out.receiver_scope = receiver;
    }
    if (!out.receiver_scope) delete out.receiver_scope;
    return out;
  });
  next.gates = next.gates.map((gate) => {
    const stage = gate.stage.trim();
    return {
      ...gate,
      stage,
      name: gate.name.trim() || stage,
      roles: [...new Set(gate.roles.map((role) => role.trim()).filter(Boolean))],
    };
  });
  next.acceptances = next.acceptances.map((acceptance) => {
    const key = acceptance.key.trim();
    return {
      ...acceptance,
      key,
      name: acceptance.name.trim() || key,
      kind: acceptance.kind,
      roles: [...new Set(acceptance.roles.map((role) => role.trim()).filter(Boolean))],
      assignees: [...new Set(acceptance.assignees.map((id) => id.trim()).filter(Boolean))],
      criteria: acceptance.criteria.trim(),
      return_to: acceptance.return_to.trim() || "resubmit",
    };
  });
  return next;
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
  let templates: CollabTemplateRecord[] = (options?.templates ?? []).map((record) => cloneRecord(record));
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
      throw apiError(
        400,
        "INVALID_FIELD",
        "Template configuration is invalid.",
        serverFieldPath(issues[0]!.path),
      );
    }
  }

  function allowedActionsFor(record: CollabTemplateRecord): string[] {
    if (record.state === "archived") return [];
    const actions: string[] = [];
    if (record.state === "draft" && permissions.canUpdate) {
      actions.push("update", "activate");
    }
    if (permissions.canArchive) actions.push("archive");
    return actions;
  }

  function decorate(record: CollabTemplateRecord): CollabTemplateRecord {
    const cloned = cloneRecord(record);
    return {
      ...cloned,
      allowed_actions: allowedActionsFor(cloned),
    };
  }

  function readVersion(record: CollabTemplateRecord, scope: CollabTemplateRecord["scope"]): CollabTemplateRecord {
    const cloned = cloneRecord(record);
    return {
      ...cloned,
      scope: { ...scope },
      inherited: false,
      source_scope: null,
      shadowed: [],
      allowed_actions: [],
    };
  }

  function nextId(): string {
    counter += 1;
    const hex = counter.toString(16).padStart(12, "0");
    return `00000000-0000-4000-8000-${hex}`;
  }

  const mock: MockCollabTemplateApi = {
    calls,
    get templates() {
      return templates;
    },
    seed(records) {
      templates = records.map((record) => cloneRecord(record));
    },
    setPermissions(next) {
      permissions = { ...permissions, ...next };
    },
    applyRemoteChange(id, config) {
      const record = find(id);
      const normalized = normalizeConfig(config);
      const updated: CollabTemplateRecord = {
        ...record,
        ...cloneTemplateConfig({
          ...normalized,
          scope: record.scope,
          type: record.type,
        }),
        rev: record.rev + 1,
        updated_by: MOCK_ACTOR,
        updated_at: nextTimestamp(),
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
      const view = params.view ?? "effective";
      if (view !== "effective" && view !== "versions") {
        throw apiError(400, "INVALID_FIELD", "view must be effective or versions", "view");
      }
      if (view === "effective" && params.state) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "state filter is only supported with view=versions",
          "state",
        );
      }
      if (params.state && !["draft", "active", "archived"].includes(params.state)) {
        throw apiError(400, "INVALID_FIELD", "state must be draft, active or archived", "state");
      }
      if (view === "versions") {
        const items = templates
          .filter((item) => scopeMatches(item.scope, params.scope))
          .filter((item) => !params.type || item.type === params.type)
          .filter((item) => !params.state || item.state === params.state)
          .sort((a, b) => {
            if (a.type !== b.type) return a.type.localeCompare(b.type);
            if (a.version !== b.version) return b.version - a.version;
            return a.id.localeCompare(b.id);
          })
          .map((item) => {
            const viewRecord = readVersion(item, params.scope);
            return viewRecord;
          });
        return { items, next_cursor: "", trace_id: traceId("versions") };
      }
      const effective = resolveEffectiveTemplates(templates, params.scope)
        .filter((item) => !params.type || item.type === params.type)
        .map((item) => {
          const cloned = cloneRecord(item);
          return {
            ...cloned,
            allowed_actions: [],
          };
        });
      return { items: effective, next_cursor: "", trace_id: traceId("effective") };
    },

    async getTemplate(id): Promise<CollabTemplateRecord> {
      calls.push({ method: "getTemplate", id });
      requirePermission("canRead");
      return decorate(find(id));
    },

    async createTemplate(config, writeOptions) {
      calls.push({ method: "createTemplate", config, options: writeOptions });
      requirePermission("canCreate");
      validateOrThrow(config);
      const normalized = normalizeConfig(config);
      const typ = normalized.type.trim();
      const name = normalized.name.trim() || typ;
      const sameGroup = templates.filter(
        (item) =>
          item.scope.tenant_id === normalized.scope.tenant_id &&
          scopeMatches(item.scope, normalized.scope) &&
          item.type === typ,
      );
      const version = Math.max(0, ...sameGroup.map((item) => item.version)) + 1;
      const now = nextTimestamp();
      const record: CollabTemplateRecord = {
        id: nextId(),
        scope: { ...normalized.scope },
        type: typ,
        name,
        version,
        state: "draft",
        fields: normalized.fields,
        states: normalized.states,
        edges: normalized.edges,
        gates: normalized.gates,
        acceptances: normalized.acceptances,
        rev: 1,
        created_by: MOCK_ACTOR,
        updated_by: MOCK_ACTOR,
        created_at: now,
        updated_at: now,
        allowed_actions: [],
        inherited: false,
        source_scope: null,
        shadowed: [],
      };
      templates = [...templates, record];
      return decorate(record);
    },

    async createDefaultTemplate(scope, writeOptions) {
      calls.push({ method: "createDefaultTemplate", scope, options: writeOptions });
      requirePermission("canCreate");
      const exact = templates.filter(
        (item) =>
          item.type === "requirement" &&
          exactScopeMatches(item.scope, scope),
      );
      const existing = exact
        .filter((item) => item.state === "active")
        .sort((a, b) => b.version - a.version || a.id.localeCompare(b.id))[0];
      if (existing) return existing;
      const version = Math.max(0, ...exact.map((item) => item.version)) + 1;
      const now = nextTimestamp();
      const config = defaultRequirementTemplateConfig(scope);
      const record: CollabTemplateRecord = {
        id: nextId(),
        ...config,
        scope: { ...scope },
        version,
        state: "active",
        rev: 2,
        created_by: MOCK_ACTOR,
        updated_by: MOCK_ACTOR,
        created_at: now,
        updated_at: now,
        allowed_actions: [],
        inherited: false,
        source_scope: null,
        shadowed: [],
      };
      templates = [...templates, record];
      return decorate(record);
    },

    async updateTemplate(id, config, updateOptions) {
      calls.push({ method: "updateTemplate", id, config, options: updateOptions });
      requirePermission("canUpdate");
      const record = find(id);
      if (record.state !== "draft") {
        throw apiError(422, "INVALID_EDGE", `template in state "${record.state}" cannot be modified`);
      }
      if (record.rev !== updateOptions.rev) {
        throw apiError(409, "REV_CONFLICT", "The template was changed by someone else.", "If-Match");
      }
      validateOrThrow(config);
      const normalized = normalizeConfig(config);
      const name = normalized.name.trim();
      if (!name || name.length > 200) {
        throw apiError(400, "INVALID_FIELD", "name is required and must be at most 200 characters", "name");
      }
      const updated: CollabTemplateRecord = {
        ...record,
        ...cloneTemplateConfig({
          ...normalized,
          scope: record.scope,
          type: record.type,
          name,
        }),
        rev: record.rev + 1,
        updated_by: MOCK_ACTOR,
        updated_at: nextTimestamp(),
      };
      templates = templates.map((item) => (item.id === id ? updated : item));
      return decorate(updated);
    },

    async activateTemplate(id, updateOptions) {
      calls.push({ method: "activateTemplate", id, options: updateOptions });
      requirePermission("canUpdate");
      const record = find(id);
      if (record.state !== "draft") {
        throw apiError(422, "INVALID_EDGE", `template in state "${record.state}" cannot be activated`);
      }
      if (record.rev !== updateOptions.rev) {
        throw apiError(409, "REV_CONFLICT", "The template was changed by someone else.", "If-Match");
      }
      const updated: CollabTemplateRecord = {
        ...record,
        state: "active",
        rev: record.rev + 1,
        updated_by: MOCK_ACTOR,
        updated_at: nextTimestamp(),
      };
      templates = templates.map((item) => (item.id === id ? updated : item));
      return decorate(updated);
    },

    async archiveTemplate(id, updateOptions) {
      calls.push({ method: "archiveTemplate", id, options: updateOptions });
      requirePermission("canArchive");
      const record = find(id);
      if (record.state !== "draft") {
        throw apiError(422, "INVALID_EDGE", `template in state "${record.state}" cannot be archived`);
      }
      if (record.rev !== updateOptions.rev) {
        throw apiError(409, "REV_CONFLICT", "The template was changed by someone else.", "If-Match");
      }
      const archived: CollabTemplateRecord = {
        ...record,
        state: "archived",
        rev: record.rev + 1,
        updated_by: MOCK_ACTOR,
        updated_at: nextTimestamp(),
      };
      templates = templates.map((item) => (item.id === id ? archived : item));
      return decorate(archived);
    },

    async archiveActiveTemplate(id, updateOptions) {
      calls.push({ method: "archiveActiveTemplate", id, options: updateOptions });
      requirePermission("canArchive");
      const record = find(id);
      if (record.state !== "active") {
        throw apiError(422, "INVALID_EDGE", `template in state "${record.state}" cannot be archived; only active versions can be archived`);
      }
      if (record.rev !== updateOptions.rev) {
        throw apiError(409, "REV_CONFLICT", "The template was changed by someone else.", "If-Match");
      }
      const archived: CollabTemplateRecord = {
        ...record,
        state: "archived",
        rev: record.rev + 1,
        updated_by: MOCK_ACTOR,
        updated_at: nextTimestamp(),
      };
      templates = templates.map((item) => (item.id === id ? archived : item));
      return decorate(archived);
    },
  };

  return mock;
}

/** Build a record from a config for seeding mocks; not used in production paths. */
export function mockTemplateRecord(
  id: string,
  config: CollabTemplateConfig,
  overrides?: Partial<
    Pick<
      CollabTemplateRecord,
      | "rev"
      | "version"
      | "state"
      | "updated_at"
      | "allowed_actions"
      | "inherited"
      | "source_scope"
      | "shadowed"
      | "name"
      | "type"
    >
  >,
): CollabTemplateRecord {
  const state = overrides?.state ?? "active";
  const defaultActions =
    state === "draft"
      ? ["update", "activate", "archive"]
      : state === "active"
        ? ["archive"]
        : [];
  return {
    id,
    version: overrides?.version ?? 1,
    rev: overrides?.rev ?? 1,
    state,
    created_by: MOCK_ACTOR,
    updated_by: MOCK_ACTOR,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: overrides?.updated_at ?? "2026-01-01T00:00:00Z",
    allowed_actions: overrides?.allowed_actions ?? defaultActions,
    inherited: overrides?.inherited ?? false,
    source_scope: overrides?.source_scope ?? null,
    shadowed: overrides?.shadowed ?? [],
    ...cloneTemplateConfig(config),
    ...(overrides?.type !== undefined ? { type: overrides.type } : {}),
    ...(overrides?.name !== undefined ? { name: overrides.name } : {}),
  };
}

export function mockScope(
  kind: "tenant" | "workspace" | "project",
  tenantId = "t1",
  workspaceId?: string,
  projectId?: string,
): CollabScope {
  return {
    kind,
    tenant_id: tenantId,
    workspace_id: kind === "tenant" ? null : workspaceId ?? "ws1",
    project_id: kind === "project" ? projectId ?? "p1" : null,
  };
}
