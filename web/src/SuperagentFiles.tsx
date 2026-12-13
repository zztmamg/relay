import { type CSSProperties, lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from "react";
import { request } from "./api";
import { ArrowUp, ChevronRight, Download, FileText, Folder, FolderOpen, GitCompare, RefreshCw, X } from "lucide-react";
import "./SuperagentFiles.css";
import { Button } from "./ui/Button";
import { FeedbackPopover } from "./ui/FeedbackPopover";

const ChangesPanel = lazy(() => import("./Changes").then(module => ({ default: module.ChangesPanel })));

type Entry = { name: string; path: string; type: string; size?: number; outside: boolean };
type FileView = { nodeId?: string; directory?: string; path: string; version?: string; size?: number; kind: string;
  entries?: Entry[]; nextOffset?: number | null; text?: string; message?: string; bytes?: string };

const MIN_WIDTH = 340;
const CHAT_WIDTH = 480;

// Keep the native dialog mounted only until its own slide finishes. A second
// toggle can reverse the transition without losing the preview or focus.
export function useFilePanel() {
  const [state, setState] = useState<"open" | "closing" | "closed">("closed");
  const ref = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    if (state !== "closing") return;
    const animations = ref.current?.getAnimations() ?? [];
    if (!animations.length) { setState("closed"); return; }
    let active = true;
    void Promise.allSettled(animations.map(animation => animation.finished)).then(() => {
      if (active) setState("closed");
    });
    return () => { active = false; };
  }, [state]);
  return {
    ref, mounted: state !== "closed", open: state === "open",
    toggle: () => setState(current => current === "open" ? "closing" : "open"),
    close: () => setState(current => current === "open" ? "closing" : current),
    reset: () => setState("closed"),
  };
}

