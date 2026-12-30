// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient, ApiError, setApiInstance } from "../../../api";
import {
  createHandover,
  decideHandover,
  getHandover,
  getHandoverConfig,
  listHandovers,
  type HandoverScope,
} from "../api";
import type { SubjectRef } from "../schema";
import { COLLAB_API_BASE } from "../types";
import {
  CONTRACT_MOCK_IDS,
  createHandoverContractMock,
  type HandoverContractMock,
} from "./contract-mock";

const scope: HandoverScope = {
  tenantId: CONTRACT_MOCK_IDS.tenantId,
  workspaceId: CONTRACT_MOCK_IDS.workspaceId,
};

const subject: SubjectRef = {
  kind: "requirement",
  id: "44444444-4444-4444-8444-444444444444",
};

let client: ApiClient;
let mock: HandoverContractMock;

function setupMock(options?: Parameters<typeof createHandoverContractMock>[0]) {
  mock = createHandoverContractMock(options);
  client = new ApiClient("");
  setApiInstance(client);
  vi.stubGlobal("fetch", mock.fetch);
  return mock;
}

function expectApiError(error: unknown): ApiError {
  expect(error).toBeInstanceOf(ApiError);
  return error as ApiError;
}

async function createDefault(overrides: Partial<Parameters<typeof createHandover>[0]> = {}) {
  return createHandover({
    scope,
    subject,
    to_state: "in_review",
    receivers: [
      { kind: "user", id: CONTRACT_MOCK_IDS.receiverId },
      { kind: "user", id: CONTRACT_MOCK_IDS.actorId },
    ],
    comment: "ready for review",
    idempotencyKey: "key-create-default",
    ...overrides,
  });
}

beforeEach(() => {
  setupMock();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("contract mock + API adapter: creation and headers", () => {
  it("creates a handover with Idempotency-Key and returns the envelope", async () => {
    const result = await createDefault();
    expect(result.handover.status).toBe("pending");
    expect(result.handover.rev).toBe(1);
    expect(result.handover.remaining_receivers).toHaveLength(2);
    expect(result.handover.subject).toEqual(subject);
    expect(result.handover.to_state).toBe("in_review");
    expect(result.allowed_actions).toEqual(["accept", "reject", "remind", "revoke"]);
    expect(result.trace_id).toMatch(/^trace-mock-/);

    const request = mock.requests[0]!;
    expect(request.method).toBe("POST");
    expect(request.path).toBe(`${COLLAB_API_BASE}/handovers`);
    expect(request.headers["idempotency-key"]).toBe("key-create-default");
    expect(request.response).toMatchObject({ trace_id: result.trace_id });
    expect(mock.events).toHaveLength(1);
    expect(mock.events[0]?.type).toBe("handover.created");
    expect(mock.notifications.map((n) => n.recipient_id)).toContain(
      CONTRACT_MOCK_IDS.receiverId,
    );
  });

  it("replays the same Idempotency-Key + body without duplicating the handover", async () => {
    const first = await createDefault({ idempotencyKey: "key-replay" });
    const second = await createDefault({ idempotencyKey: "key-replay" });
    expect(second.handover.id).toBe(first.handover.id);
    expect(second.trace_id).toBe(first.trace_id);
    expect(mock.listHandoverRecords()).toHaveLength(1);
    expect(mock.requests[1]?.replayed).toBe(true);
    expect(mock.events).toHaveLength(1);
  });

  it("rejects an Idempotency-Key reused for a different payload", async () => {
    await createDefault({ idempotencyKey: "key-reuse" });
    const err = expectApiError(
      await createDefault({
        idempotencyKey: "key-reuse",
        comment: "different body",
      }).catch((e) => e),
    );
    expect(err.status).toBe(409);
    expect(err.body).toMatchObject({ code: "KEY_REUSED" });
  });

  it("requires Idempotency-Key on raw writes", async () => {
    const err = expectApiError(
      await client
        .request(`${COLLAB_API_BASE}/handovers`, {
          method: "POST",
          body: JSON.stringify({
            scope: {
              kind: "workspace",
              tenant_id: CONTRACT_MOCK_IDS.tenantId,
              workspace_id: CONTRACT_MOCK_IDS.workspaceId,
            },
            subject,
            to_state: "in_review",
            receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.receiverId }],
          }),
        })
        .catch((e) => e),
    );
    expect(err.status).toBe(400);
    expect(err.body).toMatchObject({
      code: "INVALID_FIELD",
      field: "Idempotency-Key",
    });
  });

  it("rejects unknown body fields", async () => {
    const err = expectApiError(
      await client
        .request(`${COLLAB_API_BASE}/handovers`, {
          method: "POST",
          headers: { "Idempotency-Key": "key-unknown-field" },
          body: JSON.stringify({
            scope: {
              kind: "workspace",
              tenant_id: CONTRACT_MOCK_IDS.tenantId,
              workspace_id: CONTRACT_MOCK_IDS.workspaceId,
            },
            subject,
            to_state: "in_review",
            receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.receiverId }],
            extra: true,
          }),
        })
        .catch((e) => e),
    );
    expect(err.status).toBe(400);
    expect(err.body).toMatchObject({
      code: "INVALID_FIELD",
      field: "extra",
    });
  });

  it("rejects out-of-scope receivers and disallowed target states", async () => {
    const outOfScope = expectApiError(
      await createDefault({
        idempotencyKey: "key-scope",
        receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.unknownReceiverId }],
      }).catch((e) => e),
    );
    expect(outOfScope.status).toBe(400);
    expect(outOfScope.body).toMatchObject({
      code: "INVALID_FIELD",
      field: "receivers",
    });

    const badState = expectApiError(
      await createDefault({
        idempotencyKey: "key-state",
        to_state: "archived",
      }).catch((e) => e),
    );
    expect(badState.status).toBe(400);
    expect(badState.body).toMatchObject({
      code: "INVALID_FIELD",
      field: "to_state",
    });
  });

  it("rejects a second in-flight handover for the same subject (HANDOVER_LOCKED)", async () => {
    await createDefault({ idempotencyKey: "key-lock-1" });
    const err = expectApiError(
      await createDefault({
        idempotencyKey: "key-lock-2",
        receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.receiverId }],
      }).catch((e) => e),
    );
    expect(err.status).toBe(409);
    expect(err.body).toMatchObject({ code: "HANDOVER_LOCKED" });
    expect(mock.listHandoverRecords()).toHaveLength(1);
  });

  it("reports permissions failures as DENIED", async () => {
    mock.setPermissions({ create: false });
    const err = expectApiError(await createDefault().catch((e) => e));
    expect(err.status).toBe(403);
    expect(err.body).toMatchObject({ code: "DENIED" });
  });
});

