import type { Context } from '@deepseek-ai/cordis'
import { supportedProtocols, type PiAiProviderProfile } from '@deepseek-ai/dsh-llm-pi-ai'
import { credentialRef } from '@deepseek-ai/dsh-credentials'
import '@deepseek-ai/dsh-config-editor'
import { record } from '../vendor/superagent/src/kv.ts'
import type { Store } from '../vendor/superagent/src/app/store.ts'
import type { Platform } from './platform.ts'
import { splitRouteCompat } from './model-compat.ts'
import { modelReasoning } from './model-reasoning.ts'

type Provider = { id: string; name?: string; base_url: string; api: string; key_configured: boolean; has_headers?: boolean;
  headers?: Record<string, string>;
  compat?: PiAiProviderProfile['compat']; models: { id: string; name?: string; contextWindow?: number; maxTokens?: number;
    input?: ('text' | 'image')[]; reasoning?: boolean; reasoningEfforts?: false | import('@deepseek-ai/dsh-llm-pi-ai').PiAiReasoningEfforts;
    thinkingLevelMap?: Record<string, string | null>; api?: string; baseUrl?: string;
    compat?: PiAiProviderProfile['compat'] }[] }
const PREFIX = 'RELAY_MODEL_KEY_'
const managedKey = record<string[]>('relay:managed-model-routes')
// These are old Pi transport controls. rc.3 deliberately owns them in its
// installed vendor catalog, rather than exposing them as configurable flags.
const legacyTransport = new Set(['sendSessionAffinityHeaders', 'zaiToolStream'])
const nativeCompat = (value: PiAiProviderProfile['compat']) => value
  ? Object.fromEntries(Object.entries(value).filter(([name]) => !legacyTransport.has(name))) : undefined

export function providerProfiles(providers: Provider[]) {
  const profiles: Record<string, PiAiProviderProfile> = {}
  const ownerByRoute: Record<string, string> = {}
  const unavailable: { provider: string; reason: string }[] = []
  for (const provider of providers) {
    const reason = provider.has_headers ? '此供应商的额外认证请求头尚未接入 DSH' : undefined
    if (reason) { unavailable.push({ provider: provider.id, reason }); continue }
    const providerAPI = provider.api || 'openai-responses'
    for (const model of provider.models) {
      const api = model.api || providerAPI, baseURL = model.baseUrl || provider.base_url
      if (!supportedProtocols().includes(api)) { unavailable.push({ provider: `${provider.id}/${model.id}`, reason: '固定 DSH 版本不支持此自定义协议' }); continue }
      // Preserve a per-model protocol/endpoint by mounting another native
      // provider route. The selector still labels it with its platform owner.
      const id = api === providerAPI && baseURL === provider.base_url ? provider.id
        : `relay-${Buffer.from(provider.id).toString('hex')}-${Buffer.from(model.id).toString('hex')}`
      ownerByRoute[id] = provider.id
      const profile = profiles[id] ??= { displayName: provider.name || provider.id, api, baseURL,
        apiKeyEnv: PREFIX + Buffer.from(provider.id).toString('hex'),
        ...(provider.headers ? { headers: provider.headers } : {}),
        compat: {
          // Responses normalizes omitted strict flags. Let the native adapter
          // send its explicit strict:false so optional tool arguments stay optional.
          ...(api === 'openai-responses' ? { supportsStrictMode: true } : {}),
          ...(api === providerAPI ? nativeCompat(provider.compat) : splitRouteCompat(nativeCompat(provider.compat), api)),
        }, models: [] }
      const efforts = modelReasoning(model, api, provider.id)
      profile.models!.push({ id: model.id,
        ...(model.name ? { name: model.name } : {}), ...(model.contextWindow ? { contextWindow: model.contextWindow } : {}),
        ...(model.maxTokens ? { maxTokens: model.maxTokens } : {}), ...(model.input ? { input: model.input } : {}),
        ...(model.compat ? { compat: splitRouteCompat(nativeCompat(model.compat), api) } : {}),
        ...(efforts === undefined ? {} : { reasoningEfforts: efforts }),
      })
    }
  }
  return { profiles, unavailable, ownerByRoute }
}

