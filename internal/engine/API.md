# Relay 当前接口契约

产品接口见 [OpenAPI 3.1](../../api/openapi.yaml) 和 [TypeScript 类型](../../api/client-types.d.ts)。兼容入口按 [HTTP 路由](../httpapi/httpapi.go)、[Super-agent 桥接](../httpapi/superagent.go) 核对。

## 运行与数据归属

Go 保留身份、项目、节点、配置、批准、Wiki 和资源接口；Super-agent 内核推进任务、订阅、Worker 与报告；DSH 保存会话和公开工具过程。Go 的 `State`／`Subscribe` 是平台快照与修订通知，不能替代 DSH 完整任务／会话读取。

当前 `cmd/relay` 使用 `native.Disabled`。平台使用新表 `relay_revision`、`relay_records`、`relay_journal`，不读取旧聚合表或导入旧历史。不提供旧数据迁移或恢复旧协调引擎。

个人对话、Router、Worker 和内部子 Agent 的 Loop／会话在控制主机；文件和命令通过固定 DSH providers 到项目绑定节点。手动 SSH 登记仍不自动安装；2026-11-09 新增的一行接入入口会同时安装节点并登记运行时 `nodes`，不搬运仓库。

节点接入：登录用户 `POST /api/nodes/enroll` 取得仅返回一次的 30 分钟接入码，新节点归本人；普通用户可重试本人未完成节点，管理员可重试全部节点，保留原所有者。`GET /api/nodes/enroll/{id}` 同样按归属／管理员角色读取进度。公开 `GET /install.sh`、`/api/node-install.sh` 和白名单 `/api/node-artifacts/{file}` 下载安装组件。安装器以 `Authorization: NodeJoin <code>` 调用 `/api/node-join/prepare`、`/complete` 或 `/failure`，此凭据不适用于其他 API；绑定设备身份、地址与主机公钥，并确认 SSH／两套 DSH world 后才报告 ready。接入码记录签发人及其原角色，实际权限沿当前身份目录核对，不把成员伪装成管理员。进度 ID 与目标 nodeId 可不同，失效旧码不能覆盖新进度，不允许换机复用。

节点管理：普通用户管理本人节点，管理员管理全部节点；新增、编辑、改名和删除均从认证身份核对权限，不接受浏览器指定新归属。`POST /api/connections/node/delete {id}` 移除登记、接入码与受管连接，并通过私有 `DELETE /v1/nodes/{id}` 注销 preset。控制主机不可删除，仍关联项目或共享未收尾时拒绝；不访问目标机器、不删除机器文件。普通用户使用安装命令接入，SSH 地址／控制端私钥关联由命令维护，连接表单这两项只读。`GET /api/connections` 只返回本人或已共享项目可见节点（管理员全部），包含 owner_id、can_manage 与控制主机的可见／可管理标记；共享用户不获得控制端私钥路径。私有 `/v1/access` 的 nodeOwners 提供运行时相同的管理鉴权。

项目节点：`GET /api/projects/{id}/nodes` 返回默认节点、该项目已共享节点及本人可添加节点，不返回 SSH 私钥或其他人的未共享机器；`ready` 同时核对接入状态和正在运行的 DSH 注册信息。它不探测实时在线。`chatAllowed` 单独表示普通会话权限，发送时仍重新核验。项目设置据此通过既有 `/api/nodes/{nodeId}/shares/{projectId}` 添加多台节点、撤回共享，仍按节点所有权及版本校验，未接入完成的节点不能新增共享；不改项目默认执行位置。

`GET /api/connections` 返回账号选定的 `work_node`、`work_node_ready`、`local_node_ready` 和可见节点的 `runtime_ready`。私有接口 `POST /v1/node-readiness` 只核对控制面提供的配置。项目成员不能借此看到其他节点的连接参数。

## 公共 HTTP 入口

新增产品接口如下。`W=/api/workspaces/{workspaceId}`、`C=/api/conversations/{conversationId}`、`P=/api/projects/{projectId}`、`T=P/tasks/{taskId}`、`K=P/wiki`。任务入口 ID 与 runtime Ticket ID、Conversation ID、DSH Session ID 分开保存，不能互换。

