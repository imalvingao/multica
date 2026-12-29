import { afterEach, describe, expect, it, vi } from 'vitest'
import { Context } from '@deepseek-ai/cordis'
import { scrubbedParentEnv } from '@deepseek-ai/dsh-subprocess'
import { LocalSubprocessRuntime } from '@deepseek-ai/dsh-subprocess-local'
import {
  exemptTaskTokenOn,
  installElectronRunAsNodeSanitizer,
  installMulticaTerminalEnvironment,
  sanitizeElectronRunAsNodeOn,
  type SanitizableRuntime,
  type SubprocessSpec,
} from '../src/environment.js'

/** DSH's own credential-name matcher, cloned so a test never patches the real one. */
function scrubPattern(): RegExp {
  return /KEY|PASSWORD|SECRET|TOKEN/i
}

/** A Cordis stand-in that records effect disposers so a test can unwind them. */
function fakeContext(): { context: Context, disposers: (() => void)[], dispose: () => void } {
  const disposers: (() => void)[] = []
  const context = {
    effect(callback: () => () => void) {
      disposers.push(callback())
    },
  } as unknown as Context
  return {
    context,
    disposers,
    dispose: () => {
      for (const dispose of disposers) dispose()
    },
  }
}


/** A minimal runtime class whose spawn methods record the specs they receive. */
function recordingRuntime(): {
  runtime: SanitizableRuntime
  create: () => { spawn: (spec: SubprocessSpec) => unknown, spawnTerminal: (spec: SubprocessSpec) => unknown }
  spawned: SubprocessSpec[]
  terminals: SubprocessSpec[]
} {
  const spawned: SubprocessSpec[] = []
  const terminals: SubprocessSpec[] = []
  class FakeRuntime {
    spawn(spec: SubprocessSpec): unknown {
      spawned.push(spec)
      return 'spawned'
    }

    spawnTerminal(spec: SubprocessSpec): unknown {
      terminals.push(spec)
      return 'terminal'
    }
  }
  return {
    runtime: FakeRuntime as unknown as SanitizableRuntime,
    create: () => new FakeRuntime(),
    spawned,
    terminals,
  }
}

afterEach(() => {
  vi.unstubAllEnvs()
})

describe('sanitizeElectronRunAsNodeOn', () => {
  it('tombstones ELECTRON_RUN_AS_NODE for every runtime copy and deduplicates repeated classes', () => {
    const first = recordingRuntime()
    const second = recordingRuntime()
    const { patched, dispose } = sanitizeElectronRunAsNodeOn([
      first.runtime,
      second.runtime,
      first.runtime,
    ])

    // Two separate loaded copies of dsh-subprocess-local must both be patched;
    // resolving the same class twice must not install a second wrapper.
    expect(patched).toBe(2)
    const firstInstance = first.create()
    const secondInstance = second.create()
    const spec: SubprocessSpec = {
      argv: ['bash', '-c', 'env'],
      env: {
        KEEP_ME: 'yes',
        ELECTRON_RUN_AS_NODE: '1',
        electron_run_as_node: 'legacy-case',
      },
    }

    firstInstance.spawn(spec)
    secondInstance.spawnTerminal(spec)

    for (const received of [first.spawned[0], second.terminals[0]]) {
      expect(received?.env?.KEEP_ME).toBe('yes')
      expect(Object.hasOwn(received?.env ?? {}, 'ELECTRON_RUN_AS_NODE')).toBe(true)
      expect(received?.env?.ELECTRON_RUN_AS_NODE).toBeUndefined()
      expect(Object.entries(received?.env ?? {}).filter(
        ([key]) => key.toUpperCase() === 'ELECTRON_RUN_AS_NODE',
      )).toEqual([['ELECTRON_RUN_AS_NODE', undefined]])
    }
    // The caller's spec is not mutated.
    expect(spec.env?.ELECTRON_RUN_AS_NODE).toBe('1')

    dispose()
    firstInstance.spawn(spec)
    expect(first.spawned[1]?.env?.ELECTRON_RUN_AS_NODE).toBe('1')
    expect(Object.is(first.spawned[1]?.env, spec.env)).toBe(true)
  })

  it('adds the tombstone when the spawn spec has no explicit environment', () => {
    const runtime = recordingRuntime()
    const { dispose } = sanitizeElectronRunAsNodeOn([runtime.runtime])

    runtime.create().spawn({ argv: ['bash'] })

    expect(runtime.spawned[0]?.env).toEqual({ ELECTRON_RUN_AS_NODE: undefined })
    dispose()
  })
})

