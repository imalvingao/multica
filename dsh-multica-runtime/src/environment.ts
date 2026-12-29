import { realpathSync } from 'node:fs'
import { createRequire } from 'node:module'
import { fileURLToPath, pathToFileURL } from 'node:url'
import type { Context } from '@deepseek-ai/cordis'
import { SENSITIVE_ENV_PATTERN, scrubbedParentEnv } from '@deepseek-ai/dsh-subprocess'
import { multicaTerminalEnvironment } from './task-env.js'

/** The one credential name Multica forwards through DSH's scrub. */
const TASK_TOKEN_KEY = 'MULTICA_TOKEN'

/**
 * Electron switches to Node mode when this variable is present. DSH's CLI
 * wrapper sets it for its own process (`ELECTRON_RUN_AS_NODE=1 exec ...`), so
 * every child spawned by the runtime would otherwise inherit it and a desktop
 * application launched from an agent shell would exit silently.
 */
const ELECTRON_RUN_AS_NODE_KEY = 'ELECTRON_RUN_AS_NODE'

/** The subset of a subprocess spawn spec this module rewrites. */
export interface SubprocessSpec {
  env?: Record<string, string | undefined>
  [key: string]: unknown
}

type SubprocessSpawn = (spec: SubprocessSpec) => unknown

/** The prototype surface patched on a local subprocess runtime. */
export interface SanitizableRuntime {
  prototype: {
    spawn?: SubprocessSpawn
    spawnTerminal?: SubprocessSpawn
  }
}

/** The slice of `@deepseek-ai/dsh-subprocess-local` this module patches. */
interface SubprocessRuntimeModule {
  LocalSubprocessRuntime?: SanitizableRuntime
  default?: SanitizableRuntime
}

/** The slice of `@deepseek-ai/dsh-subprocess` this module patches and probes. */
interface ScrubModule {
  SENSITIVE_ENV_PATTERN: RegExp
  scrubbedParentEnv(): Record<string, string>
}

/** What {@link installMulticaTerminalEnvironment} actually achieved. */
export interface TerminalEnvironmentReport {
  /** How many distinct scrub instances now exempt the task token. */
  patched: number
  /** Whether the task token survives the scrub DSH is going to apply. */
  forwarded: boolean
}

/** What {@link installElectronRunAsNodeSanitizer} actually achieved. */
export interface ElectronRunAsNodeSanitizationReport {
  /** How many distinct local subprocess runtime prototypes strip the variable. */
  patched: number
}

/**
 * DSH deliberately removes credential-shaped ambient variables from every
 * model-spawned subprocess. Multica's task token is the one narrow exception:
 * its CLI requires the server-minted `mat_` credential to attribute agent
 * reads and writes to the current task. A user PAT or model-provider
 * credential must never pass through this path.
 */

/**
 * Exempt the exact task-token name from one scrub pattern. This is installed
 * at the scrub policy itself because agent-local PTY realms resolve the
 * subprocess service through a scoped proxy; decorating the host service does
 * not affect those already-composed realms. Every other `*TOKEN*`, `*KEY*`,
 * `*SECRET*`, and `*PASSWORD*` variable remains scrubbed.
 * @param pattern - the `SENSITIVE_ENV_PATTERN` of one loaded dsh-subprocess.
 * @returns a disposer restoring the untouched matcher.
 */
function exemptTaskToken(pattern: RegExp): () => void {
  const originalTest = pattern.test
  const patchedTest = function (this: RegExp, value: string): boolean {
    if (value.toUpperCase() === TASK_TOKEN_KEY) return false
    return originalTest.call(this, value)
  }
  pattern.test = patchedTest
  return () => {
    if (pattern.test === patchedTest) pattern.test = originalTest
  }
}

/**
 * Exempt the task token on every scrub instance supplied, deduplicated by
 * object identity.
 *
 * The plural matters. Patching a matcher only affects the module instance that
 * matcher belongs to, and a bridge loaded through a `link:` dependency resolves
 * its own copy of `@deepseek-ai/dsh-subprocess` rather than the copy the DSH
 * launcher loaded. Patching only the statically imported one left the real
 * scrub untouched, the token stripped, and every in-task `multica` command
 * refused for want of a `mat_` credential (MUL-6186). Nothing about that
 * failure was visible until an agent tried to use the CLI.
 * @param patterns - scrub matchers to exempt; duplicates are patched once.
 * @returns the instance count and a disposer restoring all of them.
 */
