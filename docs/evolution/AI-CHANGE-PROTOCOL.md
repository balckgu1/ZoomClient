# AI 修改代码协议

> **状态：** Draft v0.1  
> **适用对象：** 所有执行 L1/L2 任务包的 AI agent 和人类工程师

## 修改前必须做

1. 按当前层 `AI_CONTEXT.md` 的阅读顺序读取真实文件，不依赖聊天摘要。
2. 核对当前提交、`go.mod`、包名、符号和调用点是否仍与 `IMPLEMENTATION_MAP.md` 一致。
3. 一次只领取一个 `WORK_PACKETS.md` 任务包。任务包之外的改动必须停止并请求批准。
4. 先写失败测试，确认失败原因符合预期，再写最小实现。
5. 修改公共契约、枚举、大小限制或哈希规则时，不得顺手改文档语义。必须停止，由项目经理提升 `spec_version` 或 `contract_version`。

## 全局约束

- 不引入模型训练、梯度更新、PPO/GRPO、向量数据库、embedding 或外部服务依赖。
- 新增核心包优先只使用 Go 标准库；新增第三方依赖必须先获得明确批准。
- 不修改基础 Prompt 的安全、工具协议、权限和通信规则。
- 不让 Candidate、被测 Agent 或 Agent 自评结果写入晋级状态。
- 不在现有 Web 服务增加经验写入、候选生成、批准或激活 API。
- 不把经验写入 `.memory`、`.sessions`、`.tasks` 或 `metrics.jsonl`。
- 不照搬 `session/store.go` 的整文件覆盖方式。L1 使用追加事件日志；L2 使用不可变对象、临时文件、同步和原子替换。
- 新模块不得读取 `utils.GetConfig()` 全局单例。配置值必须从构造函数注入。
- 新服务接口需要接受 `context.Context`。但现有 `clients.ChatClient.Chat` 不能即时取消，文档和日志不得宣称已立即中止底层 HTTP 调用。
- 经验、候选、评测报告和控制数据目录默认位于 Agent 工作区之外。测试只能使用 `t.TempDir()`。
- 不记录真实密钥、Cookie、认证头、环境变量、私有文件全文、隐藏测试或其输出。
- 不执行真实付费 API、外部网络或不可信 `run_bash` 测试。
- 不做与任务无关的格式化、重构或依赖升级。

## 新包依赖方向

```text
main
  -> evolution
       -> experience
       -> clients
       -> skills

experience -> Go 标准库和只读消息类型
```

- `experience/` 不导入 `main`、`web`、`tools`、`prompt` 或 `evolution`。
- `evolution/` 不导入 `main`、`web`、`prompt` 或 `tools`。
- 根目录 `package main` 只负责装配、配置适配、离线命令和评测驱动，不承载第二套存储、门禁或检索逻辑。

## 验证命令

每个任务包至少运行与其相关的短命令，并在完成前运行：

```powershell
go test -count=1 ./experience/...
go test -count=1 ./evolution/...
go test -count=1 ./...
go vet ./...
git diff --check
```

Linux CI 运行竞态测试：

```bash
go test -race -count=1 ./...
```

只有在任务明确修改前端时才运行 `npm test` 或 `npm run build`。L1/L2 默认不改前端。

## 必须停止并回报的情况

- `IMPLEMENTATION_MAP.md` 中标记为 `EXISTING` 的文件、符号或调用点不存在，或签名已经变化。
- 实现需要改变安全模型、工具权限、评测规则、数据字段或状态机，但当前任务包没有授权。
- 需要将 L1/L2 数据放进 Agent 可写工作区。
- 评测运行器不能证明隐藏测试和控制目录在 Agent 可写范围之外，却要求开启自动晋级。
- 发现现有测试、CI 或依赖处于失败状态，且失败会影响当前任务判断。
- 需要新增第三方依赖、Web 写接口或后台自动任务。
- 任务包超过允许路径，或必须同时完成另一个层的职责。

## 每个任务包完成后的报告格式

```text
Packet: L?-??
Outcome: completed | blocked
Changed files: <paths>
Contracts touched: <contract IDs or none>
Tests added: <test IDs>
Commands and results: <exact commands + pass/fail>
Evidence: <test output, fixture names, report paths>
Known limitations: <short list or none>
Blockers: <short list or none>
```

“代码看起来合理”不是完成定义。任务包必须以可运行的测试、明确的失败路径和可复核证据结束。
