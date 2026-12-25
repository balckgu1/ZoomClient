---
doc_id: AEVO-L1-CONTEXT
layer: L1
kind: ai-context
status: draft
spec_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# L1 AI 修改上下文

## 1. 阅读顺序

在修改任何 L1 代码前，按以下顺序读取真实文件，不依赖对话摘要：

1. `docs/evolution/AI-CHANGE-PROTOCOL.md`
2. `docs/evolution/layer-1-experience-library/SPEC.md`
3. `docs/evolution/layer-1-experience-library/DATA_CONTRACTS.md`
4. `docs/evolution/layer-1-experience-library/IMPLEMENTATION_MAP.md`
5. `go.mod` 与 `.github/workflows/test.yml`
6. `agent.go`、`agent_loop.go`
7. `prompt/pipeline.go`、`prompt/reminder.go`
8. `repl.go`、`init.go`、`app.go`
9. `utils/loadconfig.go`
10. `memory/memory.go`、`session/store.go`、`metrics/metrics.go`

只读取当前任务包需要的测试和相邻包文件；不要顺手重构无关代码。

## 2. 已核实仓库事实

基线提交：`b647b4c`。

- `go.mod` 为 `module zoomClient`、`go 1.26.0`；CI 两个 Go job 仍写 `go-version: "1.25"`，README 仍写 Go 1.25+。这是必须先修的 P0。
- 当前分支不包含 PR #57 的 headless、Harbor 或通用评测运行器；L1 不依赖这些问题。
- `clients.ChatClient.Chat` 没有 `context.Context` 参数，无法即时取消进行中的 HTTP 请求。L1 只能在调用前后检查取消，不能宣称中断底层请求。
- `agentLoop` 是无返回值的 `package main` 函数：`func agentLoop(s *AgentSession, stopCh <-chan struct{})`。不能在其中可靠推断任务成功或失败。
- CLI 和 Web 都在调用 `agentLoop` 之前已有明确边界；Web 在 `repl.go` 的 `case "chat"`，CLI 在 `runCLIREPL` 组装用户消息处。
- `prompt.MessagePipeline` 的 Reminder 会在 `agentLoop` 每次调用模型前注入，随后由 `ClearOneShotReminders` 清除 `OneShot=true` 的项。
- `memory/` 保存用户/项目事实；`session/` 重写整个 JSON 会话文件；`metrics/` 记录原始模型与工具内容。它们都不能作为 L1 的事实来源或存储实现。
- `utils.Config` 是全局单例，现有入口通过 `utils.GetConfig()` 获取。新包必须接收注入配置，不能反向读取单例。
- `AgentSession` 是根包聚合结构；只允许增加可选的 L1 服务与版本元数据，不把存储、检索或状态机搬进根包。
- Web 服务监听所有网卡且缺少认证；第一版不得在 `web/` 增加经验写入、退役、发布或激活接口。
- 现有文件工具的路径检查以 `filepath.Abs/Clean` 为主，未形成完整 OS 沙箱；L1 的目录隔离检查必须解析真实路径和符号链接别名。

## 3. 允许修改范围

### L1-01 至 L1-05

- 新增：`experience/` 下的类型、校验、编解码、存储、服务、渲染、路径作用域、kill switch 和测试。
- 测试夹具只能放在 `experience/testdata/` 或使用 `t.TempDir()`。

### L1-06

- 新增：根包 `experience_adapter.go` 及测试。
- 修改：`utils/loadconfig.go`、`config/config.yaml.example`、`agent.go`、`app.go`、`repl.go`。
- 只做构造、配置转换、会话元数据和 `agentLoop` 前调用；不修改 `agent_loop.go`。

### L1-07

- 新增：`cmd/evolutionctl/` 下的离线命令和测试。
- 不把 CLI 逻辑导入 `main` 之外的应用运行路径，也不新增 Web 路由。

## 4. 禁止事项

- 不修改 `memory/`、`session/`、`task/`、`metrics/` 的语义，不把经验写入 `.memory`、`.sessions`、`.tasks` 或 `metrics.jsonl`。
- 不修改基础 Prompt 的安全、工具、权限和通信规则；L1 只能通过单次 Reminder 添加历史数据块。
- 不向 Agent 注册经验写工具，不让 Agent 自行写入 Outcome。
- 不在 `agentLoop` 内推断 Outcome、增加隐藏状态或改变循环返回类型。
- 不引入向量数据库、embedding、模型训练、Web 写 API 或新的第三方依赖。
- 不把真实 API Key、Cookie、环境变量、隐藏测试内容、绝对私有路径放进测试夹具、日志或提交记录。
- 不依赖 PR #57 或未合并的 headless/eval 代码。
- 不修改 `go.mod`，除非任务包明确批准且先取得依赖审批。

## 5. 实现规则

- 所有时间和 ID 都通过 `Clock`、`IDGenerator` 注入；默认实现只在生产构造中使用。
- JSON 契约使用严格解码：拒绝未知字段、尾随数据、非法枚举和未来 schema。
- 追加日志在返回成功前执行 `Sync`；锁冲突立即失败，不轮询等待。
- 所有公共方法先检查 `ctx.Err()`；`clients.ChatClient` 无法取消的限制必须如实保留在日志和文档中。
- 测试只用 `t.TempDir()`、确定性时钟、确定性 ID 和 Fake Scanner；不得读取真实用户配置目录、调用真实 LLM 或访问网络。
- 错误返回使用哨兵错误和固定错误码；面向用户的错误信息不得回显原始输入。
- 新增文件优先小而聚焦，不复制现有 `session/store.go` 的整文件覆盖方式。

## 6. 必须停止并回报

- `IMPLEMENTATION_MAP.md` 中任一 `EXISTING` 符号、签名或调用边界与代码不一致。
- 实现需要修改安全边界、字段白名单、项目隔离、哈希算法或事件格式。
- 需要把数据目录移入工作区，或测试必须读取真实用户目录。
- 需要读取原始 `clients.Message`、`ReasoningContent`、完整工具结果或文件正文才能实现 L1。
- 需要改变 `agentLoop` 返回值、`ChatClient` 接口或现有 Reminder 清理时机。
- 需要新增第三方依赖、Web 写接口或跨层修改 L2。
- 现有测试或 CI 在任务开始前已失败，且会影响当前任务结论。

