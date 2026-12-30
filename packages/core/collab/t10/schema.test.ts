// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  EMPTY_HANDOVER_LIST,
  HandoverListEnvelopeSchema,
  HandoverSchema,
  HandoverStatusSchema,
  ReceiverDecisionStatusSchema,
  ScopeSchema,
  SubjectRefSchema,
  AttachmentEnvelopeSchema,
  AttachmentSchema,
  EventListSchema,
  EventSchema,
  NoteSchema,
  RequirementEnvelopeSchema,
  RequirementListSchema,
  RequirementSchema,
  ReviewSchema,
  TemplateSchema,
  allowedTransitionTargets,
  buildRequirementCreateBody,
  buildTransitionBody,
  isCollabView,
  normalizeScope,
  receiversFromRaw,
  requirementStateLabelKey,
  scopeLabelKey,
  scopeToQuery,
  templateInitialState,
} from "./schema";

const TENANT = "11111111-1111-4111-8111-111111111111";
const WORKSPACE = "22222222-2222-4222-8222-222222222222";
const PROJECT = "33333333-3333-4333-8333-333333333333";

describe("lenient requirement parsing", () => {
  it("fills defaults for empty or malformed payloads", () => {
    expect(RequirementListSchema.parse({})).toEqual({
      items: [],
      next_cursor: null,
      trace_id: "",
    });
    expect(RequirementListSchema.parse({ items: "bad", next_cursor: 5, trace_id: null })).toEqual({
      items: [],
      next_cursor: null,
      trace_id: "",
    });
    expect(RequirementSchema.parse({ id: 42, rev: "7", allowed_actions: "x" })).toMatchObject({
      id: "42",
      rev: 7,
      state: "",
      title: "",
      values: {},
      roles: [],
      attachments: [],
      allowed_actions: [],
      handover_locked: false,
      in_flight: false,
      scope: { kind: "tenant", tenant_id: "" },
    });
  });

  it("preserves unknown enum states and adds defaults for missing fields", () => {
    const parsed = RequirementSchema.parse({
      id: "r1",
      state: "future_state",
      scope: { kind: "region", tenant_id: TENANT },
      roles: ["owner", { role: "reviewer", user_id: "u1", users: ["u2", 3] }],
      values: ["not", "a", "record"],
    });
    expect(parsed.state).toBe("future_state");
    expect(parsed.scope.kind).toBe("tenant");
    expect(parsed.roles[0]).toMatchObject({ role: "owner", users: [] });
    expect(parsed.roles[1]).toMatchObject({ role: "reviewer", user: "u1", users: ["u2"] });
    expect(parsed.values).toEqual({});
  });

  it("tracks whether list items carry per-item allowed_actions", () => {
    const list = RequirementListSchema.parse({
      items: [{ id: "r1", title: "From list" }],
    });
    expect(list.items[0]!.allowed_actions_known).toBe(false);
    expect(list.items[0]!.allowed_actions).toEqual([]);
    const detail = RequirementEnvelopeSchema.parse({
      data: { id: "r1" },
      allowed_actions: ["update"],
    });
    expect(detail.data.allowed_actions_known).toBe(true);
  });

  it("merges envelope allowed_actions onto the requirement for row actions", () => {
    const parsed = RequirementEnvelopeSchema.parse({
      data: { id: "r1", allowed_actions: ["update"] },
      allowed_actions: ["update", "transition"],
      trace_id: "trace-1",
    });
    expect(parsed.data.allowed_actions).toEqual(["update", "transition"]);
    expect(parsed.allowed_actions).toEqual(["update", "transition"]);
    expect(parsed.trace_id).toBe("trace-1");
  });
});

