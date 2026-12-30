// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ApiError } from "../../api/errors";
import { applyDecisionToHandover, allowedActionsForHandover, commentRequiredForTarget, configNeedsRequirementRoles, deriveReceiverRows, findInFlightHandoverForSubject, isCanonicalReceiverId, matchesHandoverSearch, mergeRoleUsersIntoConfig, normalizeHandoverConfig, partitionHandovers, readHandoverConfigFromTemplate, receiverOptionsForTarget, sortHandoverRows, validateHandoverDraft, validateReceiverScope } from "./logic";
import type { Handover, HandoverConfig } from "./schema";

const ACTOR = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const RECEIVER = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const CREATOR = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
const SUBJECT_ID = "dddddddd-dddd-4ddd-8ddd-dddddddddddd";

function makeHandover(overrides: Partial<Handover> = {}): Handover {
  return {
    id: "11111111-1111-4111-8111-111111111111",
    scope: { kind: "workspace", tenant_id: ACTOR, workspace_id: ACTOR },
    rev: 1,
    source_state: "draft",
    status: "pending",
    remaining_receivers: [{ kind: "user", id: RECEIVER }],
    created_by: CREATOR,
    created_at: "2026-01-01T00:00:00.000Z",
    updated_at: "2026-01-01T00:00:00.000Z",
    subject: { kind: "requirement", id: SUBJECT_ID },
    to_state: "in_review",
    receivers: [{ kind: "user", id: RECEIVER }],
    receiver_decisions: [
      { receiver: { kind: "user", id: RECEIVER }, status: "pending" },
    ],
    reminds: [],
    accepted_at: null,
    closed_at: null,
    close_reason: null,
    ...overrides,
  };
}

const config: HandoverConfig = {
  subject_kind: "requirement",
  requires_handover: true,
  to_states: ["in_review", "done"],
  allowed_kinds: ["user", "agent"],
  users: [{ kind: "user", id: RECEIVER, name: "Receiver" }],
  agents: [],
  configured: true,
};

