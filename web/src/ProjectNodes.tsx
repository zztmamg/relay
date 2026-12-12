import { useState } from "react";
import { Plus, Server, Unplug } from "lucide-react";
import { request } from "./api";
import { Button } from "./ui/Button";
import { Select } from "./ui/Select";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { enc, json, useOperation, type Schema } from "./product";

export type ProjectNode = {
  id: string;
  name: string;
  primary: boolean;
  owned: boolean;
  manageable: boolean;
  ready: boolean;
  share?: Schema["NodeShare"];
};

export function ProjectNodes({ projectId, nodes, error, onRefresh }: {
  projectId: string;
  nodes?: ProjectNode[];
  error: string;
  onRefresh: () => void;
}) {
  const [selected, setSelected] = useState("");
  const [approval, setApproval] = useState(false);
  const op = useOperation();
  const connected = nodes?.filter(node => node.primary || node.share && node.share.state !== "withdrawn") || [];
  const available = nodes?.filter(node => node.manageable && !node.primary && (!node.share || node.share.state === "withdrawn")) || [];
  const target = available.find(node => node.id === selected);
  const write = async (node: ProjectNode, withdraw: boolean) => {
    const value = await op.run(() => request(
      `/api/nodes/${enc(node.id)}/shares/${enc(projectId)}${withdraw ? "/withdraw" : ""}`,
      json(withdraw ? "POST" : "PUT", { expectedVersion: node.share?.version || 0, ...(!withdraw && approval && node.id !== "local" ? { requireApproval: true } : {}) }),
    ), withdraw ? "已请求收回共享。" : "节点已添加。");
    if (value) {
      if (!withdraw) setSelected("");
      onRefresh();
    }
  };
  return <section className="product-form project-nodes" aria-label="项目节点">
    <h3>项目节点</h3>
    <div className="project-node-list">
      {connected.map(node => <div className="project-node-row" key={node.id}>
        <Server size={16} aria-hidden="true" />
        <span className="project-node-name">{node.name}</span>
        {node.primary && <span className="project-node-default">默认执行</span>}
        <span className="project-node-state" title={node.share?.reason}>
          {node.share?.state === "draining" ? "等待退出" : node.share?.state === "withdrawn" ? "已收回" : !node.ready ? "接入未完成" : node.primary ? "" : node.share?.requireApproval ? "需申请" : "已共享"}
        </span>
        {node.manageable && !node.primary && node.share?.state === "active" &&
          <Button type="button" variant="ghost" disabled={op.busy || !!error} onClick={() => void write(node, true)}>
            <Unplug size={14} />收回共享
          </Button>}
      </div>)}
      {!connected.length && <div className="project-node-empty">{error ? "节点暂不可读取" : nodes ? "暂无节点" : "加载中…"}</div>}
    </div>
    <form className="product-inline-actions project-node-add" onSubmit={event => {
      event.preventDefault();
      if (target?.ready && !error) void write(target, false);
    }}>
      <Select aria-label="选择项目节点" value={target ? selected : ""} onValueChange={setSelected} disabled={op.busy || !nodes || !!error}>
        <option value="">{available.length ? "选择节点" : "暂无可添加节点"}</option>
        {available.map(node => <option key={node.id} value={node.id} disabled={!node.ready}>
          {node.name}{node.ready ? "" : " · 接入未完成"}
        </option>)}
      </Select>
      {target && target.id !== "local" && <label className="access-choice"><input type="checkbox" checked={approval}
        onChange={e => setApproval(e.target.checked)} />访问需申请（仅记录审批）</label>}
      <Button type="submit" disabled={op.busy || !target?.ready || !!error}><Plus size={15} />添加节点</Button>
    </form>
    <FeedbackPopover label="项目节点反馈" items={[
      ...(op.feedback ? [{ id: "action", ...op.feedback }] : []),
      ...(error ? [{ id: "read", message: error, tone: "error" as const }] : []),
      ...connected.filter(node => node.share?.state === "draining" && node.share.reason).map(node => ({
        id: node.id, message: `${node.name}：${node.share!.reason}`, tone: "info" as const,
      })),
    ]} />
  </section>;
}
