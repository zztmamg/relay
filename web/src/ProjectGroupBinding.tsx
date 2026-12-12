import { useState } from "react";
import { request } from "./api";
import { SettingsDialog } from "./Connections";
import { enc, json, useOperation, useResource } from "./product";
import { AppLink } from "./ui/AppLink";
import { Button } from "./ui/Button";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import "./ProjectGroupBinding.css";

type Binding = {
  configured: boolean;
  profile_configured: boolean;
} & (
  | { bound: false }
  | { bound: true; conversation_id: string; created_at: string; current_application: boolean }
);

export function ProjectGroupBinding({ projectId, projectName, platformOwner }: {
  projectId: string;
  projectName: string;
  platformOwner: boolean;
}) {
  const url = `/api/connections/dingtalk/project-group?project_id=${enc(projectId)}`;
  const group = useResource<Binding>(platformOwner ? url : undefined, 10000, [`project:${projectId}`]);
  const op = useOperation();
  // Preserve the record that the owner actually reviewed, including its version.
  const [review, setReview] = useState<Binding>();
  const [conversation, setConversation] = useState("");
  const status = !platformOwner ? "由平台所有者管理" : group.error ? "暂时无法读取绑定"
    : !group.data ? "正在读取…" : group.data.bound
      ? `已绑定${!group.data.current_application ? "其他应用" : !group.data.configured ? "（机器人已停用）" : ""} · ${group.data.conversation_id}`
      : "未绑定";
  const close = () => { setReview(undefined); op.clear(); group.refresh(); };
  const submit = async () => {
    if (!review) return;
    const body = review.bound
      ? { action: "unbind", conversation_id: review.conversation_id, created_at: review.created_at }
      : { action: "bind", conversation_id: conversation.trim() };
    const next = await op.run(() => request<Binding>(url, json("POST", body)),
      review.bound ? "已解除群绑定，项目历史保留。" : "已核验并绑定项目群。");
    if (next) {
      group.replace(next);
      setConversation("");
      setReview(undefined);
    }
  };

  return <section className="product-form project-group-binding" aria-label="钉钉项目群">
    <div>
      <h3>钉钉项目群</h3>
      <p role="status" title={status}>{status}</p>
    </div>
    {platformOwner && <Button type="button" disabled={!group.data && !group.error}
      onClick={() => { if (group.error) group.refresh(); else { op.clear(); setReview(group.data); } }}>
      {group.error ? "重新读取" : group.data?.bound ? "查看与解绑" : "绑定已有群"}
    </Button>}
    {review && <SettingsDialog title={review.bound ? "管理钉钉项目群" : "绑定已有钉钉群"} onClose={close} busy={op.busy}>
      <form onSubmit={e => { e.preventDefault(); if (!review.bound && review.configured && review.profile_configured && conversation.trim()) void submit(); }}>
        <div className="settings-dialog-body">
          <div className="connection-fields">
            <strong>项目「{projectName}」</strong>
            {review.bound ? <>
              <label>已绑定的群 ID<input readOnly value={review.conversation_id} /></label>
              {!review.current_application && <p>该群属于此前配置的钉钉应用。</p>}
              <p>解绑后，这个群不再作为项目入口。保留项目历史、钉钉群和机器人。</p>
            </> : !review.configured || !review.profile_configured ? <>
              <p>{!review.configured ? "请先在「设置 → IM」保存并启用钉钉机器人。" : "请先在运行 Relay 的电脑上通过 localhost 打开「设置 → IM」，完成 DWS 网页授权。"}</p>
              <p>确认授权账号和机器人都在目标群后，返回此处绑定。</p>
              <AppLink className="action-link" href="/?view=settings&section=im">查看 IM 设置</AppLink>
            </> : <>
              <p>绑定后，该群可作为此项目的消息入口。请确认群成员适合接收项目通知。</p>
              <label>钉钉群 ID（openConversationId）
                <input value={conversation} disabled={op.busy} maxLength={512} autoComplete="off"
                  onChange={event => { op.clear(); setConversation(event.target.value); }} />
              </label>
              <p>向群管理员索取开放会话 ID，或从钉钉群消息回调中获取。核验时仅读取群成员和授权身份，不建群、不加人、不发消息。</p>
            </>}
          </div>
        </div>
        <div className="settings-dialog-foot">
          <Button type="button" disabled={op.busy} onClick={close}>关闭</Button>
          {review.bound ? <Button type="button" variant="danger" disabled={op.busy} onClick={() => void submit()}>确认解绑</Button>
            : review.configured && review.profile_configured && <Button type="submit" variant="primary" disabled={op.busy || !conversation.trim()}>核验并绑定</Button>}
          <FeedbackPopover label="群绑定反馈" items={op.busy
            ? [{ id: "progress", message: review.bound ? "正在解绑…" : "正在核验授权账号和机器人是否在群中…", loading: true }]
            : op.feedback ? [{ id: "action", ...op.feedback }] : []} />
        </div>
      </form>
    </SettingsDialog>}
    {!review && <FeedbackPopover label="钉钉项目群反馈" items={op.feedback ? [{ id: "saved", ...op.feedback }] : []} />}
  </section>;
}
