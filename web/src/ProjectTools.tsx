import { Button } from "./ui/Button";
import { DisclosureSummary } from "./ui/DisclosureSummary";
import { FormEvent, useEffect, useState } from "react";
import { Check, KeyRound, Loader2, Plus, RefreshCw, Settings2, ShieldCheck, Trash2, Wrench, X } from "lucide-react";
import { request } from "./api";
import { SettingsDialog } from "./Connections";
import { FeedbackPopover } from "./ui/FeedbackPopover";

export type MCPServerView = {
  project_id: string; id: string; name: string; url: string; transport: string;
  enabled: boolean; revision: number; has_secret: boolean; roles?: string[];
};
export type MCPTool = { name: string; description?: string; inputSchema?: unknown; input_schema?: unknown };
export type MCPReport = { project_id?: string; server_id: string; revision: number; status: string; tool_count: number; error?: string; tools?: MCPTool[] };
export type MCPProbe = { reports: MCPReport[]; tools: MCPTool[] };
export type MCPServerInput = Omit<MCPServerView, "revision" | "has_secret"> & { secret_headers?: Record<string, string> };
function errorText(error: unknown) { return error instanceof Error ? error.message : "操作未完成"; }
export function mcpServerInput(server: MCPServerView, token: string, clearSecret: boolean): MCPServerInput {
  const value: MCPServerInput = { project_id: server.project_id, id: server.id, name: server.name.trim(), url: server.url.trim(), transport: "streamable_http", enabled: server.enabled, roles: server.roles || ["worker"] };
  if (clearSecret) value.secret_headers = {};
  else if (token.trim()) value.secret_headers = { Authorization: `Bearer ${token.trim().replace(/^Bearer\s+/i, "")}` };
  return value;
}
export function MCPServerEditor({ initial, isNew, onClose, onSave }: { initial: MCPServerView; isNew: boolean; onClose: () => void; onSave: (server: MCPServerInput) => Promise<void> }) {
  const [form, setForm] = useState(() => ({...initial, roles:(initial.roles || ["worker"]).filter(role => role === "worker")}));
  const [token, setToken] = useState("");
  const [clearSecret, setClearSecret] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const submit = async (event: FormEvent) => {
    event.preventDefault(); if (!(form.roles || ["worker"]).length) { setError("至少选择一个授权角色"); return; } setSaving(true); setError("");
    try { await onSave(mcpServerInput(form, token, clearSecret)); setToken(""); onClose(); }
    catch (failure) { setError(errorText(failure)); }
    finally { setSaving(false); }
  };
  return <SettingsDialog title={isNew ? "添加项目 MCP 服务" : "编辑项目 MCP 服务"} onClose={onClose} busy={saving}>
    <form onSubmit={event => void submit(event)}><fieldset className="settings-dialog-body connection-fields mcp-editor" disabled={saving}>
      <p className="field-hint">支持远程 Streamable HTTP。stdio 服务当前尚不支持。</p>
      <label><span>服务名称</span><input value={form.name} onChange={e => setForm({...form, name:e.target.value})} placeholder="例如：项目知识库" required/></label>
      <label><span>服务标识</span><input value={form.id} onChange={e => setForm({...form,id:e.target.value})} required readOnly={!isNew} pattern="[a-zA-Z0-9][a-zA-Z0-9_.-]{0,79}" maxLength={80}/><small>用于识别此项目下的服务；保存后不更改。</small></label>
      <label><span>Streamable HTTP URL</span><input type="url" value={form.url} onChange={e => setForm({...form,url:e.target.value})} placeholder="https://tools.example.com/mcp" required/></label>
      <label><span>认证 Token <small>可选</small></span><input type="password" autoComplete="new-password" value={token} disabled={clearSecret} onChange={e => setToken(e.target.value)} placeholder={initial.has_secret ? "认证已保存 · 留空保留" : "输入 Bearer Token"}/><small>仅写入新凭据；已保存的认证不会回显。</small></label>
      {initial.has_secret && <label className="checkbox-label"><input type="checkbox" checked={clearSecret} onChange={e => {setClearSecret(e.target.checked);if(e.target.checked)setToken("");}}/>清空已保存认证</label>}
      <div className="mcp-role-note"><ShieldCheck size={14}/><span>任务工具访问</span></div>
      <label className="checkbox-label"><input type="checkbox" checked={form.roles.includes("worker")} onChange={e => setForm({...form,roles:e.target.checked?["worker"]:[]})}/>允许任务助手使用</label>
      <label className="checkbox-label"><input type="checkbox" checked={form.enabled} onChange={e => setForm({...form,enabled:e.target.checked})}/>启用此项目的服务</label>
    </fieldset><div className="settings-dialog-foot"><Button className="button secondary" type="button" disabled={saving} onClick={onClose}>取消</Button><Button className="button primary" type="submit" disabled={saving || !form.roles.includes("worker")}>{saving ? <Loader2 className="spin" size={14}/> : <Check size={14}/>}保存配置</Button></div></form>
    <FeedbackPopover className="project-registration-feedback" side="bottom" label="MCP 配置反馈" items={error ? [{id:"mcp-save-error",message:error,tone:"error"}] : saving ? [{id:"mcp-save",message:"正在保存项目工具…",loading:true}] : []}/>
  </SettingsDialog>;
}
export function MCPServerCard({ server, owner, probe, probing, removing, onEdit, onProbe, onRemove }: { server: MCPServerView; owner: boolean; probe?: MCPProbe; probing: boolean; removing: boolean; onEdit: () => void; onProbe: () => void; onRemove: () => void }) {
  const [confirmRemove, setConfirmRemove] = useState(false);
  const report = probe?.reports.find(item => item.server_id === server.id && item.revision === server.revision);
  const tools = report?.tools || (report ? probe?.tools || [] : []);
  const status = report?.status === "ready" ? "探测通过" : report?.status === "failed" ? "探测失败" : report?.status === "unsupported" ? "当前配置不可用" : report?.status === "disabled" ? "服务已停用" : report?.status === "forbidden" ? "未获授权" : "尚未探测";
  return <article className="mcp-server-card">
    <div className="mcp-server-heading"><span className="section-icon blue"><Wrench size={17}/></span><div><h4>{server.name || server.id}</h4><span>{server.transport === "streamable_http" ? "Streamable HTTP" : `${server.transport || "未知协议"} · 尚不支持`}</span></div><span className={`mcp-status ${report?.status === "ready" ? "ready" : report ? "failed" : ""}`}>{probing ? "正在探测" : status}</span></div>
    <p className="mcp-server-url">{server.url}</p><div className="mcp-config-facts"><span>{server.enabled ? "已启用" : "已停用"}</span><span><KeyRound size={11}/>{server.has_secret ? "认证已配置" : "未配置认证"}</span><span>配置 v{server.revision}</span><span>{(server.roles || ["worker"]).join(" / ")}</span></div>
    <FeedbackPopover className="mcp-card-feedback" side="bottom" label={`${server.name || server.id} 探测反馈`} items={report?.error ? [{id:"probe-error",message:report.error,tone:"error"}] : []}/>
    <div className="mcp-server-actions">{owner ? <><Button type="button" className="button secondary small" onClick={onEdit} disabled={probing || removing}><Settings2 size={13}/>编辑</Button><Button type="button" className="button secondary small" onClick={onProbe} disabled={probing || removing || server.transport !== "streamable_http"}>{probing ? <Loader2 className="spin" size={13}/> : <RefreshCw size={13}/>}探测工具</Button><Button type="button" className="icon-button danger-text" title="移除此服务" onClick={() => setConfirmRemove(true)} disabled={probing || removing}><Trash2 size={14}/></Button></> : <span className="quiet-label">由所有者管理与探测</span>}</div>
    <details className="mcp-tool-list"><DisclosureSummary>{report?.status === "ready" ? `${report.tool_count} 个工具已发现` : "工具目录尚不可用"}</DisclosureSummary>{tools.length ? tools.map(tool => <details className="mcp-tool" key={tool.name}><DisclosureSummary><code>{tool.name}</code></DisclosureSummary>{tool.description && <p>{tool.description}</p>}{(tool.inputSchema || tool.input_schema) != null && <pre>{JSON.stringify(tool.inputSchema || tool.input_schema, null, 2)}</pre>}</details>) : <p className="field-hint">请先探测已保存的服务配置。</p>}</details>
    {confirmRemove && <SettingsDialog title="移除项目工具" onClose={() => setConfirmRemove(false)} busy={removing}><div className="settings-dialog-body"><p>移除“{server.name || server.id}”在此项目的服务配置？</p></div><div className="settings-dialog-foot"><Button type="button" className="button secondary small" disabled={removing} onClick={() => setConfirmRemove(false)}>保留</Button><Button type="button" className="button secondary small danger-text" disabled={removing} onClick={() => { setConfirmRemove(false); onRemove(); }}>{removing ? "移除中…" : "确认移除"}</Button></div></SettingsDialog>}
  </article>;
}
export function ProjectToolsPanel({ project, owner, onClose }: { project: {id: string; name: string; node_id?:string}; owner: boolean; onClose: () => void }) {
  const base = `/api/projects/${encodeURIComponent(project.id)}/mcp`;
  const [servers, setServers] = useState<MCPServerView[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [editing, setEditing] = useState<{server: MCPServerView; isNew: boolean} | null>(null);
  const [probes, setProbes] = useState<Record<string, MCPProbe>>({});
  const [busy, setBusy] = useState("");
  const load = async () => { const result = await request<{servers: MCPServerView[]}>(base); setServers(result.servers || []); };
  useEffect(() => { let alive = true; void request<{servers: MCPServerView[]}>(base).then(data => { if(alive) setServers(data.servers || []); }).catch(failure => { if(alive) setError(errorText(failure)); }).finally(() => { if(alive) setLoading(false); }); return () => { alive = false; }; }, [base]);
  const refresh = async () => { setLoading(true); setError(""); try { await load(); } catch(failure) { setError(errorText(failure)); } finally { setLoading(false); } };
  const save = async (server: MCPServerInput) => { await request(base, {method:"POST", body:JSON.stringify(server)}); await load(); setProbes(current => { const next={...current}; delete next[server.id]; return next; }); setNotice("配置已保存，新配置从下一轮生效。旧版本工具立即停止接受新调用；已发出的调用可能仍会完成。"); };
  const probe = async (server: MCPServerView) => { setBusy(`probe:${server.id}`); setError(""); setNotice(""); try { const report=await request<MCPProbe>(`${base}/${encodeURIComponent(server.id)}/probe`,{method:"POST"}); setProbes(current=>({...current,[server.id]:report})); } catch(failure) { setError(errorText(failure)); } finally { setBusy(""); } };
  const remove = async (server: MCPServerView) => { setBusy(`remove:${server.id}`); setError(""); try { await request(`${base}/${encodeURIComponent(server.id)}`, {method:"DELETE"}); await load(); setNotice("项目服务配置已移除。"); } catch(failure) { setError(errorText(failure)); } finally { setBusy(""); } };
  return <section className="project-tools-panel"><header className="project-tools-heading"><div><span className="eyebrow">{project.name} · 项目工具</span><h3>MCP 服务</h3><p>已开放的工具按项目绑定。支持远程 Streamable HTTP；stdio 暂不支持。</p></div><div><Button className="icon-button" title="刷新项目工具" disabled={loading || Boolean(busy)} onClick={()=>void refresh()}><RefreshCw size={15}/></Button>{owner && <Button className="button primary small" disabled={loading || Boolean(busy)} onClick={()=>setEditing({isNew:true,server:{project_id:project.id,id:`mcp-${crypto.randomUUID().slice(0,8)}`,name:"",url:"",transport:"streamable_http",enabled:true,revision:0,has_secret:false,roles:["worker"]}})}><Plus size={14}/>添加服务</Button>}<Button className="icon-button" title="关闭项目工具" onClick={onClose}><X size={16}/></Button></div></header><FeedbackPopover className="connection-feedback" side="bottom" label="项目工具反馈" items={[...(error ? [{id:"tools-error",message:error,tone:"error" as const}] : []), ...(notice ? [{id:"tools-notice",message:notice}] : []), ...(loading ? [{id:"tools-loading",message:"正在读取项目工具…",loading:true}] : [])]}/>{!servers.length && <div className="mcp-empty"><Wrench size={23}/><strong>项目尚未配置 MCP 服务</strong><p>{owner ? "添加服务后可保存配置、探测连接并查看工具清单。" : "所有者开放项目工具后，可在这里查看配置与授权角色。"}</p></div>}<div className="mcp-server-grid">{servers.map(server=><MCPServerCard key={server.id} server={server} owner={owner} probe={probes[server.id]} probing={busy===`probe:${server.id}`} removing={busy===`remove:${server.id}`} onEdit={()=>setEditing({server,isNew:false})} onProbe={()=>void probe(server)} onRemove={()=>void remove(server)}/>)}</div>{editing && <MCPServerEditor initial={editing.server} isNew={editing.isNew} onClose={()=>setEditing(null)} onSave={save}/>}</section>;
}
