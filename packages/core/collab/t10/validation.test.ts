// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  allowedTransitionTargets,
  findTransitionEdge,
  templateInitialState,
  type CollabRequirement,
  type RequirementTemplate,
} from "./schema";
import {
  COLLAB_MAX_ATTACHMENT_BYTES,
  type CollabScope,
  type CreateRequirementInput,
  type TransitionInput,
} from "./types";
import {
  allowedReceiverKinds,
  canTransition,
  hasAction,
  isUuid,
  roleAssigneeIds,
  validateAttachment,
  validateCreateRequirement,
  validateScope,
  validateTransition,
} from "./validation";

const TENANT = "11111111-1111-4111-8111-111111111111";
const WORKSPACE = "22222222-2222-4222-8222-222222222222";
const PROJECT = "33333333-3333-4333-8333-333333333333";
const USER = "44444444-4444-4444-8444-444444444444";
const AGENT = "55555555-5555-4555-8555-555555555555";
const USER_2 = "66666666-6666-4666-8666-666666666666";

const workspaceScope: CollabScope = {
  kind: "workspace",
  tenant_id: TENANT,
  workspace_id: WORKSPACE,
};

function makeTemplate(patch: Partial<RequirementTemplate> = {}): RequirementTemplate {
  return {
    id: "tpl-1",
    scope: { kind: "tenant", tenant_id: TENANT },
    rev: 1,
    state: "published",
    type: "feature",
    name: "Feature request",
    description: null,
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
        key: "budget",
        label: "Budget",
        type: "number",
        required: false,
        required_on_transition: true,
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
    ],
    states: [
      { code: "draft", label: "Draft", initial: false, terminal: false, baseline_confirmed: false },
      { code: "clarifying", label: "Clarifying", initial: true, terminal: false, baseline_confirmed: false },
      { code: "reviewing", label: "Reviewing", initial: false, terminal: false, baseline_confirmed: false },
      { code: "handing_over", label: "Handing over", initial: false, terminal: false, baseline_confirmed: false },
      { code: "closed", label: "Closed", initial: false, terminal: true, baseline_confirmed: false },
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
        requires_comment: false,
        requires_receivers: true,
        required_fields: [],
      },
      {
        from: "reviewing",
        to: "closed",
        label: null,
        required_fields: [],
      },
    ],
    roles: [
      { role: "owner", label: "Owner", required: true },
      { role: "reviewer", label: "Reviewer", required: false },
    ],
    allowed_actions: [],
    created_at: null,
    updated_at: null,
    ...patch,
  };
}

function makeRequirement(patch: Partial<CollabRequirement> = {}): CollabRequirement {
  return {
    id: "req-1",
    scope: workspaceScope,
    rev: 3,
    state: "clarifying",
    type: "feature",
    title: "Add collab workbench",
    owner: USER,
    priority: "high",
    values: { background: "Needed", level: "p0" },
    roles: [{ role: "owner", user: USER, users: [], name: null, kind: null }],
    template_id: "tpl-1",
    template_version: 1,
    template_rev: 1,
    created_by: USER,
    updated_by: USER,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    handover_locked: false,
    in_flight: false,
    archived: false,
    attachments: [],
    allowed_actions: ["update", "transition"],
    allowed_actions_known: true,
    ...patch,
  };
}

function makeCreateInput(overrides: Partial<CreateRequirementInput> = {}): CreateRequirementInput {
  return {
    scope: workspaceScope,
    type: "feature",
    title: "New request",
    owner: USER,
    priority: "high",
    values: { background: "Why", level: "p0" },
    roles: [{ role: "owner", user: USER }],
    ...overrides,
  };
}

describe("isUuid", () => {
  it("accepts canonical lowercase UUIDs only", () => {
    expect(isUuid(TENANT)).toBe(true);
    expect(isUuid("abcdef12-1111-4111-8111-111111111111")).toBe(true);
    expect(isUuid("ABCDEF12-1111-4111-8111-111111111111")).toBe(false);
    expect(isUuid("req-1")).toBe(false);
    expect(isUuid(null)).toBe(false);
  });
});

