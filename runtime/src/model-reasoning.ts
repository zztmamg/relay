import { getBuiltinModels, getBuiltinProviders } from '@earendil-works/pi-ai/providers/all'
import { getSupportedThinkingLevels } from '@earendil-works/pi-ai/models'
import type { PiAiProviderProfile, PiAiReasoningEfforts } from '@deepseek-ai/dsh-llm-pi-ai'

type ModelProfile = NonNullable<PiAiProviderProfile['models']>[number]
type ModelInput = {
  id: string
  reasoning?: boolean
  reasoningEfforts?: false | PiAiReasoningEfforts
  thinkingLevelMap?: Record<string, string | null>
}

// Read the same installed catalog DSH uses; custom gateway route ids otherwise
// prevent DSH from finding an exact model's native reasoning declarations.
const builtinModels = getBuiltinProviders().flatMap(provider => getBuiltinModels(provider))
const originProviders = new Set(['openai', 'anthropic', 'google', 'deepseek'])

export function modelReasoning(model: ModelInput, api: string, provider: string): ModelProfile['reasoningEfforts'] {
  if (model.reasoningEfforts !== undefined) return model.reasoningEfforts
  if (model.reasoning === false) return false
  if (model.thinkingLevelMap) {
    const efforts = Object.fromEntries(Object.entries(model.thinkingLevelMap)
      .filter(([level, wire]) => typeof wire === 'string' && wire.length > 0 || level === 'off' && wire === null))
    return Object.keys(efforts).some(level => level !== 'off') ? efforts : false
  }
  const candidates = builtinModels.filter(candidate => candidate.id === model.id && candidate.api === api)
  const builtin = candidates.find(candidate => candidate.provider === provider)
    ?? candidates.find(candidate => originProviders.has(candidate.provider))
    ?? candidates[0]
  if (builtin) {
    if (!builtin.reasoning) return false
    return Object.fromEntries(getSupportedThinkingLevels(builtin).map(level => [
      level, builtin.thinkingLevelMap?.[level] ?? (level === 'off' ? null : level),
    ]))
  }
  // Preserve an explicit legacy declaration using DSH's initial custom levels.
  // An unknown model without a declaration retains the provider's own default.
  return model.reasoning === true ? { off: null, low: 'low', medium: 'medium', high: 'high' } : undefined
}
