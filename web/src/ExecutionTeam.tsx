import { useCallback, useEffect, useRef, useState, type ComponentProps } from "react";
import * as Popover from "@radix-ui/react-popover";
import { CircleAlert, CircleCheck, CircleHelp, Loader2, UserRound, UsersRound, X } from "lucide-react";
import type { SessionTranscript } from "./Superagent";
import { Button } from "./ui/Button";
import "./execution-team.css";

type Session = ComponentProps<typeof SessionTranscript>["session"];
type Activity = { label: string; tone: string; Icon: typeof UserRound };
const activities: Record<string, Activity> = {
  running: { label: "运行中", tone: "running", Icon: Loader2 },
  turn_completed: { label: "本轮完成", tone: "complete", Icon: CircleCheck },
  turn_ended: { label: "本轮中断或失败", tone: "warning", Icon: CircleAlert },
  idle: { label: "当前空闲", tone: "idle", Icon: UserRound },
  unknown: { label: "执行状态待确认", tone: "unknown", Icon: CircleHelp },
  unavailable: { label: "状态不可读取", tone: "unknown", Icon: CircleHelp },
};

/** DSH TeamAction's roster geometry, backed by Relay's authorized Session children. */
export function ExecutionTeam({ session, onChild, disabled = false }: {
  session: Session;
  onChild: (id: string) => void;
  disabled?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [portal, setPortal] = useState<HTMLElement | null>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const triggerLabel = useRef<HTMLSpanElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const pinned = useRef(false);
  const focusOnOpen = useRef(false);
  const restoreFocus = useRef(false);
  const children = (session.children || []).filter(child => child.id !== session.sessionId);
  const model = session.model?.next?.model || session.model?.lastUsed?.model;
  const attach = useCallback((node: HTMLButtonElement | null) => {
    trigger.current = node;
    if (node) setPortal(node.closest("dialog") || document.body);
  }, []);
  const cancelTimer = () => clearTimeout(timer.current);
  useEffect(() => {
    cancelTimer();
    setOpen(false);
    pinned.current = false;
    return cancelTimer;
  }, [session.sessionId, disabled]);

  const hoverOpen = () => {
    cancelTimer();
    if (disabled || open || !triggerLabel.current || getComputedStyle(triggerLabel.current).display === "none") return;
    timer.current = setTimeout(() => {
      focusOnOpen.current = false;
      setOpen(true);
    }, 150);
  };
  const hoverClose = () => {
    cancelTimer();
    if (!pinned.current) timer.current = setTimeout(() => setOpen(false), 120);
  };

  return <Popover.Root open={open} onOpenChange={next => {
    cancelTimer();
    pinned.current = next;
    focusOnOpen.current = next;
    if (next) restoreFocus.current = false;
    setOpen(next);
  }}>
    <Popover.Trigger asChild>
      <Button ref={attach} type="button" variant="plain" className="execution-team-trigger"
        aria-label="执行团队" disabled={disabled} onMouseEnter={hoverOpen} onMouseLeave={hoverClose}
        onClick={event => {
          cancelTimer();
          if (open && !pinned.current) {
            event.preventDefault();
            pinned.current = true;
            panel.current?.focus();
          }
        }}>
        <UsersRound size={14} aria-hidden="true"/>
        <span ref={triggerLabel} className="execution-team-trigger-label">执行团队</span>
      </Button>
    </Popover.Trigger>
    {portal && <Popover.Portal container={portal}>
      <Popover.Content ref={panel} className="execution-team-panel" data-compact={!children.length || undefined}
        role="dialog" aria-label="执行团队成员" tabIndex={-1} side="bottom" align="end" sideOffset={5}
        collisionPadding={16} avoidCollisions onMouseEnter={cancelTimer} onMouseLeave={hoverClose}
        onOpenAutoFocus={event => {
          event.preventDefault();
          if (focusOnOpen.current) panel.current?.focus();
          focusOnOpen.current = false;
        }}
        onCloseAutoFocus={event => {
          event.preventDefault();
          if (restoreFocus.current) trigger.current?.focus();
          restoreFocus.current = false;
        }}
        onEscapeKeyDown={() => { restoreFocus.current = !!panel.current?.contains(document.activeElement); }}
        onInteractOutside={() => { restoreFocus.current = false; }}>
        <div className="execution-team-heading">
          <h3>成员 <span>{children.length + 1}</span></h3>
          <Popover.Close asChild><Button type="button" variant="plain" className="execution-team-close" aria-label="收起执行团队"
            onClick={() => { restoreFocus.current = true; }}><X size={14}/></Button></Popover.Close>
        </div>
        <div className="execution-team-body">
          <div className="execution-team-roster">
            <div className="execution-team-member execution-team-current" aria-current="true" title={session.sessionId}>
              <UserRound size={14} className="execution-team-icon" aria-hidden="true"/>
              <span className="execution-team-member-text">
                <span className="execution-team-member-name">当前会话 <span className="execution-team-current-tag">正在查看</span></span>
                <span className="execution-team-member-status" title={model || session.sessionId}>{model || "当前公开过程"}</span>
              </span>
            </div>
            {children.map(child => {
              const activity = activities[child.activity] || activities.unknown;
              const Icon = activity.Icon;
              const inaccessible = child.mode === "external" || child.mode === "unknown";
              return <Button key={child.id} type="button" variant="plain" className="execution-team-member"
                data-activity={activity.tone} disabled={inaccessible}
                title={inaccessible ? `${child.label || child.id}：原会话暂不可打开` : `查看 ${child.label || child.id} 的公开过程`}
                onClick={() => {
                  cancelTimer();
                  pinned.current = false;
                  restoreFocus.current = false;
                  setOpen(false);
                  onChild(child.id);
                }}>
                <Icon size={14} className="execution-team-icon" aria-hidden="true"/>
                <span className="execution-team-member-text">
                  <span className="execution-team-member-name">{child.label || child.id}</span>
                  <span className="execution-team-member-status">{activity.label}</span>
                </span>
              </Button>;
            })}
          </div>
          <p className="execution-team-note">{children.length
            ? "成员来自当前会话；分工与结果见各成员过程。"
            : "当前会话尚无子会话。"}</p>
        </div>
      </Popover.Content>
    </Popover.Portal>}
  </Popover.Root>;
}
