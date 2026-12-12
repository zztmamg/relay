import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import type { Parent, Root, RootContent } from "mdast";
import { request } from "./api";

// Work on Markdown text nodes only. Examples in code and existing link
// labels stay literal, and an alias cannot inject new Markdown.
export function remarkWikiLinks() {
  function visit(parent: Parent) {
    parent.children = parent.children.flatMap((node): RootContent[] => {
      if (node.type !== "text") {
        if ("children" in node && node.type !== "link" && node.type !== "linkReference") visit(node);
        return [node];
      }
      const parts: RootContent[] = [];
      let offset = 0;
      for (const match of node.value.matchAll(/\[\[([^\[\]|\n]+)(?:\|([^\[\]\n]+))?\]\]/g)) {
        const name = match[1].trim();
        if (!name) continue;
        if (match.index > offset) parts.push({ type: "text", value: node.value.slice(offset, match.index) });
        const target = name.split("#")[0];
        const url = !target || target.endsWith(".md") || target.includes(":") ? name : target + ".md" + name.slice(target.length);
        parts.push({ type: "link", url, children: [{ type: "text", value: match[2]?.trim() || name }] });
        offset = match.index + match[0].length;
      }
      if (!offset) return [node];
      if (offset < node.value.length) parts.push({ type: "text", value: node.value.slice(offset) });
      return parts;
    });
  }
  return (root: Root) => visit(root);
}

export function wikiURL(projectId: string, path: string) {
  const params = new URLSearchParams({ view: "superagent", project: projectId, section: "wiki", wikiPage: path });
  const workspace = new URLSearchParams(location.search).get("workspace");
  if (workspace) params.set("workspace", workspace);
  return "?" + params;
}

function resolve(from: string, href: string) {
  let name: string;
  try {
    name = decodeURIComponent(href.split(/[?#]/)[0]);
  } catch {
    return;
  }
  if (!name || /[\\:\u0000-\u001f]/.test(name) || name.startsWith("/") || name.endsWith("/")) return;
  const parts = from.split("/").slice(0, -1);
  for (const part of name.split("/")) {
    if (part === "..") {
      if (!parts.length) return; // never clamp an outside source to this Wiki
      parts.pop();
    } else if (part && part !== ".") {
      if (part.startsWith(".")) return;
      parts.push(part);
    }
  }
  const path = parts.join("/");
  if (!path || !path.endsWith(".md") && parts.at(-1)?.includes(".")) return;
  return path.endsWith(".md") ? path : path + ".md";
}

type Scope = { projectId: string; pages?: Set<string>; load: (path: string) => void };
export const WikiScope = createContext<Scope | null>(null);

// A conversation may contain many citations. Only request the read-only
// catalogue when a relative link appears. A new, unknown citation can
// refer to a page created by the current task after the first list loaded.
export function ProjectWikiLinks({ projectId, children }: { projectId: string; children: ReactNode }) {
  const [pages, setPages] = useState<Set<string>>();
  const requested = useRef(new Set<string>());
  const pending = useRef(false);
  const load = useCallback((path: string) => {
    if (requested.current.has(path)) return;
    requested.current.add(path);
    if (pending.current || pages?.has(path)) return;
    pending.current = true;
    request<{ pages?: { path: string }[] }>(`/api/projects/${encodeURIComponent(projectId)}/wiki/pages?preview=true`)
      .then(result => setPages(new Set(result.pages?.map(page => page.path))))
      .catch(() => setPages(new Set()))
      .finally(() => { pending.current = false; });
  }, [projectId, pages]);
  return <WikiScope.Provider value={{ projectId, pages, load }}>{children}</WikiScope.Provider>;
}

type LinkProps = { children?: ReactNode; href?: string };
export function ConversationLink({ children, href = "" }: LinkProps) {
  const scope = useContext(WikiScope);
  const path = scope && resolve("", href);
  const load = path ? scope?.load : undefined;
  useEffect(() => { if (path) load?.(path); }, [load, path]);
  if (!scope) return <a href={href} target="_blank" rel="noopener noreferrer">{children}</a>;
  return <WikiLink projectId={scope.projectId} pages={scope.pages} href={href}>{children}</WikiLink>;
}

export function WikiLink({ projectId, pages, from = "", href = "", children, onOpen }: LinkProps & {
  projectId: string; pages?: Set<string>; from?: string; onOpen?: (path: string) => void;
}) {
  if (/^(https?:\/\/|mailto:)/i.test(href)) return <a href={href} target="_blank" rel="noopener noreferrer">{children}</a>;
  const path = resolve(from, href);
  // Reserve the same source text while resolving conversation links. A
  // successful lookup only changes whether the label is interactive.
  const locator = !from && path && path !== children ? <small className="wiki-locator">（{path}）</small> : null;
  if (path && pages?.has(path)) {
    return <><a href={wikiURL(projectId, path)} title={`项目 Wiki · ${path}`} onClick={e => {
      if (!onOpen || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
      e.preventDefault();
      onOpen(path);
    }}>{children}</a>{locator}</>;
  }
  if (path && !from) return <span className="wiki-source" title={pages ? "当前 Wiki 不可用或未收录，仅供定位" : "正在核对来源"}>{children}{locator}</span>;
  let source = href;
  try { source = decodeURIComponent(href); } catch { /* Keep malformed paths readable. */ }
  const reason = !path ? "仅供定位" : "当前 Wiki 未收录";
  return <span className="wiki-source" title={reason}>{children}<small>（{reason} · {source}）</small></span>;
}