describe("note, review, attachment and event parsing", () => {
  it("normalizes note author shapes and kinds", () => {
    const parsed = NoteSchema.parse({
      id: "n1",
      body: "Hello",
      author: { id: "u1", name: "Alice" },
    });
    expect(parsed).toMatchObject({
      kind: "comment",
      author_id: "u1",
      author_name: "Alice",
    });
    expect(NoteSchema.parse({ id: "n2", author: "Bob" })).toMatchObject({
      author_id: null,
      author_name: "Bob",
    });
    expect(
      NoteSchema.parse({
        id: "n3",
        body: "With attachment",
        file_refs: ["a1", 2],
      }),
    ).toMatchObject({ file_ref: "a1", file_refs: ["a1"] });
  });

  it("normalizes review reviewer shapes", () => {
    const parsed = ReviewSchema.parse({
      id: "v1",
      result: "passed",
      opinion: "Looks good",
      reviewer: { id: "u2", name: "Bob" },
    });
    expect(parsed).toMatchObject({
      result: "passed",
      reviewer_id: "u2",
      reviewer_name: "Bob",
    });
  });

  it("normalizes attachment field aliases and rejects malformed lists", () => {
    const parsed = AttachmentSchema.parse({
      id: "a1",
      filename: "spec.pdf",
      size_bytes: "2048",
      mime_type: "application/pdf",
      uploaded_by: "u1",
    });
    expect(parsed).toMatchObject({
      name: "spec.pdf",
      size: 2048,
      content_type: "application/pdf",
      created_by: "u1",
    });
    expect(AttachmentEnvelopeSchema.parse({ data: { id: "a1" } }).data.name).toBe("");
  });

  it("normalizes event actor, action and time aliases", () => {
    const parsed = EventListSchema.parse({
      items: [
        {
          id: "e1",
          event_type: "transition",
          from_state: "draft",
          to_state: "clarifying",
          occurred_at: "2026-01-02T03:04:05Z",
          actor: { id: "u1", name: "Alice", type: "member" },
          next_cursor: "ignored",
        },
      ],
      next_cursor: "c2",
    });
    expect(parsed.items[0]).toMatchObject({
      action: "transition",
      from_state: "draft",
      to_state: "clarifying",
      created_at: "2026-01-02T03:04:05Z",
      actor_id: "u1",
      actor_name: "Alice",
      actor_type: "member",
    });
    expect(parsed.next_cursor).toBe("c2");
  });

  it("maps trace event envelopes into the t10 event shape", () => {
    const parsed = EventListSchema.parse({
      items: [
        {
          event_id: "evt-1",
          tenant_id: "t-1",
          type: "demand.requirement.transitioned",
          actor: { type: "user", id: "u1" },
          occurred_at: "2026-01-02T03:04:05Z",
          payload: {
            from_state: "draft",
            to_state: "clarifying",
            summary: "Moved to clarifying",
          },
        },
      ],
      next_cursor: null,
      trace_id: "trace-1",
    });
    expect(parsed.items[0]).toMatchObject({
      id: "evt-1",
      action: "Requirement transitioned",
      event_type: "demand.requirement.transitioned",
      from_state: "draft",
      to_state: "clarifying",
      summary: "Moved to clarifying",
      actor_id: "u1",
      actor_name: "u1",
      actor_type: "user",
      created_at: "2026-01-02T03:04:05Z",
    });
  });

  it("falls back safely for sparse trace payloads and unknown event types", () => {
    const parsed = EventSchema.parse({
      event_id: "evt-2",
      type: "future.event",
      actor: { type: "system" },
      occurred_at: "2026-01-02T03:04:05Z",
      payload: null,
    });
    expect(parsed).toMatchObject({
      id: "evt-2",
      action: "future.event",
      event_type: "future.event",
      from_state: null,
      to_state: null,
      summary: null,
      actor_id: null,
      actor_name: null,
      actor_type: "system",
      created_at: "2026-01-02T03:04:05Z",
    });

    const fromComment = EventSchema.parse({
      event_id: "evt-3",
      type: "demand.requirement.transitioned",
      actor: { id: "u2" },
      occurred_at: "2026-01-02T04:00:00Z",
      payload: { comment: "Clarified scope", from_state: "clarifying", to_state: "reviewing" },
    });
    expect(fromComment.summary).toBe("Clarified scope");
    expect(fromComment.actor_name).toBe("u2");
    expect(fromComment.from_state).toBe("clarifying");
    expect(fromComment.to_state).toBe("reviewing");
  });
});

