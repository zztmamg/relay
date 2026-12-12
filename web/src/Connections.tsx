import { Button } from "./ui/Button";
import { DisclosureSummary } from "./ui/DisclosureSummary";
import { Select } from "./ui/Select";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { DWSAuthorization } from "./DWSAuthorization";
import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { Check, ChevronLeft, ChevronRight, Download, ExternalLink, KeyRound, Loader2, Plus, Search, Settings2, X } from "lucide-react";
import { DingTalkDoctor } from "./DingTalkDoctor";
import { request } from "./api";
import { useResource } from "./product";
import { DEFAULT_API, catalogLabel, formatName, formats, refreshCatalog, type ConfiguredModel, type ModelDiscovery, type Provider } from "./modelCatalog";
import { ModelSettingsRow } from "./ModelSettings";
import modelSettings from "./ui/DshModelSettings.module.css";
export { providersForRuntime } from "./modelCatalog";
export type { ConfiguredModel, Provider } from "./modelCatalog";

export type NodeConfig = { owner_id?:string; can_manage?:boolean; project_root?:string; id: string; name: string; name_customized?: boolean; hostname?: string; setup_state?:string; setup_error?:string; runtime_ready?:boolean; ssh_host: string; binary: string; port?: number; identity_file?: string };
type DingTalk = { web_url?: string; dws_profile?: string; enabled: boolean; client_id: string; client_secret?: string };
export type Connections = { providers: Provider[]; dingtalk: DingTalk; dingtalk_secret_configured: boolean; nodes: NodeConfig[]; local_node_name?: string; local_node_visible?:boolean; local_node_ready?:boolean; local_node_manageable?:boolean; local_node_owner_id?:string; work_node?:string; work_node_ready?:boolean };
export const LOCAL_NODE_NAME_PLACEHOLDER = "主机名待获取";
const blankProvider = (): Provider => ({ id: "", name: "", base_url: "", api: DEFAULT_API, key_configured: false, models: [] });
const post = <T,>(path: string, data: unknown) => request<T>(path, { method: "POST", body: JSON.stringify(data) });
const errorText = (e: unknown) => e instanceof Error ? e.message : "操作未完成";
const PAGE_SIZE = 6;

// Discovery is only a catalog. Existing per-model capabilities must win when
// explicitly adding a selection, including when the upstream repeats IDs.
export function addSelectedModels(existing: ConfiguredModel[], discovered: ConfiguredModel[], selected: Set<string>) {
  const models = new Map(existing.map(m => [m.id, m]));
  for (const m of discovered) if (selected.has(m.id) && !models.has(m.id)) models.set(m.id, m);
  return [...models.values()];
}
function filteredModels(models: ConfiguredModel[], search: string) {
  const query = search.trim().toLowerCase();
  return models.filter(m => `${m.id} ${m.name || ""}`.toLowerCase().includes(query));
}
function SearchField({ value, onChange, label }: { value: string; onChange: (s: string) => void; label: string }) {
  return <div className="settings-search"><Search size={16} /><input aria-label={label} placeholder={label} value={value} onChange={e => onChange(e.target.value)} /></div>;
}
function Pages({ page, count, onChange }: { page: number; count: number; onChange: (n: number) => void }) {
  const pages = Math.max(1, Math.ceil(count / PAGE_SIZE));
  return <div className="catalog-pages"><span>{count} 个模型 · {page + 1} / {pages} 页</span><div><Button type="button" className="icon-button" aria-label="上一页" disabled={page === 0} onClick={() => onChange(page - 1)}><ChevronLeft size={15} /></Button><Button type="button" className="icon-button" aria-label="下一页" disabled={page + 1 >= pages} onClick={() => onChange(page + 1)}><ChevronRight size={15} /></Button></div></div>;
}
export function SettingsDialog({ title, children, onClose, busy = false }: { title: string; children: ReactNode; onClose: () => void; busy?: boolean }) {
  const ref = useRef<HTMLDialogElement>(null);
  const opener = useRef<HTMLElement | null>(null);
  const titleID = useId();
  useEffect(() => {
    const el = ref.current;
    opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    el?.showModal();
    return () => {
      el?.close();
      // React may detach the dialog before native close can restore focus.
      // Restore only a still-mounted opener, never an unrelated replacement.
      if (opener.current?.isConnected && (document.activeElement === document.body || el?.contains(document.activeElement))) opener.current.focus({ preventScroll: true });
    };
  }, []);
  return <dialog ref={ref} className="settings-dialog" aria-labelledby={titleID} onCancel={e => { e.preventDefault(); if (!busy) onClose(); }}><div className="settings-dialog-head"><h2 id={titleID}>{title}</h2><Button type="button" disabled={busy} className="icon-button" aria-label="关闭设置窗口" onClick={onClose}><X size={18} /></Button></div>{children}</dialog>;
}

