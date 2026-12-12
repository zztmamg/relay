import { useEffect, useId, useRef, useState } from "react";
import { activeMention } from "./mentions";

export function MentionTextarea({ value, onChange, members, readOnly, placeholder, enterToSend = false, onSend }: {
  value: string; onChange: (value: string) => void; members: string[]; readOnly?: boolean; placeholder?: string;
  enterToSend?: boolean; onSend: () => void;
}) {
  const textarea = useRef<HTMLTextAreaElement>(null), id = useId();
  const [caret, setCaret] = useState(value.length), [active, setActive] = useState(0), [dismissed, setDismissed] = useState("");
  const key = `${value}:${caret}`;
  const mention = members.length && !readOnly && dismissed !== key ? activeMention(value, Math.min(caret, value.length)) : undefined;
  const choices = mention ? [...[...new Set(members)].map(id => ({ id, label: id })), { id: "@all", label: "全体成员" }]
    .filter(item => item.label.toLocaleLowerCase().includes(mention.query.toLocaleLowerCase()) || item.id === "@all" && "all".startsWith(mention.query.toLocaleLowerCase())) : [];
  const visible = choices.slice(0, 20), selected = Math.min(active, visible.length - 1);
  useEffect(() => setActive(0), [mention?.start, mention?.query]);
  useEffect(() => {
    if (selected >= 0) document.getElementById(`${id}-${selected}`)?.scrollIntoView({ block: "nearest" });
  }, [id, selected]);
  function choose(label: string) {
    if (!mention) return;
    const before = value.slice(0, mention.start), after = value.slice(caret);
    const insertion = `@${label}${/^\s/.test(after) ? "" : " "}`;
    const next = before + insertion + after, cursor = before.length + insertion.length;
    onChange(next); setCaret(cursor); setDismissed(`${next}:${cursor}`);
    requestAnimationFrame(() => { textarea.current?.focus(); textarea.current?.setSelectionRange(cursor, cursor); });
  }
  return <div className="mention-editor">
    <textarea ref={textarea} aria-label="消息内容" readOnly={readOnly} placeholder={placeholder} value={value} rows={2}
      aria-autocomplete={members.length ? "list" : undefined}
      aria-controls={visible.length ? id : undefined} aria-activedescendant={visible.length ? `${id}-${selected}` : undefined}
      onChange={event => { setCaret(event.target.selectionStart); setDismissed(""); onChange(event.target.value); }}
      onSelect={event => setCaret(event.currentTarget.selectionStart)} onBlur={() => setDismissed(key)}
      onKeyDown={event => {
        if (event.nativeEvent.isComposing || event.keyCode === 229) return;
        if (visible.length) {
          if (event.key === "ArrowDown" || event.key === "ArrowUp") { event.preventDefault(); setActive(index => (index + (event.key === "ArrowDown" ? 1 : -1) + visible.length) % visible.length); return; }
          if ((event.key === "Enter" || event.key === "Tab") && !event.shiftKey) { event.preventDefault(); choose(visible[selected].label); return; }
          if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); setDismissed(key); return; }
        }
        if (enterToSend && event.key === "Enter" && !event.shiftKey) { event.preventDefault(); if (!readOnly && value.trim()) onSend(); }
      }} />
    {visible.length > 0 && <div id={id} role="listbox" aria-label="提及成员" className="mention-suggestions">
      {visible.map((item, index) => <button key={item.id} id={`${id}-${index}`} type="button" tabIndex={-1} role="option" aria-selected={index === selected}
        onMouseDown={event => event.preventDefault()} onMouseEnter={() => setActive(index)} onClick={() => choose(item.label)}>
        <span className="mention-avatar" aria-hidden="true">{item.id === "@all" ? "@" : Array.from(item.label)[0]?.toUpperCase()}</span><span>{item.label}</span>
      </button>)}
    </div>}
  </div>;
}
