import { useState } from "react";
import { Check, X } from "lucide-react";
import { Button } from "./ui/Button";
import { hostChoices, useConnections, type Connections } from "./Connections";
import "./account.css";

export type SetupTarget = "providers" | "account" | "nodes";

// Project access never selects a machine for the personal assistant.
export function assistantSetup(config: Connections, actorId: string, owner: boolean) {
  const available = hostChoices(config, owner, actorId).filter(item => item.ready);
  const selected = config.work_node ?? (owner ? "local" : "");
  const ready = config.work_node_ready ?? available.some(node => node.id === selected);
  if (ready) return undefined;
  if (available.length) return {
    target: "account" as const, label: "选择工作节点",
    message: selected ? "当前工作节点不可用，请为个人助手重新选择节点。" : "请先为个人助手选择自己的工作节点。",
  };
  if (hostChoices(config, owner, actorId).length) return {
    target: "nodes" as const, label: "检查节点",
    message: "工作节点暂不可用。请检查接入状态和助手运行环境。",
  };
  return {
    target: "nodes" as const, label: "去节点",
    message: "个人助手需要你自己的节点。请先接入，再到“账号与成员”选择工作节点。",
  };
}

export function SetupGuide({ owner, actorId, projects, onOpen }: {
  owner: boolean; actorId: string; projects: number; onOpen: (view: SetupTarget | "projects") => void;
}) {
  const connections = useConnections();
  const storageKey = `relay-setup-closed:${actorId}`;
  const [closed, setClosed] = useState(() => { try { return localStorage.getItem(storageKey) === "1"; } catch { return false; } });
  if (closed || !connections.data || connections.error) return null;
  const models = (connections.data.providers ?? []).some(provider => (provider.models ?? []).length > 0);
  const work = assistantSetup(connections.data, actorId, owner);
  const steps = [
    owner
      ? { done: models, text: "配置模型：添加供应商并选择模型", action: () => onOpen("providers"), label: "去设置" }
      : { done: models, text: models ? "所有者已配置模型" : "请所有者先配置模型，助手才能回答。" },
    { done: !work, text: work?.message || "个人助手已选好工作节点", action: () => work && onOpen(work.target), label: work?.label },
    owner
      ? { done: projects > 0, text: "建立第一个项目", action: () => onOpen("projects"), label: "去项目" }
      : { done: projects > 0, text: projects > 0 ? "已加入项目" : "要参与项目，请所有者或项目管理员邀请你。" },
  ];
  if (steps.every(step => step.done)) return null;
  const close = () => { setClosed(true); try { localStorage.setItem(storageKey, "1"); } catch { /* shown again next time */ } };
  return (
    <aside className="setup-guide" aria-label="开始使用">
      <div className="setup-guide-head"><strong>开始使用 Relay</strong><Button type="button" variant="icon" aria-label="关闭开始使用提示" onClick={close}><X size={14} /></Button></div>
      <ol>
        {steps.map(step => (
          <li key={step.text} className={step.done ? "is-done" : ""}>
            <span className="setup-guide-mark" aria-hidden="true">{step.done && <Check size={12} />}</span>
            <span>{step.text}</span>
            {!step.done && step.action && <Button type="button" variant="secondary" onClick={step.action}>{step.label}</Button>}
          </li>
        ))}
      </ol>
    </aside>
  );
}
