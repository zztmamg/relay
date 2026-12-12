import { useContext, useEffect, useState, isValidElement, Children, type ReactNode } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { Check, Copy } from "lucide-react";
import { Button } from "./ui/Button";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { mentionRanges } from "./mentions";
import { ConversationLink, remarkWikiLinks, WikiScope } from "./WikiLinks";

export function CopyText({ text, label = "复制" }: { text: string; label?: string }) {
  const [status, setStatus] = useState("");
  return <span className="copy-text-wrap"><Button type="button" className="copy-text" title={status || label} aria-label={status || label} onClick={() => { void navigator.clipboard.writeText(text).then(() => setStatus("已复制")).catch(() => setStatus("复制失败")); }}>{status === "已复制" ? <Check size={13}/> : <Copy size={13}/>}<span>{label}</span></Button><FeedbackPopover label="复制结果" items={status === "复制失败" ? [{ id: "copy", message: "复制失败，可展开并手动选择文字复制。", tone: "error" }] : []}/></span>;
}
export function MarkdownMessage({ text, mentions = [] }: { text: string; mentions?: string[] }) {
  const inProject = !!useContext(WikiScope);
  const highlight = (children: ReactNode) => Children.map(children, child => {
    if (typeof child !== "string" || !mentions.length) return child;
    const ranges = mentionRanges(child, mentions), parts: ReactNode[] = [];
    let offset = 0;
    for (const range of ranges) { parts.push(child.slice(offset, range.start), <span className="inline-mention" key={range.start}>{child.slice(range.start, range.end)}</span>); offset = range.end; }
    parts.push(child.slice(offset)); return parts;
  });
  return <div className="markdown-message"><ReactMarkdown remarkPlugins={inProject ? [remarkGfm, remarkWikiLinks] : [remarkGfm]} components={{
    p: ({ children }) => <p>{highlight(children)}</p>,
    li: ({ children }) => <li>{highlight(children)}</li>,
    pre: ({ children }) => {
      const props = isValidElement<{ children?: ReactNode; className?: string }>(children) ? children.props : {};
      const code = String(props.children || "").replace(/\n$/, "");
      return <div className="message-code"><div className="code-toolbar"><span>{props.className?.replace("language-", "") || "代码"}</span><CopyText text={code} label="复制代码"/></div><pre>{children}</pre></div>;
    },
    a: ConversationLink,
    img: ({ alt, src }) => <img src={src} alt={alt || "图片"} loading="lazy" style={{maxWidth:"100%",maxHeight:440}}/>,
  }}>{text}</ReactMarkdown></div>;
}
export function useSessionDraft(key: string): [string, (text: string) => void] {
  const read = (scope: string) => { try { return sessionStorage.getItem(scope) || ""; } catch { return ""; } };
  const [draft, setDraft] = useState(() => ({ key, text: read(key) }));
  const text = draft.key === key ? draft.text : read(key);
  useEffect(() => { if (draft.key !== key) setDraft({ key, text: read(key) }); }, [key, draft.key]);
  const update = (text: string) => { setDraft({ key, text }); try { if (text) sessionStorage.setItem(key, text); else sessionStorage.removeItem(key); } catch { /* Optional browser storage. */ } };
  return [text, update];
}
