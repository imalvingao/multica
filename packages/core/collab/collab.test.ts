// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ApiError } from "../api/errors";
import {
  cloneTemplateConfig,
  emptyTemplateConfig,
  makeCollabScope,
  parseCollabTemplateList,
  templateConfigOf,
  type CollabTemplateConfig,
} from "./schema";
import {
  issuesForTab,
  issuesAtPath,
  tabOfIssuePath,
  validateTemplateConfig,
  type CollabValidationIssue,
} from "./validation";
import {
  isCompleteTemplate,
  latestChainTemplates,
  listTemplateTypeCodes,
  resolveTemplateInheritance,
  scopeChain,
  scopeMatches,
} from "./inheritance";
import {
  collabErrorCode,
  collabErrorKey,
  isCollabDeniedError,
  isCollabNotFoundError,
  isCollabRevConflictError,
} from "./errors";
import { mockTemplateRecord, mockScope } from "./mock";

function validConfig(scope = mockScope("tenant")): CollabTemplateConfig {
  const config = emptyTemplateConfig(scope);
  config.type = { code: "feature", name: "Feature", description: "Standard feature", enabled: true };
  config.fields = [
    { key: "summary", label: "Summary", type: "text", required: true, options: [], default_value: "" },
  ];
  config.edges = [
    {
      from: "draft",
      to: "clarifying",
      required_fields: ["summary"],
      default_values: { priority: "high" },
      comment_required: true,
      receiver_scope: "role",
      receiver_roles: ["pm"],
      handover_required: false,
      editable_fields: ["title", "summary"],
      visible_fields: ["summary"],
    },
  ];
  config.gates = [
    {
      key: "baseline_gate",
      name: "Baseline review",
      stage: "baselined",
      enabled: true,
      check_roles: ["architect"],
      sign_mode: "all",
      evidence_required: true,
      pass_condition: "All checks pass",
      return_condition: "Clarification needed",
      handover_required: false,
      allow_exempt: false,
      separation_of_duties: true,
      timeout_hours: 24,
    },
  ];
  config.acceptances = [
    {
      key: "dev_acceptance",
      name: "Development acceptance",
      kind: "stage_acceptance",
      enabled: true,
      roles: ["qa"],
      assignees: [],
      criteria: "Tests pass",
      evidence_required: true,
      comment_required: true,
      return_path: "in_development",
    },
  ];
  return config;
}

function issueCodes(issues: CollabValidationIssue[]): string[] {
  return issues.map((issue) => issue.code);
}

describe("collab schemas", () => {
  it("fills defaults and unknown enum fallbacks on template records", () => {
    const parsed = parseCollabTemplateList({
      items: [
        {
          id: "tpl-1",
          rev: "bad",
          state: "unexpected",
          type: { code: "feature", name: "Feature", enabled: "yes" },
          fields: [{ key: "f1", label: "F1", type: "weird_type" }],
          states: [{ code: "draft", name: "Draft", is_start: true, category: "weird" }],
          edges: [{ from: "draft", to: "draft", receiver_scope: "nobody", default_values: ["bad"] }],
          gates: [{ key: "g1", sign_mode: "majority" }],
          acceptances: [{ key: "a1", kind: "mystery" }],
        },
      ],
      next_cursor: "cursor-1",
      trace_id: "tr-1",
    });
    const item = parsed.items[0]!;
    expect(item.rev).toBe(0);
    expect(item.state).toBe("draft");
    expect(item.type.enabled).toBe(true);
    expect(item.fields[0]?.type).toBe("text");
    expect(item.states[0]?.category).toBe("normal");
    expect(item.edges[0]?.receiver_scope).toBe("none");
    expect(item.edges[0]?.default_values).toEqual({});
    expect(item.gates[0]?.sign_mode).toBe("all");
    expect(item.gates[0]?.timeout_hours).toBeNull();
    expect(item.acceptances[0]?.kind).toBe("stage_acceptance");
    expect(parsed.next_cursor).toBe("cursor-1");
  });

  it("normalizes malformed lists and clones configs without sharing arrays", () => {
    const parsed = parseCollabTemplateList({ items: "bad" });
    expect(parsed.items).toEqual([]);
    expect(parsed.next_cursor).toBeNull();

    const config = validConfig();
    const copy = cloneTemplateConfig(config);
    copy.edges[0]!.required_fields.push("title");
    copy.states[0]!.name = "Changed";
    expect(config.edges[0]!.required_fields).toEqual(["summary"]);
    expect(config.states[0]!.name).toBe("Draft");
    expect(templateConfigOf(mockTemplateRecord("tpl-1", config))).toMatchObject({
      type: { code: "feature" },
      fields: config.fields,
    });
  });

  it("builds valid scopes for each scope kind", () => {
    expect(makeCollabScope("tenant", "t1", "ws1", "p1")).toEqual({
      kind: "tenant",
      tenant_id: "t1",
      workspace_id: null,
      project_id: null,
    });
    expect(makeCollabScope("workspace", "t1", "ws1", "p1")).toMatchObject({
      kind: "workspace",
      workspace_id: "ws1",
      project_id: null,
    });
    expect(makeCollabScope("project", "t1", "ws1", "p1")).toMatchObject({
      kind: "project",
      workspace_id: "ws1",
      project_id: "p1",
    });
  });
});