export function DiscoveredModels({ models, configured, onAdd, disabled, defaultAPI = "openai-responses" }: { models: ConfiguredModel[]; configured: ConfiguredModel[]; onAdd: (models: ConfiguredModel[]) => void; disabled: boolean; defaultAPI?: string }) {
  const [search, setSearch] = useState("");
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [page, setPage] = useState(0);
  const unique = [...new Map(models.map(m => [m.id, m])).values()];
  const known = new Set(configured.map(m => m.id));
  const available = filteredModels(unique, search);
  const current = Math.min(page, Math.max(0, Math.ceil(available.length / PAGE_SIZE) - 1));
  const picked = new Set(unique.filter(m => selected.has(m.id) && !known.has(m.id)).map(m => m.id));
  return <section className="discovery-picker"><div className="catalog-heading"><div><h4>从上游选择模型</h4><p>发现 {unique.length} 个。添加后跟随供应商格式：{formatName(defaultAPI)}；可在单模型设置中修改。</p></div><span className="settings-count">已选 {picked.size}</span></div>
    <SearchField label="搜索模型名称或 ID" value={search} onChange={s => { setSearch(s); setPage(0); }} />
    <div className="model-choice-list">{available.slice(current * PAGE_SIZE, (current + 1) * PAGE_SIZE).map(m => <label className="model-choice" key={m.id}><input type="checkbox" disabled={disabled || known.has(m.id)} checked={known.has(m.id) || selected.has(m.id)} onChange={e => setSelected(old => { const next = new Set(old); if (e.target.checked) next.add(m.id); else next.delete(m.id); return next; })} /><span><strong>{m.name || m.id}</strong>{m.name && m.name !== m.id && <code>{m.id}</code>}<small className="model-catalog-label">{catalogLabel(m)}</small></span>{known.has(m.id) && <small>已添加</small>}</label>)}{available.length === 0 && <p className="empty-hint">{unique.length ? "没有匹配的模型，换个关键词试试。" : "上游返回了空模型列表。已有配置保留，也可在下方手动添加模型 ID。"}</p>}</div>
    <Pages count={available.length} page={current} onChange={setPage} />
    <div className="catalog-footer"><Button type="button" className="text-button" disabled={!picked.size || disabled} onClick={() => setSelected(new Set())}>清空选择</Button><Button type="button" className="button primary small" disabled={!picked.size || disabled} onClick={() => { onAdd(addSelectedModels(configured, unique, picked)); setSelected(new Set()); }}><Plus size={14} />添加所选 {picked.size ? `(${picked.size})` : ""}</Button></div>
  </section>;
}

