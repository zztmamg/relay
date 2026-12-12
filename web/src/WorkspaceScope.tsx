import { useState, type ReactNode } from "react";
import * as Popover from "@radix-ui/react-popover";
import { Check, ChevronDown, Pencil, Plus, RefreshCw } from "lucide-react";
import { Button } from "./ui/Button";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { SettingsDialog } from "./Connections";
import { request } from "./api";
import { completeOperation, enc, json, stableId, useOperation, useResource, type Workspace } from "./product";
import type { Project } from "./App";
import css from "./ui/WorkspaceSwitcher.module.css";

export type WorkspaceScopeData = {
  workspace?: Workspace;
  workspaces: Workspace[];
  projects: Project[];
  associations: { projectId: string; pinned: boolean }[];
  projectsLoading: boolean;
  error: string;
  refresh: () => void;
  refreshProjects: () => void;
  saveAssociations: (projects: { projectId: string; pinned: boolean }[]) => void;
  saveWorkspace: (workspace: Workspace) => void;
};

/** One authenticated workspace source shared by the rail and its content. */
export function WorkspaceScope({ workspaceId, projects, children }: {
  workspaceId: string; projects: Project[]; children: (scope: WorkspaceScopeData) => ReactNode;
}) {
  const spaces = useResource<{ workspaces: Workspace[] }>("/api/workspaces", 5000);
  const workspaces = spaces.data?.workspaces || [];
  const workspace = workspaceId ? workspaces.find(space => space.id === workspaceId) : workspaces[0];
  const associations = useResource<{ projects: { projectId: string; pinned: boolean }[] }>(
    workspace ? `/api/workspaces/${enc(workspace.id)}/projects` : undefined, 5000,
  );
  const order = new Map((associations.data?.projects || []).map((association, index) => [association.projectId, { index, pinned: association.pinned }]));
  const scopedProjects = projects.filter(project => order.has(project.id)).sort((a, b) =>
    Number(order.get(b.id)!.pinned) - Number(order.get(a.id)!.pinned) || order.get(a.id)!.index - order.get(b.id)!.index,
  );
  return children({
    workspace, workspaces, projects: scopedProjects, associations: associations.data?.projects || [],
    projectsLoading: !workspace || !associations.data,
    error: [spaces.error, workspace ? associations.error : "", workspaceId && spaces.data && !workspace ? "工作空间不可用，请从左侧重新选择。" : ""].filter(Boolean).join("\n"),
    refresh: () => { spaces.refresh(); associations.refresh(); }, refreshProjects: associations.refresh,
    saveAssociations: projects => { associations.replace({ projects }); associations.refresh(); },
    saveWorkspace: saved => {
      spaces.replace({ workspaces: workspaces.some(space => space.id === saved.id)
        ? workspaces.map(space => space.id === saved.id ? saved : space) : [...workspaces, saved] });
      spaces.refresh();
    },
  });
}

/** Multica RailWorkspaces: one fixed tile; switching and management in its menu. */
export function WorkspaceSwitcher({ scope, actorId, connected, onSelect }: {
  scope: WorkspaceScopeData; actorId: string; connected: boolean; onSelect: (id: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [dialog, setDialog] = useState<"create" | "rename" | "">("");
  const [target, setTarget] = useState<Workspace>();
  const [name, setName] = useState("");
  const op = useOperation();
  const initial = (value: string) => Array.from(value.trim()).slice(0, 2).join("") || "W";
  const edit = (kind: "create" | "rename") => {
    setOpen(false); setDialog(kind); setTarget(kind === "rename" ? scope.workspace : undefined);
    setName(kind === "rename" ? scope.workspace?.name || "" : "");
  };
  const save = async () => {
    const result = await op.run(async () => {
      const key = `relay:new-space:${actorId}`;
      const workspace = await request<Workspace>(target ? `/api/workspaces/${enc(target.id)}` : "/api/workspaces",
        json(target ? "PATCH" : "POST", {
          name: name.trim(), expectedVersion: target?.version || 0,
          ...(!target ? { id: stableId(key, name.trim()) } : {}),
        }));
      if (!target) completeOperation(key);
      scope.saveWorkspace(workspace);
      if (!target) onSelect(workspace.id);
      return workspace;
    }, "已保存。");
    if (result) setDialog("");
  };
  return <>
    <Popover.Root open={open} onOpenChange={setOpen}>
      <Popover.Trigger asChild><Button type="button" variant="plain" className={css.tile}
        aria-label={`切换工作空间${scope.workspace ? `，当前：${scope.workspace.name}` : ""}`}
        title={scope.workspace?.name || "选择工作空间"}>
        <span className={css.avatar}>{initial(scope.workspace?.name || "W")}</span>
        <ChevronDown size={10} className={css.chevron} aria-hidden="true" />
        <span className={css.status} data-connected={connected} aria-hidden="true" />
      </Button></Popover.Trigger>
      <Popover.Portal><Popover.Content className={css.menu} side="right" align="start" sideOffset={10} collisionPadding={12} avoidCollisions aria-label="工作空间">
        <div className={css.heading}><span>工作空间</span><Button type="button" variant="plain" className={css.refresh} aria-label="刷新工作空间" title="刷新工作空间" onClick={scope.refresh}><RefreshCw size={14} /></Button></div>
        <div className={css.list}>
          {scope.workspaces.map(workspace => <Button key={workspace.id} type="button" variant="plain" className={css.item}
            aria-current={scope.workspace?.id === workspace.id ? "true" : undefined}
            onClick={() => { setOpen(false); onSelect(workspace.id); }}>
            <span className={css.avatar}>{initial(workspace.name)}</span><span className={css.name}>{workspace.name}</span>
            {scope.workspace?.id === workspace.id && <Check size={14} />}
          </Button>)}
        </div>
        <div className={css.actions}>
          <Button type="button" variant="plain" className={css.item} onClick={() => edit("create")}><Plus size={16} />新建工作空间</Button>
          {scope.workspace && <Button type="button" variant="plain" className={css.item} onClick={() => edit("rename")}><Pencil size={15} />重命名当前空间</Button>}
        </div>
      </Popover.Content></Popover.Portal>
    </Popover.Root>
    {dialog && <SettingsDialog title={dialog === "create" ? "新建工作空间" : "重命名工作空间"} onClose={() => setDialog("")} busy={op.busy}>
      <form className="modal-form" onSubmit={event => { event.preventDefault(); if (name.trim()) void save(); }}>
        <label><span>空间名称</span><input autoFocus required maxLength={160} value={name} disabled={op.busy} onChange={event => setName(event.target.value)} /></label>
        <footer className="product-inline-actions"><Button type="button" variant="secondary" disabled={op.busy} onClick={() => setDialog("")}>取消</Button><Button type="submit" variant="primary" disabled={op.busy || !name.trim()}>保存</Button></footer>
        <FeedbackPopover label="工作空间操作" items={op.feedback ? [{ id: "workspace", ...op.feedback }] : []} />
      </form>
    </SettingsDialog>}
    {!dialog && <FeedbackPopover className="connection-feedback" label="工作空间操作" items={op.feedback ? [{ id: "workspace", ...op.feedback }] : []} />}
  </>;
}
