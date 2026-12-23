import { describe, expect, it } from 'vitest'
import { OutputWriter, type OutputSink } from '../src/output.js'

const tick = (): Promise<void> => new Promise(resolve => setImmediate(resolve))

interface PendingWrite {
  chunk: string
  complete(error?: Error | null): void
}

function fakeSink(): { sink: OutputSink; writes: PendingWrite[] } {
  const writes: PendingWrite[] = []
  return {
    writes,
    sink: {
      write(chunk, callback) {
        writes.push({ chunk, complete: callback })
        return true
      },
    },
  }
}

describe('OutputWriter', () => {
  it('serializes writes and waits for their callbacks in order', async () => {
    const { sink, writes } = fakeSink()
    const writer = new OutputWriter(sink)

    writer.write('probe\n')
    writer.write('second\n')
    await tick()

    expect(writes.map(write => write.chunk)).toEqual(['probe\n'])
    let flushed = false
    const flush = writer.flush().then(() => { flushed = true })
    await tick()
    expect(flushed).toBe(false)

    writes[0]!.complete()
    await tick()
    expect(writes.map(write => write.chunk)).toEqual(['probe\n', 'second\n'])
    expect(flushed).toBe(false)

    writes[1]!.complete()
    await flush
    expect(flushed).toBe(true)
  })

  it('completes flush immediately when nothing was written', async () => {
    const { sink } = fakeSink()
    await expect(new OutputWriter(sink).flush()).resolves.toBeUndefined()
  })

  it('rejects flush when a write callback reports an error', async () => {
    const { sink, writes } = fakeSink()
    const writer = new OutputWriter(sink)
    writer.write('probe\n')
    await tick()
    writes[0]!.complete(new Error('EPIPE'))
    await expect(writer.flush()).rejects.toThrow('EPIPE')
  })

  it('stops queuing writes after a failure', async () => {
    const { sink, writes } = fakeSink()
    const writer = new OutputWriter(sink)
    writer.write('first\n')
    await tick()
    writes[0]!.complete(new Error('EPIPE'))
    await expect(writer.flush()).rejects.toThrow('EPIPE')
    writer.write('ignored\n')
    expect(writes).toHaveLength(1)
  })
})
