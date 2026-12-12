import { useRef, useState, type ComponentProps } from "react";
import { createRoot } from "react-dom/client";
import { ExecutionTeam } from "../src/ExecutionTeam";
import "../src/ui/theme.css";

type Session = ComponentProps<typeof ExecutionTeam>["session"];
const initial: Session = {
  sessionId: "root-session", events: [], facts: [],
  children: [
    { id: "research", label: "研究资料", mode: "continuable", activity: "running" },
    { id: "review", label: "检查实现", mode: "continuable", activity: "turn_completed" },
    { id: "interrupted", label: "核对结果", mode: "continuable", activity: "turn_ended" },
    { id: "unknown", label: "等待执行回执", mode: "continuable", activity: "unknown" },
    { id: "unavailable", label: "暂不可读取", mode: "external", activity: "unavailable" },
    { id: "future", label: "未知模式与状态", mode: "unknown", activity: "new-status" },
  ],
};

function Fixture() {
  const [session, setSession] = useState(initial);
  const [selected, setSelected] = useState("");
  const dialog = useRef<HTMLDialogElement>(null);
  const controls = <>
    <button onClick={() => setSession(initial)}>有成员</button>
    <button onClick={() => setSession({ ...initial, children: [] })}>空成员</button>
    <button onClick={() => setSession({ ...initial, children: initial.children?.map(child => ({ ...child, label: "很长的成员名称".repeat(20), activity: "unknown" })) })}>长名称</button>
    <button onClick={() => setSession({ ...initial, children: Array.from({ length: 35 }, (_, i) => ({ id: `member-${i}`, label: `成员 ${i}`, mode: "continuable", activity: "idle" })) })}>许多成员</button>
    <button onClick={() => dialog.current?.showModal()}>打开会话窗口</button>
  </>;
  return <div style={{ fontFamily: "system-ui, sans-serif", color: "#292a27", margin: 0, minHeight: "100dvh", background: "#fafaf7" }}>
    <header style={{ height: 48, display: "flex", alignItems: "center", justifyContent: "space-between", padding: "0 16px", borderBottom: "1px solid #e5e5df", background: "white" }}>
      <span>任务公开过程</span><ExecutionTeam session={session} onChild={setSelected}/>
    </header>
    <p style={{ padding: 16 }}>正在核对执行记录，查看成员不会改变已有输入。</p>
    <div style={{ display: "flex", flexWrap: "wrap", gap: 8, padding: 16 }}>{controls}</div>
    <input aria-label="当前输入" defaultValue="保留输入" style={{ margin: 16 }}/>
    <output aria-label="选中的会话">{selected}</output>
    <dialog ref={dialog} style={{ width: "min(560px,calc(100vw - 48px))", height: 500, padding: 12, border: "1px solid #e5e5df", borderRadius: 12 }}>
      <header style={{ display: "flex", justifyContent: "space-between" }}>
        <span>子会话过程</span><ExecutionTeam session={session} onChild={setSelected}/>
      </header>
      <button onClick={() => dialog.current?.close()}>关闭窗口</button>
    </dialog>
  </div>;
}

createRoot(document.getElementById("root")!).render(<Fixture/>);
