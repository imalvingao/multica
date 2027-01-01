import { isSplitOfflineError, isSplitRetryableError, splitRetryDelayMs } from "./errors";

export interface SplitRetryOptions {
  /** Total attempts including the first call. Default 3. */
  maxAttempts?: number;
  /** Inject a deterministic sleep (tests). */
  sleep?: (ms: number) => Promise<void>;
  onRetry?: (info: { attempt: number; delayMs: number; error: unknown }) => void;
}

/**
 * Retry a split write on 429/503/RATE_LIMITED/PORT_UNAVAILABLE after backoff,
 * always invoking `fn` again with the same Idempotency-Key. Network failures
 * are never spun: callers persist an offline draft so the user can recover by
 * batch instead.
 */
export async function withSplitRetry<T>(
  fn: (attempt: number) => Promise<T>,
  options: SplitRetryOptions = {},
): Promise<T> {
  const maxAttempts = Math.max(1, options.maxAttempts ?? 3);
  const sleep =
    options.sleep ?? ((ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms)));
  let attempt = 0;
  for (;;) {
    try {
      return await fn(attempt);
    } catch (error) {
      attempt += 1;
      if (
        attempt >= maxAttempts ||
        isSplitOfflineError(error) ||
        !isSplitRetryableError(error)
      ) {
        throw error;
      }
      const delayMs = splitRetryDelayMs(error, attempt - 1);
      options.onRetry?.({ attempt, delayMs, error });
      await sleep(delayMs);
    }
  }
}
