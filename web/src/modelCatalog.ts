export type CatalogMetadata = { source: "upstream"; fetched_at: string; endpoint_types?: string[]; supported_apis?: string[] };
export type ConfiguredModel = { id: string; name?: string; api?: string; baseUrl?: string; catalog?: CatalogMetadata; reasoning?: boolean; reasoningEfforts?: false | Record<string, string | null>; thinkingLevelMap?: Record<string, string | null>; input?: ("text" | "image")[]; contextWindow?: number; maxTokens?: number; compat?: Record<string, unknown>; [key: string]: unknown };
export type Provider = { id: string; name: string; base_url: string; api: string; key_configured: boolean; compat?: Record<string, unknown>; models: ConfiguredModel[] };
export type ModelDiscovery = { models: ConfiguredModel[]; count: number; fetched_at: string; warnings?: string[] };

export const DEFAULT_API = "openai-responses";
export const formats = [[DEFAULT_API, "OpenAI Responses"], ["openai-completions", "OpenAI Chat Completions"], ["anthropic-messages", "Anthropic Messages"], ["google-generative-ai", "Google Generative AI"]];
export const formatName = (api: string) => formats.find(([id]) => id === api)?.[1] || api || "未设置格式";
export const effectiveAPI = (provider: Provider, model: ConfiguredModel) => model.api || provider.api || DEFAULT_API;
export const reasoningLevels = ["off", "minimal", "low", "medium", "high", "xhigh", "max"];
const effortNames: Record<string, string> = { off: "关闭", minimal: "极低", low: "低", medium: "中", high: "高", xhigh: "极高", max: "最高" };
export const reasoningLabel = (id?: string, fallback?: string) => id ? effortNames[id] || fallback || id : "模型默认";
export function declaredAPIs(model: ConfiguredModel): string[] {
  return model.catalog?.supported_apis || [];
}
export function catalogLabel(model: ConfiguredModel): string {
  if (!model.catalog) return "接口能力待获取";
  const apis = declaredAPIs(model);
  if (apis.length) return `上游声明：${apis.map(formatName).join(" / ")}`;
  const endpoints = model.catalog?.endpoint_types;
  return endpoints?.length ? `上游端点：${endpoints.join(" / ")}；未声明 Agent 接口` : "上游未提供接口能力信息";
}
export function modelUnavailableReason(runtime: string, provider: Provider, model: ConfiguredModel): string {
  if (!runtime) return "请先选择 Agent";
  if (!["pi", "codex"].includes(runtime)) return "该 Agent 适配器尚未接入";
  const api = effectiveAPI(provider, model);
  if (runtime === "codex" && api !== "openai-responses") {
    return `当前为 ${formatName(api)}；Codex 需要 Responses${declaredAPIs(model).includes("openai-responses") ? "（上游已声明，请在供应商设置中修改格式）" : "（请在供应商设置中核对并修改格式）"}`;
  }
  return formats.some(([id]) => id === api) ? "" : "请在供应商设置中选择有效的接口格式";
}
export function runtimeModelOptions(runtime: string, providers: Provider[]) {
  return providers.flatMap(p => p.models.map(m => {
    const reason = modelUnavailableReason(runtime, p, m);
    return { ...m, value: `${p.id}/${m.id}`, provider: p.id, providerName: p.name || p.id, api: effectiveAPI(p, m), reason, disabled: Boolean(reason) };
  })).sort((a, b) => Number(a.disabled) - Number(b.disabled));
}
export function providersForRuntime(runtime: string, providers: Provider[]): Provider[] {
  return providers.map(p => ({ ...p, models: p.models.filter(m => !modelUnavailableReason(runtime, p, m)) })).filter(p => p.models.length > 0);
}
export function runtimeModelValid(runtime: string, value: string, providers: Provider[]): boolean {
  return runtimeModelOptions(runtime, providers).some(m => m.value === value && !m.disabled);
}
export function runtimeModelHint(runtime: string, providers: Provider[]): string {
  if (!runtime) return "请先选择 Agent。";
  if (!["pi", "codex"].includes(runtime)) return "该 Agent 适配器尚未接入，暂不能使用模型。";
  if (!providers.length) return "尚未配置供应商，请到设置页添加。";
  const options = runtimeModelOptions(runtime, providers);
  if (!options.length) return "供应商尚未添加模型，请到设置页获取并勾选模型，或手动填写模型 ID。";
  if (!options.some(m => !m.disabled)) {
    const declared = options.filter(m => declaredAPIs(m).includes("openai-responses")).length;
    return runtime === "codex"
      ? `已配置 ${options.length} 个模型，但当前格式均不是 Codex 所需的 OpenAI Responses。${declared ? `其中 ${declared} 个已有上游 Responses 声明。` : ""}请在供应商设置中核对接口格式。`
      : "已配置模型的接口格式无效，请在供应商设置中修改。";
  }
  return runtime === "codex" ? "Codex 使用 OpenAI Responses；单模型格式优先于供应商默认格式。" : "选择已配置模型，接口格式在供应商设置中管理。";
}

// Refresh declarations only. User-selected transport and model tuning win.
export function refreshCatalog(existing: ConfiguredModel[], discovery: ConfiguredModel[], baseURL: string): ConfiguredModel[] {
  const byID = new Map(discovery.map(m => [m.id, m]));
  return existing.map(m => {
    if (m.baseUrl && m.baseUrl.replace(/\/+$/, "") !== baseURL.replace(/\/+$/, "")) return m;
    const found = byID.get(m.id);
    return found ? { ...m, catalog: found.catalog } : m;
  });
}
