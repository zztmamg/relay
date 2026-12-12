import type { ComponentPropsWithoutRef } from "react";
import { ChevronRight } from "lucide-react";

export function DisclosureSummary({ className = "", children, ...props }: ComponentPropsWithoutRef<"summary">) {
  return <summary className={`ui-disclosure-summary ${className}`.trim()} {...props}>
    <ChevronRight className="ui-disclosure-chevron" size={14} strokeWidth={1.7} aria-hidden="true" />
    {children}
  </summary>;
}