describe('installElectronRunAsNodeSanitizer', () => {
  it('patches the loaded local subprocess runtime even without a task token', async () => {
    vi.stubEnv('MULTICA_TOKEN', '')
    const ctx = fakeContext()

    const report = await installElectronRunAsNodeSanitizer(ctx.context)

    expect(report.patched).toBeGreaterThanOrEqual(1)
    expect(ctx.disposers).toHaveLength(1)
    ctx.dispose()
  })

  it('strips an inherited ELECTRON_RUN_AS_NODE from a real DSH subprocess while preserving the task token and unrelated variables', async () => {
    vi.stubEnv('ELECTRON_RUN_AS_NODE', '1')
    vi.stubEnv('MULTICA_TOKEN', 'mat_task-token')
    vi.stubEnv('DEEPSEEK_API_KEY', 'provider-secret')
    vi.stubEnv('MULTICA_TEST_UNRELATED', 'keep-me')
    const installCtx = fakeContext()
    const runtimeCtx = new Context()
    try {
      const sanitization = await installElectronRunAsNodeSanitizer(installCtx.context)
      expect(sanitization.patched).toBeGreaterThanOrEqual(1)
      const forwarding = await installMulticaTerminalEnvironment(installCtx.context)
      expect(forwarding?.forwarded).toBe(true)

      const runtime = new LocalSubprocessRuntime(runtimeCtx)
      const program = [
        'console.log(JSON.stringify({',
        '  electron: process.env.ELECTRON_RUN_AS_NODE ?? null,',
        '  token: process.env.MULTICA_TOKEN ?? null,',
        '  unrelated: process.env.MULTICA_TEST_UNRELATED ?? null,',
        '  secret: process.env.DEEPSEEK_API_KEY ?? null,',
        '  explicit: process.env.MULTICA_INTEGRATION_EXPLICIT ?? null,',
        '}))',
      ].join('\n')
      const handle = runtime.spawn({
        argv: [process.execPath, '-e', program],
        cwd: process.cwd(),
        stdio: {
          stdin: 'ignore',
          stdout: { maxBytes: 64 * 1024, spill: { maxBytes: 128 * 1024 } },
          stderr: { maxBytes: 64 * 1024, spill: { maxBytes: 128 * 1024 } },
        },
        graceMs: 5000,
        env: { MULTICA_INTEGRATION_EXPLICIT: 'explicit' },
      })
      const exit = await handle.done
      expect(exit.exitCode).toBe(0)
      const output = handle.collected.stdout?.readFrom(0).text ?? ''
      expect(JSON.parse(output.trim())).toEqual({
        electron: null,
        token: 'mat_task-token',
        unrelated: 'keep-me',
        secret: null,
        explicit: 'explicit',
      })
    } finally {
      installCtx.dispose()
      await runtimeCtx.fiber.dispose()
    }
  })
})

describe('exemptTaskTokenOn', () => {
  it('exempts the task token on every distinct scrub instance', () => {
    const bridgeCopy = scrubPattern()
    const hostCopy = scrubPattern()

    const { patched, dispose } = exemptTaskTokenOn([bridgeCopy, hostCopy])

    // The MUL-6186 regression: patching one loaded copy of dsh-subprocess
    // leaves any other loaded copy — the one DSH actually spawns through —
    // still scrubbing the token.
    expect(patched).toBe(2)
    expect(bridgeCopy.test('MULTICA_TOKEN')).toBe(false)
    expect(hostCopy.test('MULTICA_TOKEN')).toBe(false)

    dispose()
    expect(bridgeCopy.test('MULTICA_TOKEN')).toBe(true)
    expect(hostCopy.test('MULTICA_TOKEN')).toBe(true)
  })

  it('patches a repeated instance once', () => {
    const pattern = scrubPattern()

    const { patched, dispose } = exemptTaskTokenOn([pattern, pattern])
    dispose()

    expect(patched).toBe(1)
    expect(pattern.test('MULTICA_TOKEN')).toBe(true)
  })

  it('keeps every other credential-shaped name scrubbed', () => {
    const pattern = scrubPattern()

    const { dispose } = exemptTaskTokenOn([pattern])

    expect(pattern.test('DEEPSEEK_API_KEY')).toBe(true)
    expect(pattern.test('MULTICA_USER_TOKEN')).toBe(true)
    expect(pattern.test('AWS_SECRET_ACCESS_KEY')).toBe(true)
    expect(pattern.test('DB_PASSWORD')).toBe(true)
    expect(pattern.test('PATH')).toBe(false)
    dispose()
  })
})

describe('installMulticaTerminalEnvironment', () => {
  it('forwards the task token through the scrub the shell tools call', async () => {
    vi.stubEnv('MULTICA_TOKEN', 'mat_task-token')
    vi.stubEnv('DEEPSEEK_API_KEY', 'provider-secret')
    const ctx = fakeContext()

    const report = await installMulticaTerminalEnvironment(ctx.context)

    expect(report?.forwarded).toBe(true)
    expect(report?.patched).toBeGreaterThanOrEqual(1)
    const env = scrubbedParentEnv()
    expect(env.MULTICA_TOKEN).toBe('mat_task-token')
    expect(env.DEEPSEEK_API_KEY).toBeUndefined()

    ctx.dispose()
    expect(scrubbedParentEnv().MULTICA_TOKEN).toBeUndefined()
  })

  it('installs nothing when the token is not task-scoped', async () => {
    vi.stubEnv('MULTICA_TOKEN', 'mul_user-token')
    const ctx = fakeContext()

    await expect(installMulticaTerminalEnvironment(ctx.context)).resolves.toBeUndefined()

    expect(ctx.disposers).toHaveLength(0)
    expect(scrubbedParentEnv().MULTICA_TOKEN).toBeUndefined()
  })

  it('still exempts the imported scrub when the launcher cannot be resolved', async () => {
    vi.stubEnv('MULTICA_TOKEN', 'mat_task-token')
    const ctx = fakeContext()

    const report = await installMulticaTerminalEnvironment(ctx.context, '/nonexistent/dsh')

    expect(report).toEqual({ patched: 1, forwarded: true })
    ctx.dispose()
  })
})