describe("template validation", () => {
  it("accepts a complete, contract-aligned configuration", () => {
    expect(validateTemplateConfig(validConfig())).toEqual([]);
  });

  it("requires type code, valid code syntax and name", () => {
    const config = validConfig();
    config.type.code = "";
    config.type.name = "  ";
    expect(issueCodes(validateTemplateConfig(config))).toEqual(
      expect.arrayContaining(["type_code_required", "type_name_required"]),
    );
    config.type.code = "Bad Code";
    expect(issueCodes(validateTemplateConfig(config))).toContain("type_code_invalid");
  });

  it("requires a start state, a terminal state and a baseline-category state", () => {
    const config = validConfig();
    config.states = [
      { code: "draft", name: "Draft", is_start: false, is_terminal: false, category: "normal" },
    ];
    const codes = issueCodes(validateTemplateConfig(config));
    expect(codes).toEqual(
      expect.arrayContaining(["state_start_missing", "state_terminal_missing", "state_baseline_missing"]),
    );

    config.states = [
      { code: "a", name: "A", is_start: true, is_terminal: false, category: "normal" },
      { code: "b", name: "B", is_start: true, is_terminal: true, category: "baseline" },
    ];
    expect(issueCodes(validateTemplateConfig(config))).toContain("state_start_multiple");
  });

  it("rejects empty, invalid and duplicate state codes and missing names", () => {
    const config = validConfig();
    config.states = [
      { code: "draft", name: "Draft", is_start: true, is_terminal: false, category: "normal" },
      { code: "draft", name: "", is_start: false, is_terminal: false, category: "normal" },
      { code: "Bad", name: "Bad", is_start: false, is_terminal: true, category: "baseline" },
    ];
    const issues = validateTemplateConfig(config);
    expect(issues.map((issue) => issue.path)).toEqual(
      expect.arrayContaining(["states.1.code", "states.1.name", "states.2.code"]),
    );
    expect(issueCodes(issues)).toEqual(
      expect.arrayContaining(["state_code_duplicate", "state_name_required", "state_code_invalid"]),
    );
  });

  it("validates custom fields: keys, duplicates, options and defaults", () => {
    const config = validConfig();
    config.fields = [
      { key: "title", label: "Title", type: "text", required: false, options: [], default_value: "" },
      { key: "summary", label: "Summary", type: "text", required: false, options: [], default_value: "" },
      { key: "summary", label: "", type: "select", required: false, options: ["a", "a"], default_value: "x" },
      { key: "Bad Key", label: "Bad", type: "multi_select", required: false, options: [], default_value: "" },
    ];
    const codes = issueCodes(validateTemplateConfig(config));
    expect(codes).toEqual(
      expect.arrayContaining([
        "field_key_builtin",
        "field_key_duplicate",
        "field_key_invalid",
        "field_label_required",
        "field_options_duplicate",
        "field_options_required",
        "field_default_invalid",
      ]),
    );
  });

  it("validates transition state references, duplicates, fields and receivers", () => {
    const config = validConfig();
    config.edges = [
      {
        from: "",
        to: "",
        required_fields: ["missing_field"],
        default_values: { ghost: "x" },
        comment_required: false,
        receiver_scope: "none",
        receiver_roles: [],
        handover_required: true,
        editable_fields: ["ghost"],
        visible_fields: ["ghost"],
      },
      {
        from: "draft",
        to: "draft",
        required_fields: [],
        default_values: {},
        comment_required: false,
        receiver_scope: "role",
        receiver_roles: [],
        handover_required: false,
        editable_fields: [],
        visible_fields: [],
      },
      {
        from: "draft",
        to: "clarifying",
        required_fields: [],
        default_values: {},
        comment_required: false,
        receiver_scope: "none",
        receiver_roles: [],
        handover_required: false,
        editable_fields: [],
        visible_fields: [],
      },
      {
        from: "draft",
        to: "clarifying",
        required_fields: [],
        default_values: {},
        comment_required: false,
        receiver_scope: "none",
        receiver_roles: [],
        handover_required: false,
        editable_fields: [],
        visible_fields: [],
      },
      {
        from: "nope",
        to: "missing",
        required_fields: [],
        default_values: {},
        comment_required: false,
        receiver_scope: "none",
        receiver_roles: [],
        handover_required: false,
        editable_fields: [],
        visible_fields: [],
      },
    ];
    config.states = [
      { code: "draft", name: "Draft", is_start: true, is_terminal: false, category: "normal" },
      { code: "clarifying", name: "Clarifying", is_start: false, is_terminal: false, category: "normal" },
      { code: "done", name: "Done", is_start: false, is_terminal: true, category: "baseline" },
    ];
    const codes = issueCodes(validateTemplateConfig(config));
    expect(codes).toEqual(
      expect.arrayContaining([
        "edge_from_required",
        "edge_to_required",
        "edge_required_field_unknown",
        "edge_default_field_unknown",
        "edge_editable_field_unknown",
        "edge_visible_field_unknown",
        "edge_handover_receiver_required",
        "edge_self_loop",
        "edge_receiver_roles_required",
        "edge_duplicate",
        "edge_state_unknown",
      ]),
    );
  });

  it("validates enabled stage gates and ignores disabled ones", () => {
    const config = validConfig();
    config.gates = [
      {
        key: "Bad Key",
        name: "",
        stage: "unknown_state",
        enabled: true,
        check_roles: [],
        sign_mode: "all",
        evidence_required: true,
        pass_condition: "",
        return_condition: "",
        handover_required: false,
        allow_exempt: false,
        separation_of_duties: false,
        timeout_hours: 0,
      },
      {
        key: "duplicate_gate",
        name: "First",
        stage: "draft",
        enabled: false,
        check_roles: [],
        sign_mode: "any",
        evidence_required: false,
        pass_condition: "",
        return_condition: "",
        handover_required: false,
        allow_exempt: true,
        separation_of_duties: false,
        timeout_hours: null,
      },
      {
        key: "duplicate_gate",
        name: "Second",
        stage: "draft",
        enabled: false,
        check_roles: [],
        sign_mode: "any",
        evidence_required: false,
        pass_condition: "",
        return_condition: "",
        handover_required: false,
        allow_exempt: true,
        separation_of_duties: false,
        timeout_hours: null,
      },
    ];
    const issues = validateTemplateConfig(config);
    expect(issueCodes(issues)).toEqual(
      expect.arrayContaining([
        "gate_key_invalid",
        "gate_name_required",
        "gate_stage_unknown",
        "gate_roles_required",
        "gate_pass_condition_required",
        "gate_return_condition_required",
        "gate_timeout_invalid",
        "gate_key_duplicate",
      ]),
    );
    // The disabled gate's other empty fields are allowed; only key uniqueness still applies.
    expect(issuesAtPath(issues, "gates.1").map((issue) => issue.code)).toEqual([]);
  });

  it("validates acceptance verifiers, criteria, return paths and duplicate keys", () => {
    const config = validConfig();
    config.acceptances = [
      {
        key: "user_final",
        name: "",
        kind: "user_final",
        enabled: true,
        roles: [],
        assignees: [],
        criteria: "",
        evidence_required: true,
        comment_required: true,
        return_path: "ghost_state",
      },
      {
        key: "dup",
        name: "First",
        kind: "stage_acceptance",
        enabled: false,
        roles: [],
        assignees: [],
        criteria: "",
        evidence_required: false,
        comment_required: false,
        return_path: "",
      },
      {
        key: "dup",
        name: "Second",
        kind: "final_acceptance",
        enabled: false,
        roles: [],
        assignees: [],
        criteria: "",
        evidence_required: false,
        comment_required: false,
        return_path: "",
      },
    ];
    const codes = issueCodes(validateTemplateConfig(config));
    expect(codes).toEqual(
      expect.arrayContaining([
        "acceptance_name_required",
        "acceptance_verifier_required",
        "acceptance_criteria_required",
        "acceptance_return_path_unknown",
        "acceptance_key_duplicate",
      ]),
    );

    const missingPath = validConfig();
    missingPath.acceptances[0]!.return_path = "";
    expect(issueCodes(validateTemplateConfig(missingPath))).toContain("acceptance_return_path_required");
  });

  it("maps issue paths to editor tabs", () => {
    expect(tabOfIssuePath("type.code")).toBe("basics");
    expect(tabOfIssuePath("states.0.code")).toBe("states");
    expect(tabOfIssuePath("edges.0.from")).toBe("transitions");
    expect(tabOfIssuePath("fields.0.key")).toBe("fields");
    expect(tabOfIssuePath("gates.0.key")).toBe("gates");
    expect(tabOfIssuePath("acceptances.0.key")).toBe("acceptances");
    const issues = validateTemplateConfig({
      ...validConfig(),
      type: { code: "", name: "", description: "", enabled: true },
    });
    expect(issuesForTab(issues, "basics").length).toBeGreaterThan(0);
    expect(issuesForTab(issues, "gates")).toEqual([]);
  });
});

