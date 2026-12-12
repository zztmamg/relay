import { useEffect, useState } from "react";
import * as Popover from "@radix-ui/react-popover";
import { Bot, ChevronDown, FolderKanban, FolderPlus, Link2, LogOut, MessageSquareText, MoreHorizontal, Pin, PinOff, Server, Settings2, PanelLeftClose, Layers3, BookOpen, Unlink, Users } from "lucide-react";
import { Button } from "./ui/Button";
import { Select } from "./ui/Select";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { SettingsDialog } from "./Connections";
import { request } from "./api";
import { enc, json, useOperation } from "./product";
import type { RelayState, View } from "./App";
import { WorkspaceSwitcher, type WorkspaceScopeData } from "./WorkspaceScope";
import { Sidebar, SidebarHeader } from "./ui/Sidebar";
import sidebarStyle from "./ui/Sidebar.module.css";

export function WorkspaceSidebar({ state, scope, view, projectId, section, connection, secondaryHidden, onSidebarMount, onView, onProject, onProjectSection, onProjectCreate, onWorkspace, onLogout, onCollapse }: {
  secondaryHidden: boolean; onSidebarMount: (node: HTMLDivElement | null) => void;
  scope: WorkspaceScopeData; onWorkspace: (id: string) => void;
  state: RelayState; view: View; projectId: string; section: string; connection: string; onView: (view: View) => void;
  onProject: (id: string) => void; onProjectSection: (section: string, projectId?: string) => void; onProjectCreate: () => void; onLogout: () => void; onCollapse: () => void;
}) {
  const personal = view === "superagent" && projectId === "@private";
  const inProject = view === "projects" || view === "superagent" && !personal;
  return <aside className="relay-navigation">
    <nav className="relay-app-rail" aria-label="主要导航">
      <WorkspaceSwitcher scope={scope} actorId={state.actor.id} connected={connection === "live"} onSelect={onWorkspace} />
      <div className="relay-rail-primary">
        <Button aria-label="个人空间" title="个人空间" aria-current={personal ? "page" : undefined} onClick={() => onProject("@private")}><MessageSquareText size={19}/></Button>
        <Button aria-label="项目" title="项目" aria-current={view === "projects" || inProject ? "page" : undefined} onClick={() => onView("projects")}><FolderKanban size={19}/></Button>
      </div>
      <div className="relay-rail-bottom">
        <Button aria-label="节点与连接" title="节点与连接" aria-current={view === "nodes" ? "page" : undefined} onClick={() => onView("nodes")}><Server size={19}/></Button>
        <Button aria-label="设置与配置" title="设置与配置" aria-current={view === "settings" ? "page" : undefined} onClick={() => onView("settings")}><Settings2 size={19}/></Button>
        <Button aria-label="退出登录" title={`${state.actor.name} · 退出登录`} onClick={onLogout}><LogOut size={18}/></Button>
      </div>
    </nav>
    <div id="context-navigation" className="relay-context-navigation" ref={onSidebarMount}
      hidden={!personal && !inProject} inert={secondaryHidden} aria-hidden={secondaryHidden}>
      {inProject && <ProjectNavigation key={scope.workspace?.id || "loading"} state={state} scope={scope} projectId={projectId} section={section}
        onProject={onProject} onProjectSection={onProjectSection} onProjectCreate={onProjectCreate} onCollapse={onCollapse} />}
    </div>
  </aside>;
}

