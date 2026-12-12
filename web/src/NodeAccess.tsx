import { useState } from "react";
import { KeyRound } from "lucide-react";
import { request } from "./api";
import { SettingsDialog } from "./Connections";
import { dateText, enc, json, type Schema, useOperation, useResource } from "./product";
import { usePeople } from "./people";
import { Button } from "./ui/Button";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import "./node-access.css";

type Access = Schema["NodeAccess"];
const stateText = {
  draft: "只发给你，未发送到项目群",
  pending: "已发到项目群，等待审批",
  approved: "已批准，尚未建立连接",
  cancelled: "已取消",
  rejected: "已拒绝",
  expired: "授权已过期",
  invalid: "原申请已失效",
};

export function AccessDecision({ item, refresh }: { item: Access; refresh: () => void }) {
  const op = useOperation();
  const people = usePeople();
  const [result, setResult] = useState<Access>();
  const current = result && result.id === item.id && result.version > item.version ? result : item;
  const act = async (action: "approve" | "forward" | "cancel" | "reject") => {
    const response = await op.run(() => request<Access>(`/api/node-access/${enc(current.id)}`,
      json("POST", { action, expectedVersion: current.version })));
    if (response) setResult(response);
    refresh();
  };
  return (
    <article className="access-request" aria-label={`节点申请 · ${current.nodeName}`}>
      <header><strong>{current.nodeName} · {current.minutes} 分钟</strong><span>{stateText[current.state]}</span></header>
      <p>{current.reason}</p>
      <small>{current.projectName} · 交办人 {people.name(current.requesterId)}
        {current.decidedBy && ` · 处理人 ${people.name(current.decidedBy)}`}
        {current.state === "approved" && current.expiresAt && ` · 有效至 ${dateText(current.expiresAt)}`}
      </small>
      {current.canForward && <p>发送后项目成员能看到申请内容，项目所有者或管理员可审批。也可以自行提供资料并取消申请。</p>}
      {(current.canDecide || current.canForward) && <small>申请的是完整节点访问。此处只记录决定，不会登录节点、批准任务方案或发布生产。</small>}
      <div className="product-inline-actions">
        {current.canForward && <Button type="button" disabled={op.busy} onClick={() => void act("forward")}>同意发到项目群</Button>}
        {current.canDecide && <>
          <Button type="button" variant="primary" disabled={op.busy} onClick={() => void act("approve")}>
            {current.state === "draft" ? "直接批准，不发群" : "批准节点访问"}
          </Button>
          <Button type="button" disabled={op.busy} onClick={() => void act("reject")}>拒绝</Button>
        </>}
        {current.canCancel && <Button type="button" variant="ghost" disabled={op.busy} onClick={() => void act("cancel")}>取消申请</Button>}
      </div>
      <FeedbackPopover label="节点申请反馈" items={op.feedback ? [{ id: "access", ...op.feedback }] : []} />
    </article>
  );
}

export function GroupAccessRequests({ projectId }: { projectId: string }) {
  const [open, setOpen] = useState(false);
  const list = useResource<{ requests: Access[] }>(`/api/node-access?projectId=${enc(projectId)}`, 5000, [`project:${projectId}`]);
  const records = list.data?.requests || [];
  const pending = records.filter(r => r.state === "pending").length;
  return <>
    <Button type="button" variant="icon" className="group-node-access"
      aria-label={pending ? `节点申请，${pending} 条待审批` : "节点申请"} title="节点申请" onClick={() => setOpen(true)}>
      <KeyRound size={16} />{!!pending && <i aria-hidden="true" />}
    </Button>
    {open && <SettingsDialog title="项目群 · 节点申请" onClose={() => setOpen(false)}>
      <section className="modal-form group-access-requests">
        {list.error ? <p role="alert">{list.error}</p> : !list.data ? <p>正在读取…</p>
          : !records.length ? <p>没有已发到项目群的申请。未发送的草稿只在交办人收件箱里显示。</p>
          : records.map(item => <AccessDecision key={item.id} item={item} refresh={list.refresh} />)}
      </section>
    </SettingsDialog>}
  </>;
}
