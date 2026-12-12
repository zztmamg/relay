import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import {
  Loader2,
  Menu,
  RefreshCw,
} from "lucide-react";
import { Button } from "./ui/Button";
import { FeedbackPopover, type FeedbackItem } from "./ui/FeedbackPopover";
import { request, ApiError } from "./api";
import {
  ConnectionSettings,
  hostChoices,
  HostSelector,
  SettingsDialog,
  useConnections,
  type IMConnectionHealth,
} from "./Connections";
import type { IdentityLink } from "./IdentityLinks";
import { PeopleProvider } from "./people";
import { SetupGuide } from "./SetupGuide";
import { AccountSettings, BindDialog, InviteScreen, LoginScreen } from "./Account";
import { NodesPage } from "./Nodes";
import { PersonalWorkspace } from "./PersonalWorkspace";
import { ProjectWorkspace } from "./ProjectWorkspace";
import { ProjectEntry, WorkspaceSidebar } from "./Workspace";
import { WorkspaceScope } from "./WorkspaceScope";
import { LiveUpdates } from "./LiveUpdates";
import "./styles.css";
import "./workspace.css";
import "./product.css";

export type Project = {
  id: string;
  name: string;
  path: string;
  branch: string;
  node_id?: string;
  workspace_only?: boolean;
  description: string;
};
export type RelayState = {
  revision: number;
  actor: { id: string; name: string; role: "owner" | "member" };
  projects: Project[];
  identity_links?: IdentityLink[];
  settings: { default_node?: string; local_project_root?: string };
  health: { im: IMConnectionHealth; database: string };
};
export type View = "superagent" | "projects" | "nodes" | "settings";
const titles: Record<View, string> = {
  superagent: "个人对话",
  projects: "项目",
  nodes: "节点与主机",
  settings: "设置",
};
function readLocation() {
  const p = new URLSearchParams(location.search),
    requested = p.get("view") || "superagent";
  if (requested === "superagent" && (!p.get("project") || p.get("project") === "@private") && p.get("section") === "projects") p.set("view", "projects");
  const requestedView = p.get("view") || requested;
  const view: View = Object.hasOwn(titles, requestedView)
    ? (requestedView as View)
    : "superagent";
  return {
    view,
    project: Object.hasOwn(titles, requested)
      ? p.get("project") || "@private"
      : "@private",
    task: requested === "superagent" ? p.get("task") || "" : "",
    router:
      requested === "superagent" &&
      !p.get("task") &&
      p.get("conversation") === "router",
    workspace: p.get("workspace") || "",
    chat: p.get("chat") || "",
    section: p.get("section") || "",
  };
}