function ProviderEditor({ initial, isNew, owner, onSave, onClose }: { initial: Provider; isNew: boolean; owner: boolean; onSave: (p: Provider) => void; onClose: () => void }) {
  const [form, setForm] = useState<Provider>({ ...initial, api: initial.api || DEFAULT_API });
  const [key, setKey] = useState("");
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [fetched, setFetched] = useState<(ModelDiscovery & { revision: number; sequence: number }) | null>(null);
  const [discoveryStatus, setDiscoveryStatus] = useState<"idle" | "loading" | "success" | "error">("idle");
  const connectionRevision = useRef(0);
  const discoverySequence = useRef(0);
  useEffect(() => () => { discoverySequence.current += 1; }, []);
  const [search, setSearch] = useState("");
  const [page, setPage] = useState(0);
  const [manual, setManual] = useState("");
  const [persisted, setPersisted] = useState(!isNew);
  const stale = Boolean(fetched && fetched.revision !== connectionRevision.current);
  const changeConnection = (patch: Partial<Provider>) => {
    connectionRevision.current += 1;
    discoverySequence.current += 1;
    setNotice("");
    setForm(f => ({ ...f, ...patch, models: f.models.map(({ catalog: _catalog, ...m }) => m) }));
  };
  const run = async (kind: string, action: () => Promise<void>) => { setBusy(kind); setError(""); setNotice(""); try { await action(); } catch (e) { setError(errorText(e)); } finally { setBusy(""); } };
  const save = async () => {
    const p = await post<Provider>("/api/connections/provider", { ...form, ...(key ? { api_key: key } : {}) });
    setKey(""); setForm(p); setPersisted(true); onSave(p); return p;
  };
  const discover = () => run("discover", async () => {
    const sequence = ++discoverySequence.current;
    const revision = connectionRevision.current;
    setDiscoveryStatus("loading");
    try {
      const p = await save(); // The button explicitly names this save boundary.
      const result = await post<ModelDiscovery>("/api/connections/models", { id: p.id });
      if (sequence !== discoverySequence.current) return;
      setFetched({ ...result, revision, sequence });
      setDiscoveryStatus("success");
      setForm(f => ({ ...f, models: refreshCatalog(f.models, result.models, p.base_url) }));
      setNotice("连接已保存，模型列表已获取。接口声明已更新到草稿，已有格式和参数保留；添加或修改模型后请保存供应商。");
    } catch (e) {
      if (sequence === discoverySequence.current) setDiscoveryStatus("error");
      throw e;
    }
  });
  const matches = filteredModels(form.models, search);
  const current = Math.min(page, Math.max(0, Math.ceil(matches.length / PAGE_SIZE) - 1));
  const updateModel = (id: string, value: ConfiguredModel) => setForm(f => ({ ...f, models: f.models.map(m => m.id === id ? value : m) }));
  const catalogFeedback = fetched ? [
    { id: "catalog-status", message: stale ? "连接条件已更改，上次模型列表已过期，请重新获取。" : discoveryStatus === "error" ? "刷新失败，保留上次结果供查看，请重新获取后添加。" : discoveryStatus === "loading" ? "正在刷新，保留上次结果…" : `获取时间：${new Date(fetched.fetched_at).toLocaleString()} · 接口能力为上游声明，尚未验证调用。` },
    ...(!stale && discoveryStatus === "success" ? (fetched.warnings || []).map((message, i) => ({ id: `catalog-warning-${i}`, message, tone: "warning" as const })) : []),
  ] : [];
  return <SettingsDialog title={isNew ? "添加供应商" : `${form.name || form.id} · 供应商设置`} onClose={onClose} busy={Boolean(busy)}>
    <div className="settings-dialog-body">
      <FeedbackPopover className="project-registration-feedback" side="bottom" label="供应商反馈" items={[...(error ? [{id:"provider-error",message:error,tone:"error" as const}] : []), ...(notice ? [{id:"provider-notice",message:notice}] : []), ...(busy ? [{id:"provider-busy",message:"正在处理供应商配置…",loading:true}] : []), ...catalogFeedback]}/>
      <fieldset className="connection-fields" disabled={!owner || Boolean(busy)}>
        <div className="form-columns"><label><span>显示名称</span><input value={form.name || ""} onChange={e => setForm({ ...form, name: e.target.value })} /></label><label><span>供应商标识</span><input value={form.id} disabled={persisted} onChange={e => changeConnection({ id: e.target.value })} /></label></div>
        <label><span>Base URL</span><input value={form.base_url} onChange={e => changeConnection({ base_url: e.target.value })} placeholder="https://your-service.example/v1" /></label>
        <div className="form-columns"><label><span>API Key</span><input type="password" autoComplete="new-password" value={key} onChange={e => { setKey(e.target.value); changeConnection({}); }} placeholder={form.key_configured ? "已保存 · 留空保留" : "输入 API Key"} /></label><label><span>默认接口格式</span><Select value={form.api} onValueChange={selectedValue => changeConnection({ api: selectedValue })}>{formats.map(([id, name]) => <option key={id} value={id}>{name}{id === DEFAULT_API ? "（默认）" : ""}</option>)}</Select></label></div>
        <div className="catalog-heading"><div><h3>模型 <span className="settings-count">{form.models.length}</span></h3></div><Button type="button" className="button secondary small" disabled={!form.id || !form.base_url} onClick={() => void discover()}>{busy === "discover" ? <Loader2 className="spin" size={14} /> : <Download size={14} />}保存连接并获取模型</Button></div>
        {fetched && <DiscoveredModels key={fetched.sequence} models={fetched.models} configured={form.models} defaultAPI={form.api} disabled={!owner || Boolean(busy) || stale || discoveryStatus !== "success"} onAdd={models => setForm(f => ({ ...f, models }))} />}
        {form.models.length > PAGE_SIZE && <SearchField label="搜索已配置模型" value={search} onChange={s => { setSearch(s); setPage(0); }} />}
        <div className={modelSettings.list}>{matches.slice(current * PAGE_SIZE, (current + 1) * PAGE_SIZE).map(m => <ModelSettingsRow
          key={form.models.indexOf(m)} model={m} provider={form} onChange={next => updateModel(m.id, next)}
          onRemove={() => setForm(f => ({ ...f, models: f.models.filter(item => item !== m) }))} />
        )}{matches.length === 0 && <p className="empty-hint">{form.models.length ? "没有匹配的模型。" : "还没有模型。从上游勾选添加，或手动填写模型 ID。"}</p>}</div>
        {matches.length > PAGE_SIZE && <Pages count={matches.length} page={current} onChange={setPage} />}
        <details className="manual-model-section"><DisclosureSummary>手动添加模型 ID</DisclosureSummary><div className="manual-model"><input aria-label="手动模型 ID" value={manual} onChange={e => setManual(e.target.value)} placeholder="多个 ID 用逗号分隔" /><Button type="button" className="button secondary small" disabled={!manual.trim()} onClick={() => { const items = manual.split(/[,，\n]/).map(id => id.trim()).filter(Boolean).map(id => ({ id, name: id })); setForm(f => ({ ...f, models: addSelectedModels(f.models, items, new Set(items.map(m => m.id))) })); setManual(""); }}>添加</Button></div></details>
      </fieldset>
    </div>
    <div className="settings-dialog-foot"><span>关闭不会保存未提交的修改。</span><Button type="button" className="button secondary" disabled={Boolean(busy)} onClick={onClose}>关闭</Button>{owner && <Button type="button" className="button primary" disabled={Boolean(busy) || !form.id || !form.base_url} onClick={() => void run("save", async () => { await save(); onClose(); })}>{busy === "save" ? <Loader2 className="spin" size={15} /> : <Check size={15} />}保存供应商</Button>}</div>
  </SettingsDialog>;
}