export function exemptTaskTokenOn(
  patterns: Iterable<RegExp>,
): { patched: number, dispose: () => void } {
  const disposers = [...new Set(patterns)].map(exemptTaskToken)
  return {
    patched: disposers.length,
    dispose: () => {
      for (const dispose of disposers) dispose()
    },
  }
}

/**
 * Resolve the dsh-subprocess instance the DSH launcher itself loaded, so the
 * exemption reaches the scrub that actually runs no matter how this plugin was
 * installed.
 * @param entrypoint - the launcher script, normally `process.argv[1]`.
 * @returns the launcher's module, or undefined when it cannot be reached.
 */
async function hostScrubModule(entrypoint: string | undefined): Promise<ScrubModule | undefined> {
  if (entrypoint === undefined || entrypoint.trim() === '') return undefined
  try {
    // realpathSync is load-bearing: `dsh` is normally a bin symlink, Node
    // leaves argv[1] as the link, and a link in a bare bin directory resolves
    // no node_modules chain of its own.
    const specifier = createRequire(realpathSync(entrypoint)).resolve('@deepseek-ai/dsh-subprocess')
    return await import(pathToFileURL(specifier).href) as ScrubModule
  } catch {
    return undefined
  }
}

/**
 * Remove Electron's Node-mode switch from a spawn spec's environment.
 *
 * A tombstone is deliberate rather than an omitted key: DSH merges the spec's
 * explicit environment over `scrubbedParentEnv()` inside `targetEnvironment`
 * (and filters undefined values afterwards). Setting the key to `undefined`
 * therefore cancels an inherited value from the runtime process while leaving
 * every unrelated ambient and explicit variable untouched. Deleting it from
 * `process.env` or from the scrub itself is not safe: DSH launches its own
 * containment runner through the current Electron executable on some
 * platforms, and that runner requires `ELECTRON_RUN_AS_NODE=1`.
 * @param spec - the spawn request handed to the local subprocess runtime.
 * @returns a copy of the spec whose environment tombstones the variable.
 */
function sanitizeSubprocessSpec(spec: SubprocessSpec): SubprocessSpec {
  const env: Record<string, string | undefined> = {}
  for (const [key, value] of Object.entries(spec.env ?? {})) {
    if (key.toUpperCase() === ELECTRON_RUN_AS_NODE_KEY) continue
    env[key] = value
  }
  env[ELECTRON_RUN_AS_NODE_KEY] = undefined
  return { ...spec, env }
}

/**
 * Strip `ELECTRON_RUN_AS_NODE` from every child spawned through each supplied
 * local subprocess runtime, including PTY terminals.
 *
 * Patching the prototype (not a service instance) matters for the same reason
 * as the scrub exemption above: agent-local PTY realms resolve the subprocess
 * service through a scoped proxy, and every instance of a loaded runtime class
 * shares its prototype. The wrapper sits at the `spawn`/`spawnTerminal`
 * boundary rather than changing the ambient scrub, so DSH's internal runner
 * still receives the variable it needs. Instances are deduplicated by
 * prototype identity so multiple resolutions of the same module are safe.
 * @param runtimes - runtime classes to patch; duplicates are patched once.
 * @returns the prototype count and a disposer restoring every patched method.
 */
export function sanitizeElectronRunAsNodeOn(
  runtimes: Iterable<SanitizableRuntime>,
): { patched: number, dispose: () => void } {
  const prototypes = new Map<object, SanitizableRuntime['prototype']>()
  for (const runtime of runtimes) {
    if (runtime?.prototype !== undefined) prototypes.set(runtime.prototype, runtime.prototype)
  }
  const disposers: (() => void)[] = []
  const patchedPrototypes = new Set<object>()
  for (const prototype of prototypes.values()) {
    for (const method of ['spawn', 'spawnTerminal'] as const) {
      const original = prototype[method]
      if (typeof original !== 'function') continue
      const wrapped = function (this: unknown, spec: SubprocessSpec): unknown {
        return original.call(this, sanitizeSubprocessSpec(spec))
      } as SubprocessSpawn
      prototype[method] = wrapped
      patchedPrototypes.add(prototype)
      disposers.push(() => {
        if (prototype[method] === wrapped) prototype[method] = original
      })
    }
  }
  return {
    patched: patchedPrototypes.size,
    dispose: () => {
      for (const dispose of disposers) dispose()
    },
  }
}

