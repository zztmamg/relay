import * as Popover from "@radix-ui/react-popover";
import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import { Check, ChevronDown, ChevronLeft, ChevronRight, Loader2, RefreshCw, Search } from "lucide-react";
import { request } from "./api";
import { Button } from "./ui/Button";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { reasoningLabel } from "./modelCatalog";
import css from "./ui/DshModelSelect.module.css";

export type ModelRoute = { provider: string; model: string; reasoningEffort?: string };
export type ModelGroup = { id: string; name: string; sourceProviderId?: string; models: { id: string; name: string; reasoning?: {
  efforts: { id: string; name: string }[]; defaultEffort?: string;
} }[] };
type ModelCatalog = { catalog: { default?: ModelRoute; groups: ModelGroup[]; failures: { name: string; message: string }[] }; unavailable: { provider: string; reason: string }[] };
type Pane = "root" | "model" | "effort";

/** DSH ModelSelect's two-level UI; existing Relay endpoints own selection. */
export function SessionModelSelector({ session, endpoint, compact = false }: {
  session: {
    model?: { next: ModelRoute | null; lastUsed: ModelRoute | null };
    projections?: Record<string, any>;
  };
  endpoint: string;
  compact?: boolean;
}) {
  const incoming = session.model?.next;
  const [selection, setSelection] = useState(incoming);
  const [groups, setGroups] = useState<ModelGroup[]>([]);
  const [open, setOpen] = useState(false);
  const [pane, setPane] = useState<Pane>("root");
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(false);
  const [pending, setPending] = useState<ModelRoute | null>(null);
  const [error, setError] = useState("");
  const menu = useRef<HTMLDivElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const rootFocus = useRef<"model" | "effort">("model");
  useEffect(() => setSelection(incoming), [incoming?.provider, incoming?.model, incoming?.reasoningEffort]);
  const choices = groups.flatMap(group => group.models.map(model => ({ group, model })));
  const current = choices.find(choice => choice.group.id === selection?.provider && choice.model.id === selection.model);
  const efforts = current?.model.reasoning?.efforts || [];
  const currentEffort = selection?.reasoningEffort ?? current?.model.reasoning?.defaultEffort;
  const used = session.model?.lastUsed;
  const changed = used && selection && (used.provider !== selection.provider || used.model !== selection.model || used.reasoningEffort !== selection.reasoningEffort);
  const currentName = current?.model.name || selection?.model || "选择模型";
  const pressure = session.projections?.contextPressure as { projectedTokens?: number; pressureTokens?: number; contextWindow?: number } | undefined;
  const contextUsed = pressure?.projectedTokens ?? pressure?.pressureTokens;
  const contextWindow = pressure?.contextWindow;
  const contextPercent = contextWindow && contextUsed !== undefined ? Math.round((contextUsed / contextWindow) * 100) : undefined;
  const breakdown = session.projections?.contextBreakdown as { systemTokens?: number; toolsTokens?: number; messageTokens?: number } | undefined;
  const contextTitle = contextWindow && contextUsed !== undefined
    ? `约 ${contextUsed.toLocaleString()} / ${contextWindow.toLocaleString()} Token${breakdown ? ` · 系统说明 ${breakdown.systemTokens ?? 0} · 工具定义 ${breakdown.toolsTokens ?? 0} · 对话 ${breakdown.messageTokens ?? 0}` : ""}`
    : undefined;
  // Display one section per configured provider while retaining each choice's
  // exact DSH route for selection, current-model matching, and effort metadata.
  const filtered = Array.from(choices.reduce((providers, choice) => {
    if (!`${choice.model.name} ${choice.model.id} ${choice.group.name}`.toLocaleLowerCase().includes(query.trim().toLocaleLowerCase())) return providers;
    const id = choice.group.sourceProviderId || choice.group.id;
    let provider = providers.get(id);
    if (!provider) {
      provider = { id, name: choice.group.name, items: [] };
      providers.set(id, provider);
    }
    provider.items.push(choice);
    return providers;
  }, new Map<string, { id: string; name: string; items: typeof choices }>()).values());
  const busy = pending !== null;
  async function load() {
    if (loading) return;
    setLoading(true); setError("");
    try {
      const value = await request<ModelCatalog>("/api/superagent/models");
      setGroups(value.catalog.groups);
      if (!selection && value.catalog.default) setSelection(value.catalog.default);
      setError([...value.catalog.failures.map(item => `${item.name}：${item.message}`), ...value.unavailable.map(item => `${item.provider}：${item.reason}`)].join("\n"));
    } catch (failure) { setError(failure instanceof Error ? failure.message : "模型列表读取失败"); }
    finally { setLoading(false); }
  }
  async function select(next: ModelRoute) {
    if (busy) return;
    setPending(next); setError("");
    try {
      await request(endpoint, { method: "POST", body: JSON.stringify(next) });
      setSelection(next); setOpen(false);
    } catch (failure) { setError(failure instanceof Error ? failure.message : "模型选择失败"); }
    finally { setPending(null); }
  }
  useLayoutEffect(() => {
    if (!open) return;
    if (pane === "model" && search.current) { search.current.focus(); return; }
    const target = pane === "root"
      ? menu.current?.querySelector<HTMLButtonElement>(`[data-pane="${rootFocus.current}"]`)
      : menu.current?.querySelector<HTMLButtonElement>('[data-model-option][aria-checked="true"]')
        || menu.current?.querySelector<HTMLButtonElement>("[data-model-option]:not(:disabled)");
    target?.focus({ preventScroll: true });
  }, [open, pane]);
  const show = (next: "model" | "effort") => { rootFocus.current = next; setPane(next); };
  const keyboard = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === "Escape" && pane !== "root") {
      event.preventDefault(); event.stopPropagation(); setPane("root"); return;
    }
    const input = event.target instanceof HTMLInputElement;
    if (event.key === "ArrowLeft" && !input && pane !== "root") { event.preventDefault(); setPane("root"); return; }
    if (!["ArrowUp", "ArrowDown", "Home", "End"].includes(event.key) || input && ["Home", "End"].includes(event.key)) return;
    const rows = Array.from(menu.current?.querySelectorAll<HTMLButtonElement>("[data-model-option]:not(:disabled)") || []);
    if (!rows.length) return;
    event.preventDefault();
    const index = rows.indexOf(document.activeElement as HTMLButtonElement);
    const next = event.key === "Home" ? 0 : event.key === "End" ? rows.length - 1
      : event.key === "ArrowDown" ? (index + 1) % rows.length : (index + rows.length - 1) % rows.length;
    rows[next]?.focus();
  };
  return <span className={css.root} data-compact={compact}>
    <Popover.Root open={open} onOpenChange={value => {
      setOpen(value);
      if (value) { setPane("root"); setQuery(""); rootFocus.current = "model"; void load(); }
    }}>
      <Popover.Trigger asChild><Button type="button" variant="plain" className={css.trigger}
        aria-label="选择模型与思考等级" title={`${currentName} · ${reasoningLabel(currentEffort)}`}>
        <span className={css.triggerLabel}>{currentName}</span>
        {currentEffort && <span className={css.triggerEffort}>{reasoningLabel(currentEffort)}</span>}
        {busy ? <Loader2 size={12} className="spin" /> : <ChevronDown size={12} />}
      </Button></Popover.Trigger>
      <Popover.Portal><Popover.Content ref={menu} className={css.menu} side="top" align="start" sideOffset={8}
        collisionPadding={12} avoidCollisions aria-label="模型与思考等级" onKeyDown={keyboard}>
        {pane === "root" ? <>
          <Button type="button" variant="plain" className={css.option} data-model-option data-pane="model" disabled={busy} onClick={() => show("model")}>
            <span>模型</span><span className={css.value}>{currentName}</span><ChevronRight size={14} />
          </Button>
          <Button type="button" variant="plain" className={css.option} data-model-option data-pane="effort"
            disabled={busy || !selection || !efforts.length && !selection.reasoningEffort} onClick={() => show("effort")}>
            <span>思考等级</span><span className={css.value}>{reasoningLabel(currentEffort)}</span><ChevronRight size={14} />
          </Button>
          {contextPercent !== undefined && (
            <div className={css.contextRow} title={contextTitle} aria-label={`上下文已用约 ${contextPercent}%${contextTitle ? `，${contextTitle}` : ""}`}>
              <span>上下文</span>
              <span className={css.value}>已用约 {contextPercent}%</span>
              {breakdown && (
                <div className={css.contextBreakdown}>
                  约 {contextUsed!.toLocaleString()} / {contextWindow!.toLocaleString()} Token · 系统 {breakdown.systemTokens ?? 0} · 工具 {breakdown.toolsTokens ?? 0} · 对话 {breakdown.messageTokens ?? 0}
                </div>
              )}
            </div>
          )}
        </> : <>
          <div className={css.heading}>
            <Button type="button" variant="plain" className={css.back} aria-label="返回模型菜单" onClick={() => setPane("root")}><ChevronLeft size={14} /></Button>
            <span>{pane === "model" ? "选择模型" : "思考等级"}</span>
            {pane === "model" && <Button type="button" variant="plain" className={css.refresh} aria-label="刷新模型列表" title="刷新模型列表" disabled={loading || busy} onClick={() => void load()}><RefreshCw size={14} className={loading ? "spin" : undefined} /></Button>}
          </div>
          {pane === "model" ? <>
            {choices.length > 4 && <label className={css.search}><Search size={14} /><input ref={search} aria-label="搜索模型" placeholder="搜索模型" value={query} onChange={event => setQuery(event.target.value)} /></label>}
            <div className={css.groups}>
              {filtered.map(provider => <section key={provider.id} className={css.group} aria-label={provider.name}>
                <div className={css.groupLabel}>{provider.name}</div>
                {provider.items.map(({ group, model }) => <Button key={`${group.id}/${model.id}`} type="button" variant="plain" className={css.option}
                  data-model-option role="menuitemradio" aria-checked={selection?.provider === group.id && selection.model === model.id}
                  title={model.id} disabled={busy} onClick={() => void select({ provider: group.id, model: model.id,
                    ...(model.reasoning?.defaultEffort ? { reasoningEffort: model.reasoning.defaultEffort } : {}),
                  })}>
                  <span className={css.name}>{model.name || model.id}</span>
                  {pending?.provider === group.id && pending.model === model.id ? <Loader2 size={14} className="spin" />
                    : selection?.provider === group.id && selection.model === model.id ? <Check size={14} /> : null}
                </Button>)}
              </section>)}
              {!loading && !filtered.length && <div className={css.empty}>{choices.length ? "没有匹配的模型" : "请先在设置中添加模型"}</div>}
            </div>
          </> : <div className={css.groups}>
            <Button type="button" variant="plain" className={css.option} data-model-option role="menuitemradio"
              aria-checked={!selection?.reasoningEffort} disabled={busy || !selection} onClick={() => selection && void select({ provider: selection.provider, model: selection.model })}>
              <span className={css.name}>模型默认</span>{!selection?.reasoningEffort && <Check size={14} />}
            </Button>
            {efforts.map(effort => <Button key={effort.id} type="button" variant="plain" className={css.option} data-model-option
              role="menuitemradio" aria-checked={selection?.reasoningEffort === effort.id} disabled={busy || !selection}
              onClick={() => selection && void select({ provider: selection.provider, model: selection.model, reasoningEffort: effort.id })}>
              <span className={css.name}>{reasoningLabel(effort.id, effort.name)}</span>{selection?.reasoningEffort === effort.id && <Check size={14} />}
            </Button>)}
          </div>}
        </>}
      </Popover.Content></Popover.Portal>
    </Popover.Root>
    {changed && <span className={css.triggerEffort} title={`最近使用 ${used.model}，下一次模型请求使用新选择`}>下次生效</span>}
    <FeedbackPopover className={css.feedback} label="模型选择反馈" side="bottom" items={[
      ...(loading ? [{ id: "model-loading", message: "正在读取模型列表…", loading: true }] : []),
      ...(error ? [{ id: "model-error", message: error, tone: "error" as const }] : []),
    ]} />
  </span>;
}
