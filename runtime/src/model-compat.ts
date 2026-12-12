import type { PiAiProviderProfile } from '@deepseek-ai/dsh-llm-pi-ai'

// Offered-field metadata from fixed dsh-llm-pi-ai 0.2.1-rc.3 catalog.ts
// COMPAT_GATES (MIT). The package does not export the table. Only route
// splitting needs it; native schema/adapter validation remains authoritative.
const completions = ['supportsStore', 'supportsDeveloperRole', 'supportsReasoningEffort', 'supportsUsageInStreaming',
  'supportsFinishReason', 'maxTokensField', 'requiresToolResultName', 'requiresAssistantAfterToolResult',
  'requiresThinkingAsText', 'requiresReasoningContentOnAssistantMessages', 'thinkingFormat', 'chatTemplateKwargs',
  'chatTemplateArgs', 'supportsThinkingTokenBudget', 'thinkingTokenBudgetField', 'vllmPriority', 'supportsStrictMode',
  'cacheControlFormat', 'supportsLongCacheRetention']
const responses = ['supportsDeveloperRole', 'supportsMaxOutputTokens', 'supportsStrictMode', 'supportsLongCacheRetention']
const offered: Record<string, readonly string[]> = {
  'openai-completions': completions, 'openai-responses': responses, 'azure-openai-responses': responses, 'openai-codex-responses': responses,
  'anthropic-messages': ['supportsEagerToolInputStreaming', 'supportsLongCacheRetention', 'supportsCacheControlOnTools',
    'supportsTemperature', 'forceAdaptiveThinking', 'allowEmptySignature', 'supportsStrictTools'],
  'bedrock-converse-stream': ['supportsStrictMode'],
}
const known = new Set(Object.values(offered).flat())

export function splitRouteCompat(value: PiAiProviderProfile['compat'], api: string) {
  // Unknown names remain present so native validation reports the mistake.
  return value ? Object.fromEntries(Object.entries(value).filter(([name]) => !known.has(name) || offered[api]?.includes(name))) : undefined
}