describe("template parsing", () => {
  it("reads configuration from nested config and string shorthand", () => {
    const parsed = TemplateSchema.parse({
      id: "t1",
      title: "Feature",
      config: {
        fields: ["summary", { code: "points", type: "number", required: "yes" }],
        states: ["draft", { code: "reviewing", is_initial: true }],
        edges: { draft: ["reviewing"], reviewing: "done" },
        roles: ["owner"],
      },
    });
    expect(parsed.name).toBe("Feature");
    expect(parsed.fields.map((field) => field.key)).toEqual(["summary", "points"]);
    expect(parsed.fields[1]).toMatchObject({ type: "number", required: false });
    expect(parsed.states[1]).toMatchObject({ code: "reviewing", initial: true });
    expect(parsed.edges.map((edge) => `${edge.from}->${edge.to}`)).toEqual([
      "draft->reviewing",
      "reviewing->done",
    ]);
    expect(parsed.roles[0]).toMatchObject({ role: "owner", required: false });
    expect(templateInitialState(parsed)).toBe("reviewing");
  });

  it("keeps explicit false edge flags distinct from absent defaults", () => {
    const parsed = TemplateSchema.parse({
      id: "t1",
      edges: [
        {
          from_state: "a",
          to_state: "b",
          requires_comment: false,
          receivers_required: true,
          fields: ["x", 1, "y"],
        },
        ["a", "c"],
      ],
    });
    expect(parsed.edges[0]).toMatchObject({
      from: "a",
      to: "b",
      requires_comment: false,
      requires_receivers: true,
      required_fields: ["x", "y"],
    });
    expect(parsed.edges[1]).toMatchObject({ from: "a", to: "c" });
    expect(parsed.edges[1]!.requires_comment).toBeUndefined();
    expect(allowedTransitionTargets(parsed, "a")).toEqual(["b", "c"]);
  });

  it("parses receiver_scope kinds, roles and explicit user ids", () => {
    const parsed = TemplateSchema.parse({
      id: "t1",
      edges: [
        {
          from: "reviewing",
          to: "handing_over",
          receiver_scope: {
            kinds: ["user"],
            roles: ["owner"],
            user_ids: [TENANT],
          },
        },
        {
          from: "reviewing",
          to: "closed",
          receiver_scope: {
            kinds: ["agent"],
            roles: [],
            userIds: [WORKSPACE],
          },
        },
        { from: "draft", to: "reviewing" },
      ],
    });
    expect(parsed.edges[0]!.receiver_scope).toEqual({
      kinds: ["user"],
      roles: ["owner"],
      user_ids: [TENANT],
    });
    expect(parsed.edges[1]!.receiver_scope).toEqual({
      kinds: ["agent"],
      roles: [],
      user_ids: [WORKSPACE],
    });
    expect(parsed.edges[2]!.receiver_scope).toBeUndefined();
  });

  it("maps server handover flags and hides baseline-confirmed targets", () => {
    const parsed = TemplateSchema.parse({
      id: "t1",
      states: [
        { code: "draft", name: "Draft", initial: true },
        { code: "review", name: "Review", terminal: false },
        { code: "baselined", name: "Baselined", baseline_confirmed: true },
      ],
      edges: [
        {
          from: "draft",
          to: "review",
          required_fields: [],
          defaults: {},
          editable_fields: [],
          comment_required: true,
          handover_required: true,
        },
        {
          from: "draft",
          to: "baselined",
          required_fields: [],
          defaults: {},
          editable_fields: [],
        },
      ],
    });
    expect(parsed.edges[0]).toMatchObject({
      requires_comment: true,
      requires_receivers: true,
      handover_required: true,
    });
    expect(parsed.states[2]).toMatchObject({ baseline_confirmed: true });
    expect(allowedTransitionTargets(parsed, "draft")).toEqual(["review"]);
  });
});

describe("request body builders and scope helpers", () => {
  it("normalizes scopes and only includes relevant query fields", () => {
    expect(
      normalizeScope({
        kind: "workspace",
        tenant_id: ` ${TENANT} `,
        workspace_id: ` ${WORKSPACE} `,
        project_id: "ignored",
      }),
    ).toEqual({ kind: "workspace", tenant_id: TENANT, workspace_id: WORKSPACE });
    expect(
      scopeToQuery({ kind: "tenant", tenant_id: TENANT, workspace_id: WORKSPACE }),
    ).toEqual({ scope_kind: "tenant", tenant_id: TENANT, workspace_id: undefined, project_id: undefined });
    expect(
      scopeToQuery({
        kind: "project",
        tenant_id: TENANT,
        workspace_id: WORKSPACE,
        project_id: PROJECT,
      }),
    ).toEqual({
      scope_kind: "project",
      tenant_id: TENANT,
      workspace_id: WORKSPACE,
      project_id: PROJECT,
    });
  });

  it("builds trimmed requirement create bodies and drops blank values", () => {
    const body = buildRequirementCreateBody({
      scope: {
        kind: "workspace",
        tenant_id: ` ${TENANT} `,
        workspace_id: WORKSPACE,
      },
      type: " feature ",
      title: " Title ",
      owner: " user-1 ",
      priority: " high ",
      values: { a: " x ", b: "  ", c: 0, d: null, e: false },
      roles: [
        { role: " owner ", user: " u1 " },
        { role: "reviewer", users: [" u2 ", " "] },
        { role: "" },
      ],
    });
    expect(body).toEqual({
      scope: { kind: "workspace", tenant_id: TENANT, workspace_id: WORKSPACE },
      type: "feature",
      title: "Title",
      owner: "user-1",
      priority: "high",
      values: { a: "x", c: 0, e: false },
      roles: [
        { role: "owner", users: ["u1"] },
        { role: "reviewer", users: ["u2"] },
      ],
    });
    expect(
      buildRequirementCreateBody({
        scope: { kind: "tenant", tenant_id: TENANT },
        type: "feature",
        title: "Minimal",
        owner: " ",
        priority: "",
        values: {},
        roles: [],
      }),
    ).toEqual({
      scope: { kind: "tenant", tenant_id: TENANT },
      type: "feature",
      title: "Minimal",
      values: {},
      roles: [],
    });
  });

  it("builds transition bodies only with provided fields", () => {
    expect(buildTransitionBody({ to: " reviewing " })).toEqual({ to: "reviewing" });
    expect(
      buildTransitionBody({
        to: "handing_over",
        comment: "  ",
        receivers: [
          { kind: "agent", id: " a1 " },
          { kind: "user", id: " " },
        ],
        values: { empty: " ", count: 0 },
      }),
    ).toEqual({
      to: "handing_over",
      receivers: [{ kind: "agent", id: "a1" }],
      values: { count: 0 },
    });
  });

  it("parses receivers safely and detects known views and state labels", () => {
    expect(
      receiversFromRaw([
        { kind: "agent", id: "a1" },
        { kind: "team", id: "u1" },
        { kind: "user", id: "" },
        null,
      ]),
    ).toEqual([
      { kind: "agent", id: "a1" },
      { kind: "user", id: "u1" },
    ]);
    expect(receiversFromRaw("boom")).toEqual([]);
    expect(isCollabView("pending")).toBe(true);
    expect(isCollabView("handover")).toBe(false);
    expect(scopeLabelKey("project")).toBe("scope.project");
    expect(scopeLabelKey("weird")).toBe("scope.tenant");
    expect(requirementStateLabelKey("done")).toBe("state.done");
    expect(requirementStateLabelKey("custom")).toBeNull();
  });
});

