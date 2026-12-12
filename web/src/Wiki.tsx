import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { BookOpen, History, Search, Settings2, Undo2, X } from "lucide-react";
import { Button } from "./ui/Button";
import { request } from "./api";
import { HostSelector, SettingsDialog, useHostNames } from "./Connections";
import "./wiki.css";

type Status = { enabled: boolean; nodeId?: string; directory?: string; canManage: boolean };
type Page = { path: string; size: number; modified: string };
type Hit = { path: string; line: number; snippet: string; matches: number };
type Change = { commit: string; author: string; at: string; subject: string; files?: string[] };
type View = { kind: "page"; path: string } | { kind: "history"; path?: string } | { kind: "change"; change: Change };

const text = (e: unknown, fallback: string) => (e instanceof Error ? e.message : fallback);
const when = (iso: string) => new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

// Obsidian links ([[Page]] and [[Page|label]]) become ordinary links so they
// can be followed here. Front matter is metadata, not part of the page.
function prepare(body: string) {
  return body
    .replace(/^---\n[\s\S]*?\n---\n/, "")
    .replace(/\[\[([^\]|#]+)(?:#[^\]|]*)?(?:\|([^\]]+))?\]\]/g, (_m, target: string, label?: string) => `[${label || target}](${encodeURI(target.trim())}.md)`);
}

// Where a link inside one page points, as a path from the Wiki's top.
function resolve(from: string, href: string) {
  if (/^[a-z][a-z0-9+.-]*:|^\/\/|^#/i.test(href)) return null;
  const parts = href.startsWith("/") ? [] : from.split("/").slice(0, -1);
  for (const part of decodeURI(href.split("#")[0]).split("/")) {
    if (part === "..") parts.pop();
    else if (part && part !== ".") parts.push(part);
  }
  const path = parts.join("/");
  return path.endsWith(".md") ? path : `${path}.md`;
}

function ConfigDialog({ base, status, defaultNode, onClose, onSaved }: { base: string; status: Status; defaultNode: string; onClose: () => void; onSaved: (s: Status) => void }) {
  const [nodeId, setNodeId] = useState(status.nodeId || defaultNode);
  const [directory, setDirectory] = useState(status.directory || "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function save(enabled: boolean) {
    setBusy(true);
    setError("");
    try {
      onSaved(await request<Status>(`${base}/config`, { method: "PUT", body: JSON.stringify({ enabled, nodeId, directory: directory.trim() }) }));
    } catch (e) {
      setError(text(e, "保存失败"));
      setBusy(false);
    }
  }
  return (
    <SettingsDialog title="Wiki 设置" onClose={onClose} busy={busy}>
      <form className="modal-form wiki-config" onSubmit={(e: FormEvent) => { e.preventDefault(); void save(true); }}>
        <p>Wiki 是节点上的一个 Markdown 目录，用 git 记录每次修改。你可以用 Obsidian 或任何编辑器直接打开它；任务助手在获批的任务里维护它。</p>
        <label>所在节点<HostSelector value={nodeId} onChange={setNodeId} /></label>
        <label>目录（节点上的绝对路径；不存在时会创建）
          <input value={directory} onChange={e => setDirectory(e.target.value)} placeholder="/srv/wiki/项目名" spellCheck={false} />
        </label>
        <p className="wiki-status is-error" role="alert">{error || " "}</p>
        <div className="settings-dialog-foot">
          {status.enabled && <Button type="button" variant="secondary" disabled={busy} onClick={() => void save(false)}>停用（保留文件）</Button>}
          <Button type="button" variant="secondary" disabled={busy} onClick={onClose}>取消</Button>
          <Button type="submit" variant="primary" disabled={busy || !directory.trim().startsWith("/")}>{busy ? "正在保存…" : status.enabled ? "保存" : "启用 Wiki"}</Button>
        </div>
      </form>
    </SettingsDialog>
  );
}

export function WikiPanel({ project }: { project: { id: string; name: string; node_id?: string } }) {
  const base = `/api/projects/${encodeURIComponent(project.id)}/wiki`;
  const hosts = useHostNames();
  const [status, setStatus] = useState<Status | null>(null);
  const [pages, setPages] = useState<Page[]>([]);
  const [view, setView] = useState<View>({ kind: "page", path: "index.md" });
  const [body, setBody] = useState("");
  const [changes, setChanges] = useState<Change[]>([]);
  const [query, setQuery] = useState("");
  const [hits, setHits] = useState<Hit[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const [config, setConfig] = useState(false);
  const [undo, setUndo] = useState<Change | null>(null);
  const [undoing, setUndoing] = useState(false);

  const loadPages = useCallback(async () => {
    const result = await request<{ pages?: Page[] }>(`${base}/pages`);
    setPages(result.pages || []);
  }, [base]);

  useEffect(() => {
    let live = true;
    setStatus(null);
    request<Status>(base).then(async s => {
      if (!live) return;
      setStatus(s);
      if (s.enabled) await loadPages();
    }).catch(e => { if (live) setError(text(e, "读取 Wiki 失败")); });
    return () => { live = false; };
  }, [base, loadPages]);

  // Load whatever the reading pane shows.
  useEffect(() => {
    if (!status?.enabled) return;
    let live = true;
    setLoading(true);
    setError("");
    const load = view.kind === "page"
      ? request<{ body?: string; truncated?: boolean }>(`${base}/page?path=${encodeURIComponent(view.path)}`).then(r => { if (live) { setBody(r.body || ""); setNote(r.truncated ? "这一页很长，只显示了开头部分。" : ""); } })
      : view.kind === "history"
        ? request<{ changes?: Change[] }>(`${base}/history${view.path ? `?path=${encodeURIComponent(view.path)}` : ""}`).then(r => { if (live) { setChanges(r.changes || []); setNote(""); } })
        : request<{ body?: string; truncated?: boolean }>(`${base}/change?commit=${view.change.commit}`).then(r => { if (live) { setBody(r.body || ""); setNote(r.truncated ? "这次修改很大，只显示了开头部分。" : ""); } });
    load.catch(e => { if (live) { setBody(""); setChanges([]); setError(text(e, "读取失败")); } }).finally(() => { if (live) setLoading(false); });
    return () => { live = false; };
  }, [base, status?.enabled, view]);

  async function search(e: FormEvent) {
    e.preventDefault();
    if (!query.trim()) return setHits(null);
    setError("");
    try {
      setHits((await request<{ hits?: Hit[] }>(`${base}/search?query=${encodeURIComponent(query.trim())}`)).hits || []);
    } catch (e) {
      setError(text(e, "查找失败"));
    }
  }

  async function confirmUndo() {
    if (!undo) return;
    setUndoing(true);
    setError("");
    try {
      await request(`${base}/revert`, { method: "POST", body: JSON.stringify({ commit: undo.commit }) });
      setUndo(null);
      await loadPages();
      setView({ kind: "history" });
      setNote("已撤销。撤销本身也记在修改记录里，可以再撤销回来。");
    } catch (e) {
      setUndo(null);
      setError(text(e, "撤销失败"));
    } finally {
      setUndoing(false);
    }
  }

  // Pages grouped by their top-level folder, index first.
  const groups = useMemo(() => {
    const out = new Map<string, Page[]>();
    for (const page of pages) {
      const folder = page.path.includes("/") ? page.path.slice(0, page.path.indexOf("/")) : "";
      out.set(folder, [...(out.get(folder) || []), page]);
    }
    return [...out.entries()].sort(([a], [b]) => (a === "" ? -1 : b === "" ? 1 : a.localeCompare(b)));
  }, [pages]);
  const folderName = (folder: string) => ({ "": "页面", inbox: "待整理的笔记", formal: "正式资料" })[folder] || folder;

  if (!status) return <section className="wiki-panel"><p className="wiki-status" role="status">{error || "正在读取 Wiki…"}</p></section>;

  if (!status.enabled)
    return (
      <section className="wiki-panel">
        <div className="wiki-empty">
          <BookOpen size={26} />
          <strong>这个项目还没有启用 Wiki</strong>
          <p>Wiki 记录项目里长期有效的事实和决定：为什么这样做、环境怎么搭、有哪些约定和坑。任务助手在工作前会先查它，完成后把新的结论写回去。</p>
          {status.canManage
            ? <Button type="button" variant="primary" onClick={() => setConfig(true)}>启用 Wiki</Button>
            : <p>需要项目所有者或管理员来启用。</p>}
        </div>
        {config && <ConfigDialog base={base} status={status} defaultNode={project.node_id || "local"} onClose={() => setConfig(false)} onSaved={s => { setStatus(s); setConfig(false); if (s.enabled) void loadPages(); }} />}
      </section>
    );

  const current = view.kind === "page" ? view.path : view.kind === "history" ? view.path : undefined;
  return (
    <section className="wiki-panel">
      <header className="wiki-head">
        <div>
          <h3>Wiki</h3>
          <span className="wiki-where" title={status.directory}>{hosts[status.nodeId || "local"] || status.nodeId} · {status.directory}</span>
        </div>
        <div className="wiki-head-actions">
          <Button type="button" variant="secondary" aria-pressed={view.kind === "history" && !view.path} onClick={() => setView({ kind: "history" })}><History size={14} />全部修改记录</Button>
          {status.canManage && <Button type="button" className="icon-button" aria-label="Wiki 设置" title="Wiki 设置" onClick={() => setConfig(true)}><Settings2 size={15} /></Button>}
        </div>
      </header>
      {/* Fixed-height line: messages appear and clear without moving the panes. */}
      <p className={`wiki-status${error ? " is-error" : ""}`} role={error ? "alert" : "status"}>{error || note || (loading ? "正在读取…" : " ")}</p>
      <div className="wiki-layout">
        <nav className="wiki-nav" aria-label="Wiki 页面">
          <form className="wiki-search" role="search" onSubmit={search}>
            <Search size={14} />
            <input value={query} onChange={e => { setQuery(e.target.value); if (!e.target.value) setHits(null); }} placeholder="查找页面内容" aria-label="查找页面内容" />
            {hits && <Button type="button" className="icon-button" aria-label="清除查找" onClick={() => { setQuery(""); setHits(null); }}><X size={13} /></Button>}
          </form>
          {hits ? (
            <ul className="wiki-list">
              {hits.length === 0 && <li className="wiki-none">没有找到包含这些词的页面。</li>}
              {hits.map(hit => (
                <li key={hit.path}>
                  <Button type="button" className="wiki-item" data-selected={current === hit.path} onClick={() => setView({ kind: "page", path: hit.path })}>
                    <span>{hit.path}</span>
                    <small>{hit.snippet}</small>
                  </Button>
                </li>
              ))}
            </ul>
          ) : (
            groups.map(([folder, list]) => (
              <div key={folder}>
                <h4>{folderName(folder)}</h4>
                <ul className="wiki-list">
                  {list.map(page => (
                    <li key={page.path}>
                      <Button type="button" className="wiki-item" data-selected={current === page.path} onClick={() => setView({ kind: "page", path: page.path })}>
                        <span>{folder ? page.path.slice(folder.length + 1) : page.path}</span>
                      </Button>
                    </li>
                  ))}
                </ul>
              </div>
            ))
          )}
        </nav>
        <article className="wiki-reader" aria-busy={loading}>
          {view.kind === "page" && (
            <>
              <header className="wiki-reader-head">
                <code>{view.path}</code>
                <Button type="button" variant="secondary" onClick={() => setView({ kind: "history", path: view.path })}><History size={14} />这一页的修改记录</Button>
              </header>
              <div className="wiki-markdown">
                <ReactMarkdown remarkPlugins={[remarkGfm]} components={{
                  a: ({ children, href = "" }) => {
                    const target = resolve(view.path, href);
                    return target
                      ? <a href={`#${target}`} onClick={e => { e.preventDefault(); setView({ kind: "page", path: target }); }}>{children}</a>
                      : <a href={href} target="_blank" rel="noopener noreferrer">{children}</a>;
                  },
                  img: ({ alt }) => <span className="wiki-image">[图片：{alt || "未命名"}]</span>,
                }}>{prepare(body)}</ReactMarkdown>
              </div>
            </>
          )}
          {view.kind === "history" && (
            <>
              <header className="wiki-reader-head">
                <code>{view.path ? `${view.path} 的修改记录` : "全部修改记录"}</code>
                {view.path && <Button type="button" variant="secondary" onClick={() => setView({ kind: "page", path: view.path! })}>回到页面</Button>}
              </header>
              <ul className="wiki-changes">
                {!loading && changes.length === 0 && <li className="wiki-none">还没有修改记录。</li>}
                {changes.map(change => (
                  <li key={change.commit}>
                    <Button type="button" className="wiki-change" onClick={() => setView({ kind: "change", change })}>
                      <strong>{change.subject}</strong>
                      <small>{change.author} · {when(change.at)}{change.files?.length ? ` · ${change.files.slice(0, 3).join("、")}${change.files.length > 3 ? ` 等 ${change.files.length} 个文件` : ""}` : ""}</small>
                    </Button>
                  </li>
                ))}
              </ul>
            </>
          )}
          {view.kind === "change" && (
            <>
              <header className="wiki-reader-head">
                <code>{view.change.subject}</code>
                <span className="wiki-head-actions">
                  <Button type="button" variant="secondary" onClick={() => setView({ kind: "history" })}>回到修改记录</Button>
                  {status.canManage && <Button type="button" variant="danger" onClick={() => setUndo(view.change)}><Undo2 size={14} />撤销这次修改</Button>}
                </span>
              </header>
              <pre className="wiki-diff">
                {body.split("\n").map((line, i) => (
                  <span key={i} className={line.startsWith("+") && !line.startsWith("+++") ? "is-added" : line.startsWith("-") && !line.startsWith("---") ? "is-removed" : line.startsWith("@@") ? "is-hunk" : ""}>{line}{"\n"}</span>
                ))}
              </pre>
            </>
          )}
        </article>
      </div>
      {config && <ConfigDialog base={base} status={status} defaultNode={project.node_id || "local"} onClose={() => setConfig(false)} onSaved={s => { setStatus(s); setConfig(false); if (s.enabled) void loadPages(); }} />}
      {undo && (
        <SettingsDialog title="撤销这次修改" onClose={() => setUndo(null)} busy={undoing}>
          <div className="settings-dialog-body">
            <p>撤销“{undo.subject}”（{undo.author}，{when(undo.at)}）？</p>
            <p>撤销会作为一次新的修改记下来，原来的记录不会消失。如果同一处之后又被改过，撤销会失败，需要在节点上手工处理。</p>
          </div>
          <div className="settings-dialog-foot">
            <Button type="button" variant="secondary" disabled={undoing} onClick={() => setUndo(null)}>取消</Button>
            <Button type="button" variant="danger" disabled={undoing} onClick={() => void confirmUndo()}>{undoing ? "正在撤销…" : "撤销"}</Button>
          </div>
        </SettingsDialog>
      )}
    </section>
  );
}