| 方法与路径 | 调用语义 |
|---|---|
| `GET/POST /api/workspaces`、`GET/PATCH W`、`GET W/assistant` | 当前用户的多个空间及各自助理；首次关联旧 WSS 保留原 Session |
| `GET W/projects`、`PUT/DELETE W/projects/{projectId}` | 个人关联／置顶；不会加入项目或增加权限 |
| `GET/POST /api/chats`、`GET /api/chats/{id}` | 仅本人普通 Chat；`context.projectId` 不公开历史 |
| `GET C`、`GET/POST C/messages`、`POST C/messages/preview` | 可分页的人类讨论；预览和提交使用同一触发规则 |
| `PUT C/follow` | 本人 `following` 与单调前进的 `readSequence` |
| `GET C/session`、`GET C/session/events/{sequence}` | 当前任务 Worker 或本人 Session 的公开事件及完整事件正文 |
| `GET /api/sessions/{id}/follow` | 原生流式正文、工具事件、上下文／队列／Team；SSE 游标补齐断线历史 |
| `POST C/session/queue`、`POST C/session/fork` | 本人待处理输入编辑／撤回／优先处理，以及原生私人分支；重答继承当前选择的模型并保留原操作事实 |
| `POST /api/media`、`GET /api/media/{id}/content` | 浏览器截图／附件上传与二进制读取；已有节点文件直接引用节点名和路径 |
| `POST C/session/model` | 原 Session 模型配置；私人入口本人操作，任务沿原项目模型权限 |
| `GET/POST /api/projects`、`GET/PATCH P`、`GET/PUT P/resources` | 逻辑项目及资源引用；创建目前沿平台 owner 权限，保存不调用模型 |
| `GET/PUT/POST P/members`、`PATCH/DELETE P/members/{actorId}` | 成员及 owner/admin/member 角色，按 `expectedVersion` 修改；所有者须先转交才能离开 |
| `POST P/leave`、`GET P/group` | 立即退出成员可见范围／读取项目群讨论入口 |
| `GET/POST /api/connections/dingtalk/project-group?project_id=` | 平台所有者须有项目访问权。绑定时核对企业、用户和机器人群成员身份，解绑时提供原群标识和绑定时间。原命令不接受浏览器自行声明的核验结果 |
| `GET /api/superagent/projects/{projectId}` | 首次读取运行设置时按需准备绑定，无须先打开项目助手，不触发对话 |
| `GET/POST P/tasks`、`GET/PATCH T`、`POST T/dispatch` | discussion 先存讨论，planning 直接交办；显式 dispatch 冻结完整讨论来源，仍需方案批准 |
| `POST T/approval`、`POST T/questions/{questionId}`、`POST T/pause`、`POST T/stop` | 沿原 Ticket 的具体批准、回答、暂停、终止；不新增任务引擎 |
| `GET T/files`、`GET T/changes`、`PUT/DELETE T/follow` | 绑定任务的文件／差异与本人关注 |
| `GET P/sessions`、`GET /api/sessions/{sessionId}/events` | 含内部子会话的授权目录与公开分页；浏览不唤醒模型 |
| `GET W/memory`、`POST W/memory/operations`、`GET W/history/search` | 同空间 Hermes 文件记忆与历史检索，空间之间隔离 |
| `GET /api/nodes/{nodeId}/shares`、`PUT .../shares/{projectId}`、`POST .../shares/{projectId}/withdraw` | 节点所有者共享、收尾退出与原操作重试 |
| `GET /api/inbox`、`POST /api/inbox/read` | 人类提醒、关注任务的方案／问题／结果；已读不代表已处理 |

创建或编辑并交办时，若保存成功但交办失败或回执未知，返回 HTTP 202 及 `entry`、`conversationId`、`dispatchError`。明确拒绝保留原因。若已有冻结的 `start`，由原发起人在原任务重试。已有 `acceptedAt` 仅表示项目助手已接手。

