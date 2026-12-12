import { useEffect, useRef, useState } from "react";
import { request } from "./api";
import { SettingsDialog } from "./Connections";
import { Button } from "./ui/Button";
import { DisclosureSummary } from "./ui/DisclosureSummary";
import { Select } from "./ui/Select";
import { FeedbackPopover } from "./ui/FeedbackPopover";

type Resource = { id: string; name: string; node_id: string; environment: string; enabled: boolean; approvers?: string[] };
type Candidate = { id: string; status: string; error?: string;
  manifest: { plan_version: number; resource_id: string; node_id: string; pipeline_version: string; source_revision: string; previous_release?: string; created_at: string;
    service_plan?: unknown; files: { path: string; size: number }[] | null; migrations?: { path: string; version: number; sql: string; already_applied?: boolean }[]; migration_from: number; migration_to: number };
  approval?: { actor_id: string; decision: string; allow_rollback: boolean; expires_at: string; revoked_at?: string };
  receipt?: { state: string; current_release?: string; migration_version: number; migration_dirty: boolean; service: { active: boolean; state: string; health: string; observed_at: string } };
  operations?: { id: string; operation: string; state: string; error?: string }[] };
type FilePage = { path: string; size: number; offset: number; data: string; next_offset?: number };
const labels: Record<string, string> = { staging: "准备候选", prepared: "候选已固化", awaiting_approval: "待批准候选", approved: "已批准", rejected: "已拒绝", running: "操作进行中", unknown: "结果待核对", failed: "检查失败", migrated: "迁移已完成", switched: "版本已切换，待健康检查", succeeded: "交付已验证", rolled_back: "已回滚并验证" };
const actions = { reconcile: "核对实际状态", migrate: "执行候选中的迁移", switch: "切换到此候选", health: "检查此版本健康状态", rollback: "回滚到候选指定旧版" };
const bytes = (value: string) => Uint8Array.from(atob(value), char => char.charCodeAt(0));

