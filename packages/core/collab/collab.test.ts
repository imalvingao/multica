// @vitest-environment node
import { describe, expect, it } from "vitest";
import { collabErrorCode } from "./errors";
import {
  activeVersionsInScope,
  previewActiveArchiveFallback,
  resolveEffectiveTemplates,
  resolveTemplateInheritance,
  scopeKey,
  versionsInScope,
} from "./inheritance";
import { createMockCollabTemplateApi, mockScope, mockTemplateRecord } from "./mock";
import {
  CollabTemplateListSchema,
  emptyTemplateConfig,
  makeCollabScope,
  parseCollabTemplateList,
  templateConfigOf,
  type CollabScope,
  type CollabTemplateConfig,
  type CollabTemplateRecord,
} from "./schema";
import {
  issuesAtPath,
  issuesForTab,
  tabOfIssuePath,
  validateConfigValue,
  validateTemplateConfig,
} from "./validation";

const TENANT = mockScope("tenant", "t1");
const WORKSPACE = mockScope("workspace", "t1", "ws1");
const PROJECT = mockScope("project", "t1", "ws1", "p1");
const OTHER_WORKSPACE = mockScope("workspace", "t1", "ws2");
const OWNER_ID = "00000000-0000-4000-8000-000000000002";

function validConfig(scope: CollabScope = WORKSPACE): CollabTemplateConfig {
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
  ];
  config.states = [
    {
      code: "draft",
      name: "Draft",
      initial: true,
      terminal: false,
      baseline_confirmed: false,
      editable_fields: ["title"],
      visible_fields: ["title", "impact"],
    },
    {
      code: "baselined",
      name: "Baselined",
      initial: false,
      terminal: false,
      baseline_confirmed: true,
      editable_fields: ["title"],
      visible_fields: ["title"],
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
      required_fields: ["title"],
      defaults: { impact: "high" },
      editable_fields: ["title"],
      comment_required: true,
      handover_required: true,
      receiver_scope: { kinds: ["user", "agent"], roles: ["owner"], user_ids: [OWNER_ID] },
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
      receiver_scope: null,
    },
  ];
  config.gates = [
    {
      stage: "baseline_review",
      name: "Baseline review",
      enabled: true,
      roles: ["reviewer"],
      countersign_mode: "all",
      evidence_required: true,
      allow_exempt: false,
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
      assignees: [OWNER_ID],
      criteria: "All acceptance criteria verified.",
      evidence_required: true,
      return_to: "baseline_review",
    },
  ];
  return config;
}

function record(
  id: string,
  scope: CollabScope,
  overrides: Partial<CollabTemplateRecord> & { config?: CollabTemplateConfig } = {},
): CollabTemplateRecord {
  const { config, ...rest } = overrides;
  return mockTemplateRecord(id, config ?? validConfig(scope), {
    state: "active",
    version: 1,
    ...rest,
  });
}

function codes(config: CollabTemplateConfig): string[] {
  return validateTemplateConfig(config).map((issue) => issue.code);
}

describe("template schema leniency", () => {
  it("fills defaults for malformed list payloads instead of throwing", () => {
    const parsed = parseCollabTemplateList({
      items: [
        {
          id: "tpl-1",
          type: "feature",
          scope: { kind: "unknown-kind", tenant_id: "t1" },
          fields: "not-array",
          states: null,
          edges: [{ from: "a", to: "b", defaults: [] }],
          gates: [{ stage: "s1", countersign_mode: "bogus", return_to: "bogus" }],
          acceptances: [{ key: "a1", kind: "bogus", return_to: null }],
          state: "published",
          allowed_actions: "activate",
        },
      ],
      next_cursor: 5,
    });
    expect(parsed.items).toHaveLength(1);
    const item = parsed.items[0]!;
    expect(item.scope.kind).toBe("tenant");
    expect(item.scope.workspace_id).toBeNull();
    expect(item.state).toBe("draft");
    expect(item.fields).toEqual([]);
    expect(item.states).toEqual([]);
    expect(item.edges[0]!.defaults).toEqual({});
    expect(item.edges[0]!.receiver_scope).toBeUndefined();
    expect(item.gates[0]!.countersign_mode).toBe("all");
    expect(item.gates[0]!.return_to).toBe("current");
    expect(item.gates[0]!.enabled).toBe(true);
    expect(item.acceptances[0]!.kind).toBe("stage_acceptance");
    expect(item.acceptances[0]!.return_to).toBe("resubmit");
    expect(item.allowed_actions).toEqual([]);
    expect(item.inherited).toBe(false);
    expect(item.shadowed).toEqual([]);
    expect(item.version).toBe(0);
    expect(parsed.next_cursor).toBe("");
    expect(parsed.trace_id).toBe("");
  });

  it("rejects non-object list payloads through the conservative schema", () => {
    expect(() => CollabTemplateListSchema.parse("nope")).toThrow();
    const fallback = parseCollabTemplateList({ items: "nope" });
    expect(fallback.items).toEqual([]);
  });

  it("builds exact scopes and strips unrelated ids", () => {
    expect(makeCollabScope("tenant", "t1", "ws1", "p1")).toEqual({
      kind: "tenant",
      tenant_id: "t1",
      workspace_id: null,
      project_id: null,
    });
    expect(makeCollabScope("workspace", "t1", "ws1", "p1")).toEqual({
      kind: "workspace",
      tenant_id: "t1",
      workspace_id: "ws1",
      project_id: null,
    });
  });
});

