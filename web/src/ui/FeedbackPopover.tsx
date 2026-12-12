import * as Popover from "@radix-ui/react-popover";
import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { CircleAlert, Info, Loader2, X } from "lucide-react";
import { Button } from "./Button";
import "./FeedbackPopover.css";

export type FeedbackItem = {
  id: string;
  message: string;
  tone?: "info" | "warning" | "error";
  loading?: boolean;
  actions?: ReactNode;
};

/** Anchor this outside normal flow; feedback must never resize its owning form. */
export function FeedbackPopover({ items, label = "提示", className = "", side = "top" }: {
  items: FeedbackItem[];
  label?: string;
  className?: string;
  side?: "top" | "bottom";
}) {
  const content = useRef<HTMLDivElement>(null);
  const [portalContainer, setPortalContainer] = useState<HTMLElement | null>(null);
  const attachTrigger = useCallback((node: HTMLButtonElement | null) => {
    if (node) setPortalContainer(node.closest("dialog") || document.body);
  }, []);
  const focusOnOpen = useRef(false);
  const restoreFocus = useRef(false);
  const [dismissed, setDismissed] = useState<string | null>(null);
  const revision = JSON.stringify(items.map(({ id, message, tone }) => [id, message, tone]));
  const open = items.length > 0 && dismissed !== revision;
  const attention = items.some(item => item.tone === "error" || item.tone === "warning");
  const hasItems = items.length > 0;
  useEffect(() => { if (!hasItems) setDismissed(null); }, [hasItems]);
  // A plain confirmation closes by itself. Errors, warnings, progress and
  // anything with a button stay until the person closes them.
  const transient = open && items.every(item => !item.loading && !item.actions && (item.tone ?? "info") === "info");
  useEffect(() => {
    if (!transient) return;
    const timer = window.setTimeout(() => setDismissed(revision), 4000);
    return () => window.clearTimeout(timer);
  }, [transient, revision]);

  return <Popover.Root open={open} onOpenChange={next => {
    focusOnOpen.current = next;
    restoreFocus.current = !!content.current?.contains(document.activeElement);
    setDismissed(next ? null : revision);
  }}>
    <div className={`ui-feedback-anchor ${className}`.trim()} hidden={!items.length}>
      <Popover.Trigger asChild>
        <Button ref={attachTrigger} type="button" variant="icon" className="ui-feedback-trigger"
          data-attention={attention || undefined} aria-label={`查看${label}`} title={label}>
          {attention ? <CircleAlert size={16}/> : items.some(item => item.loading) ? <Loader2 className="spin" size={16}/> : <Info size={16}/>}
        </Button>
      </Popover.Trigger>
    </div>
    {portalContainer && <Popover.Portal container={portalContainer}>
      <Popover.Content ref={content} className="ui-feedback-panel" aria-label={label} side={side}
        sideOffset={8} align="end" collisionPadding={12} avoidCollisions
        onOpenAutoFocus={event => {
          if (!focusOnOpen.current) event.preventDefault();
          focusOnOpen.current = false;
        }}
        onCloseAutoFocus={event => {
          if (!restoreFocus.current) event.preventDefault();
          restoreFocus.current = false;
        }}
        onEscapeKeyDown={() => { restoreFocus.current = !!content.current?.contains(document.activeElement); }}
        onInteractOutside={() => { restoreFocus.current = false; }}>
        <div className="ui-feedback-heading"><span>{label}</span>
          <Popover.Close asChild><Button type="button" variant="icon" aria-label={`收起${label}`}><X size={14}/></Button></Popover.Close>
        </div>
        <div className="ui-feedback-messages">
          {items.map(item => <div key={item.id} className="ui-feedback-message" data-tone={item.tone || "info"}
            role={item.tone === "error" ? "alert" : "status"} aria-atomic="true">
            <p>{item.message}</p>
            {item.actions && <div className="ui-feedback-actions">{item.actions}</div>}
          </div>)}
        </div>
      </Popover.Content>
    </Popover.Portal>}
  </Popover.Root>;
}
