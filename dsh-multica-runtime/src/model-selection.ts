import type { Context } from '@deepseek-ai/cordis'
import { installModelSelection, type Agent, type ModelSelection } from '@deepseek-ai/dsh-agent'
import { ReasoningEffortId, type LlmResolvedModelInfo, type LlmRuntime } from '@deepseek-ai/dsh-llm'
import type {} from '@deepseek-ai/dsh-agent-default-model'
import type { ExecuteCommand } from './protocol.js'

type Llm = LlmRuntime

/**
 * Resolve the exact provider-owned model id.
 *
 * Multica splits the configured model string on its first "/" to build the
 * execute frame, so a provider whose model ids themselves contain a slash
 * (for example provider `deepseek-ai` with model id
 * `deepseek-ai/DeepSeek-V4.1-Flash-1214`) arrives here with the prefix
 * stripped. When the exact id is not found, re-attach the provider prefix and
 * use it only if the provider actually advertises that full model id (I74-130).
 */
async function resolveModel(
  llm: Llm,
  provider: string,
  model: string,
): Promise<{ model: string; info: LlmResolvedModelInfo }> {
  try {
    return { model, info: await llm.resolveModelInfo(provider, model) }
  } catch (error: unknown) {
    const prefixed = `${provider}/${model}`
    if (prefixed === model) throw error
    try {
      const models = await llm.listModels(provider)
      if (models.some(entry => entry.id === prefixed)) {
        return { model: prefixed, info: await llm.resolveModelInfo(provider, prefixed) }
      }
    } catch {
      // The fallback is best-effort; report the original resolution failure.
    }
    throw error
  }
}

export async function resolveSelection(ctx: Context, command: ExecuteCommand): Promise<ModelSelection> {
  const defaultModel = ctx.get('agentDefaultModel')
  const llm = ctx.get('llm')
  if (defaultModel === undefined || llm === undefined) throw new Error('DSH model services are unavailable')
  const base: ModelSelection = command.model === undefined
    ? defaultModel.currentSelection()
    : { provider: command.model.provider, model: command.model.id }
  const resolved = await resolveModel(llm, base.provider, base.model)
  const effort = command.reasoning_effort ?? command.model?.reasoning_effort ?? base.reasoningEffort
  if (effort !== undefined && !resolved.info.reasoning?.efforts.some(item => String(item.id) === String(effort))) {
    throw new Error(`reasoning effort ${effort} is not supported by ${base.provider}/${resolved.model}`)
  }
  return {
    provider: base.provider,
    model: resolved.model,
    ...effort === undefined ? {} : { reasoningEffort: ReasoningEffortId(effort) },
  }
}

/**
 * Install DSH 0.2.2's model-switch notice listener and record the run's complete
 * selection on the agent before step preparation (for both new and resumed runs).
 */
export function selectRunModel(agentCtx: Context, agent: Agent, selection: ModelSelection): void {
  installModelSelection(agentCtx)
  agent.model.select(selection)
}