describe("validateTemplateConfig", () => {
  it("accepts a contract-valid configuration", () => {
    expect(validateTemplateConfig(validConfig())).toEqual([]);
  });

  it("rejects invalid type basics", () => {
    const config = validConfig();
    config.type = "Bad Type";
    config.name = "";
    const issues = validateTemplateConfig(config);
    expect(issues.map((issue) => issue.code)).toEqual(
      expect.arrayContaining(["type_code_invalid", "type_name_required"]),
    );
  });

  it("validates field keys, reserved names, options, and typed defaults", () => {
    const config = validConfig();
    config.fields = [
      {
        key: "title",
        label: "Title",
        type: "text",
        required: false,
        options: [],
      },
      {
        key: "impact",
        label: "Impact",
        type: "select",
        required: false,
        default: "urgent",
        options: ["high", "high", ""],
      },
      {
        key: "estimate",
        label: "Estimate",
        type: "number",
        required: false,
        default: "three",
        options: [],
      },
      {
        key: "notes",
        label: "Notes",
        type: "text",
        required: false,
        options: ["not-allowed"],
      },
      {
        key: "when",
        label: "When",
        type: "date",
        required: false,
        default: "2026-02-31",
        options: [],
      },
      {
        key: "owner",
        label: "Owner",
        type: "user",
        required: false,
        default: "not-a-uuid",
        options: [],
      },
      {
        key: "flags",
        label: "Flags",
        type: "multiselect",
        required: false,
        default: ["high", "missing"],
        options: ["high", "low"],
      },
      {
        key: "ok",
        label: "OK",
        type: "boolean",
        required: false,
        default: true,
        options: [],
      },
    ];
    const found = codes(config);
    expect(found).toEqual(
      expect.arrayContaining([
        "field_key_builtin",
        "field_options_duplicate",
        "field_option_invalid",
        "field_default_option",
        "field_default_invalid",
        "field_options_not_allowed",
      ]),
    );
    // A separate valid configuration proves defaults/options pass.
    const ok = validConfig();
    expect(validateTemplateConfig(ok)).toEqual([]);
  });

  it("validates state cardinality, terminal constraints, visibility, reachability, and outgoing edges", () => {
    const config = validConfig();
    config.states = [
      {
        code: "start",
        name: "",
        initial: true,
        terminal: true,
        baseline_confirmed: true,
        editable_fields: ["title", "impact"],
        visible_fields: ["title"],
      },
      {
        code: "start",
        name: "Duplicate",
        initial: false,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: [],
        visible_fields: [],
      },
      {
        code: "island",
        name: "Island",
        initial: false,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: [],
        visible_fields: ["ghost"],
      },
      {
        code: "dead_end",
        name: "Dead end",
        initial: false,
        terminal: true,
        baseline_confirmed: false,
        editable_fields: [],
        visible_fields: [],
      },
    ];
    config.edges = [
      {
        from: "start",
        to: "start",
        label: "",
        required_fields: [],
        defaults: {},
        editable_fields: [],
        comment_required: false,
        handover_required: false,
        receiver_scope: null,
      },
    ];
    const found = codes(config);
    expect(found).toEqual(
      expect.arrayContaining([
        "state_code_duplicate",
        "state_name_required",
        "state_initial_terminal",
        "state_baseline_terminal",
        "state_initial_baseline_same",
        "state_editable_not_visible",
        "state_visible_field_unknown",
        "state_unreachable",
        "state_no_outgoing",
        "edge_self_loop",
        "edge_from_terminal",
      ]),
    );
    // Duplicate state codes are only reported once for reachability/outgoing.
    expect(found.filter((code) => code === "state_unreachable")).toHaveLength(2);
  });

  it("requires exactly one initial and one baseline-confirmed state", () => {
    const config = validConfig();
    config.states = config.states.map((state) => ({
      ...state,
      initial: false,
      baseline_confirmed: false,
    }));
    const found = codes(config);
    expect(found).toEqual(
      expect.arrayContaining(["state_initial_missing", "state_baseline_missing"]),
    );

    config.states[0]!.initial = true;
    config.states[1]!.initial = true;
    config.states[1]!.baseline_confirmed = true;
    config.states[2]!.baseline_confirmed = true;
    const multiple = codes(config);
    expect(multiple).toEqual(
      expect.arrayContaining(["state_initial_multiple", "state_baseline_multiple"]),
    );

    const single = validConfig();
    single.states = single.states.slice(0, 1);
    expect(codes(single)).toContain("states_min");
  });

  it("rejects fewer than two states and missing transitions", () => {
    const config = validConfig();
    config.states = [];
    config.edges = [];
    const found = codes(config);
    expect(found).toEqual(expect.arrayContaining(["states_min", "edges_required"]));
  });

  it("validates edge fields, defaults, duplicate/terminal transitions, and receiver scope", () => {
    const config = validConfig();
    config.edges = [
      {
        from: "draft",
        to: "done",
        label: "x".repeat(201),
        required_fields: ["ghost", "goal"],
        defaults: { impact: "urgent", missing: "x", priority: 4 },
        editable_fields: [],
        comment_required: false,
        handover_required: true,
        receiver_scope: { kinds: [], roles: ["Bad Role"], user_ids: ["not-uuid"] },
      },
      {
        from: "draft",
        to: "done",
        label: "",
        required_fields: [],
        defaults: {},
        editable_fields: [],
        comment_required: false,
        handover_required: false,
        receiver_scope: { kinds: ["user"], roles: [], user_ids: [] },
      },
      {
        from: "baselined",
        to: "draft",
        label: "",
        required_fields: [],
        defaults: {},
        editable_fields: [],
        comment_required: false,
        handover_required: false,
        receiver_scope: { kinds: ["robot"], roles: [], user_ids: [] },
      },
    ];
    const issues = validateTemplateConfig(config);
    const found = issues.map((issue) => issue.code);
    expect(found).toEqual(
      expect.arrayContaining([
        "edge_label_too_long",
        "edge_required_not_editable",
        "edge_default_option",
        "edge_default_field_unknown",
        "edge_default_invalid",
        "edge_receiver_kinds_required",
        "edge_receiver_role_invalid",
        "edge_receiver_user_invalid",
        "edge_duplicate",
        "edge_receiver_scope_unexpected",
        "edge_receiver_kind_invalid",
      ]),
    );
    expect(issuesForTab(issues, "transitions").every((issue) => issue.path.startsWith("edges"))).toBe(
      true,
    );
    expect(issuesForTab(issues, "states").length).toBeGreaterThanOrEqual(1);
    expect(issuesForTab(issues, "transitions").length).toBe(13);
    expect(issuesAtPath(issues, "edges.0.defaults").length).toBe(3);
  });

  it("validates stage gates independently from state codes and acceptance return targets", () => {
    const config = validConfig();
    config.gates = [
      {
        stage: "Review-Stage_1",
        name: "Review",
        enabled: true,
        roles: ["reviewer"],
        countersign_mode: "sequential",
        evidence_required: false,
        allow_exempt: true,
        separation_of_duties: false,
        handover_required: false,
        return_to: "previous",
      },
      {
        stage: "bad stage",
        name: "Bad",
        enabled: true,
        roles: ["Bad Role"],
        countersign_mode: "nope" as never,
        evidence_required: false,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "nope" as never,
      },
      {
        stage: "disabled_gate",
        name: "",
        enabled: false,
        roles: [],
        countersign_mode: "all",
        evidence_required: false,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
      },
    ];
    config.acceptances = [
      {
        key: "review",
        name: "",
        kind: "stage_acceptance",
        roles: [],
        assignees: [],
        criteria: "",
        evidence_required: false,
        return_to: "resubmit",
      },
      {
        key: "review",
        name: "Duplicate",
        kind: "final_acceptance",
        roles: ["Bad Role"],
        assignees: ["bad"],
        criteria: "x".repeat(4001),
        evidence_required: true,
        return_to: "missing_gate",
      },
      {
        key: "ok",
        name: "Uses configured gate",
        kind: "user_final",
        roles: ["qa"],
        assignees: [],
        criteria: "Criteria",
        evidence_required: false,
        return_to: "Review-Stage_1",
      },
    ];
    const found = codes(config);
    expect(found).toEqual(
      expect.arrayContaining([
        "gate_stage_invalid",
        "gate_countersign_invalid",
        "gate_return_to_invalid",
        "gate_role_invalid",
        "acceptance_key_duplicate",
        "acceptance_role_invalid",
        "acceptance_assignee_invalid",
        "acceptance_verifier_required",
        "acceptance_criteria_required",
        "acceptance_criteria_too_long",
        "acceptance_return_to_unknown",
      ]),
    );
    // Gate stages are independent of state codes: a gate stage matching a
    // configured gate stage is accepted as an acceptance return target.
    const valid = validConfig();
    expect(validateTemplateConfig(valid)).toEqual([]);
  });

  it("requires configured verifiers only for stage acceptances", () => {
    const config = validConfig();
    config.acceptances = [
      {
        key: "final_overall",
        name: "Final overall",
        kind: "final_acceptance",
        roles: [],
        assignees: [],
        criteria: "All stage checks passed",
        evidence_required: true,
        return_to: "resubmit",
      },
      {
        key: "user_final",
        name: "User final",
        kind: "user_final",
        roles: [],
        assignees: [],
        criteria: "Owner confirms delivery",
        evidence_required: false,
        return_to: "resubmit",
      },
    ];
    expect(codes(config)).not.toContain("acceptance_verifier_required");
    expect(validateTemplateConfig(config)).toEqual([]);

    config.acceptances.push({
      key: "empty_stage",
      name: "Empty stage",
      kind: "stage_acceptance",
      roles: [],
      assignees: [],
      criteria: "Stage checks complete",
      evidence_required: true,
      return_to: "resubmit",
    });
    expect(codes(config)).toContain("acceptance_verifier_required");

    config.acceptances[2]!.roles = ["qa"];
    expect(codes(config)).not.toContain("acceptance_verifier_required");
  });

  it("validates typed default values and routes issues to tabs", () => {
    expect(validateConfigValue("text", [], "x")).toBe("ok");
    expect(validateConfigValue("text", [], 5)).toBe("type");
    expect(validateConfigValue("textarea", [], "x".repeat(40001))).toBe("type");
    expect(validateConfigValue("number", [], 3.5)).toBe("ok");
    expect(validateConfigValue("number", [], Number.NaN)).toBe("type");
    expect(validateConfigValue("date", [], "2026-02-28")).toBe("ok");
    expect(validateConfigValue("date", [], "2026-13-01")).toBe("type");
    expect(validateConfigValue("user", [], OWNER_ID)).toBe("ok");
    expect(validateConfigValue("boolean", [], false)).toBe("ok");
    expect(validateConfigValue("select", ["a"], "b")).toBe("option");
    expect(validateConfigValue("multiselect", ["a", "b"], ["a", "b"])).toBe("ok");
    expect(validateConfigValue("multiselect", ["a"], ["a", "b"])).toBe("option");
    expect(tabOfIssuePath("type")).toBe("basics");
    expect(tabOfIssuePath("fields.0.key")).toBe("fields");
    expect(tabOfIssuePath("states.0.code")).toBe("states");
    expect(tabOfIssuePath("edges.0.from")).toBe("transitions");
    expect(tabOfIssuePath("gates.0.stage")).toBe("gates");
    expect(tabOfIssuePath("acceptances.0.key")).toBe("acceptances");
  });
});