describe("validateScope", () => {
  it("requires tenant_id for tenant scope and trims whitespace", () => {
    expect(validateScope(null)).toEqual([{ field: "tenant_id", reason: "required" }]);
    expect(validateScope({ kind: "tenant", tenant_id: "  " })).toEqual([
      { field: "tenant_id", reason: "required" },
    ]);
    expect(validateScope({ kind: "tenant", tenant_id: "bad" })).toEqual([
      { field: "tenant_id", reason: "invalid" },
    ]);
    expect(validateScope({ kind: "tenant", tenant_id: ` ${TENANT} ` })).toEqual([]);
  });

  it("requires workspace and project ids for their scopes", () => {
    expect(validateScope({ kind: "workspace", tenant_id: TENANT })).toEqual([
      { field: "workspace_id", reason: "required" },
    ]);
    expect(
      validateScope({ kind: "project", tenant_id: TENANT, workspace_id: WORKSPACE }),
    ).toEqual([{ field: "project_id", reason: "required" }]);
    expect(
      validateScope({
        kind: "project",
        tenant_id: TENANT,
        workspace_id: "nope",
        project_id: PROJECT,
      }),
    ).toEqual([{ field: "workspace_id", reason: "invalid" }]);
    expect(
      validateScope({
        kind: "project",
        tenant_id: TENANT,
        workspace_id: WORKSPACE,
        project_id: PROJECT,
      }),
    ).toEqual([]);
  });
});

describe("validateAttachment", () => {
  it("rejects SVG by extension or MIME type", () => {
    expect(validateAttachment({ name: "diagram.svg", size: 10, type: "image/png" })).toBe(
      "svg_forbidden",
    );
    expect(
      validateAttachment({ name: "diagram.SVGZ", size: 10, type: "application/octet-stream" }),
    ).toBe("svg_forbidden");
    expect(
      validateAttachment({ name: "diagram", size: 10, type: "image/svg+xml; charset=utf-8" }),
    ).toBe("svg_forbidden");
  });

  it("rejects files over 50 MB and accepts the boundary", () => {
    expect(
      validateAttachment({ name: "a.bin", size: COLLAB_MAX_ATTACHMENT_BYTES, type: "application/pdf" }),
    ).toBeNull();
    expect(
      validateAttachment({ name: "a.bin", size: COLLAB_MAX_ATTACHMENT_BYTES + 1, type: "application/pdf" }),
    ).toBe("too_large");
    expect(validateAttachment({ name: "a.bin", size: Number.NaN, type: "application/pdf" })).toBe(
      "too_large",
    );
    expect(validateAttachment(null)).toBeNull();
  });
});

describe("validateCreateRequirement", () => {
  it("accepts a valid create input", () => {
    expect(validateCreateRequirement(makeCreateInput(), makeTemplate())).toEqual({});
  });

  it("flags missing scope, template, type, title and required template fields", () => {
    const issues = validateCreateRequirement(
      {
        scope: { kind: "workspace", tenant_id: "", workspace_id: WORKSPACE },
        type: "",
        title: "  ",
        owner: "",
        priority: "",
        values: {},
        roles: [],
      },
      makeTemplate(),
    );
    expect(issues).toMatchObject({
      "scope.tenant_id": "required",
      type: "required",
      title: "required",
      "fields.background": "required",
      "roles.owner": "required",
    });
    expect(issues.owner).toBeUndefined();
    expect(issues.priority).toBeUndefined();
  });

  it("accepts omitted owner and priority", () => {
    expect(
      validateCreateRequirement(makeCreateInput({ owner: "", priority: "" }), makeTemplate()),
    ).toEqual({});
  });

  it("reports template missing before checking template fields", () => {
    const issues = validateCreateRequirement(
      makeCreateInput({ title: "", type: "" }),
      null,
    );
    expect(issues.template).toBe("required");
    expect(issues.title).toBe("required");
    expect(issues.type).toBe("required");
  });

  it("rejects a type that differs from the template type", () => {
    const issues = validateCreateRequirement(
      makeCreateInput({ type: "bug" }),
      makeTemplate(),
    );
    expect(issues.type).toBe("not_allowed");
  });

  it("validates owner, role assignees and template field values", () => {
    const issues = validateCreateRequirement(
      makeCreateInput({
        owner: "not-a-uuid",
        values: { background: "Why", budget: "many", level: "p9" },
        roles: [
          { role: "owner", user: "nobody" },
          { role: "reviewer", users: [USER_2, "bad"] },
        ],
      }),
      makeTemplate(),
    );
    expect(issues).toMatchObject({
      owner: "invalid",
      "fields.budget": "number",
      "fields.level": "not_allowed",
      "roles.owner": "invalid",
      "roles.reviewer": "invalid",
    });
  });

  it("accepts numeric strings and multiple assignees for a role", () => {
    const issues = validateCreateRequirement(
      makeCreateInput({
        values: { background: "Why", budget: "12.5", level: "p1" },
        roles: [{ role: "owner", users: [USER, USER_2] }],
      }),
      makeTemplate(),
    );
    expect(issues).toEqual({});
  });
});

