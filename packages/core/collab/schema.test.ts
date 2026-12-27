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
} from "./schema";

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
