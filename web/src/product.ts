import { useRef, useState } from "react";
import type { components } from "../../api/client-types";
import { useLiveResource } from "./LiveUpdates";

export type Schema = components["schemas"];
export type Workspace = Schema["Workspace"];
export type Conversation = Schema["Conversation"];
export type Message = Schema["Message"];
export type ProductProject = Schema["Project"];
export type ProductTask = Omit<Schema["Task"], "runtime"> & {
  runtime?: RuntimeTask;
};
export type RuntimeTask = {
  id: string;
  sessionId?: string;
  nodeId?: string;
  title?: string;
  pause?: { state?: string; reason?: string; error?: string; at?: string };
  paused?: boolean;
  queue?: { state?: string; reason?: string; directory?: string };
  executionStop?: { state?: string; error?: string };
  execution?: { directory?: string };
  ended?: { by?: string; outcome?: string };
  planDecision?: { version?: number; decision?: string };
  plan?: {
    version: number;
    goal: string;
    scope?: string;
    steps?: string[];
    acceptance?: string[];
    approval?: unknown;
    completionTarget?: string;
    pullRequestTarget?: {
      repository: string;
      stage: string;
      baseBranch: string;
    };
    deliveryTargets?: { resourceId: string; kind: string }[];
    codeBase?: { sourceDirectory: string; commit: string };
  };
  report?: { state?: string; summary?: string };
  github?: { pull?: { number: number }; operations?: { kind: string; state: string }[] };
  completion?: {
    planVersion: number;
    acceptance: string[];
    evidence: { criterion: number; callIds: string[]; explanation: string }[];
    pull?: { repository: string; number: number; url: string; head: string; merged: boolean };
  };
  questions?: { id: string; question: string; answer?: { text: string } }[];
  delivery?: { error?: string };
};
export const enc = encodeURIComponent;
export const json = (method: string, body: unknown = {}) => ({
  method,
  body: JSON.stringify(body),
});
export const errorText = (error: unknown) =>
  error instanceof Error ? error.message : "操作失败，请重试";
// The message can be durable before the assistant accepts it, even on HTTP 202.
export function deliveryIssue(message: Pick<Message, "deliveryState" | "error">) {
  if (message.deliveryState === "failed") return `消息已保存，投递失败。${message.error || ""}`;
  if (message.deliveryState === "pending") return "消息已保存，正在等待投递回执。";
  return "";
}
export const dateText = (value?: string | number) =>
  value
    ? new Date(value).toLocaleString("zh-CN", {
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
      })
    : "";

// Read actual server snapshots. A failed read stays unknown; it never becomes an empty result.
export function useResource<T>(url: string | undefined, interval = 0, topics: string[] = []) {
  return useLiveResource<T>(url, undefined, interval > 0, topics);
}

export function useOperation() {
  const running = useRef(false);
  const [busy, setBusy] = useState(false),
    [feedback, setFeedback] = useState<{
      message: string;
      tone: "info" | "error";
    }>();
  const run = async <T>(
    operation: () => Promise<T>,
    success?: string,
  ): Promise<T | undefined> => {
    if (running.current) return;
    running.current = true;
    setBusy(true);
    setFeedback(undefined);
    try {
      const result = await operation();
      if (success) setFeedback({ message: success, tone: "info" });
      return result;
    } catch (e) {
      setFeedback({ message: errorText(e), tone: "error" });
      return undefined;
    } finally {
      running.current = false;
      setBusy(false);
    }
  };
  return {
    busy,
    feedback,
    run,
    clear: () => setFeedback(undefined),
    report: (message: string) => setFeedback({ message, tone: "error" }),
  };
}

export function taskStage(task: ProductTask) {
  const t = task.runtime;
  if (task.runtimeStatus === "unavailable") return "运行状态暂不可读取";
  if (!t && task.entry.startFailure) return "未被接手";
  if (!task.entry.start && !t) return "共同讨论";
  if (!t) return "等待交办回执";
  if (t.ended) {
    const label =
      t.ended.by === "human"
        ? "已终止"
        : t.ended.outcome === "completed"
          ? "已完成"
          : "已结束";
    return t.executionStop?.state === "stopped"
      ? label
      : `${label} · 执行收尾待核对`;
  }
  if (t.pause?.state)
    return (
      (
        {
          paused: "已暂停",
          stopping: "暂停收束中",
          unknown: "暂停结果待核对",
          responding: "暂停后答复中",
        } as Record<string, string>
      )[t.pause.state] || "暂停状态待核对"
    );
  if (t.queue?.reason === "ordinary_directory_busy") return "等待执行目录";
  if (t.delivery) return "投递待核对";
  if (t.plan && !t.plan.approval && t.planDecision?.decision !== "reject") return "等待方案批准";
  if (t.questions?.some((q) => !q.answer)) return "等待回答";
  if (t.planDecision?.decision === "reject") return "方案待修订";
  if (t.report?.state === "blocked") return "受阻";
  if (t.report?.state === "failed") return "执行失败";
  if (!t.plan) return "调查与规划";
  return "进行中";
}

export function stableId(key: string, signature: string) {
  try {
    const stored = JSON.parse(sessionStorage.getItem(key) || "null") as {
      signature: string;
      id: string;
    } | null;
    if (stored?.signature === signature) return stored.id;
    const id = crypto.randomUUID();
    sessionStorage.setItem(key, JSON.stringify({ signature, id }));
    return id;
  } catch {
    return crypto.randomUUID();
  }
}

export function completeOperation(key: string, id?: string) {
  try {
    if(id && JSON.parse(sessionStorage.getItem(key)||"null")?.id!==id)return false;
    sessionStorage.removeItem(key);
    return true;
  } catch {
    /* Optional storage. */
    return false;
  }
}

// Things waiting for this person. Shared by the sidebar badge, the page title
// and the inbox itself; all three read the same cached resource.
export function useInbox() {
  return useResource<{ notifications: Schema["Notification"][]; unavailableProjects: string[] }>("/api/inbox", 5000, ["inbox"]);
}
export function useUnreadCount() {
  return (useInbox().data?.notifications ?? []).filter(n => !n.read).length;
}