普通 Chat 创建参数为 `{id,title,workspaceId?,context?}`，不支持共享 Chat。`context:{projectId?,nodeId?,directory?}` 记录起始工作环境。2026-11-13 已删除手动上下文 PATCH 接口和 `pendingContext` 产品字段；旧路径返回 404。后续由 Agent 使用 DSH 原生目录工具、明确路径和 Bash SSH，保留原 Session，无须用户更换默认环境或预登记 SSH 目标。

群讨论 `GET C/messages` 另返回 `replies` 和 `repliesStatus`：前者来自原 Outbox 已投递到该 web thread 的公开回复，按稳定 id 合并；后者区分 available／unbound／unconfigured／unavailable。回复是该群当前快照，与人类消息的 after／through 分页分开，不作为冻结的人类来源或新的用户授权。运行时失败不隐藏已保存的人类讨论，也不把整个 Router 历史发送给群。

`GET /api/sessions/{id}/events/{sequence}` 与事件列表使用相同的项目／私人 Session 父链归属检查，按 offset／limit 读取公开事件全文，不唤醒会话。项目 Session 目录返回 `runtimeStatus`；尚未建立 Router 或运行时故障时仍保留本人关联 Chat，不能把 runtime 空列表当作项目没有会话。

任务 POST 的 `startMode` 为 `discussion`（默认）或 `planning`；返回 `{entry,conversationId}`。dispatch 请求为 `{version}`，返回原入口及其 `start` 回执；`GET T` 返回 `{entry,conversationId,runtime?,runtimeStatus,allowedActions}`。`runtimeStatus` 区分 `unconfigured/unbound/unavailable/available`，故障时保留人类资料。`runtime` 为原 Ticket/Plan/暂停/目录队列事实，前端不推导另一套生命周期；`allowedActions` 是当前投影，提交仍重新鉴权。Worker 初始方案 POST 使用 `version` 和 `decision`，Wiki 建议使用 `expectedRevision`，不得混淆。

立即规划的创建请求可使用同一 ID、原 `expectedVersion` 和完全相同正文重试，取得原保存版本和冻结交办回执；启动后变更正文仍拒绝。已停止任务的 `GET C/session` 和事件正文仍可读，不复用执行准入；人工停止拒绝新执行，Worker 正常结束后的 `allowedActions` 保留 `input`，沿原内核续作。

项目 `resources` 是资料引用，不自动授权他人节点共享。使用他人节点的 Chat 新输入会重核当前项目访问和共享状态；私人历史继续可读，自有节点的独立使用不因项目背景失权而全面停用。已接收输入沿同 ID 核对，不能把私人 Chat 所有权当成他人节点执行授权。

消息 POST 为 `{id,text,delivery?,replyTo?,replyEvent?,mentions?,mentionAll?}`；`delivery=auto|discussion_only|ai`。`ai` 只选择已有合法工作对象，不能提供任意 Agent ID；人的 @ 用于提醒。讨论 GET 使用 `after/through/limit`，返回 `messages/next/hasMore`；交办记录的 `discussionThrough` 是冻结来源上界。后续评论继续保存在同一 Conversation，等待原交办对应的主 Ticket，不因相关新 Ticket 改变收件 Worker。

项目群普通发送显式传 `discussion_only`；兼容的 `auto`／省略 delivery 也只保存聊天。普通消息、回复和人类 @ 不调用模型判断任务意图，只有本条 `ai` 才投递 Router。普通群聊预览／保存不访问运行时；此前一次 AI 选择不改变后续消息的默认行为。

| 消息事实 | 含义 |
|---|---|
| `deliveryState=saved` | 仅保存人类讨论 |
| `pending/accepted/failed` | 待投递／运行时已接收／投递失败；HTTP 202 不等于模型已阅读 |
| `runtimeDelivery.state=waiting_worker/queued` | 原交办等待 Worker／原输入等待消费 |
| `delivered/processed` | 原输入已进入会话／对应处理轮次已结束；不证明语义理解或任务完成 |
| `failed/unknown` | 原输入失败／暂无可确认的原运行事实；讨论仍可读取 |