function ProjectNavigation({ state, scope, projectId, section, onProject, onProjectSection, onProjectCreate, onCollapse }: {
  state: RelayState; scope: WorkspaceScopeData; projectId: string; section: string;
  onProject: (id: string) => void; onProjectSection: (section: string, projectId?: string) => void; onProjectCreate: () => void; onCollapse: () => void;
}) {
  const [linking, setLinking] = useState(false);
  const [candidate, setCandidate] = useState("");
  const [actions, setActions] = useState("");
  const [expanded, setExpanded] = useState<Record<string, boolean>>({ [projectId]: true });
  useEffect(() => {
    if (projectId === "@private") return;
    setExpanded(current => current[projectId] === undefined ? { ...current, [projectId]: true } : current);
  }, [projectId]);
  const op = useOperation();
  const available = state.projects.filter(project => !scope.associations.some(item => item.projectId === project.id));
  const change = async (id: string, operation: "link" | "unlink" | "pin") => {
    if (!scope.workspace) return;
    setActions("");
    const pinned = scope.associations.find(item => item.projectId === id)?.pinned || false;
    const result = await op.run(() => request<{ projects: { projectId: string; pinned: boolean }[] }>(
      `/api/workspaces/${enc(scope.workspace!.id)}/projects/${enc(id)}`,
      json(operation === "unlink" ? "DELETE" : "PUT", operation === "pin" ? { pinned: !pinned } : {}),
    ), operation === "unlink" ? "已取消关联。" : operation === "pin" ? "已更新置顶。" : "已关联项目。");
    if (!result) return;
    scope.saveAssociations(result.projects);
    if (operation === "link") { setLinking(false); onProject(id); }
    else if (operation === "unlink" && id === projectId) onProject(result.projects[0]?.projectId || "");
  };
  return <Sidebar className="relay-project-navigation" id="project-navigation">
    <SidebarHeader title="项目" actions={<>
      {state.actor.role === "owner" && <Button variant="plain" className={sidebarStyle.iconButton} disabled={!scope.workspace || op.busy} aria-label="创建项目" title="创建项目" onClick={onProjectCreate}><FolderPlus size={15}/></Button>}
      <Button variant="plain" className={sidebarStyle.iconButton} disabled={scope.projectsLoading || !!scope.error || op.busy || !available.length} aria-label="关联已有项目" title="关联已有项目"
        onClick={() => { setCandidate(available[0]?.id || ""); setLinking(true); }}><Link2 size={15}/></Button>
      <Button variant="plain" className={sidebarStyle.iconButton} aria-label="收起项目导航" title="收起项目导航" aria-controls="context-navigation" onClick={onCollapse}><PanelLeftClose size={16}/></Button>
    </>} />
    <div className={`${sidebarStyle.body} ${sidebarStyle.scroll}`}>
      {scope.projects.map(p => <div key={p.id}>
        <div className={sidebarStyle.projectRow}>
          <Button type="button" variant="plain" className={`${sidebarStyle.row} ${sidebarStyle.projectLink}`} aria-label={`打开项目 ${p.name}`} aria-current={p.id === projectId ? "page" : undefined}
            onClick={() => { setExpanded(current => ({ ...current, [p.id]: true })); onProject(p.id); }}><span>{p.name}</span></Button>
          <div className={sidebarStyle.actions}>
          <Popover.Root open={actions === p.id} onOpenChange={open => setActions(open ? p.id : "")}>
            <Popover.Trigger asChild><Button type="button" variant="plain" className={sidebarStyle.iconButton} disabled={op.busy} aria-label={`${p.name} 更多操作`} title="更多操作"><MoreHorizontal size={15}/></Button></Popover.Trigger>
            <Popover.Portal><Popover.Content className="relay-project-menu" side="right" align="start" sideOffset={6} collisionPadding={12} aria-label={`${p.name} 操作`}>
              <Button type="button" variant="ghost" disabled={op.busy} onClick={() => void change(p.id, "pin")}>
                {scope.associations.find(item => item.projectId === p.id)?.pinned ? <PinOff size={14}/> : <Pin size={14}/>}
                {scope.associations.find(item => item.projectId === p.id)?.pinned ? "取消置顶" : "置顶"}
              </Button>
              <Button type="button" variant="ghost" disabled={op.busy} onClick={() => void change(p.id, "unlink")}><Unlink size={14}/>取消关联</Button>
            </Popover.Content></Popover.Portal>
          </Popover.Root>
          <Button type="button" variant="plain" className={`${sidebarStyle.iconButton} ${sidebarStyle.toggle}`} aria-expanded={!!expanded[p.id]}
            aria-controls={`project-sections-${p.id}`} aria-label={`${expanded[p.id] ? "收起" : "展开"} ${p.name} 的项目分区`}
            title={expanded[p.id] ? "收起分区" : "展开分区"}
            onClick={() => setExpanded(current => ({ ...current, [p.id]: !current[p.id] }))}>
            <ChevronDown size={14} aria-hidden="true"/>
          </Button>
          </div>
        </div>
        <nav className={sidebarStyle.sections} id={`project-sections-${p.id}`} aria-label={`${p.name} 项目分区`} hidden={!expanded[p.id]}>
            {[["tasks", "任务", FolderKanban],["assistant", "项目助手", Bot],["group", "项目群", MessageSquareText],["sessions", "会话", Layers3],["wiki", "Wiki", BookOpen],["settings", "项目设置", Users]].map(([id,label,Icon]) => {
              const Glyph = Icon as typeof Users;
              return <Button key={String(id)} type="button" variant="plain" className={sidebarStyle.row} aria-pressed={p.id === projectId && section === id} onClick={() => onProjectSection(String(id), p.id)}><Glyph size={16} aria-hidden="true"/><span>{String(label)}</span></Button>;
            })}
        </nav>
      </div>)}
      {!scope.projectsLoading && !scope.error && !scope.projects.length && <p className={sidebarStyle.empty}>{state.actor.role === "owner" ? "还没有项目。点上方的“创建项目”图标创建第一个。" : "你还没有加入项目。请所有者或项目管理员把你加入后，项目会出现在这里。"}</p>}
    </div>
    {linking && <SettingsDialog title="关联已有项目" onClose={() => setLinking(false)} busy={op.busy}>
      <form className="modal-form" onSubmit={event => { event.preventDefault(); if (available.some(project => project.id === candidate)) void change(candidate, "link"); }}>
        <label><span>选择项目</span><Select aria-label="选择关联项目" value={candidate} onValueChange={setCandidate} disabled={op.busy}>
          {available.map(project => <option key={project.id} value={project.id}>{project.name}</option>)}
        </Select></label>
        <footer className="product-inline-actions"><Button type="button" variant="secondary" disabled={op.busy} onClick={() => setLinking(false)}>取消</Button><Button type="submit" variant="primary" disabled={op.busy || !available.some(project => project.id === candidate)}>关联</Button></footer>
        <FeedbackPopover label="项目关联反馈" items={op.feedback ? [{ id: "project-link", ...op.feedback }] : []}/>
      </form>
    </SettingsDialog>}
    {!linking && <FeedbackPopover className="connection-feedback" label="项目关联反馈" items={[
      ...(scope.projectsLoading ? [{ id: "projects-loading", message: "正在读取项目…", loading: true }] : []),
      ...(op.feedback ? [{ id: "project-action", ...op.feedback }] : []),
    ]}/>}
  </Sidebar>;
}

/** Old overview URLs land in the same project workbench, without another list. */
export function ProjectEntry({ scope, onOpen, canCreate = false, onCreate }: { scope: WorkspaceScopeData; onOpen: (id: string) => void; canCreate?: boolean; onCreate?: () => void }) {
  const first = scope.projects[0]?.id;
  useEffect(() => { if (first) onOpen(first); }, [first]);
  return <div className="relay-project-placeholder" aria-label="项目工作台">
    <FolderKanban size={25} strokeWidth={1.4} aria-hidden="true" />
    <span>{scope.projectsLoading ? "" : scope.error ? "项目暂不可读取" : scope.projects.length ? "从侧栏选择项目" : "这里还没有项目"}</span>
    {!scope.projectsLoading && !scope.error && !scope.projects.length && canCreate && onCreate && <Button variant="primary" onClick={onCreate}>创建项目</Button>}
  </div>;
}
