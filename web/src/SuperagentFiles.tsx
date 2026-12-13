import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { request } from "./api";
import { SettingsDialog } from "./Connections";
import { Button } from "./ui/Button";
import { FeedbackPopover } from "./ui/FeedbackPopover";

const ChangesPanel = lazy(() => import("./Changes").then(module => ({ default: module.ChangesPanel })));

type Entry = { name: string; path: string; type: string; size?: number; outside: boolean };
type FileView = { nodeId?: string; directory?: string; path: string; version?: string; size?: number; kind: string;
  entries?: Entry[]; nextOffset?: number | null; text?: string; message?: string; bytes?: string };

export function SuperagentFiles({ endpoint, onClose }: { endpoint: string; onClose: () => void }) {
  const task = /\/tasks\/[^/]+\/files$/.test(endpoint);
  const [view, setView] = useState<FileView>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [changes, setChanges] = useState(false);
  const operation = useRef<AbortController | undefined>(undefined);
  function url(path: string, extra: Record<string, string> = {}) { return `${endpoint}?${new URLSearchParams({ path, ...extra })}`; }
  async function open(path: string, offset = 0) {
    operation.current?.abort();
    const controller = operation.current = new AbortController();
    setBusy(true); setError(""); setNotice("");
    setChanges(false);
    try {
      const value = await request<FileView>(url(path, { offset: String(offset), ...(offset && view?.version ? { version: view.version } : {}) }), { signal: controller.signal });
      if (!controller.signal.aborted) setView(value);
    } catch (error) {
      if (!controller.signal.aborted) {
        setView(previous => previous?.kind === "unstarted" ? undefined : previous);
        setError(error instanceof Error ? error.message : "文件读取失败");
      }
    }
    finally { if (!controller.signal.aborted) setBusy(false); }
  }
  useEffect(() => { void open("."); return () => operation.current?.abort(); }, [endpoint]);
  async function download() {
    if (!view?.version || busy) return;
    const controller = operation.current = new AbortController();
    setBusy(true); setError(""); setNotice("");
    try {
      const chunks: BlobPart[] = [];
      let offset: number | null = 0;
      do {
        const page: FileView = await request<FileView>(url(view.path, { download: "true", offset: String(offset), version: view.version }), { signal: controller.signal });
        if (page.kind !== "download" || page.version !== view.version || typeof page.bytes !== "string") throw new Error("文件下载响应不完整");
        chunks.push(Uint8Array.from(atob(page.bytes), char => char.charCodeAt(0)));
        if (page.nextOffset != null && page.nextOffset <= offset) throw new Error("文件下载游标未前进");
        offset = page.nextOffset ?? null;
      } while (offset !== null);
      controller.signal.throwIfAborted();
      const object = URL.createObjectURL(new Blob(chunks));
      const link = document.createElement("a");
      link.href = object; link.download = view.path.split("/").at(-1) || "artifact"; link.click();
      setTimeout(() => URL.revokeObjectURL(object), 1000);
      setNotice("已读取完整文件并交给浏览器下载。");
    } catch (error) { if (!controller.signal.aborted) setError(error instanceof Error ? error.message : "下载失败"); }
    finally { if (!controller.signal.aborted) setBusy(false); }
  }
  const parent = view?.path.split("/").slice(0, -1).join("/") || ".";
  const location = task ? "任务执行目录" : "会话工作目录";
  return <SettingsDialog title={task ? "任务文件与产物" : "文件与产物"} onClose={onClose}>
    <div className="sa-files">
      <FeedbackPopover label="文件反馈" items={[
        ...(busy ? [{ id: "loading", message: "正在读取文件…", loading: true }] : []),
        ...(error ? [{ id: "error", message: error, tone: "error" as const }] : []),
        ...(notice ? [{ id: "notice", message: notice }] : []),
      ]}/>
      <div className="sa-files-location" title={view?.nodeId && view.directory ? `${view.nodeId} · ${view.directory}/${view.path}` : location}>
        {view?.nodeId ? `${view.nodeId} · ${view.path}` : location}
      </div>
      <div className="sa-files-actions">
        <Button onClick={() => void open(parent)} disabled={busy || !view || view.path === "."}>上级目录</Button>
        <Button onClick={() => void open(view?.path || ".")} disabled={busy}>重新读取</Button>
        <Button onClick={() => void download()} disabled={busy || view?.kind !== "file" || !view.version}>下载原文件</Button>
      </div>
      <div className="sa-files-content" data-changes={changes || undefined}>
        {!view ? error && <p>暂时无法读取文件，请稍后重新读取。</p>
          : view.kind === "unstarted" ? <p role="status">{view.message || "会话还没开始。发送第一条消息后，再来查看文件与产物。"}</p>
          : task && changes ? <Suspense fallback={<span role="status">正在加载差异视图…</span>}><ChangesPanel taskId={endpoint.split("/").at(-2)!}
          candidate="available" candidateLabel="当前固定提交" revision=""
          endpoint={`${endpoint.replace(/\/files$/, "/changes")}?${new URLSearchParams({ directory: view.path })}`}/></Suspense>
          : view?.kind === "directory" ? <ul>{view.entries?.map(entry => <li key={entry.path}>
          <Button disabled={busy || entry.outside || entry.type === "other"} onClick={() => void open(entry.path)}>
            {entry.name}{entry.type === "directory" ? "/" : ""}{entry.outside ? "（目录外链接）" : ""}
          </Button><span>{entry.size === undefined ? "" : `${entry.size} B`}</span>
        </li>)}</ul> : view?.text !== undefined ? <pre>{view.text}</pre> : <p>{view?.message || "选择文件查看内容。"}</p>}
      </div>
      <div className="sa-files-footer"><span title={view?.version}>{view?.version ? `版本 ${view.version}` : ""}</span>
        {task && <Button disabled={busy || view?.kind !== "directory"} onClick={() => setChanges(value => !value)}>{changes ? "返回文件" : "代码差异"}</Button>}
        <Button disabled={busy || changes || view?.kind !== "directory" || view.nextOffset == null} onClick={() => void open(view!.path, view!.nextOffset!)}>更多文件</Button>
      </div>
    </div>
  </SettingsDialog>;
}