describe("template inheritance", () => {
  const tenant = mockScope("tenant");
  const workspace = mockScope("workspace");
  const project = mockScope("project", "t1", "ws1", "p1");
  const siblingProject = mockScope("project", "t1", "ws1", "p2");

  it("inherits tenant defaults through workspace to project", () => {
    const record = mockTemplateRecord("tpl-tenant", validConfig(tenant), { rev: 2 });
    const result = resolveTemplateInheritance([record], project, "feature");
    expect(result.own).toBeNull();
    expect(result.inherited?.id).toBe("tpl-tenant");
    expect(result.inheritedFrom).toBe("tenant");
    expect(result.effective?.id).toBe("tpl-tenant");
    expect(result.source).toBe("inherited");
    expect(result.overrides).toBe(false);
    expect(isCompleteTemplate(record)).toBe(true);
    expect(scopeChain(project).map((scope) => scope.kind)).toEqual(["project", "workspace", "tenant"]);
    expect(scopeMatches(project, siblingProject)).toBe(false);
  });

  it("resolves the nearest complete version and skips incomplete drafts in ancestors", () => {
    const tenantRecord = mockTemplateRecord("tpl-tenant", validConfig(tenant));
    const brokenWorkspace = validConfig(workspace);
    brokenWorkspace.type.name = "";
    const workspaceDraft = mockTemplateRecord("tpl-ws-draft", brokenWorkspace, {
      state: "draft",
      rev: 5,
    });
    const result = resolveTemplateInheritance([tenantRecord, workspaceDraft], project, "feature");
    expect(result.inherited?.id).toBe("tpl-tenant");
    expect(result.inheritedFrom).toBe("tenant");
  });

  it("keeps an incomplete local draft from shadowing inherited config for effective resolution", () => {
    const tenantRecord = mockTemplateRecord("tpl-tenant", validConfig(tenant));
    const draftConfig = validConfig(workspace);
    draftConfig.type.name = "";
    const draft = mockTemplateRecord("tpl-ws", draftConfig, { state: "draft", rev: 2 });
    const result = resolveTemplateInheritance([tenantRecord, draft], workspace, "feature");
    expect(result.own?.id).toBe("tpl-ws");
    expect(result.overrides).toBe(true);
    expect(result.inherited?.id).toBe("tpl-tenant");
    expect(result.effective?.id).toBe("tpl-tenant");
    expect(result.source).toBe("inherited");
  });

  it("applies an override only within its own scope tree", () => {
    const tenantRecord = mockTemplateRecord("tpl-tenant", validConfig(tenant));
    const workspaceConfig = validConfig(workspace);
    workspaceConfig.type.name = "Workspace override";
    const workspaceRecord = mockTemplateRecord("tpl-ws", workspaceConfig, { rev: 3 });
    const projectConfig = validConfig(project);
    projectConfig.type.name = "Project override";
    const projectRecord = mockTemplateRecord("tpl-proj", projectConfig, { rev: 4 });

    const workspaceResult = resolveTemplateInheritance(
      [tenantRecord, workspaceRecord, projectRecord],
      workspace,
      "feature",
    );
    expect(workspaceResult.own?.id).toBe("tpl-ws");
    expect(workspaceResult.inherited?.id).toBe("tpl-tenant");
    expect(workspaceResult.source).toBe("own");

    const projectResult = resolveTemplateInheritance(
      [tenantRecord, workspaceRecord, projectRecord],
      project,
      "feature",
    );
    expect(projectResult.own?.id).toBe("tpl-proj");
    expect(projectResult.inherited?.id).toBe("tpl-ws");
    expect(projectResult.source).toBe("own");

    const siblingResult = resolveTemplateInheritance(
      [tenantRecord, workspaceRecord, projectRecord],
      siblingProject,
      "feature",
    );
    expect(siblingResult.own).toBeNull();
    expect(siblingResult.inherited?.id).toBe("tpl-ws");
    expect(siblingResult.inheritedFrom).toBe("workspace");
  });

  it("picks the latest revision, ignores archived records and lists chain types", () => {
    const older = mockTemplateRecord("tpl-old", validConfig(tenant), { rev: 1 });
    const newerConfig = validConfig(tenant);
    newerConfig.type.name = "Latest tenant";
    const newer = mockTemplateRecord("tpl-new", newerConfig, { rev: 4 });
    const archivedConfig = validConfig(workspace);
    archivedConfig.type.code = "archived_type";
    const archived = mockTemplateRecord("tpl-arch", archivedConfig, { state: "archived", rev: 9 });
    const otherTypeConfig = validConfig(workspace);
    otherTypeConfig.type = { code: "bug", name: "Bug", description: "", enabled: true };
    const otherType = mockTemplateRecord("tpl-bug", otherTypeConfig, { rev: 1 });

    const result = resolveTemplateInheritance([older, newer, archived], workspace, "feature");
    expect(result.inherited?.id).toBe("tpl-new");
    expect(listTemplateTypeCodes([older, newer, archived, otherType], project)).toEqual([
      "bug",
      "feature",
    ]);
    const latest = latestChainTemplates([older, newer, archived, otherType], project);
    expect(latest.map((item) => item.id).sort()).toEqual(["tpl-bug", "tpl-new"]);
  });
});

