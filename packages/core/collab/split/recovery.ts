/**
 * Failure recovery and projection visibility helpers (ARC-MUL-372 §3.1,
 * §3.3, §3.6, AC8).
 *
 * The split trace exposes a single `progress` record per requirement. While
 * the consumer is stopped events stay `pending`; after it resumes the server
 * replays them and the same trace turns `synced` (or `failed`). These helpers
 * cover the three client-side recovery concerns:
 *
 * 1. Stable retry keys: a failed event is replayed with one Idempotency-Key
 *    per event, reused across transient 429/503 retries and cleared only
 *    after success or when the failing event changes.
 * 2. Polling: pending traces poll with the contract 2s→10s backoff and stop
 *    at any terminal state, so recovery becomes visible within AC8's 30s
 *    projection deadline without hammering the API.
 * 3. Recovery detection: a pending → visible transition is reported so views
 *    can refresh the collab caches and show the recovered projection.
 */
import { createIdempotencyKey } from "../t08/api";
import { toSplitError } from "./errors";
import { splitSyncStatusKey } from "./policy";
import type { SplitClient } from "./client";
import type {
  SplitProgress,
  SplitRetryEventResult,
} from "./schema";

/** AC8: a normal commit becomes visible in the projection within 30 seconds. */
export const SPLIT_PROJECTION_DEADLINE_MS = 30_000;

/** Backoff used when POST /split/events/{id}/retry answers 429 or 503. */
export const SPLIT_RETRY_BACKOFF_MS = [1000, 2000, 4000] as const;

/** Total attempts (including the first) for one click on retry. */
export const SPLIT_RETRY_MAX_ATTEMPTS = 3;

export interface SplitRetryKeyStore {
  /** Stable key for this event; created on first use and reused afterwards. */
  keyFor(eventId: string): string;
  /** Forget an event's key once the retry succeeded. */
  clear(eventId: string): void;
  /** Drop keys for events other than the one currently shown. */
  retainOnly(eventId: string | null | undefined): void;
  /** Inspection helper for tests. */
  peek(eventId: string): string | undefined;
}

/**
 * Per-panel registry of retry idempotency keys. Keyed by the server event id
 * so a second click, a timeout retry or a 429/503 retry all reuse the same
 * key and can never enqueue a duplicate replay.
 */
export function createSplitRetryKeyStore(
  createKey: () => string = createIdempotencyKey,
): SplitRetryKeyStore {
  const keys = new Map<string, string>();
  const normalize = (eventId: string) => eventId.trim();
  return {
    keyFor(eventId) {
      const id = normalize(eventId);
      const existing = keys.get(id);
      if (existing) return existing;
      const created = createKey();
      keys.set(id, created);
      return created;
    },
    clear(eventId) {
      keys.delete(normalize(eventId));
    },
    retainOnly(eventId) {
      const keep = eventId ? normalize(eventId) : null;
      for (const key of [...keys.keys()]) {
        if (key !== keep) keys.delete(key);
      }
    },
    peek(eventId) {
      return keys.get(normalize(eventId));
    },
  };
}

/** 429/503 and the contract's throttling codes may be retried with the same key. */
export function isSplitRetryTransient(err: unknown): boolean {
  const info = toSplitError(err);
  return (
    info.status === 429 ||
    info.status === 503 ||
    info.code === "RATE_LIMITED" ||
    info.code === "PORT_UNAVAILABLE"
  );
}

export function splitRetryBackoffMs(attempt: number): number {
  const index = Math.max(0, Math.min(attempt - 1, SPLIT_RETRY_BACKOFF_MS.length - 1));
  return SPLIT_RETRY_BACKOFF_MS[index]!;
}

export interface SplitRetryEventOptions {
  /** Stable key registry; pass the panel-scoped store so keys survive clicks. */
  keys?: SplitRetryKeyStore;
  /** Total attempts including the first; defaults to 3. */
  maxAttempts?: number;
  /** Injectable delay for tests. */
  wait?: (ms: number) => Promise<void>;
}

function defaultWait(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

/**
 * Replay a failed split event. Transient 429/503 responses are retried after
 * backoff with the SAME idempotency key (never a blind resubmit); any other
 * error surfaces immediately. The key is cleared only on success.
 */
export async function retrySplitEvent(
  client: Pick<SplitClient, "retryEvent">,
  eventId: string,
  options: SplitRetryEventOptions = {},
): Promise<SplitRetryEventResult> {
  const keys = options.keys ?? createSplitRetryKeyStore();
  const maxAttempts = Math.max(1, options.maxAttempts ?? SPLIT_RETRY_MAX_ATTEMPTS);
  const wait = options.wait ?? defaultWait;
  let attempt = 0;
  for (;;) {
    attempt += 1;
    const idempotencyKey = keys.keyFor(eventId);
    try {
      const result = await client.retryEvent(eventId, { idempotencyKey });
      keys.clear(eventId);
      return result;
    } catch (err) {
      if (attempt < maxAttempts && isSplitRetryTransient(err)) {
        await wait(splitRetryBackoffMs(attempt));
        continue;
      }
      throw err;
    }
  }
}

/** Coarse projection phase used by the list, detail and recovery notices. */
export type SplitProjectionPhase =
  | "empty"
  | "pending"
  | "visible"
  | "failed"
  | "disabled"
  | "unknown";

export function splitProjectionPhase(
  progress: Pick<SplitProgress, "sync_status"> | null | undefined,
): SplitProjectionPhase {
  if (!progress) return "empty";
  switch (splitSyncStatusKey(progress.sync_status)) {
    case "synced":
      return "visible";
    case "pending":
      return "pending";
    case "failed":
      return "failed";
    case "disabled":
      return "disabled";
    default:
      return "unknown";
  }
}

/** Poll a trace only while its projection is still pending. */
export function splitProjectionShouldPoll(
  progress: Pick<SplitProgress, "sync_status"> | null | undefined,
): boolean {
  return splitProjectionPhase(progress) === "pending";
}

/**
 * Contract polling cadence for pending projections: 2s → 4s → 8s → 10s,
 * driven by the completed poll count. The first poll lands at 2s so a
 * consumer that resumes after downtime is reflected well inside the 30s
 * projection deadline.
 */
export function splitTracePollDelay(updateCount: number): number {
  return Math.min(2000 * 2 ** Math.max(0, updateCount - 1), 10000);
}

/** AC8 恢复可见: the projection went from pending to visible after replay. */
export function splitProjectionRecovered(
  previous: SplitProjectionPhase | null | undefined,
  next: SplitProjectionPhase,
): boolean {
  return previous === "pending" && next === "visible";
}

/**
 * Whether a failed progress carries enough information for a manual replay.
 * Mirrors `splitProgressRetryable` but also exposes the event id for keys.
 */
export function splitProjectionFailureEventId(
  progress: Pick<SplitProgress, "sync_status" | "event_id"> | null | undefined,
): string | null {
  if (!progress) return null;
  if (splitProjectionPhase(progress) !== "failed") return null;
  const id = (progress.event_id ?? "").trim();
  return id || null;
}
