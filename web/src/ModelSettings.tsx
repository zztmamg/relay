import { useId, useState } from "react";
import { ChevronDown, ChevronRight, Plus, Trash2 } from "lucide-react";
import { Button } from "./ui/Button";
import { Select } from "./ui/Select";
import { DEFAULT_API, effectiveAPI, formatName, formats, reasoningLabel, reasoningLevels, type ConfiguredModel, type Provider } from "./modelCatalog";
import css from "./ui/DshModelSettings.module.css";

function declaredEfforts(model: ConfiguredModel): false | Record<string, string | null> | undefined {
  if (model.reasoningEfforts !== undefined) return model.reasoningEfforts;
  if (model.reasoning === false) return false;
  if (model.thinkingLevelMap) return Object.fromEntries(Object.entries(model.thinkingLevelMap)
    .filter(([level, wire]) => typeof wire === "string" && wire.length > 0 || level === "off" && wire === null));
  return undefined;
}

function ModelReasoning({ model, onChange }: { model: ConfiguredModel; onChange: (model: ConfiguredModel) => void }) {
  const declaration = declaredEfforts(model);
  const mode = declaration === false ? "off" : declaration ? "custom" : "auto";
  const entries = declaration && typeof declaration === "object" ? Object.entries(declaration) : [];
  const [typing, setTyping] = useState<{ level: string; value: string }>();
  const used = entries.map(([level]) => level);
  const write = (efforts: false | Record<string, string | null> | undefined) => {
    const { reasoning: _reasoning, reasoningEfforts: _efforts, thinkingLevelMap: _legacy, ...rest } = model;
    onChange(efforts === undefined ? rest : { ...rest, reasoningEfforts: efforts });
  };
  const replace = (index: number, level: string, wire: string | null) =>
    write(Object.fromEntries(entries.map((entry, at) => at === index ? [level, wire] : entry)));
  return <div className={css.reasoning} role="group" aria-label={`${model.name || model.id} 思考等级设置`}>
    <label className={css.field}><span>思考等级</span><Select aria-label={`${model.id} 思考等级配置`} value={mode} onValueChange={value => {
      setTyping(undefined);
      write(value === "auto" ? undefined : value === "off" ? false : { off: null, low: "low", medium: "medium", high: "high" });
    }}><option value="auto">自动适配模型</option><option value="custom">自定义等级</option><option value="off">不提供等级选择</option></Select></label>
    {mode === "custom" && <>
      <div className={`${css.effortRow} ${css.columnLabels}`}><span>等级</span><span>API 参数值</span><span /></div>
      {entries.map(([level, wire], index) => <div className={css.effortRow} key={level}>
        <Select aria-label={`${model.id} 等级 ${level}`} value={level} onValueChange={next => {
          setTyping(undefined);
          const carried = wire && wire !== level && level !== "off" && next !== "off";
          replace(index, next, carried ? wire : next === "off" ? null : next);
        }}>
          {!reasoningLevels.includes(level) && <option value={level}>{level}</option>}
          {reasoningLevels.filter(choice => choice === level || !used.includes(choice)).map(choice => <option key={choice} value={choice}>{reasoningLabel(choice)} · {choice}</option>)}
        </Select>
        <input aria-label={`${model.id} ${level} API 参数值`} value={typing?.level === level ? typing.value : wire ?? ""}
          placeholder={level === "off" ? "留空不发送" : level}
          onChange={event => {
            const value = event.target.value;
            setTyping({ level, value });
            replace(index, level, value.trim() || (level === "off" ? null : level));
          }} onBlur={() => setTyping(undefined)} />
        <Button type="button" variant="plain" className={css.iconButton}
          aria-label={`移除 ${model.id} 的 ${level} 等级`} title="移除等级"
          disabled={level !== "off" && entries.filter(([entry]) => entry !== "off").length <= 1}
          onClick={() => write(Object.fromEntries(entries.filter(([entry]) => entry !== level)))}><Trash2 size={14} /></Button>
      </div>)}
      <Button type="button" variant="ghost" className={css.addEffort} disabled={used.length >= reasoningLevels.length}
        onClick={() => {
          const highest = Math.max(-1, ...used.map(level => reasoningLevels.indexOf(level)));
          const next = reasoningLevels.find((level, index) => index > highest && !used.includes(level))
            || reasoningLevels.find(level => !used.includes(level));
          if (next) write(Object.fromEntries([...entries, [next, next === "off" ? null : next]]));
        }}><Plus size={13} />添加等级</Button>
    </>}
  </div>;
}