describe("active-only inheritance resolution", () => {
  it("resolves nearest scope and highest active version, never draft or archived", () => {
    const items = [
      record("tenant-1", TENANT, { version: 1 }),
      record("tenant-2", TENANT, { version: 2 }),
      record("tenant-draft", TENANT, { version: 3, state: "draft" }),
      record("tenant-archived", TENANT, { version: 4, state: "archived" }),
      record("ws-draft", WORKSPACE, { version: 1, state: "draft" }),
      record("ws-archived", WORKSPACE, { version: 2, state: "archived" }),
      record("other-ws", OTHER_WORKSPACE, { version: 9 }),
      record("proj-other", mockScope("project", "t1", "ws1", "p2"), { version: 5 }),
    ];
    const atWorkspace = resolveTemplateInheritance(items, WORKSPACE, "feature");
    expect(atWorkspace.source).toBe("inherited");
    expect(atWorkspace.effective?.id).toBe("tenant-2");
    expect(atWorkspace.inheritedFrom).toBe("tenant");
    expect(atWorkspace.own).toBeNull();
    expect(atWorkspace.overrides).toBe(false);

    const atProject = resolveTemplateInheritance(items, PROJECT, "feature");
    expect(atProject.source).toBe("inherited");
    expect(atProject.inheritedFrom).toBe("tenant");
    expect(atProject.effective?.id).toBe("tenant-2");

    expect(activeVersionsInScope(items, TENANT, "feature").map((item) => item.version)).toEqual([
      2, 1,
    ]);
    expect(versionsInScope(items, TENANT, "feature").map((item) => item.id)).toEqual([
      "tenant-archived",
      "tenant-draft",
      "tenant-2",
      "tenant-1",
    ]);
    expect(scopeKey(PROJECT)).toBe("project:t1:ws1:p1");
  });

  it("marks own overrides and shadowed wider-scope templates", () => {
    const items = [
      record("tenant-1", TENANT, { version: 1 }),
      record("tenant-2", TENANT, { version: 2 }),
      record("ws-1", WORKSPACE, { version: 1 }),
    ];
    const resolved = resolveTemplateInheritance(items, WORKSPACE, "feature");
    expect(resolved.source).toBe("own");
    expect(resolved.overrides).toBe(true);
    expect(resolved.effective?.id).toBe("ws-1");
    expect(resolved.inherited?.id).toBe("tenant-2");
    expect(resolved.shadowed.map((item) => item.template_id)).toEqual(["tenant-2"]);
  });

  it("builds the effective list with source metadata sorted by type", () => {
    const otherType = validConfig();
    otherType.type = "bug";
    const items = [
      record("tenant-feature", TENANT, { version: 1 }),
      record("ws-bug", WORKSPACE, { version: 2, config: otherType }),
      record("proj-draft", PROJECT, { version: 9, state: "draft" }),
    ];
    const list = resolveEffectiveTemplates(items, PROJECT);
    expect(list.map((item) => `${item.type}:${item.id}`)).toEqual(["bug:ws-bug", "feature:tenant-feature"]);
    expect(list[0]!.inherited).toBe(true);
    expect(list[0]!.source_scope).toEqual(WORKSPACE);
    expect(list[0]!.shadowed).toEqual([]);
    expect(list[1]!.inherited).toBe(true);
    expect(list[1]!.source_scope).toEqual(TENANT);

    const workspaceList = resolveEffectiveTemplates(items, WORKSPACE);
    expect(workspaceList.find((item) => item.type === "bug")?.inherited).toBe(false);
  });

  it("previews deactivation fallback for top, non-top, inherited, and sole active versions", () => {
    const top = record("ws-2", WORKSPACE, { version: 2 });
    const lower = record("ws-1", WORKSPACE, { version: 1 });
    const parent = record("tenant-1", TENANT, { version: 1 });
    const ownVersions = [top, lower];
    const inheritedResult = previewActiveArchiveFallback(top, ownVersions, top);
    expect(inheritedResult).toMatchObject({
      mode: "same_scope",
      nextActive: expect.objectContaining({ id: "ws-1" }),
      inheritedScope: null,
      inheritedVersion: null,
    });

    const sole = previewActiveArchiveFallback(top, [top], {
      ...top,
      shadowed: [{ scope: TENANT, template_id: parent.id, version: 1 }],
    });
    expect(sole.mode).toBe("inherited");
    expect(sole.inheritedScope?.kind).toBe("tenant");
    expect(sole.inheritedVersion).toBe(1);

    const none = previewActiveArchiveFallback(top, [top], null);
    expect(none.mode).toBe("none");
    expect(none.nextActive).toBeNull();

    const unchanged = previewActiveArchiveFallback(lower, ownVersions, top);
    expect(unchanged.mode).toBe("unchanged");
    expect(unchanged.nextActive?.id).toBe("ws-2");

    const inheritedOnly = previewActiveArchiveFallback(
      record("p-top", PROJECT, { version: 1 }),
      [record("p-top", PROJECT, { version: 1 })],
      {
        ...record("p-top", PROJECT, { version: 1 }),
        shadowed: [{ scope: TENANT, template_id: parent.id, version: 1 }],
      },
    );
    expect(inheritedOnly.mode).toBe("inherited");
    expect(inheritedOnly.inheritedScope?.kind).toBe("tenant");
  });
});