const UUID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const UUID2 = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";

const baseHandover = {
  id: UUID,
  scope: { kind: "workspace", tenant_id: UUID, workspace_id: UUID2 },
  rev: 1,
  source_state: "draft",
  status: "pending",
  remaining_receivers: [{ kind: "user", id: UUID2 }],
  created_by: UUID,
  created_at: "2026-01-01T00:00:00.000Z",
  updated_at: "2026-01-01T00:00:00.000Z",
};

describe("collab handover schema", () => {
  it("parses the T-00b required handover fields", () => {
    const parsed = HandoverSchema.parse(baseHandover);
    expect(parsed.id).toBe(UUID);
    expect(parsed.status).toBe("pending");
    expect(parsed.remaining_receivers).toEqual([{ kind: "user", id: UUID2 }]);
  });

  it("keeps unknown server fields and statuses lenient", () => {
    const parsed = HandoverSchema.parse({
      ...baseHandover,
      status: "archived_by_future_server",
      future_field: "x",
      subject: { kind: "requirement", id: UUID2 },
    });
    expect(parsed.status).toBe("unknown");
    expect((parsed as Record<string, unknown>).future_field).toBe("x");
    expect(parsed.subject).toEqual({ kind: "requirement", id: UUID2 });
  });

  it("degrades unknown receiver decision statuses to unknown", () => {
    expect(ReceiverDecisionStatusSchema.parse("accepted")).toBe("accepted");
    expect(ReceiverDecisionStatusSchema.parse("future")).toBe("unknown");
    expect(HandoverStatusSchema.parse("pending")).toBe("pending");
    expect(HandoverStatusSchema.parse(42)).toBe("unknown");
  });

  it("rejects a malformed handover (missing required fields)", () => {
    const result = HandoverSchema.safeParse({ id: UUID, status: "pending" });
    expect(result.success).toBe(false);
  });

  it("validates UUIDs and scope/subject shapes", () => {
    expect(UUID.length).toBe(36);
    expect(
      SubjectRefSchema.safeParse({ kind: "requirement", id: "not-a-uuid" }).success,
    ).toBe(false);
    expect(
      ScopeSchema.safeParse({ kind: "tenant", tenant_id: UUID }).success,
    ).toBe(true);
    expect(
      ScopeSchema.safeParse({ kind: "other", tenant_id: UUID }).success,
    ).toBe(false);
  });

  it("parses the list envelope with optional next_cursor fallback", () => {
    const parsed = HandoverListEnvelopeSchema.parse({
      items: [baseHandover],
      next_cursor: "",
      trace_id: "trace-1",
    });
    expect(parsed.items).toHaveLength(1);
    expect(parsed.next_cursor).toBe("");
    expect(EMPTY_HANDOVER_LIST.items).toEqual([]);
  });
});