describe("contract mock + API adapter: state machine", () => {
  it("keeps source state on partial accept and completes on the last accept", async () => {
    const created = await createDefault({ idempotencyKey: "key-partial" });
    const id = created.handover.id;

    // Creator (also a pending receiver) accepts first → partially accepted.
    const first = await decideHandover({
      id,
      rev: 1,
      action: "accept",
      idempotencyKey: "key-accept-1",
    });
    expect(first.decision.status).toBe("partially_accepted");
    expect(first.decision.remaining_receivers).toEqual([
      { kind: "user", id: CONTRACT_MOCK_IDS.receiverId },
    ]);
    expect(first.decision.source_state).toBe("draft");
    expect(first.decision.to_state).toBe("in_review");
    expect(first.decision.event_id).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/,
    );
    expect(mock.getSubjectState(subject, "draft")).toBe("draft");
    expect(mock.events.at(-1)?.type).toBe("handover.partially_accepted");

    // Second receiver accepts → accepted, subject transitioned.
    mock.setActor(CONTRACT_MOCK_IDS.receiverId);
    const before = await getHandover(id);
    expect(before.allowed_actions).toEqual(["accept", "reject"]);
    const second = await decideHandover({
      id,
      rev: before.handover.rev,
      action: "accept",
      idempotencyKey: "key-accept-2",
    });
    expect(second.decision.status).toBe("accepted");
    expect(second.decision.remaining_receivers).toEqual([]);
    expect(second.allowed_actions).toEqual([]);
    expect(mock.getSubjectState(subject, "draft")).toBe("in_review");
    expect(mock.events.at(-1)?.type).toBe("handover.accepted");
    expect(mock.notifications.at(-1)).toMatchObject({
      type: "handover.accepted",
      recipient_id: CONTRACT_MOCK_IDS.actorId,
    });

    const terminal = await getHandover(id);
    expect(terminal.handover.status).toBe("accepted");
    expect(terminal.handover.accepted_at).toBeTruthy();
    expect(terminal.handover.closed_at).toBeTruthy();
    expect(terminal.allowed_actions).toEqual([]);

    const locked = expectApiError(
      await decideHandover({
        id,
        rev: terminal.handover.rev,
        action: "accept",
        idempotencyKey: "key-after-terminal",
      }).catch((e) => e),
    );
    expect(locked.status).toBe(409);
    expect(locked.body).toMatchObject({ code: "HANDOVER_LOCKED" });
  });

  it("requires a reason for reject, keeps source state, and closes as rejected", async () => {
    const created = await createDefault({ idempotencyKey: "key-reject" });
    const id = created.handover.id;
    mock.setActor(CONTRACT_MOCK_IDS.receiverId);

    const missingReason = expectApiError(
      await decideHandover({
        id,
        rev: 1,
        action: "reject",
        idempotencyKey: "key-reject-missing",
      }).catch((e) => e),
    );
    expect(missingReason.status).toBe(400);
    expect(missingReason.body).toMatchObject({
      code: "INVALID_FIELD",
      field: "reason",
    });

    const rejected = await decideHandover({
      id,
      rev: 1,
      action: "reject",
      reason: "scope unclear",
      idempotencyKey: "key-reject-ok",
    });
    expect(rejected.decision.status).toBe("rejected");
    expect(rejected.decision.source_state).toBe("draft");
    expect(rejected.decision.remaining_receivers).toEqual([]);
    expect(mock.getSubjectState(subject, "draft")).toBe("draft");
    expect(mock.events.at(-1)).toMatchObject({
      type: "handover.rejected",
      reason: "scope unclear",
    });

    // RV-08: after rejection a new handover can be created for the same subject.
    mock.setActor(CONTRACT_MOCK_IDS.actorId);
    const again = await createDefault({ idempotencyKey: "key-reject-retry" });
    expect(again.handover.id).not.toBe(id);
    expect(again.handover.status).toBe("pending");
  });

  it("lets only the initiator remind or revoke and records reminders", async () => {
    const created = await createDefault({ idempotencyKey: "key-revoke" });
    const id = created.handover.id;

    mock.setActor(CONTRACT_MOCK_IDS.receiverId);
    const denied = expectApiError(
      await decideHandover({
        id,
        rev: 1,
        action: "revoke",
        reason: "nope",
        idempotencyKey: "key-revoke-denied",
      }).catch((e) => e),
    );
    expect(denied.status).toBe(403);
    expect(denied.body).toMatchObject({ code: "DENIED" });

    mock.setActor(CONTRACT_MOCK_IDS.actorId);
    const reminded = await decideHandover({
      id,
      rev: 1,
      action: "remind",
      reason: "ping",
      idempotencyKey: "key-remind",
    });
    expect(reminded.decision.action).toBe("remind");
    expect(reminded.decision.status).toBe("pending");
    expect(mock.events.at(-1)?.type).toBe("handover.reminded");
    expect(mock.notifications.at(-1)).toMatchObject({
      type: "handover.remind",
      recipient_id: CONTRACT_MOCK_IDS.receiverId,
    });

    const record = mock.getHandoverRecord(id);
    expect(record?.rev).toBe(2);
    expect(record?.reminds).toHaveLength(1);
    expect(record?.reminds?.[0]?.note).toBe("ping");

    const revoked = await decideHandover({
      id,
      rev: 2,
      action: "revoke",
      reason: "no longer needed",
      idempotencyKey: "key-revoke-ok",
    });
    expect(revoked.decision.status).toBe("revoked");
    expect(revoked.decision.source_state).toBe("draft");
    expect(mock.getSubjectState(subject, "draft")).toBe("draft");
    expect(mock.notifications.at(-1)).toMatchObject({
      type: "handover.revoked",
      recipient_id: CONTRACT_MOCK_IDS.receiverId,
    });
  });

  it("enforces If-Match: missing header is INVALID_FIELD, stale rev is REV_CONFLICT", async () => {
    const created = await createDefault({ idempotencyKey: "key-conflict" });
    const id = created.handover.id;

    const missing = expectApiError(
      await client
        .request(`${COLLAB_API_BASE}/handovers/${id}/decide`, {
          method: "POST",
          headers: { "Idempotency-Key": "key-if-match-missing" },
          body: JSON.stringify({ action: "remind" }),
        })
        .catch((e) => e),
    );
    expect(missing.status).toBe(400);
    expect(missing.body).toMatchObject({
      code: "INVALID_FIELD",
      field: "If-Match",
    });

    await decideHandover({
      id,
      rev: 1,
      action: "remind",
      idempotencyKey: "key-conflict-1",
    });
    const stale = expectApiError(
      await decideHandover({
        id,
        rev: 1,
        action: "remind",
        idempotencyKey: "key-conflict-2",
      }).catch((e) => e),
    );
    expect(stale.status).toBe(409);
    expect(stale.body).toMatchObject({ code: "REV_CONFLICT" });
    expect(mock.events).toHaveLength(2);
  });
});

