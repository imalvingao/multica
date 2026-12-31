/**
 * Shared concurrency gate for resolving saved picker values. At most four
 * resolutions run at once across all pickers so opening a list with many
 * pre-selected ids never fans out an unbounded burst of detail requests.
 */
export const PICKER_RESOLVE_CONCURRENCY = 4;

interface ResolveJob {
  cancelled: boolean;
  run: () => Promise<void>;
}

const queue: ResolveJob[] = [];
let active = 0;

function pump(): void {
  while (active < PICKER_RESOLVE_CONCURRENCY && queue.length > 0) {
    const job = queue.shift()!;
    if (job.cancelled) continue;
    active += 1;
    void Promise.resolve()
      .then(() => (job.cancelled ? undefined : job.run()))
      .catch(() => undefined)
      .finally(() => {
        active -= 1;
        pump();
      });
  }
}

/** Enqueue a resolve job. The returned function removes it or marks it cancelled. */
export function schedulePickerResolve(
  signal: AbortSignal | undefined,
  run: () => Promise<void>,
): () => void {
  const job: ResolveJob = { cancelled: false, run };
  const cancel = () => {
    if (job.cancelled) return;
    job.cancelled = true;
    const index = queue.indexOf(job);
    if (index >= 0) queue.splice(index, 1);
  };
  if (signal?.aborted) return cancel;
  signal?.addEventListener("abort", cancel, { once: true });
  queue.push(job);
  pump();
  return () => {
    cancel();
    signal?.removeEventListener("abort", cancel);
  };
}