`runtimeDelivery` 是 GET 时对原 DSH/Super-agent 的只读投影，可在运行时不可用时缺省；GET 不重发输入。重复消息保持相同 ID、作者和正文。普通暂停保留 Ticket/Session；只有新的有效人类输入可以触发回应，解释保持只读，明确继续才解除暂停。仅讨论、旧积压、后台结果和重启不能解除暂停；人工终止后新工作重新接单。

无目标任务时，回执可带 `decision=ignore|stop|unavailable|filtered` 以区分原接单结果。`ignore` 仅说明本条没有建立任务，群聊显示普通状态；内核的终止等待语义保持，不能把它当成消息丢失或已完成某项任务。

版本修改使用聚合对象与 `expectedVersion` 标识同一次操作。项目资料／资源／成员共用项目 `accessVersion`；节点共享使用该条共享的 `version`。完全相同操作返回原回执；同版本改内容或改作者是 409，失去当前访问后为 404。请求超时先读取当前对象或重试原操作，不能换 ID 规避不确定结果。

个人记忆操作为 `{id,expectedVersion,target,action,content?,oldText?}`；`target=user|memory`，`action=add|patch|remove`。USER/MEMORY 上限分别为1375／2200字符，容量或旧片段不唯一时明确失败，不裁剪／驱逐旧记忆。新 Session 冻结初始快照；同空间其他会话更新不替换正在进行的 Session 系统提示。详细历史通过独立检索读取；私人内容只有明确选择归档后进入共享 Wiki。

节点共享状态为 `active → draining → withdrawn`。退出成员后仍可由节点所有者读取最小收尾信息；排队、暂停、待批准、离线／未知及同步未确认都可能继续等待，不自动恢复或取消任务。旧工作及其必要后续保留，新独立工作拒绝。未对任意 root SSH 进程提供隔离或扫描保证。

### Wiki

| 方法与路径 | 参数及结果 |
|---|---|
| `GET K`、`PUT K/config` | Wiki 是否启用、节点与目录、`canManage`；配置 `{enabled,nodeId,directory}`，节点须为项目已使用的节点，控制主机仅所有者可选 |
| `GET K/pages`、`GET K/page?path=` | 页面列表与单页全文（超过 2 MiB 时 `truncated`）；默认仅记录可见且未暂存的 Markdown 页面改动。`?preview=true` 只读列出可核对的页面 |
| `GET K/search?query=&limit=` | 支持中文问句和英文标识符，按相关性返回路径、摘要和匹配行 |
| `GET K/history?path=&limit=`、`GET K/change?commit=` | 修改记录（git 提交）与单次修改的差异文本 |
| `POST K/revert` | `{commit}`；项目所有者或管理员撤销一次修改，撤销本身是新的修改 |
| `POST K/notes` | `{conversationId,seq}`；本人把私人会话中的一条消息保存到 Wiki 的 `inbox/`，正文由服务端读取 |

Wiki 不要求项目先交办任务；内部索引与只读整理直接核对 Go 项目。完整来源、旧页相关检索、读取范围和版本绑定补丁沿现有维护 Session；不是独立 Wiki Agent。`source_status` 为 `available/stale/missing/offline/unavailable`；旧节点未提供类型化错误时只能返回 unavailable。截断且无下一页不能声称完整覆盖。

全文搜索保留 `base` 查询参数；结果 `metadata.baseCommit/candidateCommit` 表示适用版本，仅在查询提供非空 base 且候选不同时显示 `in_progress_other_version`，未知当前版本不误报不匹配。`indexComplete` 同时要求已完成扫描、无扫描游标积压／错误／进行中，以及无已知来源读取缺口；返回 `scanOffset/scanError/scanning/lastScanAt` 解释实际状态，不以现有快照可查询宣称目录已完整收录。

来源／页面读取附带 `lineage:{tasks,bases,candidates}`，为 Go 从实际引用聚合的版本集合；原 DSH 读取回执保留它，以原 jsdiff／YAML 机制维护生成页的托管字段，模型补丁不能添加未经核对的来源 ID。正式资料不自动写入这些字段。代码候选须为当前方案基线的后代提交且工作区干净；未知、未提交、其他仓库或只有历史 PR head 时不推定候选关系。

