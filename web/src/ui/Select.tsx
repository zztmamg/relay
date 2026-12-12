import * as SelectPrimitive from "@radix-ui/react-select";
import { Children, isValidElement, useEffect, useId, useRef, useState, type OptionHTMLAttributes, type ReactNode } from "react";
import { Check, ChevronDown, ChevronUp } from "lucide-react";
import { Button } from "./Button";

type SelectProps = {
  value: string;
  onValueChange: (value: string) => void;
  children: ReactNode;
  disabled?: boolean;
  required?: boolean;
  className?: string;
  id?: string;
  "aria-label"?: string;
  "aria-describedby"?: string;
};

type Option = { value: string; label: ReactNode; text: string; disabled: boolean };
function plainText(node: ReactNode): string {
  return Children.toArray(node).map(child => isValidElement<{ children?: ReactNode }>(child)
    ? plainText(child.props.children)
    : typeof child === "string" || typeof child === "number" ? String(child) : "").join("");
}
function readOptions(children: ReactNode): Option[] {
  return Children.toArray(children).flatMap(child => {
    if (!isValidElement<OptionHTMLAttributes<HTMLOptionElement>>(child)) return [];
    if (child.type !== "option") return readOptions(child.props.children);
    const text = plainText(child.props.children);
    return [{ value: String(child.props.value ?? text), label: child.props.children, text, disabled: Boolean(child.props.disabled) }];
  });
}

// Existing option declarations are data only. Radix renders the actual custom menu.
export function Select({ value, onValueChange, children, disabled, required, className = "", ...labelProps }: SelectProps) {
  const trigger = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const emptyKey = `empty-${useId()}`;
  const options = readOptions(children);
  const selected = options.find(option => option.value === value);
  const empty = options.find(option => option.value === "");
  const encode = (item: string) => item || (empty && !empty.disabled ? emptyKey : "");
  useEffect(() => { if (disabled) setOpen(false); }, [disabled]);
  useEffect(() => {
    if (!open || !trigger.current) return;
    const observer = new MutationObserver(() => { if (trigger.current?.matches(":disabled")) setOpen(false); });
    for (let parent = trigger.current.parentElement; parent; parent = parent.parentElement) {
      if (parent.tagName === "FIELDSET") observer.observe(parent, { attributes: true, attributeFilter: ["disabled"] });
    }
    return () => observer.disconnect();
  }, [open]);

  return <SelectPrimitive.Root value={encode(value)} disabled={disabled} required={required} open={open}
    onOpenChange={next => { if (!next || !trigger.current?.matches(":disabled")) setOpen(next); }}
    onValueChange={next => {
      // A disabled ancestor fieldset must also prevent changes from an open menu.
      if (!trigger.current?.matches(":disabled")) onValueChange(next === emptyKey ? "" : next);
    }}>
    <SelectPrimitive.Trigger asChild>
      <Button ref={trigger} type="button" variant="plain" className={`ui-select ${className}`.trim()} {...labelProps}>
        <SelectPrimitive.Value placeholder={empty?.label || "请选择"}>
          {selected?.label || value || "请选择"}
        </SelectPrimitive.Value>
        <SelectPrimitive.Icon asChild><ChevronDown size={14}/></SelectPrimitive.Icon>
      </Button>
    </SelectPrimitive.Trigger>
    <SelectPrimitive.Portal container={trigger.current?.closest("dialog") || undefined}>
      <SelectPrimitive.Content className="ui-select-menu" position="popper" sideOffset={6} collisionPadding={12}>
        <SelectPrimitive.ScrollUpButton className="ui-select-scroll"><ChevronUp size={14}/></SelectPrimitive.ScrollUpButton>
        <SelectPrimitive.Viewport className="ui-select-options">
          {options.filter(option => option.value || !option.disabled).map(option =>
            <SelectPrimitive.Item key={option.value} value={option.value || emptyKey} textValue={option.text} disabled={option.disabled} className="ui-select-option">
              <SelectPrimitive.ItemText>{option.label}</SelectPrimitive.ItemText>
              <SelectPrimitive.ItemIndicator className="ui-select-check"><Check size={14}/></SelectPrimitive.ItemIndicator>
            </SelectPrimitive.Item>)}
        </SelectPrimitive.Viewport>
        <SelectPrimitive.ScrollDownButton className="ui-select-scroll"><ChevronDown size={14}/></SelectPrimitive.ScrollDownButton>
      </SelectPrimitive.Content>
    </SelectPrimitive.Portal>
  </SelectPrimitive.Root>;
}
