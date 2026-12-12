import { Button } from "./ui/Button";
import { DisclosureSummary } from "./ui/DisclosureSummary";
import { Select } from "./ui/Select";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { useEffect, useRef, useState } from "react";
import { PatchDiff } from "@pierre/diffs/react";
import { request } from "./api";
import { useHostNames } from "./Connections";

type Comment = { id: string; version: string; path: string; side: "additions" | "deletions"; line: number; text: string; actor: { id: string; name: string }; created_at: string };
export type TaskChanges = { node_id: string; directory?: string; observed_at: string; task_id: string; epoch: number; scope: "working" | "candidate";
  version: string; base_commit: string; candidate_commit: string; truncated: boolean;
  files: { previous_path?: string; path: string; status: string; diff: string; binary: boolean; truncated: boolean; error?: string }[]; comments?: Comment[] };

export function ChangesPanel({ taskId, candidate, revision, endpoint, candidateLabel = "候选版本" }: {
  taskId: string; candidate: string; revision: string; endpoint?: string; candidateLabel?: string;
}) {
  const hostNames = useHostNames();
  const [scope, setScope] = useState<"working" | "candidate">("working");
  const [split, setSplit] = useState(false), [selected, setSelected] = useState("");
  const [snapshot, setSnapshot] = useState<{ source: string; data: TaskChanges }>();
  const [error, setError] = useState(""), [loading, setLoading] = useState(true), [reload, setReload] = useState(0);
  const [anchor, setAnchor] = useState<{ path: string; side: "additions" | "deletions"; line: number; version: string; source: string } | null>(null);
  const [text, setText] = useState(""), [busy, setBusy] = useState(false);
  const saving = useRef<AbortController | undefined>(undefined);
  const source = endpoint || `/api/tasks/${encodeURIComponent(taskId)}/changes`;
  const data = snapshot?.source === source && snapshot.data.task_id === taskId && snapshot.data.scope === scope ? snapshot.data : undefined;
  const stale = !!anchor && (anchor.source !== source || anchor.version !== data?.version);
  useEffect(() => { if (scope === "candidate" && !candidate) { setScope("working"); setAnchor(null); } }, [scope, candidate]);
  useEffect(() => {
    const controller = new AbortController();
    setLoading(true); setError("");
    void request<TaskChanges>(`${source}${source.includes("?") ? "&" : "?"}scope=${scope}`, { signal: controller.signal })
      .then(result => { if (!controller.signal.aborted) setSnapshot({ source, data: result }); })
      .catch(error => { if (!controller.signal.aborted) setError(error instanceof Error ? error.message : "读取失败"); })
      .finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [source, scope, revision, reload]);
  useEffect(() => () => saving.current?.abort(), [source]);
  async function save() {
    if (!anchor || stale || busy || loading || !text.trim()) return;
    const controller = saving.current = new AbortController();
    const { source: _source, ...location } = anchor;
    const payload = { task_id: taskId, scope, ...location, text };
    setBusy(true); setError("");
    try {
      await request(endpoint || "/api/commands", { method: "POST", signal: controller.signal,
        body: JSON.stringify(endpoint ? payload : { type: "change.comment", payload }) });
      if (!controller.signal.aborted) { setAnchor(null); setText(""); setReload(value => value + 1); }
    } catch (error) { if (!controller.signal.aborted) setError(error instanceof Error ? error.message : "评论失败"); }
    finally { if (!controller.signal.aborted) setBusy(false); }
  }
  const files = data?.files || [];
  return <div className="professional-changes">
    <FeedbackPopover label="差异反馈" items={[
      ...(error ? [{ id: "error", message: error, tone: "error" as const }] : []),
      ...(loading ? [{ id: "loading", message: "正在读取变更…", loading: true }] : []),
      ...(stale ? [{ id: "stale", message: "代码版本已变化，请重新选择行。草稿已保留。", tone: "warning" as const }] : []),
      ...(data?.truncated ? [{ id: "truncated", message: "部分文件过大，已保留文件条目并省略正文。", tone: "warning" as const }] : []),
    ]}/>
    <div className="diff-controls">
      <Select aria-label="变更来源" disabled={busy} value={scope} onValueChange={value => { setScope(value as typeof scope); setAnchor(null); }}>
        <option value="working">工作现场 · 含未提交文件</option><option value="candidate" disabled={!candidate}>{candidateLabel}</option>
      </Select>
      <Button className="button secondary small" onClick={() => setSplit(!split)}>{split ? "统一视图" : "并排视图"}</Button>
      <Button className="button secondary small" disabled={loading} onClick={() => setReload(value => value + 1)}>刷新</Button>
    </div>
    <p className="diff-summary field-hint" title={data?.directory}>
      {data ? `${scope === "candidate" ? candidateLabel : "当前工作目录"} · ${hostNames[data.node_id || "local"] || data.node_id} · 基线 ${data.base_commit.slice(0, 12) || "尚未创建"}${scope === "candidate" ? ` → ${data.candidate_commit.slice(0, 12)}` : ""}` : "代码来源版本"}
    </p>
    <Select aria-label="筛选变更文件" value={files.some(file => file.path === selected) ? selected : ""} onValueChange={setSelected}>
      <option value="">全部文件（{files.length}）</option>{files.map(file => <option value={file.path} key={file.path}>{file.status} · {file.path}</option>)}
    </Select>
    <div className="diff-results">
      {data && !files.length && <p>{data.base_commit ? "当前来源没有文件差异。" : "任务尚未建立可比较的工作目录和基线。"}</p>}
      {files.filter(file => !selected || !files.some(item => item.path === selected) || file.path === selected).map(file => <section key={file.path} className="diff-file">
        <h4>{file.status} · {file.previous_path ? `${file.previous_path} → ` : ""}{file.path}</h4>
        {file.error || file.binary || file.truncated ? <p>{file.error ? `读取失败：${file.error}` : file.binary ? "二进制文件，无法按行展示。" : "文件过大，正文未加载。"}</p>
          : file.diff ? <PatchDiff patch={file.diff} options={{ diffStyle: split ? "split" : "unified", themeType: "light",
            onLineNumberClick: line => !busy && !loading && setAnchor({ path: file.path, side: line.annotationSide, line: line.lineNumber, version: data!.version, source }) }}
            lineAnnotations={(data?.comments || []).filter(comment => comment.path === file.path && comment.version === data?.version)
              .map(comment => ({ lineNumber: comment.line, side: comment.side, metadata: comment }))}
            renderAnnotation={({ metadata: comment }) => <div className="diff-comment"><strong>{comment.actor.name || comment.actor.id}</strong><p>{comment.text}</p></div>}/>
            : <p>此文件没有可显示的文本差异。</p>}
      </section>)}
      {(data?.comments || []).some(comment => comment.version !== data?.version) && <details><DisclosureSummary>历史版本评论</DisclosureSummary>
        {data!.comments!.filter(comment => comment.version !== data?.version).map(comment => <article className="diff-comment" key={comment.id}>
          <strong>{comment.path}:{comment.line} · 旧版本</strong><p>{comment.text}</p>
        </article>)}
      </details>}
    </div>
    {anchor && <form className="line-comment-form" onSubmit={event => { event.preventDefault(); void save(); }}>
      <strong>{anchor.path} · {anchor.side === "additions" ? "新" : "旧"}行 {anchor.line}</strong>
      <textarea aria-label="行评论" disabled={busy} value={text} onChange={event => setText(event.target.value)} rows={3}/>
      <Button className="button primary small" disabled={busy || loading || stale || !text.trim()}>保存评论</Button>
      <Button type="button" className="button secondary small" disabled={busy} onClick={() => setAnchor(null)}>关闭评论</Button>
    </form>}
  </div>;
}