export function Deployments({ endpoint, ticketId, planVersion, stopped, actorId, owner, onClose }: {
  endpoint: string; ticketId: string; planVersion?: number; stopped: boolean; actorId: string; owner: boolean; onClose: () => void;
}) {
  const [values, setValues] = useState<Candidate[]>([]);
  const [resources, setResources] = useState<Resource[]>([]);
  const [selected, setSelected] = useState("");
  const [filePath, setFilePath] = useState("");
  const [file, setFile] = useState<FilePage>();
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [rollback, setRollback] = useState(false);
  const [operation, setOperation] = useState<keyof typeof actions>("reconcile");
  const lifetime = useRef<AbortController | undefined>(undefined);
  const candidate = values.find(value => value.id === selected);
  const resource = resources.find(value => value.id === candidate?.manifest.resource_id);
  const canApprove = owner || !!resource?.approvers?.includes(actorId);
  const currentPlan = !stopped && planVersion === candidate?.manifest.plan_version;
  const approved = candidate?.approval?.decision === "approve" && !candidate.approval.revoked_at && Date.parse(candidate.approval.expires_at) > Date.now();

  async function load(signal: AbortSignal) {
    const result = await request<{ resources: Resource[]; deployments: Candidate[] }>(`${endpoint}?${new URLSearchParams({ ticket: ticketId })}`, { signal });
    if (signal.aborted) return;
    setResources(result.resources); setValues(result.deployments);
    setSelected(previous => previous || result.deployments.at(-1)?.id || "");
  }
  useEffect(() => {
    const controller = lifetime.current = new AbortController();
    let running = false;
    const refresh = async () => {
      if (running) return;
      running = true;
      try { await load(controller.signal); }
      catch (error) { if (!controller.signal.aborted) setError(error instanceof Error ? error.message : "发布记录读取失败"); }
      finally { running = false; }
    };
    setLoading(true);
    void refresh().finally(() => { if (!controller.signal.aborted) setLoading(false); });
    const timer = window.setInterval(() => void refresh(), 3000);
    return () => { controller.abort(); clearInterval(timer); };
  }, [endpoint, ticketId]);
  useEffect(() => { setFilePath(""); setFile(undefined); setRollback(false); setOperation("reconcile"); }, [selected]);
  useEffect(() => {
    if (!selected || !filePath) return;
    const controller = new AbortController();
    setLoading(true); setFile(undefined);
    void request<FilePage>(`${endpoint}/${encodeURIComponent(selected)}/files?${new URLSearchParams({ path: filePath })}`, { signal: controller.signal })
      .then(value => { if (!controller.signal.aborted) setFile(value); })
      .catch(error => { if (!controller.signal.aborted) setError(error instanceof Error ? error.message : "候选文件读取失败"); })
      .finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [endpoint, selected, filePath]);

  async function perform(kind: "approve" | "reject" | "revoke" | "action") {
    const signal = lifetime.current?.signal;
    if (busy || !candidate || !signal) return;
    setBusy(true); setError(""); setNotice("");
    try {
      const result = await request<Candidate>(`${endpoint}/${encodeURIComponent(candidate.id)}/${kind === "action" ? "actions" : "decision"}`, {
        method: "POST", signal, body: JSON.stringify(kind === "action" ? { operation } : { decision: kind, allow_rollback: rollback, minutes: 30 }),
      });
      if (signal.aborted) return;
      setValues(previous => previous.map(value => value.id === result.id ? result : value));
      setNotice(kind === "action" ? "操作请求已记录，完成状态以节点回执为准。" : "具体候选的决定已记录。任务会沿原工作流程继续。");
    } catch (error) { if (!signal.aborted) setError(error instanceof Error ? error.message : "操作失败"); }
    finally { if (!signal.aborted) setBusy(false); }
  }
  async function download() {
    const signal = lifetime.current?.signal;
    if (!candidate || !filePath || busy || !signal) return;
    setBusy(true); setError("");
    try {
      const chunks: Uint8Array<ArrayBuffer>[] = [];
      let offset: number | undefined = 0;
      do {
        const part: FilePage = await request(`${endpoint}/${encodeURIComponent(candidate.id)}/files?${new URLSearchParams({ path: filePath, offset: String(offset) })}`, { signal });
        if (signal.aborted) return;
        if (part.offset !== offset || part.path !== filePath || part.next_offset !== undefined && part.next_offset <= offset) throw new Error("文件分页位置不一致，请重新读取候选。");
        chunks.push(bytes(part.data)); offset = part.next_offset;
      } while (offset !== undefined);
      const url = URL.createObjectURL(new Blob(chunks));
      const link = document.createElement("a"); link.href = url; link.download = filePath.split("/").at(-1) || "artifact"; link.click();
      window.setTimeout(() => URL.revokeObjectURL(url), 30_000);
      setNotice("已下载此候选的固化文件。");
    } catch (error) { if (!signal.aborted) setError(error instanceof Error ? error.message : "文件下载失败"); }
    finally { if (!signal.aborted) setBusy(false); }
  }
  const fileText = file ? new TextDecoder().decode(bytes(file.data)) : "选择清单中的文件，读取已固化候选的内容。";
  return <SettingsDialog title="发布与迁移" onClose={onClose}>
    <div className="sa-deployments">
      <FeedbackPopover label="发布反馈" items={[
        ...((busy || loading) ? [{ id: "busy", message: "正在读取或提交…", loading: true }] : []),
        ...(error ? [{ id: "error", message: error, tone: "error" as const }] : []),
        ...(candidate?.error ? [{ id: "node-error", message: candidate.error, tone: "error" as const }] : []),
        ...(candidate?.operations || []).flatMap(op => op.error ? [{ id: `operation-${op.id}`, message: `${actions[op.operation as keyof typeof actions] || op.operation}：${op.error}`, tone: "error" as const }] : []),
        ...(notice ? [{ id: "notice", message: notice }] : []),
      ]}/>
      <div className="sa-deployment-picker"><label>候选<Select aria-label="选择发布候选" value={selected} onValueChange={setSelected}>
        <option value="">选择候选</option>{values.map(value => <option key={value.id} value={value.id}>{value.id} · {labels[value.status] || value.status}</option>)}
      </Select></label><span className="sa-deployment-status" title={candidate ? labels[candidate.status] || candidate.status : "尚无候选"}>{candidate ? labels[candidate.status] || candidate.status : "尚无候选"}</span></div>
      <div className="sa-deployment-content">
        {candidate ? <>
          <dl className="sa-deployment-metadata">
            <dt>目标环境</dt><dd>{resource?.name || candidate.manifest.resource_id} · {resource?.environment || "已登记环境"} · {candidate.manifest.node_id}</dd>
            <dt>绑定版本</dt><dd>方案 v{candidate.manifest.plan_version} · 流程 {candidate.manifest.pipeline_version}</dd>
            <dt>来源版本</dt><dd>{candidate.manifest.source_revision}</dd>
            <dt>批准</dt><dd>{candidate.approval ? `${candidate.approval.actor_id} · ${candidate.approval.decision === "approve" ? "已批准" : "已拒绝"}${candidate.approval.revoked_at ? " · 已撤销" : ""} · 有效至 ${new Date(candidate.approval.expires_at).toLocaleString()}` : "尚未批准此候选"}</dd>
          </dl>
          <details><DisclosureSummary>服务配置与迁移内容</DisclosureSummary><div className="sa-deployment-definition"><pre>{JSON.stringify(candidate.manifest.service_plan || {}, null, 2)}</pre>
            {(candidate.manifest.migrations || []).map(migration => <div key={migration.path}><strong>{migration.path} · v{migration.version}{migration.already_applied ? " · 已应用基线，不重跑" : " · 本次迁移"}</strong><pre>{migration.sql}</pre></div>)}
            </div>
          </details>
          <label className="sa-deployment-file-picker">固化文件<Select aria-label="选择候选文件" value={filePath} onValueChange={setFilePath}>
            <option value="">选择文件</option>{(candidate.manifest.files ?? []).map(file => <option key={file.path} value={file.path}>{file.path} · {file.size} B</option>)}
          </Select></label>
          <div className="sa-deployment-file-meta"><span>{file ? `${file.size} B${file.next_offset !== undefined ? " · 预览已截断，可下载完整文件" : " · 完整文件"}` : "预览来自此候选，不跟随任务目录后续修改。"}</span><Button disabled={!filePath || busy} onClick={() => void download()}>下载文件</Button></div>
          <pre className="sa-deployment-file">{fileText}</pre>
          <h4>实际操作与结果</h4>
          <p className="sa-deployment-receipt" tabIndex={0}>{candidate.receipt ? `当前版本 ${candidate.receipt.current_release || "未切换"} · 服务 ${candidate.receipt.service.state} · 健康 ${candidate.receipt.service.health} · 数据库版本 ${candidate.receipt.migration_version}${candidate.receipt.migration_dirty ? "（dirty，须核对）" : ""}` : "尚无节点执行回执。"}</p>
          <ol className="sa-deployment-operations">{(candidate.operations || []).map(op => <li key={op.id} tabIndex={0}>{actions[op.operation as keyof typeof actions] || op.operation} · {labels[op.state] || op.state}{op.error && " · 详情见发布反馈"}</li>)}</ol>
        </> : <p>{resources.length ? "由任务助手按已批准方案准备候选；候选固化后可在此审核具体版本。" : "此项目尚未登记受控发布资源。"}</p>}
      </div>
      <div className="sa-deployment-controls">
        <label><input type="checkbox" checked={candidate?.approval?.allow_rollback ?? rollback} disabled={!candidate?.manifest.previous_release || !!candidate.approval || !canApprove || busy} onChange={event => setRollback(event.target.checked)}/>同时允许回滚到 {candidate?.manifest.previous_release || "候选指定旧版"}</label>
        <div className="sa-deployment-decisions">
          <Button disabled={busy || !canApprove || !currentPlan || candidate?.status !== "awaiting_approval"} onClick={() => void perform("approve")}>批准此候选</Button>
          <Button disabled={busy || !canApprove || !currentPlan || candidate?.status !== "awaiting_approval"} onClick={() => void perform("reject")}>拒绝</Button>
          <Button disabled={busy || !canApprove || !candidate?.approval || candidate.approval.decision !== "approve"} onClick={() => void perform("revoke")}>撤销批准</Button>
        </div>
        <div className="sa-deployment-run"><Select aria-label="发布动作" value={operation} onValueChange={value => setOperation(value as keyof typeof actions)}>
          {Object.entries(actions).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </Select><Button disabled={busy || !candidate || candidate.status === "running" || operation !== "reconcile" && (!approved || !currentPlan || operation === "rollback" && !candidate.approval?.allow_rollback)} onClick={() => void perform("action")}>执行所选动作</Button></div>
      </div>
    </div>
  </SettingsDialog>;
}