describe("contract mock + API adapter: list, detail, templates and resilience", () => {
  it("paginates with a bound cursor and returns next_cursor empty on the last page", async () => {
    for (let i = 0; i < 3; i += 1) {
      mock.advance(1000 * (i + 1));
      await createDefault({
        idempotencyKey: `key-page-${i}`,
        subject: {
          kind: "requirement",
          id: `55555555-5555-4555-8555-55555555555${i}`,
        },
      });
    }
    const page1 = await listHandovers(scope, { limit: 2 });
    expect(page1.items).toHaveLength(2);
    expect(page1.next_cursor).not.toBe("");
    const page2 = await listHandovers(scope, { limit: 2, cursor: page1.next_cursor });
    expect(page2.items).toHaveLength(1);
    expect(page2.next_cursor).toBe("");
    const ids = new Set([...page1.items, ...page2.items].map((item) => item.id));
    expect(ids.size).toBe(3);

    const otherScope = { ...scope, workspaceId: "66666666-6666-4666-8666-666666666666" };
    const badCursor = expectApiError(
      await listHandovers(otherScope, { limit: 2, cursor: page1.next_cursor }).catch(
        (e) => e,
      ),
    );
    expect(badCursor.status).toBe(400);
    expect(badCursor.body).toMatchObject({
      code: "INVALID_FIELD",
      field: "cursor",
    });
  });

  it("reads handover configuration from the templates endpoint", async () => {
    const config = await getHandoverConfig(scope, "requirement");
    expect(config).toMatchObject({
      subject_kind: "requirement",
      requires_handover: true,
      to_states: ["in_progress", "in_review", "done"],
      allowed_kinds: ["user", "agent"],
      configured: true,
    });
    expect(config.users.map((u) => u.id)).toContain(CONTRACT_MOCK_IDS.receiverId);
    expect(config.agents).toEqual([]);
    expect(config.allowed_kinds).toEqual(["user", "agent"]);
    expect(mock.requests[0]?.query.scope_kind).toBe("workspace");
  });

  it("falls back to an unconfigured default when templates omit handover config", async () => {
    setupMock({ templateConfig: null });
    const config = await getHandoverConfig(scope, "requirement");
    expect(config.configured).toBe(false);
    expect(config.requires_handover).toBe(false);
    expect(config.to_states).toEqual([]);
  });

  it("gracefully parses contract-only read model responses", async () => {
    setupMock({ readModel: "contract-only" });
    const created = await createDefault({ idempotencyKey: "key-contract-only" });
    expect(created.handover.subject).toBeUndefined();
    expect(created.handover.to_state).toBeUndefined();
    expect(created.handover.receivers).toBeUndefined();
    const detail = await getHandover(created.handover.id);
    expect(detail.handover.id).toBe(created.handover.id);
    expect(detail.handover.remaining_receivers).toHaveLength(2);
  });

  it("returns typed NOT_FOUND and injected retryable failures", async () => {
    const notFound = expectApiError(
      await getHandover("77777777-7777-4777-8777-777777777777").catch((e) => e),
    );
    expect(notFound.status).toBe(404);
    expect(notFound.body).toMatchObject({ code: "NOT_FOUND" });

    mock.failNext({
      status: 503,
      code: "SYNC_UNAVAILABLE",
      message: "directory unavailable",
      retryable: true,
    });
    const unavailable = expectApiError(
      await listHandovers(scope).catch((e) => e),
    );
    expect(unavailable.status).toBe(503);
    expect(unavailable.body).toMatchObject({
      code: "SYNC_UNAVAILABLE",
      retryable: true,
    });
    // One-shot failure: the next request succeeds.
    const ok = await listHandovers(scope);
    expect(ok.items).toEqual([]);
  });
});
