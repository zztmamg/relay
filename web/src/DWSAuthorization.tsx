import { ExternalLink } from "lucide-react";
import { useEffect, useRef } from "react";
import { request } from "./api";
import { json, useOperation, useResource } from "./product";
import { Button } from "./ui/Button";
import { DisclosureSummary } from "./ui/DisclosureSummary";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import "./DWSAuthorization.css";

type AuthJob = {
  id: string;
  state: string;
  can_start: boolean;
  flow?: string;
  url?: string;
  expires_at?: string;
  corp_id?: string;
  user_id?: string;
  user_name?: string;
  error?: string;
};
const labels: Record<string, string> = {
  idle: "尚未授权", waiting: "等待网页授权", processing: "正在处理", success: "已完成网页授权",
  failed: "授权失败", expired: "授权已过期", cancelled: "已取消",
};
const endpoint = "/api/connections/dingtalk/dws-auth";

export function DWSAuthorization({ owner, onAuthorized, profileConfigured }: {
  owner: boolean;
  onAuthorized: (profile: string) => void;
  profileConfigured: boolean;
}) {
  const applied = useRef("");
  const auth = useResource<AuthJob>(owner ? endpoint : undefined);
  const job = auth.data;
  const op = useOperation();
  const active = job?.state === "waiting" || job?.state === "processing";
  const localBrowser = ["localhost", "127.0.0.1", "[::1]"].includes(window.location.hostname);
  const local = localBrowser && job?.can_start === true;
  const expired = active && !!job?.expires_at && Date.parse(job.expires_at) <= Date.now();
  const legacy = active && job?.flow !== "browser";

  useEffect(() => {
    if (!active || op.busy || auth.error || auth.loading) return;
    const timer = window.setTimeout(auth.refresh, 2000);
    return () => clearTimeout(timer);
  }, [active, job, op.busy, auth.error, auth.loading, auth.refresh]);
  useEffect(() => {
    if (job?.state === "success" && job.corp_id && job.user_id && applied.current !== job.id) {
      applied.current = job.id;
      onAuthorized(`${job.corp_id}:${job.user_id}`);
    }
  }, [job, onAuthorized]);

  if (!owner) return null;
  const act = async (cancel = false) => {
    const next = await op.run(() => request<AuthJob>(endpoint + (cancel ? "/cancel" : ""),
      json("POST", cancel ? { id: job?.id } : {})));
    if (next) auth.replace(next);
  };
  const status = auth.error ? "暂时无法读取授权状态" : !job ? "正在读取授权状态…"
    : legacy ? "旧设备码授权，请在本机取消后重新连接" : expired ? labels.expired
    : job.state === "idle" && profileConfigured ? "已保存授权账号，可在下方检查有效性"
    : labels[job.state] || "状态待核对";
  const message = op.feedback?.message || auth.error || job?.error;
  return <section className="im-feedback dws-authorization" id="dingtalk-authorization">
    <h3>群管理授权（DWS，可选）</h3>
    <p>机器人私聊和已绑定群的消息收发无需 DWS。绑定已有群、建群和查询成员时才需要钉钉官方 CLI 授权。</p>
    <p className="dws-instructions">{!localBrowser || job?.can_start === false
      ? "当前为远程访问。请在运行 Relay 的电脑上，用 localhost 或 127.0.0.1 打开工作台，进入「设置 → IM」完成网页授权。"
      : "在运行 Relay 的电脑上安装 DWS，保存应用配置后点击「连接 DWS」，再打开授权网页。授权回调需在该电脑上完成。"}</p>
    <p className="dws-status" role="status">{status}
      {job?.state === "success" && ` · ${job.user_name || job.user_id}（${job.corp_id}）`}
      {active && !expired && !legacy && job?.expires_at && ` · 有效期至 ${new Date(job.expires_at).toLocaleTimeString()}`}
    </p>
    <div className="dws-actions">
      {local && (active && !expired && !legacy && job?.url
        ? <a className="button primary" href={job.url} target="_blank" rel="noreferrer">打开授权网页</a>
        : <Button type="button" variant="primary" disabled={op.busy || active || !!auth.error} onClick={() => void act()}>
            {active ? "等待授权" : job?.state === "success" ? "重新授权" : "连接 DWS"}
          </Button>)}
      {local && active && !auth.error
        ? <Button type="button" disabled={op.busy} onClick={() => void act(true)}>取消</Button>
        : <Button type="button" aria-label="刷新授权状态" disabled={op.busy || auth.loading} onClick={() => { op.clear(); auth.refresh(); }}>刷新状态</Button>}
      <FeedbackPopover label="群管理授权反馈" items={message ? [{ id: "auth", message, tone: "error" }] : []} />
    </div>
    <details>
      <DisclosureSummary>官方授权说明</DisclosureSummary>
      <p>若官方页面提示组织未开放 CLI 访问，请按页面申请开通。</p>
      <a className="action-link" href="https://open.dingtalk.com/document/development/dingtalk-dws-cli-install-guide" target="_blank" rel="noreferrer">
        钉钉 DWS 官方文档 <ExternalLink size={14} aria-hidden="true" />
      </a>
    </details>
  </section>;
}
