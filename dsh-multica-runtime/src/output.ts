export interface OutputSink {
  write(chunk: string, callback: (error?: Error | null) => void): unknown
}

/**
 * Serialize writes to one stream and wait for each write callback.
 *
 * A bare `process.stdout.write` only queues bytes, so a process that calls
 * `appExit` right after writing can exit before the pipe flushes its last
 * frame (for example the one-frame `--probe` response).
 */
export class OutputWriter {
  private tail: Promise<void> = Promise.resolve()
  private failure: Error | undefined

  constructor(private readonly stream: OutputSink) {}

  write(chunk: string): void {
    if (this.failure !== undefined) return
    this.tail = this.tail.then(() => new Promise<void>((resolve, reject) => {
      try {
        this.stream.write(chunk, (error?: Error | null) => {
          if (error != null) reject(error)
          else resolve()
        })
      } catch (error: unknown) {
        reject(error instanceof Error ? error : new Error(String(error)))
      }
    })).catch((error: unknown) => {
      this.failure ??= error instanceof Error ? error : new Error(String(error))
    })
  }

  /** Resolve once every queued write has been handed off to the stream. */
  async flush(): Promise<void> {
    await this.tail
    if (this.failure !== undefined) throw this.failure
  }
}