export class Models {
  private syncing?: Promise<void>
  private snapshot = ''
  private unavailable: { provider: string; reason: string }[] = []
  private ownerByRoute: Record<string, string> = {}
  private readonly restore: () => void
  constructor(private readonly ctx: Context, private readonly platform: Platform, private readonly store: Store) {
    const credentials = ctx.credentials
    const resolve = credentials.resolve, describe = credentials.describe
    const providerOf = (ref: string) => {
      if (!ref.startsWith(PREFIX)) return
      const hex = ref.slice(PREFIX.length)
      if (!/^(?:[a-f0-9]{2})+$/.test(hex)) throw new Error('Invalid Relay credential reference')
      return Buffer.from(hex, 'hex').toString('utf8')
    }
    credentials.resolve = async ref => {
      const provider = providerOf(ref)
      if (provider === undefined) return resolve.call(credentials, ref)
      const result = await platform.request<{ value: string }>(`/v1/model-credential?provider=${encodeURIComponent(provider)}`)
      return result.value ? { value: result.value, source: 'relay-platform' } : undefined
    }
    credentials.describe = async ref => {
      if (providerOf(ref) === undefined) return describe.call(credentials, ref)
      const hit = await credentials.resolve(credentialRef(ref))
      return { configured: !!hit, source: 'relay-platform', writable: false }
    }
    this.restore = () => { credentials.resolve = resolve; credentials.describe = describe }
  }
  sync(): Promise<void> {
    return this.syncing ??= this.synchronize().finally(() => { this.syncing = undefined })
  }
  private async synchronize() {
    const catalog = await this.platform.request<{ providers: Provider[] }>('/v1/models')
    const snapshot = JSON.stringify(catalog)
    if (snapshot === this.snapshot) return
    const { profiles, unavailable, ownerByRoute } = providerProfiles(catalog.providers)
    const editor = this.ctx.configEditor
    const entry = editor.entries().find(entry => entry.options.id === 'llm-pi-ai')
    if (!entry) throw new Error('The fixed DSH multi-provider adapter is not mounted')
    const managed = this.store.get(managedKey) ?? []
    await editor.edit(entry, current => {
      const providers = { ...(current.providers as Record<string, unknown> ?? {}) }
      for (const id of managed) delete providers[id]
      for (const [id, profile] of Object.entries(profiles)) {
        if (providers[id] && JSON.stringify(providers[id]) !== JSON.stringify(profile)) throw new Error(`模型路由 ${id} 已由 DSH profile 配置，请先统一其配置来源。`)
        providers[id] = profile
      }
      return { ...current, providers }
    })
    this.store.set(managedKey, Object.keys(profiles))
    this.unavailable = unavailable
    this.ownerByRoute = ownerByRoute
    this.snapshot = snapshot
  }
  async catalog() {
    await this.sync()
    const catalog = await this.ctx.sessionController.modelCatalog()
    return { catalog: { ...catalog, groups: catalog.groups.map(group => ({
      ...group, sourceProviderId: this.ownerByRoute[group.id] ?? group.id,
    })) }, unavailable: this.unavailable }
  }
  route(selection: { provider: string; model: string; reasoningEffort?: string }) {
    const providers = (JSON.parse(this.snapshot || '{"providers":[]}') as { providers: Provider[] }).providers
    const source = providers.find(provider => provider.id === selection.provider)
    if (!source) return selection
    const { profiles } = providerProfiles([source])
    const entry = Object.entries(profiles).find(([, profile]) => profile.models?.some(model => model.id === selection.model))
    if (!entry) throw new Error('知识模型未在当前平台 DSH 路由中开放')
    return { ...selection, provider: entry[0] }
  }
  stop() { this.restore() }
}