function SettingsPage({
  state,
  section,
  onTab,
  refresh,
  save,
  saving,
}: {
  state: RelayState;
  section: string;
  onTab: (section: string) => void;
  refresh: () => void;
  save: (data: Record<string, unknown>) => Promise<unknown>;
  saving: boolean;
}) {
  const [defaults, setDefaults] = useState({
    default_node: state.settings.default_node || "local",
    local_project_root: state.settings.local_project_root || "",
  });
  const owner = state.actor.role === "owner";
  const tabs = [
    ["account", "账号与成员"],
    ["providers", "模型与供应商"],
    ["projects", "项目默认设置"],
    ["im", "IM"],
  ];
  const tab = tabs.some(([id]) => id === section) ? section : "account";
  return (
    <div className="page-content settings-page">
      <div className="page-toolbar">
        <div>
          <h2>设置</h2>
        </div>
      </div>
      <div className="settings-tabs" role="tablist" aria-label="设置分类">
        {tabs.map(([id, label], index) => (
          <Button
            variant="plain"
            key={id}
            id={`settings-tab-${id}`}
            role="tab"
            aria-selected={tab === id}
            aria-controls={`settings-panel-${id}`}
            tabIndex={tab === id ? 0 : -1}
            onClick={() => onTab(id)}
            onKeyDown={(e) => {
              const next =
                e.key === "ArrowRight"
                  ? (index + 1) % tabs.length
                  : e.key === "ArrowLeft"
                    ? (index + tabs.length - 1) % tabs.length
                    : e.key === "Home"
                      ? 0
                      : e.key === "End"
                        ? tabs.length - 1
                        : -1;
              if (next >= 0) {
                e.preventDefault();
                onTab(tabs[next][0]);
                document
                  .getElementById(`settings-tab-${tabs[next][0]}`)
                  ?.focus();
              }
            }}
          >
            {label}
          </Button>
        ))}
      </div>
      <div id="settings-panel-account" role="tabpanel" aria-labelledby="settings-tab-account" hidden={tab !== "account"}>
        <AccountSettings actor={state.actor} links={state.identity_links || []} onRefresh={refresh} />
      </div>
      <div
        id="settings-panel-providers"
        role="tabpanel"
        aria-labelledby="settings-tab-providers"
        hidden={tab !== "providers"}
      >
        <ConnectionSettings
          section="providers"
          owner={owner}
          onProviders={() => {}}
        />
      </div>
      <div
        id="settings-panel-projects"
        role="tabpanel"
        aria-labelledby="settings-tab-projects"
        hidden={tab !== "projects"}
      >
        <form
          className="settings-section connection-fields"
          onSubmit={(e) => {
            e.preventDefault();
            void save(defaults).catch(() => {});
          }}
        >
          <fieldset disabled={!owner || saving}>
            <label>
              <span>默认项目节点</span>
              <HostSelector
                value={defaults.default_node}
                onChange={(value) =>
                  setDefaults({ ...defaults, default_node: value })
                }
              />
            </label>
            <label>
              <span>控制主机新项目根目录</span>
              <input
                value={defaults.local_project_root}
                onChange={(e) =>
                  setDefaults({
                    ...defaults,
                    local_project_root: e.target.value,
                  })
                }
                placeholder="默认 ~/.local/share/relay/projects"
              />
            </label>
            <Button className="button primary" type="submit">
              保存项目默认设置
            </Button>
          </fieldset>
        </form>
      </div>
      <div
        id="settings-panel-im"
        role="tabpanel"
        aria-labelledby="settings-tab-im"
        hidden={tab !== "im"}
      >
        <ConnectionSettings
          section="im"
          active={tab === "im"}
          health={state.health.im}
          owner={owner}
          onProviders={() => {}}
        />
      </div>
    </div>
  );
}

type ProjectInput = {
  name: string;
  path: string;
  description: string;
  node_id: string;
  workspace_only: boolean;
  request_id: string;
};
export function ProjectModal({
  onClose,
  onCreate,
  creating,
  onNodes,
  defaultNode = "local",
  feedback = [],
}: {
  onClose: () => void;
  onCreate: (data: ProjectInput) => Promise<void>;
  creating: boolean;
  onNodes: () => void;
  defaultNode?: string;
  feedback?: FeedbackItem[];
}) {
  const [node, setNode] = useState(defaultNode),
    [name, setName] = useState(""),
    [path, setPath] = useState(""),
    [description, setDescription] = useState("");
  const config = useConnections();
  const hostReady = hostChoices(config.data).some(item => item.id === node && item.ready);
  const remote = config.data?.nodes?.find(item => item.id === node);
  const needsPath = !!remote && !remote.project_root?.startsWith("/");
  const canCreate = !creating && !!name.trim() && hostReady && !config.error && (!needsPath || !!path.trim());
  const requestKey = useRef<{ signature: string; id: string } | undefined>(
    undefined,
  );
  function submit(e: FormEvent) {
    e.preventDefault();
    if (!canCreate) return;
    const signature = JSON.stringify([
      node,
      name.trim(),
      path.trim(),
      description.trim(),
    ]);
    if (!requestKey.current || requestKey.current.signature !== signature)
      requestKey.current = { signature, id: crypto.randomUUID() };
    if (name.trim())
      void onCreate({
        name: name.trim(),
        path: path.trim(),
        description: description.trim(),
        node_id: node,
        workspace_only: true,
        request_id: requestKey.current.id,
      });
  }
  return (
    <SettingsDialog title="创建项目" onClose={onClose} busy={creating}>
      <form className="modal-form" onSubmit={submit}>
        <label>
          <span>在哪台机器上工作</span>
          <HostSelector value={node} onChange={setNode} />
        </label>
        <label>
          <span>项目名称</span>
          <input
            autoFocus
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="例如：relay-console"
          />
        </label>
        <label>
          <span>默认工作目录{needsPath ? "（必填）" : "（可选）"}</span>
          <input
            aria-label="项目目录"
            required={needsPath}
            value={path}
            onChange={(e) => setPath(e.target.value)}
            placeholder="节点上的绝对路径"
          />
          <small className="field-hint project-path-hint">
            {needsPath ? "所选节点没有默认项目目录。请填写项目在这台机器上的绝对路径。" :
              "助手在这个目录里读写文件。可以是已有的代码仓库，也可以是空目录。不填就用这台机器的默认项目目录。"}
          </small>
        </label>
        <label>
          <span>项目说明（可选）</span>
          <textarea
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            rows={3}
          />
        </label>
        <div className="modal-foot">
          <Button
            className="button secondary"
            type="button"
            onClick={onClose}
            disabled={creating}
          >
            取消
          </Button>
          <Button
            className="button primary"
            type="submit"
            disabled={!canCreate}
          >
            {creating ? "保存中…" : "创建项目"}
          </Button>
        </div>
        <FeedbackPopover
          className="project-registration-feedback"
          side="bottom"
          label="操作结果"
          items={config.error ? [{ id: "nodes", message: "节点暂不可读取。", tone: "error", actions: <Button type="button" onClick={config.refresh}>重试</Button> }]
            : config.data && !hostReady ? [{ id: "host", message: "所选节点尚不可用，请先完成接入或选择其他节点。", tone: "warning",
              actions: <Button type="button" onClick={onNodes}>去节点</Button> }] : feedback}
        />
      </form>
    </SettingsDialog>
  );
}

