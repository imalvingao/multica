// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ApiError } from "../api/errors";
import { applyDecisionToHandover, allowedActionsForHandover, deriveReceiverRows, findInFlightHandoverForSubject, matchesHandoverSearch, normalizeHandoverConfig, partitionHandovers, readHandoverConfigFromTemplate, sortHandoverRows, validateHandoverDraft, validateReceiverScope } from "./logic";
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
    closed_reason: null,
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
    expect(rejected.closed_reason).toBe("not ready");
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
    expect(revoked.receiver_decisions?.[0]?.status).toBe("revoked");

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
