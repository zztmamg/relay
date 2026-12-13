import { Button } from "./ui/Button";
import { AppLink } from "./ui/AppLink";
import { useEffect, useRef, useState } from "react";
import {
  Check,
  ChevronDown,
  Cpu,
  Copy,
  FolderGit2,
  Loader2,
  Plus,
  RefreshCw,
  Server,
  Trash2,
} from "lucide-react";
import { ApiError, request } from "./api";
import { LOCAL_NODE_NAME_PLACEHOLDER, nodeReady, SettingsDialog, type Connections, type NodeConfig } from "./Connections";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { NodeShares } from "./NodeShares";
import { taskStage, useOperation, type ProductTask } from "./product";

type NodeJoin = { id: string; code?: string; expiresAt: string; state: string; error?: string };

type NodeInfo = {
  id: string;
  name: string;
  hostname: string;
  os: string;
  arch: string;
  status: string;
  component_version?: number;
  available_component_version?: number;
  component_outdated?: boolean;
  error?: string;
  user: string;
  cpus: number;
  pi: { available: boolean; version?: string };
  sandbox: boolean;
  git: boolean;
  observed_at: string;
};
type NodeTask = {
  id: string;
  node_id?: string;
  project_id?: string;
  title: string;
  state: string;
  phase: string;
};
type NodeProject = { id: string; node_id?: string; name: string; path: string };

function nodeDisplayName(node: NodeInfo): string {
  return node.name || node.hostname || (node.id === "local" ? LOCAL_NODE_NAME_PLACEHOLDER : node.id);
}

function componentLabel(node: NodeInfo): string {
  if (node.status !== "online") return "待确认";
  const installed = node.component_version ? `v${node.component_version}` : "旧版（未上报）";
  return node.component_outdated && node.available_component_version
    ? `${installed} → v${node.available_component_version}` : installed;
}

function pendingNode(id: string, name: string): NodeInfo {
  return { id, name, hostname: "", os: "", arch: "", status: "checking", user: "", cpus: 0,
    pi: { available: false }, sandbox: false, git: false, observed_at: "" };
}

const remoteNameHint = "远程名称同时用于 SSH 别名：以字母或数字开头，仅支持字母、数字、下划线和连字符，不能含点号，最多 63 个字符。";
const validRemoteName = (name: string) => /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$/.test(name);
function NodeNameField({ name, remote, onSave, onError }: {
  name: string;
  remote: boolean;
  onSave: (name: string) => Promise<void>;
  onError: (message: string) => void;
}) {
  const [draft, setDraft] = useState(name);
  const [busy, setBusy] = useState(false);
  const [invalid, setInvalid] = useState(false);
  const saved = useRef(name), editing = useRef(false), dirty = useRef(false);
  useEffect(() => {
    saved.current = name;
    if (!editing.current && !dirty.current) setDraft(name);
  }, [name]);
  const commit = async (value: string) => {
    if (!editing.current) return;
    editing.current = false;
    if (!dirty.current) { setDraft(saved.current); return; }
    const next = value.trim();
    if (!next) { setInvalid(true); onError("名称不能为空。"); return; }
    if (next === saved.current) { dirty.current = false; setDraft(next); setInvalid(false); onError(""); return; }
    if (remote && !validRemoteName(next)) { setInvalid(true); onError(remoteNameHint); return; }
    setBusy(true);
    onError("");
    try {
      await onSave(next);
      saved.current = next;
      dirty.current = false;
      setDraft(next);
      setInvalid(false);
    } catch (error) {
      setInvalid(true);
      onError(error instanceof Error ? error.message : "名称保存失败，请重试。");
    } finally { setBusy(false); }
  };
  return <input className="node-name-input" aria-label={`${name} 的名称`} aria-invalid={invalid || undefined} aria-busy={busy}
    title={remote ? remoteNameHint : "编辑名称"} aria-description={remote ? remoteNameHint : undefined} maxLength={remote ? 63 : 80} disabled={busy} value={draft}
    onFocus={() => { editing.current = true; }}
    onChange={(event) => { dirty.current = true; setDraft(event.target.value); setInvalid(false); onError(""); }}
    onClick={(event) => event.stopPropagation()}
    onBlur={(event) => { void commit(event.currentTarget.value); }}
    onKeyDown={(event) => {
      event.stopPropagation();
      if (event.nativeEvent.isComposing) return;
      if (event.key === "Enter") { event.preventDefault(); event.currentTarget.blur(); }
      if (event.key === "Escape") {
        event.preventDefault();
        editing.current = false;
        dirty.current = false;
        setDraft(saved.current);
        setInvalid(false);
        onError("");
        event.currentTarget.blur();
      }
    }} />;
}