export default function App() {
  const [state, setState] = useState<RelayState | null>(null),
    [loading, setLoading] = useState(true),
    [busy, setBusy] = useState(false);
  const [feedback, setFeedback] = useState<{
      message: string;
      tone: "error" | "info";
    }>();
  const [connection, setConnection] = useState<"idle" | "live" | "reconnecting">("idle"),
    [connectionStale, setConnectionStale] = useState(false),
    [route, setRoute] = useState(readLocation);
  const updateConnection = useCallback((live: boolean) => setConnection(live ? "live" : "reconnecting"), []);
  useEffect(() => {
    if (connection !== "reconnecting") {
      setConnectionStale(false);
      return;
    }
    const timer = setTimeout(() => setConnectionStale(true), 30_000);
    return () => clearTimeout(timer);
  }, [connection]);
  const inLiveConversation =
    route.view === "superagent" &&
    (route.project === "@private"
      ? !["memory", "inbox"].includes(route.section)
      : Boolean(route.task) || route.section === "assistant");
  const [projectModal, setProjectModal] = useState(false),
    [navigationOpen, setNavigationOpen] = useState(false),
    [collapsed, setCollapsed] = useState(false);
  const [compact, setCompact] = useState(
    () => window.matchMedia("(max-width: 900px)").matches,
  );
  const [sidebarMount, setSidebarMount] = useState<HTMLDivElement | null>(null);
  const navigationRef = useRef<HTMLDivElement>(null),
    authGeneration = useRef(0),
    refreshInFlight = useRef<Promise<void> | null>(null),
    refreshAgain = useRef(false);
  const hidden = compact && !navigationOpen;
  useEffect(() => {
    const m = window.matchMedia("(max-width: 900px)");
    const update = () => setCompact(m.matches);
    m.addEventListener("change", update);
    return () => m.removeEventListener("change", update);
  }, []);
  useEffect(() => {
    if (!compact && collapsed) {
      if (document.activeElement === document.body || navigationRef.current?.contains(document.activeElement))
        document.querySelector<HTMLButtonElement>(".has-context-navigation .desktop-sidebar-toggle")?.focus();
    } else if (hidden && navigationRef.current?.contains(document.activeElement))
      document
        .querySelector<HTMLButtonElement>(
          compact ? ".compact-navigation button" : ".desktop-sidebar-toggle",
        )
        ?.focus();
  }, [hidden, compact, collapsed]);
  useEffect(() => {
    const back = () => {
      setRoute(readLocation());
      setNavigationOpen(false);
    };
    window.addEventListener("popstate", back);
    return () => window.removeEventListener("popstate", back);
  }, []);
  useEffect(() => {
    const close = (e: KeyboardEvent) => {
      if (e.key === "Escape") setNavigationOpen(false);
    };
    window.addEventListener("keydown", close);
    return () => window.removeEventListener("keydown", close);
  }, []);
  useEffect(() => {
    try {
      for (const key of Object.keys(sessionStorage))
        if (
          /^relay:(task-form|session-form|supervisor|thread|task:|agent:)/.test(
            key,
          )
        )
          sessionStorage.removeItem(key);
    } catch {
      /* Optional browser storage. */
    }
    const current = readLocation(),
      p = new URLSearchParams();
    p.set("view", current.view);
    p.set("project", current.project);
    if (current.task) p.set("task", current.task);
    if (current.router) p.set("conversation", "router");
    if (current.workspace) p.set("workspace", current.workspace);
    if (current.chat) p.set("chat", current.chat);
    if (current.section) p.set("section", current.section);
    const wikiPage = new URLSearchParams(location.search).get("wikiPage");
    if (current.section === "wiki" && wikiPage) p.set("wikiPage", wikiPage);
    history.replaceState(null, "", `?${p}`);
  }, []);
  function navigate(
    view: View,
    project = route.project,
    task = "",
    router = false,
    extra: { workspace?: string; chat?: string; section?: string; replace?: boolean } = {},
  ) {
    const next = {
      view,
      project,
      task,
      router,
      workspace: extra.workspace ?? route.workspace,
      chat: extra.chat || "",
      section: extra.section || "",
    };
    setRoute(next);
    setNavigationOpen(false);
    if (JSON.stringify(next) === JSON.stringify(route)) return;
    const p = new URLSearchParams({ view, project });
    if (task) p.set("task", task);
    if (router) p.set("conversation", "router");
    if (next.workspace) p.set("workspace", next.workspace);
    if (next.chat) p.set("chat", next.chat);
    if (next.section) p.set("section", next.section);
    // An automatic redirect replaces the entry it came from; otherwise Back
    // would land on the redirecting page and be sent forward again.
    if (extra.replace) history.replaceState(null, "", `?${p}`);
    else history.pushState(null, "", `?${p}`);
  }
  const refresh = useCallback(async () => {
    if (refreshInFlight.current) {
      refreshAgain.current = true;
      return refreshInFlight.current;
    }
    const pending = (async () => {
      do {
        refreshAgain.current = false;
        const generation = authGeneration.current;
        try {
          const incoming = await request<RelayState>("/api/state");
          if (generation !== authGeneration.current) continue;
          incoming.projects ||= [];
          setState((old) =>
            old &&
            old.actor.id === incoming.actor.id &&
            old.revision > incoming.revision
              ? old
              : incoming,
          );
          setConnection("live");
        } catch (error) {
          if (generation !== authGeneration.current) continue;
          if (error instanceof ApiError && error.status === 401) setState(null);
          else {
            setConnection("reconnecting");
            setFeedback({
              message: error instanceof Error ? error.message : "状态读取失败",
              tone: "error",
            });
          }
        } finally {
          setLoading(false);
        }
      } while (refreshAgain.current);
    })().finally(() => {
      refreshInFlight.current = null;
    });
    refreshInFlight.current = pending;
    return pending;
  }, []);
  useEffect(() => {
    void refresh();
  }, [refresh]);
  // Invite and DingTalk-link tokens arrive in the URL once. Keep them in
  // memory and strip them from the address bar so they are not left in
  // history or copied along with a page link.
  const [inviteCode, setInviteCode] = useState(() => new URLSearchParams(location.search).get("invite") || "");
  const [bindToken, setBindToken] = useState(() => new URLSearchParams(location.search).get("bind") || "");
  useEffect(() => {
    const p = new URLSearchParams(location.search);
    if (!p.has("invite") && !p.has("bind")) return;
    p.delete("invite");
    p.delete("bind");
    history.replaceState(history.state, "", `${location.pathname}${p.size ? `?${p}` : ""}`);
  }, []);
  async function signedIn() {
    authGeneration.current++;
    setInviteCode("");
    await refresh();
  }
  async function logout() {
    try {
      await request("/api/logout", { method: "POST" });
      authGeneration.current++;
      setState(null);
      navigate("superagent", "@private", "", false, { workspace: "" });
    } catch (e) {
      setFeedback({ message: String(e), tone: "error" });
    }
  }
  async function command(type: string, payload: Record<string, unknown>) {
    setBusy(true);
    try {
      const result = await request<{ id?: string }>("/api/commands", {
        method: "POST",
        body: JSON.stringify({ type, payload }),
      });
      await refresh();
      setFeedback({ message: "已保存", tone: "info" });
      return result;
    } catch (e) {
      setFeedback({
        message: e instanceof Error ? e.message : "操作失败",
        tone: "error",
      });
      throw e;
    } finally {
      setBusy(false);
    }
  }
  async function createProject(data: ProjectInput, workspaceId?: string) {
    if (!workspaceId) {
      setFeedback({ message: "请先选择工作空间。", tone: "error" });
      return;
    }
    setBusy(true);
    try {
      const result = await request<{ id: string }>("/api/projects", {
        method: "POST",
        body: JSON.stringify({
          id: data.request_id,
          workspaceId,
          name: data.name,
          description: data.description,
          nodeId: data.node_id,
          directory: data.path,
        }),
      });
      await refresh();
      setProjectModal(false);
      navigate("superagent", result.id, "", false, { workspace: workspaceId });
    } catch (e) {
      setFeedback({
        message: e instanceof Error ? e.message : "项目创建失败",
        tone: "error",
      });
    } finally {
      setBusy(false);
    }
  }
  if (loading)
    return (
      <div className="loading-shell">
        <Loader2 className="spin" />
        <span>正在加载 Relay 工作区…</span>
      </div>
    );
  if (inviteCode && !state) return <InviteScreen code={inviteCode} onSignedIn={() => void signedIn()} />;
  if (!state) return <LoginScreen onSignedIn={() => void signedIn()} />;

  return (
    <LiveUpdates key={state.actor.id} onState={refresh} onConnection={updateConnection} revision={state.revision}>
    <PeopleProvider>
    {route.view === "superagent" && route.project === "@private" && !navigationOpen && <SetupGuide owner={state.actor.role === "owner"} actorId={state.actor.id} projects={state.projects.length}
      onOpen={view => {
        if (view === "projects") setProjectModal(true);
        else if (view === "nodes") navigate("nodes", "@private");
        else navigate("settings", "@private", "", false, { section: view });
      }} />}
    {bindToken && <BindDialog token={bindToken} actor={state.actor} onDone={linked => { setBindToken(""); if (linked) { void refresh(); setFeedback({ message: "钉钉账号已关联", tone: "info" }); } }} />}
    <WorkspaceScope key={state.actor.id} workspaceId={route.workspace} projects={state.projects}>{scope => (
    <div
      className={`app-shell workspace-shell relay-workbench ${route.view === "projects" || route.view === "superagent" ? "has-context-navigation" : ""} ${navigationOpen ? "navigation-open" : ""} ${collapsed ? "sidebar-collapsed" : ""}`}
    >
      <Button
        className="navigation-backdrop"
        aria-label="关闭导航"
        aria-hidden={!navigationOpen || !compact}
        tabIndex={navigationOpen && compact ? 0 : -1}
        onClick={() => setNavigationOpen(false)}
      />
      <div
        id="workspace-navigation"
        className="workspace-navigation"
        ref={navigationRef}
        inert={hidden}
        aria-hidden={hidden}
      >
        <WorkspaceSidebar
          state={state}
          scope={scope}
          view={route.view}
          projectId={route.project}
          section={route.section || (route.router ? "sessions" : "tasks")}
          connection={connection}
          secondaryHidden={!compact && collapsed}
          onSidebarMount={setSidebarMount}
          onView={(v) => {
            if (v !== "projects") { navigate(v, route.project, "", false, { workspace: scope.workspace?.id }); return; }
            setCollapsed(false);
            if (!(route.view === "superagent" && route.project !== "@private")) {
              const id = scope.projects[0]?.id;
              navigate(id ? "superagent" : "projects", id || "@private", "", false, { workspace: scope.workspace?.id });
            }
            setNavigationOpen(compact);
          }}
          onProject={(id) => {
            setCollapsed(false);
            navigate(id ? "superagent" : "projects", id || "@private", "", false, { workspace: scope.workspace?.id });
            if (!id) setNavigationOpen(compact);
          }}
          onProjectSection={(section, projectId) => navigate("superagent", projectId || route.project, "", false, { section, workspace: scope.workspace?.id })}
          onWorkspace={(id) => {
            const personal = route.view === "superagent" && route.project === "@private";
            setCollapsed(false);
            navigate(route.view === "superagent" && !personal ? "projects" : route.view, "@private", "", false, {
              workspace: id, section: personal ? route.section : "",
            });
            if (route.view === "projects" || route.view === "superagent" && !personal) setNavigationOpen(compact);
          }}
          onProjectCreate={() => {
            setNavigationOpen(false);
            setProjectModal(true);
          }}
          onLogout={() => void logout()}
          onCollapse={() => {
            setCollapsed(true);
            setNavigationOpen(false);
          }}
        />
      </div>
      <main className="main-content">
        <Button
          className="desktop-sidebar-toggle"
          aria-label="展开侧栏"
          title="展开侧栏"
          aria-controls="context-navigation"
          aria-expanded={!collapsed}
          onClick={() => setCollapsed(false)}
        >
          <Menu size={18} />
        </Button>
        <div className="compact-navigation">
          <Button
            aria-label="打开导航与设置"
            aria-expanded={navigationOpen}
            aria-controls="workspace-navigation"
            onClick={() => setNavigationOpen(!navigationOpen)}
          >
            <Menu size={18} />
            导航与设置
          </Button>
          <span>relay</span>
        </div>
        {(route.view === "nodes" || route.view === "settings") && <header className="topbar">
          <div className="topbar-title">
            <h1>
              {titles[route.view]}
            </h1>
          </div>
          <Button
            className="icon-button"
            title="刷新状态"
            onClick={() => void refresh()}
          >
            <RefreshCw size={17} />
          </Button>
        </header>}
        {route.view === "superagent" &&
          (route.project === "@private" ? (
            <PersonalWorkspace
              key={`${state.actor.id}:${scope.workspace?.id || "loading"}`}
              scope={scope}
              sidebarMount={sidebarMount}
              onCollapse={() => { setCollapsed(true); setNavigationOpen(false); }}
              projects={state.projects}
              actorId={state.actor.id}
              owner={state.actor.role === "owner"}
              route={{
                workspace: scope.workspace?.id,
                conversation: route.chat,
                section: route.section,
              }}
              onNavigate={(value) =>
                navigate("superagent", "@private", "", false, {
                  workspace: value.workspace,
                  chat: value.conversation,
                  section: value.section,
                })
              }
              onTask={(project, task, section) =>
                navigate("superagent", project, task, false, { section, workspace: scope.workspace?.id })
              }
            />
          ) : (
            <ProjectWorkspace
              key={`${state.actor.id}:${route.project}`}
              projectId={route.project}
              taskId={route.task}
              section={route.section || (route.router ? "sessions" : "tasks")}
              actorId={state.actor.id}
              owner={state.actor.role === "owner"}
              onNavigate={(task, section) =>
                navigate("superagent", route.project, task, false, { section, workspace: scope.workspace?.id })
              }
              onLeave={() => {
                void refresh();
                navigate("superagent", "@private");
              }}
            />
          ))}
        {route.view === "projects" && (
          <ProjectEntry scope={scope} canCreate={state.actor.role === "owner"} onCreate={() => setProjectModal(true)} onOpen={id => {
            navigate("superagent", id, "", false, { workspace: scope.workspace?.id, replace: true });
            setNavigationOpen(compact);
          }} />
        )}
        {route.view === "nodes" && (
          <NodesPage
            owner={state.actor.role === "owner"}
            actorId={state.actor.id}
            projects={state.projects}
          />
        )}
        {route.view === "settings" && (
          <SettingsPage
            key={state.actor.id}
            state={state}
            section={route.section}
            onTab={section => navigate("settings", route.project, "", false, { section })}
            refresh={() => void refresh()}
            saving={busy}
            save={(data) => command("settings.update", data)}
          />
        )}
      </main>
      <FeedbackPopover
        className="global-feedback"
        side="bottom"
        label="操作结果"
        items={[
          ...(scope.error ? [{ id: "workspace-error", message: scope.error, tone: "error" as const,
            actions: <Button type="button" variant="secondary" onClick={scope.refresh}>重试</Button> }] : []),
          ...(!scope.workspace && !scope.error ? [{ id: "workspace-loading", message: "正在读取工作空间…", loading: true }] : []),
          ...(feedback && !projectModal ? [{ id: "action", ...feedback }] : []),
          ...(connectionStale && !inLiveConversation && !projectModal
            ? [
                {
                  id: "connection",
                  tone: "warning" as const,
                  message: "页面暂时收不到更新，正在重试。已显示的内容可能不是最新。",
                },
              ]
            : []),
        ]}
      />
      {projectModal && (
        <ProjectModal
          onClose={() => setProjectModal(false)}
          onNodes={() => { setProjectModal(false); navigate("nodes"); }}
          onCreate={async data => { await createProject(data, scope.workspace?.id); scope.refreshProjects(); }}
          creating={busy}
          defaultNode={state.settings.default_node}
          feedback={feedback ? [{ id: "action", ...feedback }] : []}
        />
      )}
    </div>
    )}</WorkspaceScope>
    </PeopleProvider>
    </LiveUpdates>
  );
}