describe("collab errors", () => {
  it("maps contract codes case-insensitively to i18n keys", () => {
    expect(collabErrorKey("REV_CONFLICT")).toBe("errors.REV_CONFLICT");
    expect(collabErrorKey("denied")).toBe("errors.DENIED");
    expect(collabErrorKey("UNKNOWN_CODE")).toBeUndefined();
    expect(collabErrorKey(undefined)).toBeUndefined();
  });

  it("classifies denied, conflict and not-found errors", () => {
    const denied = new ApiError("no", 403, "Forbidden", { code: "DENIED" });
    expect(collabErrorCode(denied)).toBe("DENIED");
    expect(isCollabDeniedError(denied)).toBe(true);
    expect(isCollabDeniedError(new ApiError("no", 401, "Unauthorized"))).toBe(true);
    expect(isCollabDeniedError(new ApiError("no", 400, "Bad"))).toBe(false);

    const conflict = new ApiError("stale", 409, "Conflict", { code: "REV_CONFLICT" });
    expect(isCollabRevConflictError(conflict)).toBe(true);
    expect(isCollabRevConflictError(new ApiError("stale", 409, "Conflict"))).toBe(true);
    expect(isCollabRevConflictError(new ApiError("bad", 400, "Bad", { code: "REV_CONFLICT" }))).toBe(true);
    expect(isCollabRevConflictError(new ApiError("denied", 403, "Forbidden", { code: "DENIED" }))).toBe(false);

    expect(isCollabNotFoundError(new ApiError("missing", 404, "Not Found"))).toBe(true);
    expect(isCollabNotFoundError(new ApiError("missing", 400, "Bad", { code: "NOT_FOUND" }))).toBe(true);
    expect(isCollabNotFoundError(new Error("network"))).toBe(false);
  });
});