describe("handover partitioning and actions", () => {
  it("splits pending-for-me from initiated-by-me and skips terminal items", () => {
    const pendingForMe = makeHandover();
    const mine = makeHandover({
      id: "22222222-2222-4222-8222-222222222222",
      created_by: RECEIVER,
      remaining_receivers: [{ kind: "user", id: ACTOR }],
      receivers: [{ kind: "user", id: ACTOR }],
    });
    const terminal = makeHandover({
      id: "33333333-3333-4333-8333-333333333333",
      status: "accepted",
      remaining_receivers: [],
    });
    const result = partitionHandovers(
      [pendingForMe, mine, terminal],
      RECEIVER,
    );
    expect(result.pendingForMe.map((h) => h.id)).toEqual([pendingForMe.id]);
    expect(result.initiatedByMe.map((h) => h.id)).toEqual([mine.id]);
    const actorResult = partitionHandovers([pendingForMe, mine, terminal], ACTOR);
    expect(actorResult.initiatedByMe).toEqual([]);
    expect(actorResult.pendingForMe.map((h) => h.id)).toEqual([mine.id]);
  });

  it("derives allowed actions from role and state when server list is absent", () => {
    const handover = makeHandover();
    expect(allowedActionsForHandover(handover, RECEIVER)).toEqual([
      "accept",
      "reject",
    ]);
    expect(allowedActionsForHandover(handover, CREATOR)).toEqual([
      "remind",
      "revoke",
    ]);
    expect(allowedActionsForHandover(handover, ACTOR)).toEqual([]);
    expect(
      allowedActionsForHandover(
        makeHandover({ status: "rejected", remaining_receivers: [] }),
        CREATOR,
      ),
    ).toEqual([]);
  });

  it("prefers authoritative server allowed_actions and ignores unknown actions", () => {
    const handover = makeHandover();
    expect(allowedActionsForHandover(handover, RECEIVER, ["revoke", "future"])).toEqual([
      "revoke",
    ]);
    expect(allowedActionsForHandover(handover, RECEIVER, [])).toEqual([]);
  });

  it("never exposes actions for unknown or terminal statuses even with server actions", () => {
    expect(
      allowedActionsForHandover(
        makeHandover({ status: "mystery" as Handover["status"] }),
        CREATOR,
        ["revoke", "remind"],
      ),
    ).toEqual([]);
    expect(
      allowedActionsForHandover(
        makeHandover({ status: "accepted", remaining_receivers: [] }),
        CREATOR,
        ["revoke"],
      ),
    ).toEqual([]);
  });

  it("normalizes receiver rows from decisions, receivers or remaining only", () => {
    const withDecisions = deriveReceiverRows(
      makeHandover({
        receiver_decisions: [
          {
            receiver: { kind: "user", id: ACTOR },
            status: "accepted",
            decided_by: ACTOR,
            decided_at: "2026-01-01T00:01:00.000Z",
          },
          { receiver: { kind: "user", id: RECEIVER }, status: "pending" },
        ],
      }),
    );
    expect(withDecisions.map((r) => r.status)).toEqual(["accepted", "pending"]);

    const minimalReceivers = deriveReceiverRows(
      makeHandover({ receiver_decisions: undefined, status: "accepted", remaining_receivers: [] }),
    );
    expect(minimalReceivers).toEqual([
      { receiver: { kind: "user", id: RECEIVER }, status: "accepted", decided_by: null, decided_at: null, reason: null },
    ]);

    const contractOnly = deriveReceiverRows(
      makeHandover({
        receivers: undefined,
        receiver_decisions: undefined,
        remaining_receivers: [{ kind: "agent", id: ACTOR }],
      }),
    );
    expect(contractOnly).toEqual([
      { receiver: { kind: "agent", id: ACTOR }, status: "pending", decided_by: null, decided_at: null, reason: null },
    ]);
  });

  it("reads receiver rows from the flat T-10a receivers read model", () => {
    const rows = deriveReceiverRows(
      makeHandover({
        receiver_decisions: undefined,
        remaining_receivers: [{ kind: "user", id: RECEIVER }],
        receivers: [
          {
            kind: "user",
            id: ACTOR,
            decision: "accepted",
            decided_at: "2026-01-01T00:01:00.000Z",
          },
          {
            kind: "user",
            id: RECEIVER,
            decision: "pending",
          },
          {
            kind: "agent",
            id: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
            decision: "invalidated",
            reason: "order revoked",
          },
        ],
      }),
    );
    expect(rows.map((row) => [row.receiver.kind, row.receiver.id, row.status])).toEqual([
      ["user", ACTOR, "accepted"],
      ["user", RECEIVER, "pending"],
      ["agent", "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", "invalidated"],
    ]);
    expect(rows[0]?.decided_at).toBe("2026-01-01T00:01:00.000Z");
    expect(rows[2]?.reason).toBe("order revoked");
  });
});

