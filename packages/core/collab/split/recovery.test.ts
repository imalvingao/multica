// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { SplitError } from "./errors";
import {
  SPLIT_RETRY_BACKOFF_MS,
  createSplitRetryKeyStore,
  isSplitRetryTransient,
  retrySplitEvent,
  splitProjectionFailureEventId,
  splitProjectionPhase,
  splitProjectionRecovered,
  splitProjectionShouldPoll,
  splitRetryBackoffMs,
  splitTracePollDelay,
} from "./recovery";
import type { SplitRetryEventResult } from "./schema";

function splitError(code: string, status: number, retryable = false) {
  return new SplitError({ code, message: code, status, retryable });
}

describe("split retry key store", () => {
  it("reuses one key per event id, clears it on success and drops stale events", () => {
    let n = 0;
    const keys = createSplitRetryKeyStore(() => `key-${++n}`);
    expect(keys.keyFor("evt-1")).toBe("key-1");
    expect(keys.keyFor("evt-1")).toBe("key-1");
    expect(keys.keyFor("evt-2")).toBe("key-2");
    expect(keys.peek("evt-1")).toBe("key-1");
    keys.retainOnly("evt-2");
    expect(keys.peek("evt-1")).toBeUndefined();
    expect(keys.peek("evt-2")).toBe("key-2");
    keys.clear("evt-2");
    expect(keys.keyFor("evt-2")).toBe("key-3");
  });
});

describe("retrySplitEvent", () => {
  it("reuses the same idempotency key across clicks and clears it after success", async () => {
    const client = {
      retryEvent: vi
        .fn<(_id: string, _opts?: { idempotencyKey?: string }) => Promise<SplitRetryEventResult>>()
        .mockRejectedValueOnce(splitError("DENIED", 403))
        .mockResolvedValueOnce({ event_id: "evt-1", status: "queued" })
        .mockResolvedValueOnce({ event_id: "evt-1", status: "queued" }),
    };
    const keys = createSplitRetryKeyStore();
    await expect(retrySplitEvent(client, "evt-1", { keys })).rejects.toMatchObject({
      info: { code: "DENIED" },
    });
    const first = client.retryEvent.mock.calls[0]![1]!.idempotencyKey;
    expect(first).toBeTruthy();
    // A second explicit click after a non-transient failure reuses the key.
    await retrySplitEvent(client, "evt-1", { keys });
    expect(client.retryEvent.mock.calls[1]![1]!.idempotencyKey).toBe(first);
    // Success cleared the key, so a later event replay gets a fresh key.
    await retrySplitEvent(client, "evt-1", { keys });
    expect(client.retryEvent.mock.calls[2]![1]!.idempotencyKey).not.toBe(first);
  });

  it("retries 429/503 with backoff and the same key until it succeeds", async () => {
    const waits: number[] = [];
    const client = {
      retryEvent: vi
        .fn<(_id: string, _opts?: { idempotencyKey?: string }) => Promise<SplitRetryEventResult>>()
        .mockRejectedValueOnce(splitError("RATE_LIMITED", 429, true))
        .mockRejectedValueOnce(splitError("PORT_UNAVAILABLE", 503, true))
        .mockResolvedValueOnce({ event_id: "evt-1", status: "queued" }),
    };
    const result = await retrySplitEvent(client, "evt-1", {
      wait: async (ms) => {
        waits.push(ms);
      },
    });
    expect(result).toEqual({ event_id: "evt-1", status: "queued" });
    expect(client.retryEvent).toHaveBeenCalledTimes(3);
    const keys = client.retryEvent.mock.calls.map(
      (call) => call[1]!.idempotencyKey,
    );
    expect(new Set(keys).size).toBe(1);
    expect(waits).toEqual([SPLIT_RETRY_BACKOFF_MS[0], SPLIT_RETRY_BACKOFF_MS[1]]);
  });

  it("stops after the attempt budget and never retries non-transient errors", async () => {
    const waits: number[] = [];
    const unavailable = {
      retryEvent: vi.fn().mockRejectedValue(splitError("PORT_UNAVAILABLE", 503, true)),
    };
    await expect(
      retrySplitEvent(unavailable, "evt-1", {
        maxAttempts: 2,
        wait: async (ms) => {
          waits.push(ms);
        },
      }),
    ).rejects.toMatchObject({ info: { code: "PORT_UNAVAILABLE" } });
    expect(unavailable.retryEvent).toHaveBeenCalledTimes(2);
    expect(waits).toEqual([SPLIT_RETRY_BACKOFF_MS[0]]);

    const denied = {
      retryEvent: vi.fn().mockRejectedValue(splitError("DENIED", 403)),
    };
    await expect(
      retrySplitEvent(denied, "evt-1", { wait: async () => {} }),
    ).rejects.toMatchObject({ info: { code: "DENIED" } });
    expect(denied.retryEvent).toHaveBeenCalledTimes(1);
  });

  it("classifies throttling and transient codes", () => {
    expect(isSplitRetryTransient(splitError("RATE_LIMITED", 429))).toBe(true);
    expect(isSplitRetryTransient(splitError("PORT_UNAVAILABLE", 503))).toBe(true);
    expect(isSplitRetryTransient(splitError("DENIED", 403))).toBe(false);
    expect(splitRetryBackoffMs(1)).toBe(1000);
    expect(splitRetryBackoffMs(2)).toBe(2000);
    expect(splitRetryBackoffMs(3)).toBe(4000);
    expect(splitRetryBackoffMs(9)).toBe(4000);
  });
});

describe("projection phases and recovery", () => {
  it("maps sync statuses to projection phases", () => {
    expect(splitProjectionPhase(null)).toBe("empty");
    expect(splitProjectionPhase({ sync_status: "ok" })).toBe("visible");
    expect(splitProjectionPhase({ sync_status: "synced" })).toBe("visible");
    expect(splitProjectionPhase({ sync_status: "pending" })).toBe("pending");
    expect(splitProjectionPhase({ sync_status: "queued" })).toBe("pending");
    expect(splitProjectionPhase({ sync_status: "failed" })).toBe("failed");
    expect(splitProjectionPhase({ sync_status: "disabled" })).toBe("disabled");
    expect(splitProjectionPhase({ sync_status: "weird" })).toBe("unknown");
    expect(splitProjectionShouldPoll({ sync_status: "pending" })).toBe(true);
    expect(splitProjectionShouldPoll({ sync_status: "ok" })).toBe(false);
    expect(splitProjectionShouldPoll(null)).toBe(false);
  });

  it("reports recovery only for pending → visible and exposes the failed event id", () => {
    expect(splitProjectionRecovered("pending", "visible")).toBe(true);
    expect(splitProjectionRecovered("visible", "visible")).toBe(false);
    expect(splitProjectionRecovered("pending", "failed")).toBe(false);
    expect(splitProjectionRecovered(null, "visible")).toBe(false);

    expect(
      splitProjectionFailureEventId({ sync_status: "failed", event_id: " evt-9 " }),
    ).toBe("evt-9");
    expect(
      splitProjectionFailureEventId({ sync_status: "failed", event_id: null }),
    ).toBeNull();
    expect(
      splitProjectionFailureEventId({ sync_status: "ok", event_id: "evt-9" }),
    ).toBeNull();
  });

  it("backs off pending trace polling from 2s to 10s", () => {
    expect(splitTracePollDelay(1)).toBe(2000);
    expect(splitTracePollDelay(2)).toBe(4000);
    expect(splitTracePollDelay(3)).toBe(8000);
    expect(splitTracePollDelay(4)).toBe(10000);
    expect(splitTracePollDelay(20)).toBe(10000);
  });
});
