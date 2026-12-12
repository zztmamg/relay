import { useState } from "react";
import { Check, X } from "lucide-react";
import { Button } from "./ui/Button";
import { useResource } from "./product";
import "./account.css";

type Connections = { providers?: { models?: unknown[] }[]; nodes?: unknown[]; local_node_visible?: boolean };

// What a new person needs before Relay can do anything for them. It floats
// above the page instead of sitting in it, and disappears once every step is
// done or the person closes it.
export function SetupGuide({ owner, projects, onOpen }: { owner: boolean; projects: number; onOpen: (view: "settings" | "nodes" | "projects") => void }) {
  const connections = useResource<Connections>("/api/connections", 0, ["connections", "nodes"]);
  const [closed, setClosed] = useState(() => { try { return localStorage.getItem("relay-setup-closed") === "1"; } catch { return false; } });
  if (closed || !connections.data) return null;
  const models = (connections.data.providers ?? []).some(provider => (provider.models ?? []).length > 0);
  const nodes = (connections.data.nodes ?? []).length > 0 || !!connections.data.local_node_visible;
  const steps = owner
    ? [
        { done: models, text: "配置模型：添加一个供应商并选择模型", action: () => onOpen("settings"), label: "去设置" },
        { done: nodes, text: "准备执行位置：接入一台节点，或使用控制主机", action: () => onOpen("nodes"), label: "去节点" },
        { done: projects > 0, text: "建立第一个项目", action: () => onOpen("projects"), label: "去项目" },
      ]
    : [
        { done: models, text: "模型由所有者配置" + (models ? "" : "；目前还没有配置，助手暂时无法回答") },
        { done: nodes, text: "准备执行位置：接入你自己的节点，或使用项目共享的节点", action: () => onOpen("nodes"), label: "去节点" },
        { done: projects > 0, text: "加入项目：请所有者或项目管理员把你加入项目" },
      ];
  if (steps.every(step => step.done)) return null;
  const close = () => { setClosed(true); try { localStorage.setItem("relay-setup-closed", "1"); } catch { /* shown again next time */ } };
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