整理作业的 `runtime_status` 保存原 DSH 最后结果；`superseded_by` 指向已有或新后继，原输入／Session／错误保留。retry 对重复的 queued/running/completed 请求返回原结果，对旧作业返回其后继；unknown 与未结文件意图仍须 reconcile。已完成但输出校验失败的尝试不得反复 Resume 同一输出。历史记录缺 runtime_status 时先读取原回执，必要的后继由后续 retry 建立。同 kind/Ref 恢复为历史版本时保存新的观察 ID，当前搜索只索引最新观察，历史引用仍可直读。

已写入建议的相同批准只返回原结果，不再写文件；即使后来人工修改正文也不会被旧批准覆盖。提交结果 unknown 使用 reconcile；来源与文件不组成分布式原子事务，写后发现来源改变须待复核。外部编辑器不参与 Relay 文件锁，不能宣称无条件原子 CAS。

### 分页、通知与验证

创建者、评论者、实际交办者与 Router 的真实发起人沿原保存／投影事务自动关注，普通消息与方案／问题／结果共用有效关注事实；评论 @ 只定向通知，不订阅被 @ 者。`Follow.automatic` 区分新自动／只读记录和显式选择，显式取消后再评论也不重新订阅。历史 `following=false` 无法区分原意，保留原值。停止操作沿原 Store.atomic 和 executionStop 保存 `actorId/endedAt`，只有与当前 human 结束事实匹配才排除操作者自己的结果通知；旧无归属记录不猜测操作者。

DSH 事件用 `after/limit` 与 `nextAfter/hasMore`；长事件按 `events/{sequence}` 读取，正文的 `offset/total_chars/next_offset` 按字符，末尾 next_offset 为 null，**不同于 Wiki 的字节游标**。公开过程不含模型隐藏推理、请求认证头或 API 密钥。

SSE `/api/events` 保留默认 `{revision}`，新增命名 `resources` 事件 `{revision,projects}`，仅包含接收者当时可见项目。它是合并后的刷新提示；断线后重新 GET 当前可见资源，不能当作可永久回放日志。获取通知、已读与浏览 Session 均不批准或唤醒工作。

通知 `id` 是不透明标识，客户端须原样交给 `/api/inbox/read`，不要拼接或解析；任务通知包含项目归属，以免不同项目的同名入口共用已读。已读只属于当前人，不代表批准或回答。已决定的当前方案、已回答的问题不再作为待处理通知；新方案版本与新问题分别产生未读项。已退出项目的通知及已读请求立即受当前访问权限限制。

在 `api/` 执行 `npm ci --ignore-scripts && npm run generate && npm run check && npm test` 可重生成类型并验证真实 Go HTTP 样本与 JSON Schema；日期等格式不在该 schema 测试内。运行时／节点组合、真实模型及 Wiki 质量验收分别记录，类型生成成功不能代替它们。本期没有 UI 实现或生产发布。

### 兼容入口

以下路径均需当前登录身份；Cookie 写请求另有同源检查。项目归属、节点、目录和用户身份由服务端绑定，客户端不能自填为授权依据。表中 `P` 表示 `/api/superagent/projects/{project}`。