export function ProviderCards({ providers, owner, onEdit }: { providers: Provider[]; owner: boolean; onEdit: (p: Provider | null) => void }) {
  return <div className="supplier-grid">{providers.map(p => <article className="supplier-card" key={p.id}><div className="supplier-head"><div className="supplier-avatar">{(p.name || p.id).slice(0, 1).toUpperCase()}</div><div><h3>{p.name || p.id}</h3><span>{formats.find(([id]) => id === p.api)?.[1] || p.api}</span></div><span className={`credential-status ${p.key_configured ? "ready" : ""}`}><KeyRound size={12} />{p.key_configured ? "Key 已配置" : "无 Key"}</span></div><p className="supplier-address" title={p.base_url}>{p.base_url}</p><div className="supplier-models">{p.models.slice(0, 3).map(m => <span key={m.id} title={m.id}>{m.name || m.id}</span>)}{p.models.length > 3 && <span>+{p.models.length - 3}</span>}{!p.models.length && <span>尚未添加模型</span>}</div><div className="supplier-foot"><span>{p.models.length} 个已配置模型</span><Button className="button secondary small" onClick={() => onEdit(p)}><Settings2 size={14} />{owner ? "管理" : "查看"}</Button></div></article>)}{owner && <Button type="button" className="supplier-add" onClick={() => onEdit(null)}><Plus size={22} /><strong>添加供应商</strong><span>连接你的模型服务</span></Button>}</div>;
}


