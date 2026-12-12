# 第三方源码及许可

| 组件 | 项目中的用途 | 参考 |
| --- | --- | --- |
| [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness) | DSH 会话、工具和 SSH provider | [运行时依赖](../../runtime/package.json) |
| [DSH Super-agent](https://github.com/deepseek-ai/dsh-superagent-prototype) | Router、Worker、任务状态、订阅、投递及持久化 | [版本和适配说明](../../runtime/vendor/README.md) · [MIT 许可](../../runtime/vendor/superagent/LICENSE) |
| [OpenClaw](https://github.com/openclaw/openclaw) | 查询处理 | [保留的源文件](../../runtime/vendor/openclaw-query/) · [MIT 许可](../../runtime/vendor/openclaw-query/LICENSE) |
| [OpenAPI TypeScript](https://openapi-ts.dev/) | 根据接口契约生成前端类型 | [契约](../../api/openapi.yaml) |

Go 依赖由 [go.mod](../../go.mod) 和 go.sum 管理。前端、运行时及 API 工具分别使用各自的 package-lock.json。变更固定版本时请同时检查上游许可证和本地适配的兼容性。
