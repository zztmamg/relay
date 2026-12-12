import { useState } from "react";
import { request } from "./api";
import { Button } from "./ui/Button";
import { Select } from "./ui/Select";
import { FeedbackPopover } from "./ui/FeedbackPopover";
import { enc, json, useOperation, useResource, type Schema } from "./product";

export function NodeShares({
  nodeId,
  actorId,
  projects,
  canCreate,
  admin = false,
}: {
  nodeId: string;
  actorId: string;
  projects: { id: string; name: string }[];
  canCreate: boolean;
  admin?: boolean;
}) {
  const base = `/api/nodes/${enc(nodeId)}/shares`;
  const resource = useResource<{ shares: Schema["NodeShare"][] }>(base, 5000),
    op = useOperation();
  const [projectId, setProjectId] = useState("");
  const [requireApproval, setRequireApproval] = useState(false);
  const write = async (id: string, version: number, withdraw: boolean) => {
    const value = await op.run(
      () =>
        request(
          `${base}/${enc(id)}${withdraw ? "/withdraw" : ""}`,
          json(withdraw ? "POST" : "PUT", { expectedVersion: version, ...(!withdraw && (version ? resource.data?.shares.find(s=>s.projectId===id)?.requireApproval : requireApproval) ? { requireApproval: true } : {}) }),
        ),
      withdraw
        ? "已请求收回共享。"
        : "已共享。",
    );
    if (value) resource.refresh();
  };
  return (
    <section className="product-node-shares">
      <h3>项目共享</h3>
      {resource.data?.shares.map((s) => (
        <div className="product-member" key={s.projectId}>
          <span>
            {projects.find((p) => p.id === s.projectId)?.name || s.projectId}
            <small>
              {" "}
              ·{" "}
              {
                { active: "已共享", draining: "等待退出", withdrawn: "已撤销" }[
                  s.state
                ]
              }
            </small>
            {s.requireApproval && <small> · 需申请</small>}
            {s.reason && <p className="product-muted">{s.reason}</p>}
          </span>
          {(s.ownerId === actorId || admin) && s.state === "active" && (
            <Button
              disabled={op.busy}
              onClick={() => void write(s.projectId, s.version, true)}
            >
              收回共享
            </Button>
          )}
          {(s.ownerId === actorId || admin) &&
            s.state === "withdrawn" &&
            projects.some((p) => p.id === s.projectId) && (
              <Button
                disabled={op.busy}
                onClick={() => void write(s.projectId, s.version, false)}
              >
                重新共享
              </Button>
            )}
        </div>
      ))}
      {canCreate && (
        <form
          className="product-inline-actions"
          onSubmit={(e) => {
            e.preventDefault();
            if (projectId)
              void write(
                projectId,
                resource.data?.shares.find((s) => s.projectId === projectId)
                  ?.version || 0,
                false,
              );
          }}
        >
          <Select
            aria-label={`将 ${nodeId} 共享给项目`}
            value={projectId}
            onValueChange={setProjectId}
          >
            <option value="">选择项目</option>
            {projects
              .filter(
                (p) =>
                  !resource.data?.shares.some(
                    (s) => s.projectId === p.id && s.state !== "withdrawn",
                  ),
              )
              .map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
          </Select>
          {nodeId !== "local" && <label className="access-choice"><input type="checkbox" checked={requireApproval}
            onChange={e => setRequireApproval(e.target.checked)} />访问需申请（仅记录审批）</label>}
          <Button type="submit" disabled={op.busy || !projectId}>
            共享节点
          </Button>
        </form>
      )}
      <FeedbackPopover
        label="节点共享反馈"
        items={[
          ...(op.feedback ? [{ id: "action", ...op.feedback }] : []),
          ...(resource.error
            ? [{ id: "read", message: resource.error, tone: "error" as const }]
            : []),
        ]}
      />
    </section>
  );
}