describe("contract mock lifecycle and permissions", () => {
  it("creates, edits, activates, deactivates, and resolves effective versions", async () => {
    const mock = createMockCollabTemplateApi();
    const base = validConfig();
    const created = await mock.createTemplate(base, { idempotencyKey: "k1" });
    expect(created.state).toBe("draft");
    expect(created.version).toBe(1);
    expect(created.allowed_actions).toEqual(["update", "activate", "archive"]);

    expect((await mock.listTemplates({ scope: WORKSPACE, view: "effective" })).items).toEqual([]);
    const versions = await mock.listTemplates({ scope: WORKSPACE, view: "versions" });
    expect(versions.items.map((item) => item.id)).toEqual([created.id]);
    expect(versions.items[0]!.allowed_actions).toEqual([]);

    const updated = await mock.updateTemplate(
      created.id,
      { ...base, name: "Feature v1 edited" },
      { rev: created.rev },
    );
    expect(updated.rev).toBe(2);
    expect(updated.name).toBe("Feature v1 edited");

    const active = await mock.activateTemplate(created.id, { rev: updated.rev });
    expect(active.state).toBe("active");
    expect(active.allowed_actions).toEqual(["archive"]);
    expect((await mock.listTemplates({ scope: WORKSPACE })).items.map((item) => item.id)).toEqual([
      created.id,
    ]);

    const stored = await mock.getTemplate(created.id);
    const archived = await mock.archiveActiveTemplate(created.id, { rev: stored.rev });
    expect(archived?.state).toBe("archived");
    expect(archived?.allowed_actions).toEqual([]);
    expect((await mock.listTemplates({ scope: WORKSPACE })).items).toEqual([]);
    expect((await mock.listTemplates({ scope: WORKSPACE, view: "versions", state: "archived" })).items).toHaveLength(1);
  });

  it("creates the default S1–S5 workflow template idempotently in the exact scope", async () => {
    const mock = createMockCollabTemplateApi();
    const created = await mock.createDefaultTemplate(WORKSPACE, { idempotencyKey: "def-1" });
    expect(created).toMatchObject({
      scope: WORKSPACE,
      type: "requirement",
      name: "默认需求流程",
      state: "active",
      version: 1,
      rev: 2,
    });
    expect(created.gates.map((gate) => gate.stage)).toEqual(["S1", "S2", "S3", "S4"]);
    expect(created.acceptances.map((item) => item.kind)).toEqual([
      "final_acceptance",
      "user_final",
    ]);
    expect(validateTemplateConfig(templateConfigOf(created))).toEqual([]);

    const again = await mock.createDefaultTemplate(WORKSPACE);
    expect(again.id).toBe(created.id);
    expect(again.version).toBe(1);
    expect(mock.templates).toHaveLength(1);
    expect(
      mock.calls.filter((call) => call.method === "createDefaultTemplate"),
    ).toHaveLength(2);

    // Exact scope only: a wider active template does not satisfy a project and
    // an existing active requirement template in the same scope is reused.
    const projectDefault = await mock.createDefaultTemplate(PROJECT);
    expect(projectDefault.id).not.toBe(created.id);
    expect(projectDefault.scope).toEqual(PROJECT);
    expect(projectDefault.state).toBe("active");

    const existing = createMockCollabTemplateApi();
    const custom = await existing.createTemplate({
      ...validConfig(WORKSPACE),
      type: "requirement",
      name: "Custom requirement flow",
    });
    await existing.activateTemplate(custom.id, { rev: custom.rev });
    const reused = await existing.createDefaultTemplate(WORKSPACE);
    expect(reused.id).toBe(custom.id);
    expect(reused.name).toBe("Custom requirement flow");
    expect(existing.templates).toHaveLength(1);
  });

  it("numbers versions per exact scope/type, keeps scope isolation, and falls back on deactivation", async () => {
    const mock = createMockCollabTemplateApi();
    const tenantV1 = await mock.createTemplate(validConfig(TENANT));
    await mock.activateTemplate(tenantV1.id, { rev: tenantV1.rev });
    const wsV1 = await mock.createTemplate(validConfig(WORKSPACE));
    await mock.activateTemplate(wsV1.id, { rev: wsV1.rev });
    const wsV2 = await mock.createTemplate(validConfig(WORKSPACE));
    await mock.activateTemplate(wsV2.id, { rev: wsV2.rev });
    const projectV1 = await mock.createTemplate(validConfig(PROJECT));
    expect(projectV1.version).toBe(1);
    expect(wsV2.version).toBe(2);

    const wsEffective = await mock.listTemplates({ scope: WORKSPACE, view: "effective" });
    expect(wsEffective.items).toHaveLength(1);
    expect(wsEffective.items[0]).toMatchObject({
      id: wsV2.id,
      version: 2,
      inherited: false,
      source_scope: WORKSPACE,
      shadowed: [{ scope: TENANT, template_id: tenantV1.id, version: 1 }],
    });

    const projectEffective = await mock.listTemplates({ scope: PROJECT, view: "effective" });
    expect(projectEffective.items[0]).toMatchObject({
      id: wsV2.id,
      source_scope: WORKSPACE,
      inherited: true,
    });

    const siblingEffective = await mock.listTemplates({ scope: OTHER_WORKSPACE, view: "effective" });
    expect(siblingEffective.items[0]).toMatchObject({
      id: tenantV1.id,
      source_scope: TENANT,
      inherited: true,
    });

    // Deactivate top active ws version: same-scope lower active version wins.
    await mock.archiveActiveTemplate(wsV2.id, { rev: 2 });
    const fallbackSame = await mock.listTemplates({ scope: WORKSPACE, view: "effective" });
    expect(fallbackSame.items[0]).toMatchObject({ id: wsV1.id, version: 1, inherited: false });
    // Project now inherits ws v1.
    const projectAfter = await mock.listTemplates({ scope: PROJECT, view: "effective" });
    expect(projectAfter.items[0]).toMatchObject({ id: wsV1.id, source_scope: WORKSPACE, inherited: true });

    // Deactivate ws v1: project falls back to inherited tenant v1.
    const stored = await mock.getTemplate(wsV1.id);
    await mock.archiveActiveTemplate(wsV1.id, { rev: stored.rev });
    const fallbackInherited = await mock.listTemplates({ scope: WORKSPACE, view: "effective" });
    expect(fallbackInherited.items[0]).toMatchObject({
      id: tenantV1.id,
      source_scope: TENANT,
      inherited: true,
    });

    // Tenant v1 stays effective in tenant scope; sibling scope unaffected.
    const tenantEffective = await mock.listTemplates({ scope: TENANT, view: "effective" });
    expect(tenantEffective.items[0]?.id).toBe(tenantV1.id);
    const raw = await mock.getTemplate(wsV2.id);
    expect(raw.state).toBe("archived");
    expect(raw.allowed_actions).toEqual([]);
  });

  it("rejects invalid config on create/update without persisting", async () => {
    const mock = createMockCollabTemplateApi();
    const invalid = validConfig();
    invalid.type = "Bad";
    invalid.states[0]!.name = "";
    await expect(mock.createTemplate(invalid)).rejects.toMatchObject({
      status: 400,
      body: { code: "INVALID_FIELD", field: "type" },
    });
    expect(mock.templates).toHaveLength(0);

    const created = await mock.createTemplate(validConfig());
    const updatedConfig = validConfig();
    updatedConfig.fields = [{ ...updatedConfig.fields[0]!, key: "title" }];
    await expect(
      mock.updateTemplate(created.id, updatedConfig, { rev: created.rev }),
    ).rejects.toMatchObject({
      status: 400,
      body: { code: "INVALID_FIELD", field: "fields[0].key" },
    });
    expect(mock.templates[0]!.rev).toBe(1);
  });

  it("enforces lifecycle states, revision conflicts, and state filter rules", async () => {
    const mock = createMockCollabTemplateApi();
    const created = await mock.createTemplate(validConfig());
    await expect(
      mock.updateTemplate(created.id, validConfig(), { rev: created.rev + 5 }),
    ).rejects.toMatchObject({ status: 409, body: { code: "REV_CONFLICT" } });

    await expect(
      mock.archiveActiveTemplate(created.id, { rev: created.rev }),
    ).rejects.toMatchObject({ status: 422, body: { code: "INVALID_EDGE" } });

    const active = await mock.activateTemplate(created.id, { rev: created.rev });
    await expect(
      mock.updateTemplate(created.id, validConfig(), { rev: active.rev }),
    ).rejects.toMatchObject({ status: 422, body: { code: "INVALID_EDGE" } });
    await expect(
      mock.activateTemplate(created.id, { rev: active.rev }),
    ).rejects.toMatchObject({ status: 422, body: { code: "INVALID_EDGE" } });
    await expect(
      mock.archiveTemplate(created.id, { rev: active.rev }),
    ).rejects.toMatchObject({ status: 422, body: { code: "INVALID_EDGE" } });

    await expect(
      mock.listTemplates({ scope: WORKSPACE, view: "effective", state: "active" }),
    ).rejects.toMatchObject({ status: 400, body: { code: "INVALID_FIELD", field: "state" } });
    await expect(
      mock.listTemplates({ scope: WORKSPACE, view: "versions", state: "published" as never }),
    ).rejects.toMatchObject({ status: 400, body: { code: "INVALID_FIELD", field: "state" } });

    const archived = await mock.archiveActiveTemplate(created.id, { rev: active.rev });
    expect(archived?.state).toBe("archived");
    await expect(
      mock.archiveActiveTemplate(created.id, { rev: archived!.rev }),
    ).rejects.toMatchObject({ status: 422, body: { code: "INVALID_EDGE" } });
  });

  it("derives allowed_actions from independent permissions and returns 403 when denied", async () => {
    const mock = createMockCollabTemplateApi({
      permissions: { canUpdate: false, canArchive: false },
    });
    const created = await mock.createTemplate(validConfig());
    expect(created.allowed_actions).toEqual([]);
    await expect(
      mock.updateTemplate(created.id, validConfig(), { rev: created.rev }),
    ).rejects.toMatchObject({ status: 403, body: { code: "DENIED" } });

    mock.setPermissions({ canArchive: true });
    const reloaded = await mock.getTemplate(created.id);
    expect(reloaded.allowed_actions).toEqual(["archive"]);
    await expect(
      mock.activateTemplate(created.id, { rev: reloaded.rev }),
    ).rejects.toMatchObject({ status: 403, body: { code: "DENIED" } });

    mock.setPermissions({ canUpdate: true });
    expect((await mock.getTemplate(created.id)).allowed_actions).toEqual([
      "update",
      "activate",
      "archive",
    ]);
    mock.setPermissions({ canCreate: false, canRead: false });
    await expect(mock.createTemplate(validConfig())).rejects.toMatchObject({
      status: 403,
      body: { code: "DENIED" },
    });
    await expect(mock.listTemplates({ scope: WORKSPACE })).rejects.toMatchObject({
      status: 403,
      body: { code: "DENIED" },
    });
  });

  it("returns 404 for unknown templates and supports remote change simulation", async () => {
    const mock = createMockCollabTemplateApi();
    await expect(mock.getTemplate("missing")).rejects.toMatchObject({
      status: 404,
      body: { code: "NOT_FOUND" },
    });
    const created = await mock.createTemplate(validConfig());
    const remote = mock.applyRemoteChange(created.id, {
      ...validConfig(),
      name: "Remote",
    });
    expect(remote.rev).toBe(2);
    await expect(
      mock.updateTemplate(created.id, validConfig(), { rev: created.rev }),
    ).rejects.toMatchObject({ status: 409, body: { code: "REV_CONFLICT" } });
    expect(collabErrorCode(new Error("plain"))).toBeUndefined();
    expect(templateConfigOf(created).scope).toEqual(WORKSPACE);
  });
});