type IMInboundHealth = {
  started_at?: string; frame_count: number; last_frame_at?: string; last_topic?: string;
  malformed_frame_count: number; last_malformed_frame_at?: string;
  callback_count: number; last_callback_at?: string; message_id?: string; conversation_id?: string;
  message_type?: string; mention?: string; stage?: string; reason?: string; input_id?: string;
};
export type IMConnectionHealth = { configured: boolean; connected: boolean; started?: boolean; error?: string; last_message_at?: string; last_reply_at?: string; delivery_error?: string; inbound?: IMInboundHealth };

export function ConnectionSettings({ owner, onProviders, section, active = true, health = { configured: false, connected: false } }: { owner: boolean; onProviders: (providers: Provider[]) => void; section: "providers" | "im"; active?: boolean; health?: IMConnectionHealth }) {
  const [config, setConfig] = useState<Connections | null>(null);
  const [connectionHealth, setConnectionHealth] = useState(health);
  const [, setChecking] = useState(false);
  useEffect(() => { if (section === "im") setConnectionHealth(health); }, [health, section]);
  const checkConnection = async () => { setChecking(true); try { const result = await request<{ im?: IMConnectionHealth }>("/api/health"); if (!result?.im || typeof result.im.configured !== "boolean" || typeof result.im.connected !== "boolean") throw new Error("Invalid IM health response"); setConnectionHealth(result.im); setError(""); } catch { setError("暂时无法读取连接状态，请检查 Relay 服务后重试。"); } finally { setChecking(false); } };
  const [editing, setEditing] = useState<{ provider: Provider; isNew: boolean } | null>(null);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const [ding, setDing] = useState<DingTalk>({ enabled: false, client_id: "" });
  useEffect(() => { let live = true; void request<Connections>("/api/connections").then(c => { if (!live) return; setConfig(c); setDing(c.dingtalk); if (section === "providers") onProviders(c.providers); }).catch(e => { if (live) setError(errorText(e)); }); return () => { live = false; }; }, []);
  const savedProvider = (p: Provider) => { setConfig(c => { if (!c) return c; return { ...c, providers: c.providers.some(x => x.id === p.id) ? c.providers.map(x => x.id === p.id ? p : x) : [...c.providers, p] }; }); const providers = config?.providers || []; onProviders(providers.some(x => x.id === p.id) ? providers.map(x => x.id === p.id ? p : x) : [...providers, p]); };
  if (section === "providers") return <div className="supplier-settings"><div className="settings-pane-heading"><div><h3>模型供应商</h3><p>先连接服务，按需添加模型，再为 Agent 分配。</p></div><span className="settings-count">{config?.providers.length || 0} 个供应商</span></div><FeedbackPopover className="connection-feedback" side="bottom" label="供应商列表反馈" items={error ? [{id:"providers-error",message:error,tone:"error"}] : !config ? [{id:"providers-loading",message:"正在加载供应商…",loading:true}] : []}/>{config && <ProviderCards providers={config.providers} owner={owner} onEdit={p => setEditing({ provider: p || blankProvider(), isNew: !p })} />}{editing && <ProviderEditor initial={editing.provider} isNew={editing.isNew} owner={owner} onSave={savedProvider} onClose={() => setEditing(null)} />}</div>;
  return <section className="settings-section connection-settings im-settings"><div className="settings-pane-heading"><div><h3>钉钉</h3><p>填写应用凭证并启用 Stream 连接。成员私聊机器人即可获取 15 分钟有效的账号关联链接。</p></div><div className="im-config-links"><a className="action-link" href="https://open-dev.dingtalk.com/" target="_blank" rel="noreferrer">开发者后台 <ExternalLink size={14} aria-hidden="true"/></a><a className="action-link" href="https://opensource.dingtalk.com/developerpedia/docs/explore/tutorials/stream/bot/java/create-bot/" target="_blank" rel="noreferrer">官方教程 <ExternalLink size={14} aria-hidden="true"/></a></div></div>
    <FeedbackPopover className="connection-feedback" side="bottom" label="IM 配置反馈" items={[...(error ? [{id:"im-error",message:error,tone:"error" as const}] : []), ...(notice ? [{id:"im-notice",message:notice}] : [])]}/>
    <fieldset className="connection-fields" id="dingtalk-application" disabled={!owner || busy || !config}>
      <div className="form-columns"><label><span>Client ID / AppKey</span><input value={ding.client_id} onChange={e => setDing({ ...ding, client_id: e.target.value })} /></label><label><span>Client Secret / AppSecret</span><input type="password" autoComplete="new-password" value={ding.client_secret || ""} placeholder={config?.dingtalk_secret_configured ? "已保存 · 留空保留" : "输入应用密钥"} onChange={e => setDing({ ...ding, client_secret: e.target.value })} /></label></div>
      <label className="checkbox-label"><input type="checkbox" checked={ding.enabled} onChange={e => setDing({ ...ding, enabled: e.target.checked })} />启用钉钉连接</label>
      <Button type="button" className="button primary" onClick={() => { setBusy(true); setError(""); setNotice(""); const origin = window.location.origin; const payload = !isLocalAddress(origin) ? { ...ding, web_url: origin } : ding; void post("/api/connections/dingtalk", payload).then(async () => { const c = await request<Connections>("/api/connections"); setConfig(c); setDing(c.dingtalk); await checkConnection(); setNotice(ding.enabled ? "配置已保存。" : "钉钉连接已关闭。"); }).catch(e => setError(errorText(e))).finally(() => setBusy(false)); }}>{busy ? <Loader2 className="spin" size={15} /> : <Check size={15} />}保存并应用</Button>
    </fieldset>
    {active && <DWSAuthorization owner={owner} profileConfigured={!!ding.dws_profile} onAuthorized={profile=>setDing(current=>current.dws_profile===profile?current:{...current,dws_profile:profile})}/>}
    {active && <DingTalkDoctor owner={owner} health={connectionHealth} />}
  </section>;
}

