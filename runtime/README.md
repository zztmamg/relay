# Relay Super-agent runtime

2026-11-13：已删除 Relay 手动 Chat 环境切换接口和 idle preset 扩展。起始绑定保持，Agent 使用固定 DSH 的原生目录／文件／Bash 工具；历史切换回执只作启动兼容，不重放操作。

Node.js 24.9+。复用固定原型的编排、订阅、队列、Worker、子 Agent、召回和持久会话。版本与差异见 [vendor/README.md](vendor/README.md)。

代码工作区所用 Git 须支持固定原型的 `git config --show-scope`（Git 2.26+）；Git 2.25.1 的实际受管运行已被该检查拒绝。无仓库项目不因缺少 Git 而阻止启动。此版本条件不能替代具体节点上 clone/worktree/测试/交付的实际验证。

受管入口 `start.mjs` 在写配置和启动 DSH 前取得 state/home 生命周期锁。备份和恢复须覆盖 PostgreSQL、运行时状态、DSH 及节点目录。还原后应先核对撤销、删除与外部现场，再开放写入。

`relay-backup recovery-inspect` 可在维护锁下读取还原快照的任务、批准、待投递和资源操作关联，保留启动阻挡；此快照清单不能替代备份之后的删除/撤销与现场记录。

```sh
npm ci
npm run typecheck
npm run build
npm test
node start.mjs /absolute/runtime-config.json
```

配置示例（按实际部署填写绝对路径）：

```json
{
  "stateDir": "/var/lib/relay/superagent",
  "socketPath": "/run/relay/superagent.sock",
  "platformSocket": "/run/relay/platform.sock",
  "dshHome": "/var/lib/relay/dsh",
  "cwd": "/var/lib/relay",
  "patches": ["/etc/relay/dsh-models.patch.yml"]
}
```

`patches` 使用同版本 DSH 的供应商配置，不由浏览器传递密钥；可选 `provider`、`model` 指定运行时默认值。项目 Router、Worker 分别选择已装配的供应商与模型。目录和 Unix socket 父目录须由服务账号可访问，socket 为 0600。Go 配置 `RELAY_SUPERAGENT_SOCKET` 指向同一个 socket。通过 Relay 的 DSH 工作台入口绑定项目、交办、审阅方案和查看公开过程。

接回 Relay 现有模型目录时，Go 同时设置 `RELAY_SUPERAGENT_PLATFORM_SOCKET`，与 `platformSocket` 指向同一私有 socket。DSH 用原 `llm-pi-ai` 适配器注册路由，保留单模型协议/端点覆盖和思考强度映射；凭据在每次模型请求时向平台读取，仅配置引用会写入 DSH profile。不支持的协议或额外认证请求头显示具体原因。DSH 原生适配器拥有客户端归属标识，`User-Agent` 使用 DSH 自身值。启动脚本在 SDK 完成初始化后执行 bootstrap，再恢复已有任务；平台暂不可用时不会先用旧路由执行任务。真实模型效果另行验证。

初始方案未批准时，主 Worker 和内部分析子 Agent 受同一工具 guard 限制。方案按具体版本批准；平台记录批准事实后再提交内核。有实际依据且达到约定目标即可完成，不再要求通用逐条工具矩阵，也没有统一最终人工验收；适用的发布／迁移和正式资料批准继续保留。Shell 实际退出状态独立于 `isError` 的事实记录继续有效，工具成功不等于自然语言验收条件成立。

远端节点在配置的 `nodes` 数组装配：`id` 对应项目的 `nodeId`，`ssh` 使用固定版官方 helper 的 `host/workspace/helper/helperHash/launch` 协议。可选消费者同属该节点：`ptc` 为节点 Node 的 `executable` 与 `bootstrapPath`，`skillDirectories` 为节点上现有 Skill 目录；`mcp` 每项指定 `serverName`、节点上的绝对 `command` 和 `args`；`lsp.servers` 每项指定绝对 `command`、`args`、`extensionToLanguage`（如 `{ ".ts": "typescript" }`），可选 `initializationOptions/configuration`。MCP 经已验证 SSH 的 stdio 连接，LSP 复用同节点文件/进程 provider。未配置不会借主机环境补齐。MCP/LSP/PTC 执行仍须先有有效方案批准；安装这些节点依赖是节点配置工作，不由任务启动自动安装。

网页登记和运行时 `nodes` 装配是两步。个人对话、Router、Worker 和子 Agent 的会话均由控制主机承载。执行节点处理绑定的文件和工具操作。

任务结束与执行停止分别记录。停止结果等待原后台清理和前台回合结束，远端还须由原 SSH 连接确认；失联保持 unknown，不能用新连接推断旧进程已停止。后台命令的原 `job/registered`、`job/settled` 事件进入公开过程，并关联到创建调用；后台作业记录结束不自动证明远端资源释放。

`platformSocket` 同时提供当前 Web/IM canonical 身份与项目范围；模型、WSS 工具和投递不得用静态成员配置绕过平台校验。私人消息只在本人明确选择后归档到 Wiki；整理使用无工具 DSH 会话，文件版本提交仍由 Go 知识服务负责。

项目已开放的 MCP 通过 `relay_project_tools` 读取目录及版本，再由 `relay_project_tool` 使用具体版本调用；Go 保留配置、官方 MCP transport 和外部调用回执。普通目录读取不授予执行权限，调用仍须当前方案批准。同 ID 不重发，结果 running/unknown 时不能换 ID 重放相同参数；其他独立查询仍可继续。用户已确认可信 root 执行，凭据型 MCP 通过 `TrustedExecution` 启用，不沿用旧 native 保护标志、不宣称 OS 隔离；目录和返回结果仍不公开密钥。

受管服务模板默认 `User=root/Group=root`。节点 `ssh.host` 未指定用户时使用 `root@host`（覆盖 SSH 别名里的普通 User），显式 `user@host` 才使用该身份，连接失败不回退；父/子 Agent 和节点所有工具共用它。本地手工运行继承当前 UID，不自动 sudo。root 运行需要准备实际 SSH 登录与工具路径，不能把旧账号的 PATH、Git/gh 登录和私有配置视为自动可用。

`npm test` 使用真实 DSH 会话、工具、文件与原型内核，模型为本地 fixture。构建后可在仓库根使用 `RELAY_DSH_INTEGRATION=1 go test ./internal/httpapi -run TestSuperagentProductIntegration -count=1 -timeout=15m` 检查端到端集成。仅在独立测试环境中运行。

当前 `cmd/relay` 入口使用 `native.Disabled`。旧任务与原生会话命令已退出，DSH 不可用时不会回退旧引擎。见[接口契约](../internal/engine/API.md)。

停止服务使用 SIGTERM/SIGINT，等待 SDK 关闭和会话落盘。备份必须同时覆盖平台批准记录、`stateDir` 内 registry/project SQLite 与 `dshHome` 的会话持久数据。不要只备份 Go 数据库，也不要通过删除锁或强制重放输入恢复未知外部动作。
