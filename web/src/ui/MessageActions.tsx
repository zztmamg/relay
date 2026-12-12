import { useRef, useState } from "react";
import * as Popover from "@radix-ui/react-popover";
import { BookOpen, MoreHorizontal } from "lucide-react";
import { Button } from "./Button";
import "./MessageActions.css";

export function MessageActions({ onSaveToWiki }: { onSaveToWiki: () => void }) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const selected = useRef(false);
  return <Popover.Root open={open} onOpenChange={setOpen}>
    <Popover.Trigger asChild>
      <Button ref={trigger} type="button" variant="plain" className="message-actions-trigger"
        aria-label="消息更多操作" title="更多操作"><MoreHorizontal size={16} /></Button>
    </Popover.Trigger>
    <Popover.Portal container={trigger.current?.closest("dialog") || undefined}>
      <Popover.Content className="message-actions-menu" aria-label="消息操作" side="bottom" align="end"
        sideOffset={5} collisionPadding={12} avoidCollisions onCloseAutoFocus={event => {
          if (!selected.current) return;
          event.preventDefault();
          selected.current = false;
          trigger.current?.focus({ preventScroll: true });
          onSaveToWiki();
        }}>
        <Button type="button" variant="plain" onClick={() => { selected.current = true; setOpen(false); }}>
          <BookOpen size={15} />保存到项目 Wiki
        </Button>
      </Popover.Content>
    </Popover.Portal>
  </Popover.Root>;
}