/**
 * Import every reachable copy of `@deepseek-ai/dsh-subprocess-local`.
 *
 * DSH's launcher copy is resolved from its entrypoint; the plugin's own
 * resolution chain is included as well because a local installation may carry
 * a second copy. In the DSH desktop runtime both resolve to the code the host
 * actually loaded.
 * @param entrypoint - the launcher script, normally `process.argv[1]`.
 * @returns every loaded runtime module.
 */
async function subprocessRuntimeModules(
  entrypoint: string | undefined,
): Promise<SubprocessRuntimeModule[]> {
  const bases: string[] = []
  if (entrypoint !== undefined && entrypoint.trim() !== '') {
    try {
      bases.push(realpathSync(entrypoint))
    } catch {
      // A missing or unreadable launcher simply yields no host resolution.
    }
  }
  bases.push(fileURLToPath(import.meta.url))

  const seen = new Set<string>()
  const modules: SubprocessRuntimeModule[] = []
  for (const base of bases) {
    try {
      const specifier = createRequire(base).resolve('@deepseek-ai/dsh-subprocess-local')
      if (seen.has(specifier)) continue
      seen.add(specifier)
      modules.push(await import(pathToFileURL(specifier).href) as SubprocessRuntimeModule)
    } catch {
      // The package is optional for non-DSH hosts and older DSH versions.
    }
  }
  return modules
}

/**
 * Keep `ELECTRON_RUN_AS_NODE` out of shell and PTY subprocesses launched by
 * the DSH runtime, on every reachable local subprocess runtime copy.
 * @param ctx - the Cordis context whose disposal restores the runtime methods.
 * @param entrypoint - the launcher script to resolve DSH's own copy from.
 * @returns how many runtime prototypes were patched.
 */
export async function installElectronRunAsNodeSanitizer(
  ctx: Context,
  entrypoint: string | undefined = process.argv[1],
): Promise<ElectronRunAsNodeSanitizationReport> {
  const modules = await subprocessRuntimeModules(entrypoint)
  const runtimes: SanitizableRuntime[] = []
  for (const module of modules) {
    const runtime = module.LocalSubprocessRuntime ?? module.default
    if (runtime !== undefined) runtimes.push(runtime)
  }
  const { patched, dispose } = sanitizeElectronRunAsNodeOn(runtimes)
  ctx.effect(() => dispose, 'multica electron run-as-node sanitization')
  return { patched }
}

/**
 * Let the current task's `mat_` token — and nothing else — reach the shell
 * tools, on whichever dsh-subprocess instances are reachable from here.
 * @param ctx - the Cordis context whose disposal restores the scrub.
 * @param entrypoint - the launcher script to resolve DSH's own copy from.
 * @returns what was installed, or undefined when there is no task token to forward.
 */
export async function installMulticaTerminalEnvironment(
  ctx: Context,
  entrypoint: string | undefined = process.argv[1],
): Promise<TerminalEnvironmentReport | undefined> {
  const explicitEnvironment = multicaTerminalEnvironment(process.env)
  if (explicitEnvironment[TASK_TOKEN_KEY] === undefined) return undefined

  const host = await hostScrubModule(entrypoint)
  const { patched, dispose } = exemptTaskTokenOn(
    host === undefined
      ? [SENSITIVE_ENV_PATTERN]
      : [SENSITIVE_ENV_PATTERN, host.SENSITIVE_ENV_PATTERN],
  )
  ctx.effect(() => dispose, 'multica task environment forwarding')

  // Probe the scrub the shell tools will really call rather than trusting that
  // the patch landed. A silent miss here costs the whole task.
  const scrub = host?.scrubbedParentEnv ?? scrubbedParentEnv
  return { patched, forwarded: scrub()[TASK_TOKEN_KEY] !== undefined }
}

export { multicaTerminalEnvironment } from './task-env.js'
