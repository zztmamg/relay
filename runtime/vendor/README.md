# 固定上游来源

2026-11-02 引入 [dsh-superagent-prototype](https://github.com/deepseek-ai/dsh-superagent-prototype/tree/6337fc823ce20251c8de8085948165c81aaa701e)，提交 `6337fc823ce20251c8de8085948165c81aaa701e`，MIT 许可证保留于 `superagent/LICENSE`。

`superagent/` 保留上游源码、提示、测试与构建说明；Relay 桥接放在 `../src/`。以源码直接复用任务内核、Store/Effects、Executor、链式资源读取和 DSH Session 管理；不会将整个原型的 GitHub 自动接单或界面默认值作为 Relay 已确认行为。

DSH 固定为 `0.2.1-rc.3`。Relay 适配入口见 [runtime/src](../src/)。

2026-11-18 与上述固定提交逐文件重新对照（`git archive 6337fc8` 后 `diff -r`）：`src` 有以下 10 个文件被修改，`prompts/`、`skills/` 未改。2026-11-03 的旧版本清单写的是 8 个、`core` 未改，漏了 `core/intake.ts` 和 `app/resources.ts`：

| 文件 | Relay 补丁 |
|---|---|
| `src/app/sessions.ts` | 可选远端 Worker 创建/preset/工具钩子；PTC 注册边界展开 Zod JSON schema |
| `src/executor/dsh.ts` | 节点工作区准备、真实停止确认与 unknown 回调；续接时 Git/PR 按适用条件检查；progress 局部问题保留无关子 Agent，整体 handoff 沿原停止行为 |
| `src/app/tools/executor.ts` | GitHub 可选、按交付终点调用宿主 PR claim |
| `src/app/tools/main.ts` | 导出原 routeTool 与 coordinationTools（note/request_status/reply）、缩窄宿主类型，原算法保持 |
| `src/app/outbox.ts` | receipt 入队前可选 Source 文本校验；队列、去重、重试、撤回继续原实现 |
| `src/deployment.ts` | 可选节点 GitHub CLI 解析 |
| `src/sources/github-pull.ts` | 可选 PR lifecycle 绑定，支持不同交付终点 |
| `src/sources/github.ts` | 导出原 watch，增加仅订阅模式，跳过通知箱/全仓扫描；上下文订阅接入原评论/CI轮询及 PR 状态事实，不绑定任务自动结束 |
| `src/core/intake.ts` | **改动了上游核心的订阅扇出**：Relay 明确指定了目标任务的讨论（`meta.targetTicket`）只送给该任务，同一 Thread 的其他订阅不再收到；这类输入在没有订阅者时也不进入 Router 评估队列 |
| `src/app/resources.ts` | 增加可选的 `projectResource` 钩子，`project`、`project/resources` 两个资源读取 Relay 的项目元数据 |
