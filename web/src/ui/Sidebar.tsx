import type { HTMLAttributes, ReactNode } from "react";
import css from "./Sidebar.module.css";

export function Sidebar({ className = "", ...props }: HTMLAttributes<HTMLElement>) {
  return <aside className={`${css.panel} ${className}`.trim()} {...props} />;
}

export function SidebarHeader({ title, actions }: { title: string; actions?: ReactNode }) {
  return <header className={css.header}>
    <h2 title={title}>{title}</h2>
    {actions && <div className={css.actions}>{actions}</div>}
  </header>;
}