| 方法与路径 | 用途 |
|---|---|
| `GET /api/state`、`GET /api/events` | 平台快照与修订通知 |
| `POST /api/commands` | 仍有效的平台产品命令；已退役任务／原生命令被拒绝 |
| `GET /api/superagent/health`、`GET /api/superagent/models` | DSH 启动就绪、版本及模型目录；health 不等于全部组件健康 |
| `GET /api/superagent/wss`、`POST /api/superagent/wss/inputs` | 本人的个人对话及显式输入；`wss` 是 wire 名称 |
| `POST /api/superagent/wss/model`、`GET /api/superagent/wss/events/{seq}` | 本人会话模型选择及公开事件正文 |
| `POST /api/superagent/wss/archive` | 将本人明确选择的对话内容归档到项目 Wiki |
| `GET P`、`PUT P` | 读取／由所有者绑定项目运行配置；身份、节点和路径取 Go 项目记录 |
| `POST P/router`、`POST P/inputs`、`GET P/tasks` | 项目 Router、显式交办／跟进、任务列表 |
| `GET/POST P/drafts`、`POST P/drafts/{draft}/start` | 保存待办与启动具体版本；保存不调用模型，启动成功返回 202 |
| `POST P/tasks/{ticket}/approval` | 提交具体方案 `version` 与 `decision`，经平台批准服务校验 |
| `POST P/tasks/{ticket}/questions/{question}`、`POST P/tasks/{ticket}/stop` | 回答当前问题、停止任务；停止结果与任务完成分开 |
| `GET P/sessions/{session}`、`GET P/sessions/{session}/events/{seq}` | 项目会话、公开事件分页及正文读取，包含可见的内部子会话 |
| `POST P/sessions/{session}/model` | 所有者明确变更项目会话模型，沿 DSH 下一请求生效 |
| `GET P/tasks/{ticket}/files`、`GET P/tasks/{ticket}/changes` | 绑定任务目录的文件／差异；不接受任意节点路径作为读取权限 |
| `POST P/github`、`GET P/tasks/{ticket}/github` | 项目 GitHub 配置检查与任务交付状态；真实账号端到端尚未实测 |
| `P/deployments/...` | 资源候选、具体批准、动作、回执与文件；见 [发布接口](../httpapi/deployments.go) |
| `/api/projects/{project}/wiki...`、`/api/projects/{project}/mcp...` | 项目 Wiki 与已开放 MCP；见 [Wiki 接口](../httpapi/wiki.go)、[工具接口](../httpapi/project_tools.go) |
| `/api/connections...`、`GET /api/nodes` | 模型／渠道／SSH 配置和节点探测；`?node={id}`只检查指定已配置节点或`local`，省略参数仍返回全部；保存配置不等于实际工具已可用 |

完整路由、字段与错误码以对应 handler 为准。草稿见 [superagent_drafts.go](../httpapi/superagent_drafts.go)。

## 私有桥接与动作语义

Go 与 TS 通过私有 Unix socket 的 `/v1/...` 通信，桥接协议版本为 1。运行时路径、节点 providers 和凭据来自受管配置；公共请求不直接获得私有平台调用权限。实现见 [Go client](../superagent/client.go)、[TS schema](../../runtime/src/contracts.ts)、[运行时路由](../../runtime/src/plugin.ts) 与 [配置说明](../../runtime/README.md)。

稳定输入 ID、真实 actor、来源与任务引用用于持久去重。已受理、已入会话、模型已处理、工具结果和任务完成分别记录；网络回执不保证外部动作恰好执行一次。发布／迁移 unknown 先核对现场，不改 ID 盲重发。

初始方案按具体版本批准，批准前仅做读取、检索和只读查询；测试、依赖安装及复现实验等待批准。新方案使旧批准失效。有依据且达到约定目标即可完成，没有统一最终验收或固定 Reviewer。普通结束沿原 Ticket／Worker、新 Assignment 续接；人明确停止后的新请求交 Router 新接单。

节点按可信环境运行。API 不公开密钥，应用层流程不提供对 root 的操作系统隔离。验证项见[接口与验收](../../docs/spec/interfaces-validation.md)。

## 已退役入口

当前 `/api/tasks/*`、`/api/agents/*`、`/api/runtimes` 返回 410。旧 `task.*`、`agent.*`、`session.*`、`supervisor.*`、`worker.*`、`subtask.*` 和 `approval.*` 命令由退役检查拒绝。源码中仍保留部分历史实现／迁移测试，不代表生产启用了第二套引擎。

2026-11-20：网页回复不受 IM 摘要长度约束。自动结果通知由 IM 出口生成摘要并附原任务链接；主动询问的回答保留细节。工具调用内联显示摘要、参数及可展开结果，完整公开事件仍可分页读取。共享节点文件保持 `节点名:/绝对路径`，`relay_nodes` / `relay_node_read` 复用当前节点共享与原生 SSH 文件系统；普通 Bash SSH 沿已有执行授权。