describe("transition matrix helpers", () => {
  it("lists unique outgoing targets without self loops", () => {
    const template = makeTemplate({
      edges: [
        ...makeTemplate().edges,
        { from: "clarifying", to: "clarifying", label: null, required_fields: [] },
        { from: "clarifying", to: "reviewing", label: null, required_fields: [] },
      ],
    });
    expect(allowedTransitionTargets(template, "clarifying")).toEqual(["reviewing"]);
    expect(allowedTransitionTargets(template, "draft")).toEqual(["clarifying"]);
    expect(allowedTransitionTargets(template, "closed")).toEqual([]);
    expect(allowedTransitionTargets(null, "draft")).toEqual([]);
  });

  it("finds the edge for a pair and falls back to the initial state", () => {
    const template = makeTemplate();
    expect(findTransitionEdge(template, "clarifying", "reviewing")?.requires_comment).toBe(true);
    expect(findTransitionEdge(template, "clarifying", "closed")).toBeNull();
    expect(templateInitialState(template)).toBe("clarifying");
    expect(
      templateInitialState(
        makeTemplate({
          states: [
            { code: "draft", label: "Draft", initial: false, terminal: false, baseline_confirmed: false },
          ],
        }),
      ),
    ).toBe("draft");
    expect(templateInitialState(null)).toBe("");
  });
});

describe("hasAction and canTransition", () => {
  it("reads allowed_actions from either an entity or an array", () => {
    expect(hasAction({ allowed_actions: ["update"] }, "update")).toBe(true);
    expect(hasAction(["transition"], "transition")).toBe(true);
    expect(hasAction({ allowed_actions: [] }, "update")).toBe(false);
    expect(hasAction(null, "update")).toBe(false);
  });

  it("blocks transition without permission, while locked/in flight, or with no target", () => {
    const template = makeTemplate();
    expect(canTransition(makeRequirement(), template)).toBe(true);
    expect(
      canTransition(makeRequirement({ allowed_actions: ["update"] }), template),
    ).toBe(false);
    expect(canTransition(makeRequirement({ handover_locked: true }), template)).toBe(false);
    expect(canTransition(makeRequirement({ in_flight: true }), template)).toBe(false);
    expect(canTransition(makeRequirement({ state: "closed" }), template)).toBe(false);
    expect(canTransition(makeRequirement(), null)).toBe(false);
  });
});