export function ModelSettingsRow({ model, provider, onChange, onRemove }: {
  model: ConfiguredModel; provider: Provider; onChange: (model: ConfiguredModel) => void; onRemove: () => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const panelId = useId();
  const api = effectiveAPI(provider, model);
  const patch = (value: Partial<ConfiguredModel>) => onChange({ ...model, ...value });
  return <article className={css.entry}>
    <div className={css.row}>
      <input aria-label={`模型 ID ${model.id}`} placeholder="模型 ID" value={model.id} onChange={event => patch({ id: event.target.value })} />
      <input aria-label={`${model.id} 显示名称`} placeholder="显示名称" value={model.name || ""} onChange={event => patch({ name: event.target.value || undefined })} />
      <Button type="button" variant="plain" className={css.iconButton} aria-label={`${model.id} 详细配置`} title="详细配置"
        aria-expanded={expanded} aria-controls={panelId} onClick={() => setExpanded(value => !value)}>
        {expanded ? <ChevronDown size={16} /> : <ChevronRight size={16} />}
      </Button>
      <Button type="button" variant="plain" className={`${css.iconButton} ${css.remove}`} aria-label={`移除模型 ${model.id}`} title="移除模型" onClick={onRemove}><Trash2 size={14} /></Button>
    </div>
    {expanded && <div id={panelId} className={css.advanced}>
      <label className={css.field}><span>接口格式</span><Select aria-label={`${model.id} 接口格式`} value={model.api || ""} onValueChange={value => patch({ api: value || undefined })}>
        <option value="">默认 · {formatName(provider.api || DEFAULT_API)}</option>
        {formats.map(([id, name]) => <option key={id} value={id}>{name}</option>)}
      </Select></label>
      <label className={css.field}><span>模型接口地址</span><input aria-label={`${model.id} 接口地址`} placeholder="使用供应商地址" value={model.baseUrl || ""} onChange={event => patch({ baseUrl: event.target.value || undefined })} /></label>
      {(["contextWindow", "maxTokens"] as const).map(field => <label className={css.field} key={field}>
        <span>{field === "contextWindow" ? "上下文长度" : "最大输出 Token"}</span>
        <input aria-label={`${model.id} ${field === "contextWindow" ? "上下文长度" : "最大输出 Token"}`} type="number" min={1}
          placeholder="使用模型默认值" value={model[field] ?? ""} onChange={event => patch({ [field]: event.target.value ? Number(event.target.value) : undefined })} />
      </label>)}
      <div className={css.inputTypes} role="group" aria-label={`${model.id} 输入类型`}>
        <span>输入类型</span>{(["text", "image"] as const).map(type => <label key={type}>
          <input type="checkbox" checked={(model.input || ["text"]).includes(type)} disabled={(model.input || ["text"]).length === 1 && (model.input || ["text"]).includes(type)} onChange={event => {
            const current = model.input || ["text"];
            patch({ input: event.target.checked ? [...current.filter(value => value !== type), type] : current.filter(value => value !== type) });
          }} />{type === "text" ? "文本" : "图片"}
        </label>)}
      </div>
      <ModelReasoning model={model} onChange={onChange} />
      {api === "openai-completions" && <label className={css.field}><span>推理协议</span><Select aria-label={`${model.id} 推理协议`} value={String(model.compat?.thinkingFormat || "auto")} onValueChange={value => {
        const compat = { ...model.compat };
        if (value === "auto") delete compat.thinkingFormat;
        else compat.thinkingFormat = value;
        patch({ compat });
      }}><option value="auto">自动</option><option value="openai">OpenAI</option><option value="zai">GLM / Z.ai</option><option value="qwen">Qwen</option><option value="deepseek">DeepSeek</option></Select></label>}
    </div>}
  </article>;
}