// A stalled proxy must not leave the page permanently in the checking state.
// Navigation/refresh cancels every request belonging to the previous view.
async function readNodePage<T>(path: string, parent: AbortSignal): Promise<T> {
  const controller = new AbortController();
  const abort = () => controller.abort();
  if (parent.aborted) abort();
  else parent.addEventListener("abort", abort, { once: true });
  let timedOut = false;
  const timer = setTimeout(() => { timedOut = true; controller.abort(); }, 25_000);
  try {
    return await request<T>(path, { signal: controller.signal });
  } catch (error) {
    if (timedOut) throw new Error("读取超时，请检查连接后重试。");
    throw error;
  } finally {
    clearTimeout(timer);
    parent.removeEventListener("abort", abort);
  }
}

export function NodesPage({
  owner,
  projects,
  actorId = "",
}: {
  owner: boolean;
  projects: NodeProject[];
  actorId?: string;
}) {
  const [nodes, setNodes] = useState<NodeInfo[]>([]);
  const [configs, setConfigs] = useState<NodeConfig[]>([]);
  const [localReady, setLocalReady] = useState(true);
  const [localManageable, setLocalManageable] = useState(owner);
  const [localOwnerId, setLocalOwnerId] = useState("");
  const [checking, setChecking] = useState(true);
  const [saving, setSaving] = useState(false);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [form, setForm] = useState<NodeConfig | null>(null);
  const [editingConnection, setEditingConnection] = useState(false);
  const [joinOpen, setJoinOpen] = useState(false);
  const [nodeJoin, setNodeJoin] = useState<NodeJoin>();
  const [deletingNode, setDeletingNode] = useState<NodeInfo>();
  const [updatingNode, setUpdatingNode] = useState("");
  const [updateStep, setUpdateStep] = useState<Record<string, string>>({});
  const joinOp = useOperation();
  const deleteOp = useOperation();
  const joinGeneration = useRef(0);
  const renamed = useRef<Record<string, string>>({});
  const renamedTargets = useRef<Record<string, string>>({});
  const [dshTasks, setDshTasks] = useState<NodeTask[]>([]);
  const [pendingProjects, setPendingProjects] = useState<Set<string>>(new Set());
  const [revision, setRevision] = useState(0);
  const [expandedNodes, setExpandedNodes] = useState<Set<string>>(new Set());
  const projectKeys = JSON.stringify(projects.map((p) => [p.id, p.name, p.node_id]));
  const beginJoin = async (retryId?: string, regenerate = false) => {
    const id = retryId || (regenerate && nodeJoin && nodeJoin.state !== "ready" ? nodeJoin.id : undefined);
    setJoinOpen(true);
    setNodeJoin(undefined);
    const generation = ++joinGeneration.current;
    const value = await joinOp.run(() => request<NodeJoin>("/api/nodes/enroll", { method:"POST", body:JSON.stringify({ id }) }));
    if (value && generation === joinGeneration.current) setNodeJoin(value);
  };
  useEffect(() => {
    if (!nodeJoin?.id || ["ready", "expired"].includes(nodeJoin.state)) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const status = await request<NodeJoin>(`/api/nodes/enroll/${encodeURIComponent(nodeJoin.id)}`, { signal:controller.signal });
        if (controller.signal.aborted) return;
        setNodeJoin(previous => previous?.id === status.id ? { ...previous, ...status } : previous);
        if (status.state !== nodeJoin.state) setRevision(value => value + 1);
        if (status.state === "ready") return;
        if (status.state === "expired") return;
      } catch { /* Keep the command and retry a temporary connection failure. */ }
      if (!controller.signal.aborted) timer = setTimeout(poll, 2500);
    };
    void poll();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [nodeJoin?.id, nodeJoin?.state]);
  const setupKey = JSON.stringify(configs.map(node => [node.id, node.setup_state]));
  useEffect(() => {
    if (!configs.some(node => node.setup_state && node.setup_state !== "ready")) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const result = await readNodePage<Connections>("/api/connections", controller.signal);
        const next = (result.nodes || []).filter(node => node.id !== "local");
        if (!controller.signal.aborted && JSON.stringify(next.map(node => [node.id, node.setup_state])) !== setupKey) {
          setRevision(value => value + 1);
          return;
        }
      } catch { /* A transient connection failure must not hide the node list. */ }
      if (!controller.signal.aborted) timer = setTimeout(poll, 5000);
    };
    timer = setTimeout(poll, 5000);
    return () => { controller.abort(); clearTimeout(timer); };
  }, [setupKey, actorId]);
  const shellQuote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
  const joinCommand = nodeJoin?.code ? `curl -fsSLm45 ${shellQuote(location.origin + "/install.sh")} | bash -s -- ${shellQuote(nodeJoin.code)}` : "";
  useEffect(() => {
    renamed.current = {};
    renamedTargets.current = {};
    const controller = new AbortController(), signal = controller.signal;
    setChecking(true);
    setErrors({});
    setPendingProjects(new Set(projects.map((p) => p.id)));
    setDshTasks((previous) => previous.filter((t) => projects.some((p) => p.id === t.project_id)));
    setNodes((previous) => previous
      .map((node) => ({ ...node, status: "checking", error: undefined })));

    const inspect = async (id: string) => {
      try {
        const result = await readNodePage<{ nodes: NodeInfo[] }>(`/api/nodes?node=${encodeURIComponent(id)}`, signal);
        const info = result.nodes?.[0];
        if (!info || info.id !== id || result.nodes.length !== 1) throw new Error("节点检查返回了无效结果。");
        if (!signal.aborted) {
          setNodes((previous) => previous.map((node) => node.id === id ? { ...info, name: renamed.current[id] || info.name } : node));
          setConfigs((previous) => previous.map((node) => node.id === id ? { ...node, hostname: info.hostname || node.hostname, name: renamed.current[id] || info.name } : node));
        }
      } catch (error) {
        if (!signal.aborted) setNodes((previous) => previous.map((node) => node.id === id ? {
          ...node, status: "unknown", error: error instanceof Error ? error.message : "连接状态暂不可读取。",
        } : node));
      }
    };
    const loadConfigs = async () => {
      try {
        const result = await readNodePage<Connections>("/api/connections", signal);
        if (signal.aborted) return;
        const configured = (result.nodes || []).filter((node) => node.id !== "local");
        const localVisible = result.local_node_visible !== false;
        setLocalReady(result.local_node_ready !== false);
        setLocalManageable(result.local_node_manageable ?? owner);
        setLocalOwnerId(result.local_node_owner_id || "");
        setConfigs(configured.map((node) => renamed.current[node.id] ? { ...node, name: renamed.current[node.id], name_customized: true, ssh_host: renamedTargets.current[node.id] || node.ssh_host } : node));
        setNodes((previous) => [
          ...(localVisible ? [{ ...(previous.find((node) => node.id === "local") || pendingNode("local", LOCAL_NODE_NAME_PLACEHOLDER)), name: renamed.current.local || result.local_node_name || LOCAL_NODE_NAME_PLACEHOLDER }] : []),
          ...configured.map((config) => {
            const previousNode = previous.find((node) => node.id === config.id);
            const name = renamed.current[config.id] || config.name;
            return previousNode ? { ...previousNode, name, status: "checking", error: undefined }
              : pendingNode(config.id, name);
          }),
        ]);
        await Promise.all([...configured.map((node) => inspect(node.id)), ...(localVisible ? [inspect("local")] : [])]);
      } catch (error) {
        if (signal.aborted) return;
        if (error instanceof ApiError && [401, 403].includes(error.status)) {
          setConfigs([]);
          setNodes([]);
          setDshTasks([]);
        } else {
          setNodes((previous) => previous.map((node) => node.id === "local" ? node : { ...node, status: "unknown" }));
        }
        setErrors((previous) => ({ ...previous, configs: error instanceof Error ? error.message : "无法读取主机配置。" }));
      }
    };
    const loadTasks = async (project: NodeProject) => {
      try {
        const result = await readNodePage<{ tasks: ProductTask[] }>(`/api/projects/${encodeURIComponent(project.id)}/tasks`, signal);
        if (signal.aborted) return;
        const rows: NodeTask[] = result.tasks.filter((task) => !!task.entry.start || !!task.runtime).map((task) => ({
          id: task.entry.id, title: task.entry.title, project_id: project.id,
          node_id: task.runtime?.nodeId || project.node_id,
          state: task.runtime?.ended ? task.runtime.executionStop?.state === "stopped" ? "completed" : "unknown" : "active",
          phase: taskStage(task),
        }));
        setDshTasks((previous) => [...previous.filter((task) => task.project_id !== project.id), ...rows]);
      } catch (error) {
        if (signal.aborted) return;
        if (error instanceof ApiError && [401, 403, 404].includes(error.status))
          setDshTasks((previous) => previous.filter((task) => task.project_id !== project.id));
        setErrors((previous) => ({ ...previous, [`project:${project.id}`]: `${project.name}：${error instanceof Error ? error.message : "任务状态读取失败"}` }));
      } finally {
        if (!signal.aborted) setPendingProjects((previous) => { const next = new Set(previous); next.delete(project.id); return next; });
      }
    };
    void Promise.all([loadConfigs(), ...projects.map(loadTasks)])
      .finally(() => { if (!signal.aborted) setChecking(false); });
    return () => controller.abort();
  }, [projectKeys, actorId, revision]);

  const save = async () => {
    if (!form) return;
    if (form.name.trim() && !validRemoteName(form.name.trim())) {
      setErrors(previous => ({ ...previous, save: remoteNameHint })); return;
    }
    setSaving(true);
    setErrors((previous) => { const next = { ...previous }; delete next.save; return next; });
    try {
      await request("/api/connections/node", {
        method: "POST",
        body: JSON.stringify(form),
      });
      renamed.current[form.id] = form.name;
      setForm(null);
      setRevision((value) => value + 1);
    } catch (e) {
      setErrors((previous) => ({ ...previous, save: e instanceof Error ? e.message : "主机保存失败" }));
    } finally {
      setSaving(false);
    }
  };
  const deleteNode = async () => {
    if (!deletingNode) return;
    const id = deletingNode.id;
    const result = await deleteOp.run(() => request<{ ok: boolean }>("/api/connections/node/delete", {
      method: "POST", body: JSON.stringify({ id }),
    }));
    if (!result) return;
    if (nodeJoin?.id === id) setNodeJoin(undefined);
    setDeletingNode(undefined);
    setNodes(previous => previous.filter(node => node.id !== id));
    setConfigs(previous => previous.filter(node => node.id !== id));
    setRevision(value => value + 1);
  };
  // Puts the Relay program this server ships onto a node joined earlier. It
  // runs on the server and takes a minute or two, so this asks how it is going
  // instead of waiting on one long request.
  type UpdateJob = { state: "running" | "done" | "failed"; step?: string; error?: string };
  const followUpdate = async (node: NodeInfo) => {
    setUpdatingNode(node.id);
    try {
      for (;;) {
        const { update, found } = await request<{ update: UpdateJob; found: boolean }>(`/api/connections/node/update?id=${encodeURIComponent(node.id)}`);
        if (!found) break;
        if (update.state === "running") {
          setUpdateStep((previous) => ({ ...previous, [node.id]: update.step || "正在更新" }));
          await new Promise((resolve) => setTimeout(resolve, 3000));
          continue;
        }
        if (update.state === "failed") setErrors((previous) => ({ ...previous, [`update:${node.id}`]: `${nodeDisplayName(node)}：${update.error || "更新失败"}` }));
        else {
          const result = await request<{ nodes: NodeInfo[] }>(`/api/nodes?node=${encodeURIComponent(node.id)}`);
          const fresh = result.nodes?.[0];
          // Take the node's state as it is now, not merged over the old one.
          if (fresh) setNodes((previous) => previous.map((item) => item.id === node.id ? { ...fresh, name: item.name, component_outdated: !!fresh.component_outdated } : item));
        }
        break;
      }
    } catch (error) {
      setErrors((previous) => ({ ...previous, [`update:${node.id}`]: `${nodeDisplayName(node)}：${error instanceof Error ? error.message : "读取更新进度失败"}` }));
    } finally {
      setUpdatingNode("");
      setUpdateStep((previous) => { const next = { ...previous }; delete next[node.id]; return next; });
    }
  };
  const updateComponent = async (node: NodeInfo) => {
    setUpdatingNode(node.id);
    setErrors((previous) => { const next = { ...previous }; delete next[`update:${node.id}`]; return next; });
    try {
      await request("/api/connections/node/update", { method: "POST", body: JSON.stringify({ id: node.id }) });
    } catch (error) {
      setUpdatingNode("");
      setErrors((previous) => ({ ...previous, [`update:${node.id}`]: `${nodeDisplayName(node)}：${error instanceof Error ? error.message : "更新失败"}` }));
      return;
    }
    await followUpdate(node);
  };
  const resumed = useRef(new Set<string>());
  useEffect(() => {
    for (const node of nodes) {
      if (node.id === "local" || node.status !== "online" || !node.component_outdated || resumed.current.has(node.id)) continue;
      const config = configs.find(item => item.id === node.id);
      if (!(config?.can_manage ?? (owner || config?.owner_id === actorId))) continue;
      resumed.current.add(node.id);
      void request<{ update: UpdateJob; found: boolean }>(`/api/connections/node/update?id=${encodeURIComponent(node.id)}`)
        .then(({ update, found }) => { if (found && update.state === "running") void followUpdate(node); })
        .catch(() => {});
    }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [nodes, configs, owner, actorId]);
  const saveName = async (id: string, name: string) => {
    const result = await request<{ node?: NodeConfig }>("/api/connections/node/name", { method: "POST", body: JSON.stringify({ id, name }) });
    renamed.current[id] = name;
    if (result.node) renamedTargets.current[id] = result.node.ssh_host;
    setNodes((previous) => previous.map((node) => node.id === id ? { ...node, name } : node));
    setConfigs((previous) => previous.map((node) => node.id === id ? { ...node, ...result.node, name, name_customized: true } : node));
  };
  return (
    <div className="page-content nodes-page">
      <div className="page-toolbar">
        <div>
          <h2>节点与主机</h2>
        </div>
        <div className="connection-actions">
          <Button
            className="button secondary"
            disabled={saving}
            onClick={() => setRevision((value) => value + 1)}
          >
            {checking ? (
              <Loader2 className="spin" size={15} />
            ) : (
              <RefreshCw size={15} />
            )}
            检查连接
          </Button>
          {(
            <Button
              className="button primary"
              onClick={() => void beginJoin()}
            >
              <Plus size={15} />
              添加节点
            </Button>
          )}
        </div>
      </div>
      <FeedbackPopover
        className="global-feedback"
        label="节点反馈"
        side="bottom"
        items={[
          ...Object.entries(updateStep).map(([id, message]) => ({ id: `progress:${id}`, message, loading: true })),
          ...Object.entries(errors).filter(([id]) => id !== "save" || !form).map(([id, message]) => ({ id, message, tone: "error" as const })),
          ...nodes
            .filter((n) => n.error)
            .map((n) => ({
              id: n.id,
              message: `${nodeDisplayName(n)}：${n.error}`,
              tone: "error" as const,
            })),
        ]}
      />
      <div className="node-list" aria-label="节点列表">
        <div className="node-list-head" aria-hidden="true">
          <span>节点</span><span>状态</span><span>系统 / 账号</span><span>项目 / 任务</span><span>详情</span>
        </div>
        {nodes.map((n) => {
          const onNode = (id?: string) => (id || "local") === n.id;
          const ps = projects.filter((p) => onNode(p.node_id));
          const pending = dshTasks.filter(
            (t) =>
              onNode(t.node_id) &&
              ["active", "unknown", "stopping"].includes(t.state),
          );
          const tasksLoading = ps.some((project) => pendingProjects.has(project.id));
          const tasksIncomplete = ps.some((project) => !!errors[`project:${project.id}`]);
          const config = configs.find((config) => config.id === n.id);
          const canManage = n.id === "local" ? localManageable : config?.can_manage ?? (owner || config?.owner_id === actorId);
          const setupState = config?.setup_state;
          const prepared = config ? nodeReady(config) : localReady;
          const needsRuntime = !prepared && (!setupState || setupState === "ready");
          const manual = needsRuntime && !!config && !setupState;
          const ready = n.status === "online" && prepared;
          const outdated = n.id !== "local" && n.status === "online" && n.component_outdated;
          const status = needsRuntime ? manual ? "仅登记 SSH" : "运行环境不可用"
            : !prepared ? setupState === "failed" ? "接入未完成" : "准备中"
            : ready ? "在线" : n.status === "checking" ? "检查中" : n.status === "offline" ? "未连接" : "待确认";
          const sshHost = config?.ssh_host;
          const hostDescription = n.id === "local" ? "控制主机" : sshHost || "远程主机";
          return (
            <div className="node-row" key={n.id}>
              <details className="node-row-disclosure" onToggle={event => {
                const open = event.currentTarget.open;
                setExpandedNodes(previous => { const next = new Set(previous); if (open) next.add(n.id); else next.delete(n.id); return next; });
              }}>
              <summary className="node-row-summary">
                <span className="node-row-identity">
                  <span className="node-row-icon"><Server size={17} aria-hidden="true" /></span>
                  <span className="node-row-name">
                    {canManage ? <NodeNameField remote={n.id !== "local"} name={nodeDisplayName(n)} onSave={(name) => saveName(n.id, name)} onError={(message) => setErrors((previous) => { const next = { ...previous }; if (message) next[`name:${n.id}`] = `${nodeDisplayName(n)}：${message}`; else delete next[`name:${n.id}`]; return next; })} /> : <strong title={nodeDisplayName(n)}>{nodeDisplayName(n)}</strong>}
                    <small title={hostDescription}>{hostDescription}</small>
                  </span>
                </span>
                <span className="node-row-status" data-status={!prepared ? setupState === "failed" ? "unknown" : "checking" : n.status}>
                  <i aria-hidden="true" /><span><span>{status}</span>{outdated && <strong className="node-update-hint">组件需更新</strong>}</span>
                </span>
                <span className="node-row-system">
                  <span>{n.os ? `${n.os} / ${n.arch}` : "系统未知"}</span>
                  <small>{n.user || "账号未知"}</small>
                </span>
                <span className="node-row-counts">
                  <span>{ps.length} 个项目</span>
                  <span>{tasksLoading ? "任务读取中" : tasksIncomplete ? "任务待核对" : `${pending.length} 个未结束任务`}</span>
                </span>
                <span className="node-row-expand">
                  <span className="node-row-open-label">详情</span><span className="node-row-close-label">收起</span>
                  <ChevronDown size={14} aria-hidden="true" />
                </span>
              </summary>
              <div className="node-row-details">
                <div className="node-detail-columns">
                  <section className="node-detail-section">
                    <h4><Server size={15} />主机信息</h4>
                    <dl className="node-detail-facts">
                      <div><dt>所属用户</dt><dd>{n.id === "local" ? localOwnerId || "—" : config?.owner_id || "—"}</dd></div>
                      <div><dt>系统主机名</dt><dd>{n.hostname || "待获取"}</dd></div>
                      <div><dt>系统</dt><dd>{n.os ? `${n.os} / ${n.arch}` : "未知"}</dd></div>
                      <div><dt>执行账号</dt><dd>{n.user || "未知"}</dd></div>
                      <div><dt>CPU</dt><dd>{n.cpus ? `${n.cpus} 核` : "未知"}</dd></div>
                      <div><dt>Git</dt><dd>{n.status === "online" ? (n.git ? "已安装" : "未安装") : "未知"}</dd></div>
                      {n.id !== "local" && <div><dt>节点组件</dt><dd aria-live="polite">{componentLabel(n)}</dd></div>}
                    </dl>
                  </section>
                  <section className="node-detail-section">
                    <h4><FolderGit2 size={15} />项目 · {ps.length}</h4>
                    {ps.length ? ps.map((p) => (
                      <div className="node-detail-project" key={p.id}>
                        <AppLink href={`?view=superagent&project=${encodeURIComponent(p.id)}`}>{p.name}</AppLink>
                        <code>{p.path}</code>
                      </div>
                    )) : <p className="muted-text">暂无项目</p>}
                  </section>
                  <section className="node-detail-section">
                    <h4><Cpu size={15} />未结束的任务 · {tasksLoading ? "…" : pending.length}</h4>
                    {pending.length ? pending.map((t) => (
                      <AppLink className="node-detail-task" key={`${t.project_id}:${t.id}`}
                        href={`?view=superagent&project=${encodeURIComponent(t.project_id || "")}&task=${encodeURIComponent(t.id)}`}>
                        <span>{t.title}</span><small>{t.phase}</small>
                      </AppLink>
                    )) : <p className="muted-text">{tasksLoading ? "加载中…" : tasksIncomplete ? "状态读取失败" : "暂无未结束任务"}</p>}
                  </section>
                </div>
                {expandedNodes.has(n.id) && <NodeShares nodeId={n.id} actorId={actorId} projects={projects}
                  canCreate={canManage} admin={owner} />}
                {setupState === "failed" && config?.setup_error && <p className="node-setup-error" role="note">接入失败的原因：{config.setup_error}</p>}
                {needsRuntime && <p className="node-runtime-note">
                  {n.status === "online" ? "连接正常。" : ""}助手运行环境尚不可用。
                  {canManage ? "请检查 Relay 运行环境，再点击“检查连接”重新检测。" : "请联系节点所有者完成接入。"}
                </p>}
                <div className="node-row-footer">
                  <span>{n.observed_at ? `${n.status === "checking" || n.status === "unknown" ? "上次检查于" : "检查于"} ${new Date(n.observed_at).toLocaleTimeString("zh-CN")}` : "暂无检查结果"}</span>
                  {canManage && n.id !== "local" && <>
                    {manual && <Button className="text-button" onClick={() => void beginJoin()}>生成新接入命令</Button>}
                    {setupState && setupState !== "ready" && <Button className="text-button" onClick={() => void beginJoin(n.id)}>继续接入</Button>}
                    {(!setupState || setupState === "ready") && <span className="node-update-action">
                      {outdated && <Button className="text-button" disabled={updatingNode !== ""} title={`更新 Relay 节点组件 · ${componentLabel(n)}`} onClick={() => void updateComponent(n)}>{updatingNode === n.id ? "正在更新…" : "更新节点组件"}</Button>}
                    </span>}
                    <Button className="text-button" onClick={() => { setEditingConnection(true); const config = configs.find((c) => c.id === n.id); setForm(config ? { ...config, name: config.name_customized ? config.name : "" } : null); }}>编辑连接</Button>
                    <Button variant="danger" onClick={() => { deleteOp.clear(); setDeletingNode(n); }}><Trash2 size={14} />删除节点</Button>
                  </>}
                </div>
              </div>
              </details>
            </div>
          );
        })}
      </div>
      {joinOpen && <SettingsDialog title="添加节点" onClose={() => { setJoinOpen(false); ++joinGeneration.current; }} busy={joinOp.busy}>
        <div className="settings-dialog-body node-enrollment">
          <p className="node-runtime-note">在要接入的机器上运行命令。新接入会单独登记节点，原手动 SSH 配置保留。</p>
          <textarea className="node-install-command" aria-label="节点安装命令" readOnly rows={4}
            value={joinCommand} placeholder="正在生成安装命令…" spellCheck={false} />
          <div className="node-enrollment-status" aria-live="polite">
            {nodeJoin?.state === "ready" ? "已接入" : nodeJoin?.state === "expired" ? "命令已过期" : nodeJoin?.state === "installing" ? "安装中…" : nodeJoin?.state === "registering" ? "连接中…" : nodeJoin?.state === "failed" ? "接入失败，可重试" : "有效期 30 分钟"}
          </div>
          <div className="product-inline-actions">
            <Button type="button" variant="primary" disabled={joinOp.busy || !joinCommand || nodeJoin?.state === "expired"}
              onClick={() => void joinOp.run(async () => { await navigator.clipboard.writeText(joinCommand); return true; }, "已复制安装命令。") }><Copy size={15}/>复制命令</Button>
            <Button type="button" variant="secondary" disabled={joinOp.busy} onClick={() => void beginJoin(undefined, true)}>重新生成</Button>
            {owner && <Button type="button" variant="ghost" disabled={joinOp.busy} onClick={() => {
              setJoinOpen(false); ++joinGeneration.current; setEditingConnection(false);
              setForm({ id:`node-${crypto.randomUUID()}`, name:"", ssh_host:"", binary:"/opt/relay/bin/relay-node" });
            }}>手动配置 SSH</Button>}
          </div>
          <FeedbackPopover label="节点接入反馈" side="bottom" items={[
            ...(joinOp.feedback ? [{ id:"node-join-action", ...joinOp.feedback }] : []),
            ...(joinOp.busy ? [{ id:"node-join-busy", message:"正在处理…", loading:true }] : []),
            ...(nodeJoin?.error ? [{ id:"node-join-error", message:nodeJoin.error, tone:"error" as const }] : []),
          ]}/>
        </div>
      </SettingsDialog>}
      {deletingNode && <SettingsDialog title="删除节点" busy={deleteOp.busy} onClose={() => { if (!deleteOp.busy) setDeletingNode(undefined); }}>
        <div className="settings-dialog-body">
          <p>删除“{nodeDisplayName(deletingNode)}”？机器文件保留。</p>
          <div className="product-inline-actions">
            <Button variant="secondary" disabled={deleteOp.busy} onClick={() => setDeletingNode(undefined)}>取消</Button>
            <Button variant="danger" disabled={deleteOp.busy} onClick={() => void deleteNode()}><Trash2 size={15} />删除节点</Button>
          </div>
          <FeedbackPopover label="删除节点反馈" side="bottom" items={[
            ...(deleteOp.feedback ? [{ id:"node-delete", ...deleteOp.feedback }] : []),
            ...(deleteOp.busy ? [{ id:"node-delete-busy", message:"正在删除…", loading:true }] : []),
          ]} />
        </div>
      </SettingsDialog>}
      {form && (
        <SettingsDialog title={editingConnection ? "编辑远程主机" : "接入远程主机"} busy={saving} onClose={() => { setForm(null); setErrors(previous => { const next = { ...previous }; delete next.save; return next; }); }}>
            <form
              className="modal-form"
              onSubmit={(e) => {
                e.preventDefault();
                void save();
              }}
            >
              <label>
                <span>名称（可选）</span>
                <input
                  maxLength={63}
                  value={form.name}
                  onChange={(e) => setForm({ ...form, name: e.target.value })}
                  placeholder={form.hostname || "默认使用系统主机名"}
                  aria-description={remoteNameHint}
                />
                <small className="field-hint">{remoteNameHint}</small>
              </label>
              <label>
                <span>SSH 地址</span>
                <input
                  required
                  readOnly={!owner}
                  value={form.ssh_host}
                  onChange={(e) =>
                    setForm({ ...form, ssh_host: e.target.value })
                  }
                  placeholder="root@your-host 或别名"
                />
                {!editingConnection && <small className="field-hint">手动保存只登记 SSH 连接。助手需要这台主机已接入 Relay 并配置好运行环境。</small>}
              </label>
              <div className="form-columns">
                <label>
                  <span>端口（可选）</span>
                  <input
                    type="number"
                    min={1}
                    max={65535}
                    value={form.port || ""}
                    onChange={(e) =>
                      setForm({
                        ...form,
                        port: Number(e.target.value) || undefined,
                      })
                    }
                    placeholder="跟随 SSH 配置"
                  />
                </label>
                <label>
                  <span>私钥路径（可选）</span>
                  <input
                    readOnly={!owner}
                    value={form.identity_file || ""}
                    onChange={(e) =>
                      setForm({ ...form, identity_file: e.target.value })
                    }
                    placeholder="跟随 SSH 配置"
                  />
                </label>
              </div>
              <label>
                <span>新项目根目录</span>
                <input
                  value={form.project_root || ""}
                  onChange={(e) =>
                    setForm({ ...form, project_root: e.target.value })
                  }
                  placeholder="/opt/relay/projects"
                />
              </label>
              <label>
                <span>节点程序路径</span>
                <input
                  required
                  value={form.binary}
                  onChange={(e) => setForm({ ...form, binary: e.target.value })}
                />
              </label>
              <div className="node-config-actions"><Button
                type="submit"
                className="button primary"
                disabled={saving}
              >
                {saving ? (
                  <Loader2 className="spin" size={16} />
                ) : (
                  <Check size={16} />
                )}
                保存并检查连接
              </Button>
              <FeedbackPopover label="主机配置反馈" items={errors.save ? [{ id: "save", message: errors.save, tone: "error" }] : []} />
              </div>
            </form>
        </SettingsDialog>
      )}
    </div>
  );
}