export function SuperagentFiles({ id, endpoint, panelState }: {
  id: string; endpoint: string; panelState: ReturnType<typeof useFilePanel>;
}) {
  const { ref: panel, open: expanded, close: onClose } = panelState;
  const [preferred, setPreferred] = useState(420);
  const [maximum, setMaximum] = useState(680);
  const width = Math.min(preferred, maximum);
  const drag = useRef<{ x: number; width: number } | null>(null);
  const resize = (value: number) => setPreferred(Math.min(maximum, Math.max(MIN_WIDTH, value)));
  useLayoutEffect(() => {
    const dialog = panel.current!;
    const host = dialog.parentElement!;
    const opener = document.activeElement;
    const layout = () => {
      // Measure the available work area, including changes to the left sidebar.
      const available = host.clientWidth - CHAT_WIDTH;
      const compact = available < MIN_WIDTH;
      setMaximum(Math.max(MIN_WIDTH, available));
      if (dialog.open && dialog.matches(":modal") === compact) return;
      if (dialog.open) dialog.close();
      if (compact) dialog.showModal();
      else dialog.show();
    };
    layout();
    const observer = new ResizeObserver(layout);
    observer.observe(host);
    return () => {
      observer.disconnect();
      const restore = dialog.contains(document.activeElement) || document.activeElement === document.body;
      dialog.close();
      if (restore && opener instanceof HTMLElement) opener.focus({ preventScroll: true });
    };
  }, []);
  useEffect(() => {
    const escape = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || document.querySelector("dialog:modal")) return;
      onClose();
    };
    window.addEventListener("keydown", escape);
    return () => window.removeEventListener("keydown", escape);
  }, [onClose]);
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
      if (!controller.signal.aborted) {
        setView(previous => offset && previous?.path === value.path && previous.version === value.version
          ? { ...value, entries: [...(previous.entries || []), ...(value.entries || [])] } : value);
      }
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
  const title = task ? "任务文件与产物" : "文件与产物";
  const path = view && view.path !== "." ? view.path : "";
  const label = path || location;
  const canDownload = view?.kind === "file" && !!view.version;
  return <dialog id={id} ref={panel} className="sa-files" aria-label={title} data-closing={!expanded || undefined}
    style={{ "--file-width": width + "px" } as CSSProperties}
    onCancel={event => { event.preventDefault(); onClose(); }}
    onClick={event => {
      if (event.target === event.currentTarget && event.clientX < event.currentTarget.getBoundingClientRect().left) onClose();
    }}>
    <header className="sa-files-header">
      <FolderOpen size={17} aria-hidden="true" />
      <h2>{title}</h2>
      <FeedbackPopover label="文件反馈" side="bottom" items={[
        ...(error ? [{ id: "error", message: error, tone: "error" as const }] : []),
        ...(notice ? [{ id: "notice", message: notice }] : []),
      ]}/>
      <Button variant="icon" aria-label="关闭文件面板" title="关闭文件面板 (Esc)" onClick={onClose}><X size={18} /></Button>
    </header>
    <div className="sa-files-actions">
      <Button variant="icon" aria-label="上级目录" title="上级目录" onClick={() => void open(parent)} disabled={busy || !path}><ArrowUp size={16} /></Button>
      <span className="sa-files-location" title={view?.directory ? [view.nodeId, view.directory, path].filter(Boolean).join(" · ") : location}>{label}</span>
      <Button variant="icon" aria-label="重新读取" title="重新读取" onClick={() => void open(view?.path || ".")} disabled={busy}><RefreshCw size={15} className={busy ? "spin" : undefined} /></Button>
      <Button variant="icon" aria-label="下载原文件" title="下载原文件" onClick={() => void download()} disabled={busy || !canDownload}><Download size={16} /></Button>
    </div>
    <div key={path} className="sa-files-content" data-changes={changes || undefined} aria-busy={busy}>
      {!view ? error && <p>暂时无法读取文件，请稍后重新读取。</p>
        : view.kind === "unstarted" ? <p role="status">{view.message || "会话还没开始。发送第一条消息后，再来查看文件与产物。"}</p>
        : task && changes ? <Suspense fallback={<span role="status">正在加载差异视图…</span>}><ChangesPanel taskId={endpoint.split("/").at(-2)!}
          candidate="available" candidateLabel="当前固定提交" revision=""
          endpoint={`${endpoint.replace(/\/files$/, "/changes")}?${new URLSearchParams({ directory: view.path })}`}/></Suspense>
        : view.kind === "directory" ? view.entries?.length ? <ul>{view.entries.map(entry => {
          const folder = entry.type === "directory";
          return <li key={entry.path}>
            <Button variant="ghost" disabled={busy || entry.outside || entry.type === "other"} onClick={() => void open(entry.path)}
              title={entry.name} aria-label={entry.name + (entry.outside ? "（目录外链接）" : "")}>
              {folder ? <Folder size={16} /> : <FileText size={16} />}
              <span>{entry.name}{entry.outside && "（目录外链接）"}</span>
              {folder ? <ChevronRight size={14} /> : entry.size !== undefined && <small>{entry.size.toLocaleString()} B</small>}
            </Button>
          </li>;
        })}</ul> : <p>这个目录是空的。</p>
        : view.text !== undefined ? <pre>{view.text}</pre> : <p>{view.message || "选择文件查看内容。"}</p>}
    </div>
    <footer className="sa-files-footer">
      <span role="status" title={view?.version}>{busy ? "正在读取…" : view?.kind === "directory"
        ? `${view.entries?.length ?? 0} 项${view.nextOffset != null ? "，还有更多" : ""}`
        : view?.size !== undefined ? `${view.size.toLocaleString()} B` : ""}</span>
      {task && <Button variant="ghost" disabled={busy || view?.kind !== "directory"} onClick={() => setChanges(value => !value)}><GitCompare size={15}/>{changes ? "返回文件" : "代码差异"}</Button>}
      {view?.nextOffset != null && view.kind === "directory" && <Button variant="ghost" disabled={busy || changes} onClick={() => void open(view.path, view.nextOffset!)}>更多文件</Button>}
    </footer>
    <div className="sa-files-divider" role="separator" tabIndex={0} aria-label="调整文件面板宽度" aria-orientation="vertical"
      aria-valuemin={MIN_WIDTH} aria-valuemax={maximum} aria-valuenow={width}
      onPointerDown={event => {
        if (event.button !== 0) return;
        event.currentTarget.setPointerCapture(event.pointerId);
        drag.current = { x: event.clientX, width };
      }}
      onPointerMove={event => { if (expanded && drag.current) resize(drag.current.width + drag.current.x - event.clientX); }}
      onLostPointerCapture={() => { drag.current = null; }}
      onDoubleClick={() => setPreferred(420)}
      onKeyDown={event => {
        if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
        event.preventDefault();
        resize(width + (event.key === "ArrowLeft" ? 24 : -24));
      }} />
  </dialog>;
}