describe("handover draft and receiver scope validation", () => {
  it("accepts a valid draft", () => {
    expect(
      validateHandoverDraft(
        { to_state: "in_review", receivers: [{ kind: "user", id: RECEIVER }] },
        config,
      ),
    ).toEqual({});
  });

  it("reports missing target state and disallowed target state", () => {
    expect(
      validateHandoverDraft(
        { to_state: " ", receivers: [{ kind: "user", id: RECEIVER }] },
        config,
      ).to_state,
    ).toBe("required");
    expect(
      validateHandoverDraft(
        { to_state: "draft", receivers: [{ kind: "user", id: RECEIVER }] },
        config,
      ).to_state,
    ).toBe("not_allowed");
  });

  it("reports empty, duplicate, disallowed kind and out-of-scope receivers", () => {
    expect(validateReceiverScope([], config)).toBe("empty");
    expect(
      validateReceiverScope(
        [
          { kind: "user", id: RECEIVER },
          { kind: "user", id: RECEIVER },
        ],
        config,
      ),
    ).toBe("duplicate");
    expect(
      validateReceiverScope(
        [{ kind: "user", id: RECEIVER }],
        { ...config, users: [{ kind: "user", id: ACTOR }] },
      ),
    ).toBe("out_of_scope");
    expect(
      validateReceiverScope(
        [{ kind: "agent", id: RECEIVER }],
        {
          ...config,
          agents: [{ kind: "agent", id: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee" }],
        },
      ),
    ).toBe("out_of_scope");
    expect(
      validateReceiverScope(
        [{ kind: "agent", id: RECEIVER }],
        { ...config, allowed_kinds: ["user"] },
      ),
    ).toBe("kind_not_allowed");
  });

  it("does not enforce candidate lists when the server config is unavailable", () => {
    expect(
      validateReceiverScope(
        [{ kind: "user", id: ACTOR }],
        { ...config, configured: false, users: [] },
      ),
    ).toBeNull();
  });
});

describe("handover search, sort and config reading", () => {
  it("searches across identifiers, states, subject and comment", () => {
    const handover = makeHandover({ comment: "Please review this" });
    expect(matchesHandoverSearch(handover, "review")).toBe(true);
    expect(matchesHandoverSearch(handover, SUBJECT_ID)).toBe(true);
    expect(matchesHandoverSearch(handover, "missing")).toBe(false);
    expect(matchesHandoverSearch(handover, " ")).toBe(true);
  });

  it("sorts by updated_at in either direction", () => {
    const older = makeHandover({
      id: "11111111-1111-4111-8111-111111111111",
      updated_at: "2026-01-01T00:00:00.000Z",
    });
    const newer = makeHandover({
      id: "22222222-2222-4222-8222-222222222222",
      updated_at: "2026-01-02T00:00:00.000Z",
    });
    expect(sortHandoverRows([older, newer], "newest").map((h) => h.id)).toEqual([
      newer.id,
      older.id,
    ]);
    expect(sortHandoverRows([older, newer], "oldest").map((h) => h.id)).toEqual([
      older.id,
      newer.id,
    ]);
  });


  it("reads T-10a effective template edges, current state and receiver_scope", () => {
    const raw = {
      items: [
        {
          type: "workflow",
          edges: [
            { from: "draft", to: "review", handover_required: false },
            {
              from: "approved",
              to: "closed",
              handover_required: true,
              receiver_scope: {
                kinds: ["user"],
                roles: ["owner"],
                user_ids: [ACTOR],
              },
            },
          ],
        },
      ],
    };
    const fromDraft = readHandoverConfigFromTemplate(raw, "requirement", {
      currentState: "draft",
    });
    expect(fromDraft?.configured).toBe(true);
    expect(fromDraft?.requires_handover).toBe(false);
    expect(fromDraft?.to_states).toEqual([]);

    const fromApproved = readHandoverConfigFromTemplate(raw, "requirement", {
      currentState: "approved",
    });
    expect(fromApproved).toMatchObject({
      configured: true,
      requires_handover: true,
      to_states: ["closed"],
      allowed_kinds: ["user"],
      roles: ["owner"],
    });
    expect(fromApproved?.users).toEqual([{ kind: "user", id: ACTOR }]);

    const typed = readHandoverConfigFromTemplate(raw, "requirement", {
      templateType: "workflow",
      currentState: "approved",
    });
    expect(typed?.to_states).toEqual(["closed"]);
    expect(
      readHandoverConfigFromTemplate(raw, "requirement", {
        templateType: "other",
      }),
    ).toBeNull();
  });

  it("reads the handover block from template payloads and normalizes it", () => {
    const fromItems = readHandoverConfigFromTemplate(
      {
        items: [
          { type: "epic", handover: { require_handover: true, to_states: ["done"] } },
          {
            type: "requirement",
            handover: {
              require_handover: true,
              to_states: ["in_review", "done"],
              receiver_scope: {
                allowed_kinds: ["user"],
                users: [{ kind: "user", id: RECEIVER, name: "R" }],
              },
            },
          },
        ],
      },
      "requirement",
    );
    expect(fromItems).toMatchObject({
      subject_kind: "requirement",
      requires_handover: true,
      to_states: ["in_review", "done"],
      allowed_kinds: ["user"],
      configured: true,
    });
    expect(fromItems?.users).toEqual([
      { kind: "user", id: RECEIVER, name: "R" },
    ]);

    const fromNested = readHandoverConfigFromTemplate(
      { config: { handover: { to_states: ["done"] } } },
      "story",
    );
    expect(fromNested?.to_states).toEqual(["done"]);
    expect(readHandoverConfigFromTemplate({ items: [] }, "requirement")).toBeNull();
    expect(
      normalizeHandoverConfig({ to_states: "bad", receiver_scope: 3 }, "epic").to_states,
    ).toEqual([]);
  });

  it("extracts error code and field from ApiError bodies", () => {
    const err = new ApiError(
      "invalid",
      400,
      "Bad Request",
      { code: "INVALID_FIELD", field: "receivers", message: "bad", trace_id: "t" },
    );
    // The helper lives in logic; import lazily to keep this test focused.
    return import("./logic").then((mod) => {
      expect(mod.errorBodyCode(err)).toBe("INVALID_FIELD");
      expect(mod.errorBodyField(err)).toBe("receivers");
      expect(mod.errorBodyCode(new Error("x"))).toBeUndefined();
    });
  });
});

describe("handover cache folding helpers", () => {
  it("finds the in-flight handover for a subject", () => {
    const subject = { kind: "requirement" as const, id: SUBJECT_ID };
    const inFlight = makeHandover();
    const closed = makeHandover({
      id: "22222222-2222-4222-8222-222222222222",
      status: "rejected",
      remaining_receivers: [],
    });
    expect(findInFlightHandoverForSubject([closed, inFlight], subject)?.id).toBe(
      inFlight.id,
    );
    expect(findInFlightHandoverForSubject([closed], subject)).toBeNull();
    expect(
      findInFlightHandoverForSubject([inFlight], { kind: "epic", id: SUBJECT_ID }),
    ).toBeNull();
  });

  it("folds a partial accept decision without closing the handover", () => {
    const handover = makeHandover({
      receiver_decisions: [
        { receiver: { kind: "user", id: RECEIVER }, status: "pending" },
        { receiver: { kind: "user", id: ACTOR }, status: "pending" },
      ],
      remaining_receivers: [
        { kind: "user", id: RECEIVER },
        { kind: "user", id: ACTOR },
      ],
    });
    const next = applyDecisionToHandover(handover, {
      status: "partially_accepted",
      source_state: "draft",
      to_state: "in_review",
      remaining_receivers: [{ kind: "user", id: RECEIVER }],
      action: "accept",
      decided_by: ACTOR,
      decided_at: "2026-01-01T00:02:00.000Z",
    });
    expect(next.status).toBe("partially_accepted");
    expect(next.remaining_receivers).toEqual([{ kind: "user", id: RECEIVER }]);
    expect(next.rev).toBe(2);
    expect(next.closed_at).toBeNull();
    expect(
      next.receiver_decisions?.find((row) => row.receiver.id === ACTOR)?.status,
    ).toBe("accepted");
  });

  it("folds a full accept, reject, revoke and remind", () => {
    const handover = makeHandover();
    const accepted = applyDecisionToHandover(handover, {
      status: "accepted",
      source_state: "draft",
      to_state: "in_review",
      remaining_receivers: [],
      action: "accept",
      decided_by: RECEIVER,
      decided_at: "2026-01-01T00:02:00.000Z",
    });
    expect(accepted.accepted_at).toBe("2026-01-01T00:02:00.000Z");
    expect(accepted.closed_at).toBe("2026-01-01T00:02:00.000Z");

    const rejected = applyDecisionToHandover(
      handover,
      {
        status: "rejected",
        source_state: "draft",
        to_state: "in_review",
        remaining_receivers: [],
        action: "reject",
        decided_by: RECEIVER,
        decided_at: "2026-01-01T00:03:00.000Z",
      },
      "  not ready ",
    );
    expect(rejected.status).toBe("rejected");
    expect(rejected.close_reason).toBe("not ready");
    expect(rejected.receiver_decisions?.[0]?.status).toBe("rejected");

    const revoked = applyDecisionToHandover(
      handover,
      {
        status: "revoked",
        source_state: "draft",
        to_state: "in_review",
        remaining_receivers: [],
        action: "revoke",
        decided_by: CREATOR,
        decided_at: "2026-01-01T00:04:00.000Z",
      },
      "withdrawn",
    );
    expect(revoked.status).toBe("revoked");
    expect(revoked.receiver_decisions?.[0]?.status).toBe("invalidated");

    const reminded = applyDecisionToHandover(
      handover,
      {
        status: "pending",
        source_state: "draft",
        to_state: "in_review",
        remaining_receivers: [{ kind: "user", id: RECEIVER }],
        action: "remind",
        decided_by: CREATOR,
        decided_at: "2026-01-01T00:05:00.000Z",
      },
      "please look",
    );
    expect(reminded.reminds).toHaveLength(1);
    expect(reminded.reminds?.[0]?.note).toBe("please look");
    expect(reminded.status).toBe("pending");
  });
});

describe("per-target receiver scope", () => {
  const perTargetConfig: HandoverConfig = {
    subject_kind: "requirement",
    requires_handover: true,
    to_states: ["B", "C"],
    allowed_kinds: ["user", "agent"],
    users: [],
    agents: [],
    configured: true,
    targets: [
      {
        to_state: "B",
        comment_required: false,
        scope: {
          kinds: ["user"],
          roles: ["owner"],
          user_ids: [RECEIVER, CREATOR],
          users: [],
          agents: [],
        },
      },
      {
        to_state: "C",
        comment_required: false,
        scope: {
          kinds: ["user", "agent"],
          roles: ["reviewer"],
          user_ids: [],
          users: [],
          agents: [],
        },
      },
    ],
  };
  const withRoles = mergeRoleUsersIntoConfig(perTargetConfig, [
    { role: "owner", users: [ACTOR, RECEIVER] },
    { role: "reviewer", users: [CREATOR] },
  ]);

  it("computes candidates per selected edge and intersects roles with user_ids", () => {
    const optionsB = receiverOptionsForTarget(withRoles, "B");
    expect(optionsB.allowedKinds).toEqual(["user"]);
    expect(optionsB.users.map((u) => u.id)).toEqual([RECEIVER]);
    expect(optionsB.agents).toEqual([]);
    expect(optionsB.manualKinds).toEqual([]);

    const optionsC = receiverOptionsForTarget(withRoles, "C");
    expect(optionsC.allowedKinds).toEqual(["user"]);
    expect(optionsC.users.map((u) => u.id)).toEqual([CREATOR]);
    expect(optionsC.agents).toEqual([]);
    expect(optionsC.manualKinds).toEqual([]);

    expect(receiverOptionsForTarget(withRoles, "D")).toEqual({
      allowedKinds: [],
      users: [],
      agents: [],
      manualKinds: [],
    });
    expect(configNeedsRequirementRoles(withRoles)).toBe(true);
  });

  it("validates receivers against the selected edge only", () => {
    expect(
      validateReceiverScope([{ kind: "user", id: RECEIVER }], withRoles, "B"),
    ).toBeNull();
    expect(
      validateReceiverScope([{ kind: "user", id: ACTOR }], withRoles, "B"),
    ).toBe("out_of_scope");
    expect(
      validateReceiverScope([{ kind: "user", id: CREATOR }], withRoles, "B"),
    ).toBe("out_of_scope");
    expect(
      validateReceiverScope([{ kind: "user", id: RECEIVER }], withRoles, "C"),
    ).toBe("out_of_scope");
    expect(
      validateReceiverScope([{ kind: "user", id: CREATOR }], withRoles, "C"),
    ).toBeNull();
    expect(
      validateReceiverScope([{ kind: "agent", id: ACTOR }], withRoles, "C"),
    ).toBe("kind_not_allowed");
    expect(
      validateReceiverScope([{ kind: "user", id: ACTOR }], withRoles, "D"),
    ).toBe("kind_not_allowed");
    expect(
      validateHandoverDraft(
        { to_state: "B", receivers: [{ kind: "user", id: ACTOR }] },
        withRoles,
      ),
    ).toEqual({ receivers: "out_of_scope" });
  });

  it("does not fall back to unrestricted candidates when roles or ids match nobody", () => {
    const emptyIntersection = mergeRoleUsersIntoConfig(perTargetConfig, [
      { role: "owner", users: [] },
      { role: "reviewer", users: [] },
    ]);
    expect(receiverOptionsForTarget(emptyIntersection, "B").users).toEqual([]);
    expect(
      validateReceiverScope(
        [{ kind: "user", id: RECEIVER }],
        emptyIntersection,
        "B",
      ),
    ).toBe("out_of_scope");
    const emptyRolesOnly = mergeRoleUsersIntoConfig(
      {
        ...perTargetConfig,
        targets: [
          {
            to_state: "C",
            comment_required: false,
            scope: {
              kinds: ["user"],
              roles: ["reviewer"],
              user_ids: [],
              users: [],
              agents: [],
            },
          },
        ],
      },
      [{ role: "reviewer", users: [] }],
    );
    expect(receiverOptionsForTarget(emptyRolesOnly, "C")).toMatchObject({
      users: [],
      manualKinds: [],
    });
    expect(
      validateReceiverScope(
        [{ kind: "user", id: ACTOR }],
        emptyRolesOnly,
        "C",
      ),
    ).toBe("out_of_scope");
  });

  it("offers manual canonical UUID entry for restricted kinds without fixed lists", () => {
    const agentOnly: HandoverConfig = {
      ...perTargetConfig,
      configured: true,
      targets: [
        {
          to_state: "done",
          comment_required: false,
          scope: {
            kinds: ["agent"],
            roles: [],
            user_ids: [],
            users: [],
            agents: [],
          },
        },
      ],
    };
    expect(receiverOptionsForTarget(agentOnly, "done")).toEqual({
      allowedKinds: ["agent"],
      users: [],
      agents: [],
      manualKinds: ["agent"],
    });
    expect(
      validateReceiverScope([{ kind: "agent", id: ACTOR }], agentOnly, "done"),
    ).toBeNull();
    expect(
      validateReceiverScope([{ kind: "user", id: ACTOR }], agentOnly, "done"),
    ).toBe("kind_not_allowed");

    const userOnly: HandoverConfig = {
      ...agentOnly,
      targets: [
        {
          to_state: "done",
          comment_required: false,
          scope: {
            kinds: ["user"],
            roles: [],
            user_ids: [],
            users: [],
            agents: [],
          },
        },
      ],
    };
    expect(receiverOptionsForTarget(userOnly, "done").manualKinds).toEqual([
      "user",
    ]);
    expect(
      validateReceiverScope([{ kind: "user", id: RECEIVER }], userOnly, "done"),
    ).toBeNull();
  });

  it("rejects uppercase or malformed receiver ids and keeps agent restricted", () => {
    expect(isCanonicalReceiverId(RECEIVER)).toBe(true);
    expect(isCanonicalReceiverId(RECEIVER.toUpperCase())).toBe(false);
    expect(
      validateReceiverScope([{ kind: "user", id: "not-a-uuid" }], config),
    ).toBe("invalid_id");
    expect(
      validateReceiverScope(
        [{ kind: "agent", id: ACTOR }],
        {
          ...perTargetConfig,
          targets: [
            {
              to_state: "B",
              comment_required: false,
              scope: {
                kinds: ["user", "agent"],
                roles: ["owner"],
                user_ids: [],
                users: [],
                agents: [],
              },
            },
          ],
        },
        "B",
      ),
    ).toBe("kind_not_allowed");
  });

  it("keeps each handover-required template edge as a distinct target scope", () => {
    const raw = {
      items: [
        {
          type: "workflow",
          edges: [
            { from: "initial", to: "approved", handover_required: false },
            {
              from: "approved",
              to: "closed",
              handover_required: true,
              receiver_scope: {
                kinds: ["user"],
                roles: ["owner"],
                user_ids: [RECEIVER, CREATOR],
              },
            },
            {
              from: "approved",
              to: "returned",
              handover_required: true,
              receiver_scope: {
                kinds: ["agent"],
              },
            },
          ],
        },
      ],
    };
    const parsed = readHandoverConfigFromTemplate(raw, "requirement", {
      currentState: "approved",
    });
    expect(parsed?.targets).toEqual([
      {
        to_state: "closed",
        comment_required: false,
        scope: {
          kinds: ["user"],
          roles: ["owner"],
          user_ids: [RECEIVER, CREATOR],
          users: [],
          agents: [],
        },
      },
      {
        to_state: "returned",
        comment_required: false,
        scope: {
          kinds: ["agent"],
          roles: [],
          user_ids: [],
          users: [],
          agents: [],
        },
      },
    ]);
    expect(parsed?.to_states).toEqual(["closed", "returned"]);
  });

  it("reads comment_required per target edge and validates the selected edge", () => {
    const raw = {
      items: [
        {
          type: "workflow",
          edges: [
            {
              from: "approved",
              to: "closed",
              handover_required: true,
              comment_required: true,
              receiver_scope: { kinds: ["user"], roles: ["owner"] },
            },
            {
              from: "approved",
              to: "returned",
              handover_required: true,
              comment_required: false,
              receiver_scope: { kinds: ["user"], roles: ["owner"] },
            },
          ],
        },
      ],
    };
    const parsed = readHandoverConfigFromTemplate(raw, "requirement", {
      currentState: "approved",
    });
    expect(parsed?.targets?.map((target) => [target.to_state, target.comment_required])).toEqual([
      ["closed", true],
      ["returned", false],
    ]);
    expect(commentRequiredForTarget(parsed!, "closed")).toBe(true);
    expect(commentRequiredForTarget(parsed!, "returned")).toBe(false);
    const merged = mergeRoleUsersIntoConfig(parsed!, [
      { role: "owner", users: [RECEIVER] },
    ]);
    expect(
      validateHandoverDraft(
        { to_state: "closed", receivers: [{ kind: "user", id: RECEIVER }] },
        merged,
      ),
    ).toEqual({ comment: "required" });
    expect(
      validateHandoverDraft(
        {
          to_state: "closed",
          receivers: [{ kind: "user", id: RECEIVER }],
          comment: "   ",
        },
        merged,
      ),
    ).toEqual({ comment: "required" });
    expect(
      validateHandoverDraft(
        {
          to_state: "closed",
          receivers: [{ kind: "user", id: RECEIVER }],
          comment: "ready to close",
        },
        merged,
      ),
    ).toEqual({});
    expect(
      validateHandoverDraft(
        { to_state: "returned", receivers: [{ kind: "user", id: RECEIVER }] },
        merged,
      ),
    ).toEqual({});
  });
});

describe("mergeRoleUsersIntoConfig", () => {
  const base: HandoverConfig = {
    subject_kind: "requirement",
    requires_handover: true,
    to_states: ["closed"],
    allowed_kinds: ["user", "agent"],
    users: [{ kind: "user", id: RECEIVER, name: "Receiver" }],
    agents: [],
    roles: ["owner"],
    configured: true,
  };

  it("resolves role assignments into role_users without flattening into users", () => {
    const merged = mergeRoleUsersIntoConfig(base, [
      { role: "owner", users: [RECEIVER, ACTOR] },
      { role: "reviewer", users: [CREATOR] },
    ]);
    expect(merged.role_users?.map((u) => u.id)).toEqual([RECEIVER, ACTOR]);
    expect(merged.role_users?.[0]?.name).toBe("Receiver");
    expect(merged.users.map((u) => u.id)).toEqual([RECEIVER]);
    expect(merged.roles).toEqual(["owner"]);
    expect(base.users).toHaveLength(1);
    expect(receiverOptionsForTarget(merged, "closed").users.map((u) => u.id)).toEqual([
      RECEIVER,
      ACTOR,
    ]);
  });

  it("returns the same config when there are no role constraints or no assignments", () => {
    const withoutRoles = { ...base, roles: undefined };
    expect(
      mergeRoleUsersIntoConfig(withoutRoles, [{ role: "owner", users: [ACTOR] }]),
    ).toBe(withoutRoles);
    expect(mergeRoleUsersIntoConfig(base, [])).toBe(base);
  });

  it("skips empty role assignments and handles configs without roles", () => {
    const emptyAssignments = mergeRoleUsersIntoConfig(base, [
      { role: "owner", users: [] },
    ]);
    expect(emptyAssignments.role_users).toEqual([]);
    expect(emptyAssignments.users).toEqual([
      { kind: "user", id: RECEIVER, name: "Receiver" },
    ]);
    expect(receiverOptionsForTarget(emptyAssignments, "closed").users).toEqual([]);
    const noRoles = { ...base, roles: [] };
    expect(mergeRoleUsersIntoConfig(noRoles, [{ role: "owner", users: [ACTOR] }])).toBe(
      noRoles,
    );
  });
});
