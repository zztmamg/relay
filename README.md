# Relay

Relay 是面向可信团队的自托管 AI 协作工作台。个人助手管理自己的对话和工作空间，项目成员通过共享的项目助手讨论和分派任务。任务助手先调查并提交方案，人工批准后再到项目绑定的节点执行。

项目可以关联 Git 仓库，也可以只使用普通文件目录。工作台展示任务讨论、工具执行、子任务进度、交付文件和代码差异。项目 Wiki、钉钉接入和发布流程按需配置。

## 组件

| 目录 | 职责 |
| --- | --- |
| [cmd](cmd/) | 控制服务、SSH 执行节点和发布入口 |
| [internal](internal/) | Go 业务逻辑、身份和权限、HTTP 接口、PostgreSQL 持久化及 IM 适配 |
| [runtime](runtime/) | DSH 会话、任务编排与节点工具，使用固定版本的 Super-agent |
| [web](web/) | React、TypeScript 和 Vite 工作台 |
| [api](api/) | OpenAPI 契约、生成的类型和接口测试 |
| [scripts](scripts/) | 本地开发、构建、服务和备份脚本 |

## 本地开发

准备 Go 1.26、Node.js 24.9 或更高版本、npm、Git 2.26 或更高版本、Python 3 和一个独立的 PostgreSQL 数据库。请在受信任的开发环境中操作。节点可以执行完整的 Shell 命令，受管服务模板默认使用 root 权限。

在仓库根目录安装依赖并构建。

```sh
go mod download
(cd runtime && npm ci && npm run build)
(cd web && npm ci && npm run build)
(cd api && npm ci)
go build ./...
```

1. 参考 [.env.example](.env.example) 在本机导出环境变量。指定可访问的 `RELAY_DB_DSN`，使用单独的开发数据库。启动脚本不会自动读取 `.env`。
2. 参照 [运行时配置](runtime/README.md) 创建私有 JSON 文件，配置状态目录、工作目录、模型和两个 Unix socket。将 `RELAY_SUPERAGENT_SOCKET`、`RELAY_SUPERAGENT_PLATFORM_SOCKET` 分别设为配置中的 `socketPath` 和 `platformSocket`。
3. 在仓库根目录运行 `./scripts/dev.sh`，再在另一个终端运行 `node runtime/start.mjs /absolute/path/to/runtime.json`。
4. 打开 <http://127.0.0.1:7700>。开发启动脚本首次运行时会在本机 `data/mvp/access.env` 中生成所有者访问令牌。模型、节点与 IM 需要单独配置。

不要让两个开发实例共用同一份数据库或运行时状态。具体的模型账号、域名、节点地址和 SSH 配置应留在运行环境中。

## 常用检查

```sh
go test ./...
(cd api && npm run check && npm test)
(cd runtime && npm run typecheck && npm test)
(cd web && npm run build && node --test test/conversation-redesign.test.mjs && npm run test:compaction)
```

需要真实浏览器的检查可通过 `RELAY_BROWSER_PATH` 指定浏览器。运行外部模型、节点或线上实例的检查前，请先确认目标及授权范围。

## 部署与私有配置

`scripts/deploy-production.sh` 用于升级已经安装了控制服务、运行时和节点程序的环境。通过 `RELAY_DEPLOY_HOST` 指定 SSH 目标，按需使用 `RELAY_DEPLOY_SSH` 指定 SSH 客户端。也可仅在当前克隆中运行 `git config --local relay.deployHost <SSH别名>` 和 `git config --local relay.deploySSH <客户端路径>`。环境变量优先。未指定目标时，脚本会在构建前退出。

线上浏览器检查需要 `RELAY_VERIFY_URL` 和 `RELAY_VERIFY_TOKEN`。旧版切换检查还需指定 `RELAY_VERIFY_PROOF` 指向本地 JSON。模型检查需显式提供 `RELAY_LIVE_PLATFORM_SOCKET`、`RELAY_LIVE_ROUTER` 和 `RELAY_LIVE_WORKER`。请勿提交真实凭据、会话、数据库、备份或检查产物。

## 进一步阅读

- [产品需求](docs/PRD.md)与[用户动线](docs/design/personal-team-user-journeys.md)
- [技术规格](docs/SPEC.md)与[任务编排](docs/spec/superagent.md)
- [API 说明](internal/engine/API.md)与[接口定义](api/openapi.yaml)
- [第三方源码及许可](docs/implementation/references.md)