export function useConnections() {
  return useResource<Connections>("/api/connections", 5000, ["nodes", "settings"]);
}

export function nodeReady(node: NodeConfig) {
  return node.runtime_ready !== false && (!node.setup_state || node.setup_state === "ready");
}

export function hostChoices(config?: Connections, includeLocal = true, ownedBy?: string) {
  if (!config) return [];
  const local = includeLocal && config.local_node_visible !== false
    ? [{ id: "local", label: (config.local_node_name || "控制主机") + (config.local_node_ready === false ? " · 运行环境不可用" : ""), ready: config.local_node_ready !== false }] : [];
  const remote = (config.nodes || []).filter(node => node.id !== "local" && (!ownedBy || node.owner_id === ownedBy)).map(node => {
    const ready = nodeReady(node);
    const reason = !node.setup_state ? "仅登记 SSH，需完成接入" : node.setup_state === "ready" ? "运行环境不可用" : "接入未完成";
    return { id: node.id, label: [node.name || node.id, ready ? node.ssh_host : reason].filter(Boolean).join(" · "), ready };
  });
  return [...local, ...remote];
}

export function HostSelector({ value, onChange, includeLocal = true, ownedBy }: { value: string; onChange: (id: string) => void; includeLocal?: boolean; ownedBy?: string }) {
  const config = useConnections();
  const choices = hostChoices(config.data, includeLocal, ownedBy);
  return <Select value={choices.some(item => item.id === value) ? value : ""} onValueChange={id => { if (id) onChange(id); }} disabled={!choices.length}>
    <option value="" disabled>{config.error ? "节点读取失败" : !config.data ? "正在读取节点…" : choices.length ? "请选择节点" : "没有可用节点"}</option>
    {choices.map(item => <option key={item.id} value={item.id} disabled={!item.ready}>{item.label}</option>)}
  </Select>;
}

export function useHostNames() {
  const [names, setNames] = useState<Record<string, string>>({ local: LOCAL_NODE_NAME_PLACEHOLDER });
  useEffect(() => {
    let live = true;
    void request<Connections>("/api/connections").then(c => {
      if (live) setNames({ local: c.local_node_name || LOCAL_NODE_NAME_PLACEHOLDER, ...Object.fromEntries((c.nodes || []).map(n => [n.id, n.name || n.id])) });
    }).catch(() => {});
    return () => { live = false; };
  }, []);
  return names;
}

function isLocalAddress(value:string){try{return ["localhost","127.0.0.1","[::1]"].includes(new URL(value).hostname);}catch{return false;}}