describe("validateTransition", () => {
  const template = makeTemplate();

  function validate(input: TransitionInput, req = makeRequirement()) {
    return validateTransition(input, { requirement: req, template });
  }

  it("requires a legal target", () => {
    expect(validate({ to: "" }).to).toBe("required");
    expect(validate({ to: "closed" }).to).toBe("not_allowed");
  });

  it("rejects when the actor has no transition action or the record is locked", () => {
    expect(
      validate({ to: "closed" }, makeRequirement({ allowed_actions: ["update"] })).general,
    ).toBe("no_permission");
    expect(
      validate({ to: "closed" }, makeRequirement({ handover_locked: true })).general,
    ).toBe("locked");
    expect(
      validate({ to: "closed" }, makeRequirement({ in_flight: true })).general,
    ).toBe("locked");
  });

  it("requires a comment and required edge fields when configured", () => {
    const issues = validate({ to: "reviewing" });
    expect(issues).toMatchObject({
      comment: "required",
      "fields.level": "required",
      "fields.budget": "required",
    });
    expect(
      validate({
        to: "reviewing",
        comment: "Ready for review",
        values: { level: "p0", budget: "10" },
      }),
    ).toEqual({});
  });

  it("requires receivers for handover edges and validates them", () => {
    const req = makeRequirement({ state: "reviewing" });
    expect(validate({ to: "handing_over" }, req).receivers).toBe("required");
    expect(
      validate({ to: "handing_over", receivers: [{ kind: "user", id: "bad" }] }, req)
        .receivers,
    ).toBe("invalid");
    expect(
      validate(
        {
          to: "handing_over",
          receivers: [
            { kind: "user", id: USER },
            { kind: "agent", id: AGENT },
          ],
          values: { budget: "10" },
        },
        req,
      ),
    ).toEqual({});
  });

  it("restricts receiver kinds to the edge receiver_scope", () => {
    const base = makeTemplate();
    const scoped = {
      ...base,
      edges: base.edges.map((edge) =>
        edge.to === "handing_over"
          ? {
              ...edge,
              receiver_scope: { kinds: ["user"], roles: [], user_ids: [] },
            }
          : edge,
      ),
    };
    const edge = findTransitionEdge(scoped, "reviewing", "handing_over");
    expect(allowedReceiverKinds(edge)).toEqual(["user"]);
    expect(allowedReceiverKinds(findTransitionEdge(base, "reviewing", "handing_over"))).toEqual([
      "user",
      "agent",
    ]);

    const req = makeRequirement({ state: "reviewing" });
    const agentIssues = validateTransition(
      { to: "handing_over", receivers: [{ kind: "agent", id: AGENT }] },
      { requirement: req, template: scoped },
    );
    expect(agentIssues.receivers).toBe("receiver_out_of_scope");
    const userIssues = validateTransition(
      { to: "handing_over", receivers: [{ kind: "user", id: USER }] },
      { requirement: req, template: scoped },
    );
    expect(userIssues.receivers).toBeUndefined();
    // Format problems keep precedence over scope feedback.
    const invalidIssues = validateTransition(
      { to: "handing_over", receivers: [{ kind: "agent", id: "bad" }] },
      { requirement: req, template: scoped },
    );
    expect(invalidIssues.receivers).toBe("invalid");
  });

  it("validates receiver roles and explicit user_ids from receiver_scope", () => {
    const base = makeTemplate();
    const withScope = (scope: {
      kinds: string[];
      roles: string[];
      user_ids: string[];
    }) => ({
      ...base,
      edges: base.edges.map((edge) =>
        edge.to === "handing_over" ? { ...edge, receiver_scope: scope } : edge,
      ),
    });
    const req = makeRequirement({
      state: "reviewing",
      roles: [
        { role: "owner", user: USER, users: [], name: null, kind: null },
        { role: "reviewer", user: USER_2, users: [], name: null, kind: null },
      ],
    });

    const rolesTemplate = withScope({
      kinds: ["user", "agent"],
      roles: ["owner"],
      user_ids: [],
    });
    expect(
      validateTransition(
        { to: "handing_over", receivers: [{ kind: "user", id: USER }] },
        { requirement: req, template: rolesTemplate },
      ).receivers,
    ).toBeUndefined();
    expect(
      validateTransition(
        { to: "handing_over", receivers: [{ kind: "user", id: USER_2 }] },
        { requirement: req, template: rolesTemplate },
      ).receivers,
    ).toBe("receiver_out_of_scope");

    const usersTemplate = withScope({
      kinds: ["user"],
      roles: [],
      user_ids: [USER_2],
    });
    expect(
      validateTransition(
        { to: "handing_over", receivers: [{ kind: "user", id: ` ${USER_2} ` }] },
        { requirement: req, template: usersTemplate },
      ).receivers,
    ).toBeUndefined();
    expect(
      validateTransition(
        { to: "handing_over", receivers: [{ kind: "user", id: USER }] },
        { requirement: req, template: usersTemplate },
      ).receivers,
    ).toBe("receiver_out_of_scope");
  });

  it("filters receiver kinds to contract values and deduplicates them", () => {
    const base = makeTemplate();
    const scoped = {
      ...base,
      edges: base.edges.map((edge) =>
        edge.to === "handing_over"
          ? {
              ...edge,
              receiver_scope: {
                kinds: ["agent", "agent", "unknown"],
                roles: [],
                user_ids: [],
              },
            }
          : edge,
      ),
    };
    expect(
      allowedReceiverKinds(findTransitionEdge(scoped, "reviewing", "handing_over")),
    ).toEqual(["agent"]);
    expect(allowedReceiverKinds(null)).toEqual(["user", "agent"]);
  });

  it("reports template_missing when the template is unavailable", () => {
    const issues = validateTransition(
      { to: "closed" },
      { requirement: makeRequirement(), template: null },
    );
    expect(issues.general).toBe("template_missing");
    expect(issues.to).toBeUndefined();
  });

  it("validates numbers and select options on required transition fields", () => {
    const issues = validate({
      to: "reviewing",
      comment: "Ready",
      values: { level: "p9", budget: "abc" },
    });
    expect(issues["fields.level"]).toBe("not_allowed");
    expect(issues["fields.budget"]).toBe("number");
  });
});

describe("roleAssigneeIds", () => {
  it("collects single and multiple assignees in order", () => {
    expect(
      roleAssigneeIds({
        role: "owner",
        user: ` ${USER} `,
        users: [USER_2, "  "],
        name: null,
        kind: null,
      }),
    ).toEqual([USER, USER_2]);
  });
});
