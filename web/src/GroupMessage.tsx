import { Attachments } from './Attachments';
import { useRef, useState, type MouseEvent } from "react";
import * as Popover from "@radix-ui/react-popover";
import { Bot, Check, CheckSquare, Copy, MoreHorizontal, Reply, Sparkles } from "lucide-react";
import { MarkdownMessage } from "./Conversation";
import { Button } from "./ui/Button";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { usePeople } from "./people";

export function GroupMessage({ id, author: authorId, text, time, own, ai, compact, attachments = [], mentions = [], reply, selecting, selected, selectionLabel, selectionDisabled,
  onToggle, onSelect, onReply, onAsk, error, feedbackTone = "error", onRetry, onTask, onFeedback }: {
  attachments?: string[];
  id: string; author: string; text: string; time: number; own?: boolean; ai?: boolean; compact?: boolean; mentions?: string[];
  reply?: { author: string; text: string }; selecting: boolean; selected: boolean; selectionLabel: string; selectionDisabled?: boolean;
  onToggle: () => void; onSelect: () => void; onReply?: () => void; onAsk?: () => void; error?: string; feedbackTone?: "info" | "warning" | "error"; onRetry?: () => void; onTask?: () => void; onFeedback: (text: string) => void;
}) {
  const people = usePeople(), author = people.name(authorId);
  const [menu, setMenu] = useState(false), [copied, setCopied] = useState(false);
  const copy = () => { setMenu(false); void Promise.resolve().then(() => navigator.clipboard.writeText(text)).then(() => setCopied(true)).catch(() => onFeedback("复制失败，请手动选择消息文字。")); };
  const date = Number.isFinite(time) ? new Date(time) : undefined;
  // Right-click opens the same menu at the pointer. With text selected inside
  // the message the browser's own menu stays, so copying a part still works.
  const point = useRef({ x: 0, y: 0 }), [atPointer, setAtPointer] = useState(false);
  const pointer = useRef({ getBoundingClientRect: () => { const { x, y } = point.current; return { x, y, left: x, top: y, right: x, bottom: y, width: 0, height: 0, toJSON: () => ({}) } as DOMRect; } });
  const contextMenu = (event: MouseEvent<HTMLElement>) => {
    const chosen = window.getSelection();
    if (selecting || chosen && !chosen.isCollapsed && event.currentTarget.contains(chosen.anchorNode)) return;
    event.preventDefault();
    point.current = { x: event.clientX, y: event.clientY };
    setAtPointer(true); setCopied(false); setMenu(true);
  };
  return <article id={id} className="group-message" aria-label={`${author} 的消息`} data-own={own} data-compact={compact} data-selected={selected} onContextMenu={contextMenu}>
    {selecting && <input className="group-message-check" type="checkbox" aria-label={selectionLabel} checked={selected} disabled={selectionDisabled} onChange={onToggle} />}
    <span className="group-sender-avatar" aria-hidden="true">{ai ? <Sparkles size={18} /> : Array.from(author.trim())[0]?.toUpperCase() || "人"}</span>
    <div className="group-message-main">
      {!compact && <div className="group-sender-name"><span>{author}</span><time dateTime={date?.toISOString()}>{date?.toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" })}</time></div>}
      <div className="group-message-content">
        <div className="group-message-bubble" title={date?.toLocaleString("zh-CN")}>
          {reply && <blockquote className="group-reply-preview"><strong>回复 {people.name(reply.author)}：</strong><span>{reply.text}</span></blockquote>}
          <MarkdownMessage text={text} mentions={mentions} />{attachments.length>0&&<Attachments ids={attachments}/>}
        </div>
        {!selecting && <div className="group-message-actions" role="group" aria-label={`${author} 的消息操作`}>
          {onReply && <Button variant="icon" className="group-message-action" title="回复" aria-label={`回复 ${author} 的消息`} onClick={onReply}><Reply size={16} /></Button>}
          <Button variant="icon" className="group-message-action" title={copied ? "已复制" : "复制"} aria-label={copied ? "已复制" : `复制 ${author} 的消息`} onClick={copy}>{copied ? <Check size={16} /> : <Copy size={16} />}</Button>
          <Button variant="icon" className="group-message-action" data-action="select" title="多选" aria-label={`多选 ${author} 的消息`} onClick={onSelect}><CheckSquare size={16} /></Button>
          <Popover.Root open={menu} onOpenChange={open => { setMenu(open); if (open) setCopied(false); else setAtPointer(false); }}>
            {atPointer && <Popover.Anchor virtualRef={pointer} />}
            <Popover.Trigger asChild><Button variant="icon" className="group-message-more" title={copied ? "已复制" : "更多操作"} aria-label={copied ? "已复制" : `更多操作：${author} 的消息`}>{copied ? <Check size={15} /> : <MoreHorizontal size={15} />}</Button></Popover.Trigger>
            <Popover.Portal><Popover.Content className="message-actions-menu group-message-menu" side="top" align="start" sideOffset={6} collisionPadding={12}>
              {onReply && <Button variant="plain" onClick={() => { setMenu(false); onReply(); }}><Reply size={14} />回复</Button>}
              <Button variant="plain" onClick={copy}><Copy size={14} />复制</Button>
              <Button variant="plain" onClick={() => { setMenu(false); onSelect(); }}><CheckSquare size={14} />多选</Button>
              {onAsk && <Button variant="plain" onClick={() => { setMenu(false); onAsk(); }}><Bot size={14} />交给项目助手</Button>}
            </Popover.Content></Popover.Portal>
          </Popover.Root>
        </div>}
      </div>
      {onTask && <Button variant="ghost" className="group-related-task" onClick={onTask}>查看关联任务</Button>}
      <FeedbackPopover className="group-message-feedback" label="消息处理状态" items={error || onRetry ? [{ id: "delivery", message: error || "投递结果待确认", tone: feedbackTone, actions: onRetry ? <Button onClick={onRetry}>重试</Button> : undefined }] : []} />
    </div>
  </article>;
}
