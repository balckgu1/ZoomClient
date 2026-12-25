---
doc_id: AEVO-L2-CONTEXT
layer: L2
kind: ai-context
status: draft
spec_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# L2 AI 修改上下文

## 1. 阅读顺序

修改 L2 前，按顺序读取真实文件：

1. `docs/evolution/AI-CHANGE-PROTOCOL.md`
2. `docs/evolution/layer-2-controlled-evolution/SPEC.md`
3. `docs/evolution/layer-2-controlled-evolution/DATA_CONTRACTS.md`
4. `docs/evolution/layer-2-controlled-evolution/IMPLEMENTATION_MAP.md`
5. `docs/evolution/layer-1-experience-library/SPEC.md` 与 `DATA_CONTRACTS.md`
6. `go.mod`、`.github/workflows/test.yml`
7. `agent.go`、`agent_loop.go`、`app.go`
8. `prompt/builder.go`、`prompt/pipeline.go`、`prompt/safety.go`
9. `skills/skill_registry.go`、`skills/skill_vetter.go`、`skills/lab_api.go`
10. `clients/client.go`
11. `subagent/subagent.go`
12. `repl.go`、`utils/loadconfig.go`
13. `web/server.go`（仅核实不新增控制接口）

## 2. 已核实仓库事实

基线提交：`b647b4c`。

- 当前分支不包含 PR #57 的 headless、Harbor 或隔离评测器。L2 必须先交付接口和确定性 Fake，不能假设真实 runner 已存在。
- `clients.ChatClient.Chat` 没有 `context.Context`；Proposer 只能在调用前后检查取消，无法即时取消底层 HTTP 请求。
- `subagent.BuildSubAgentRegistry` 注册了 `run_bash` 和 `web_fetch`。Proposer 绝不能使用 `subagent.SubAgent`；它只能直接调用 `ChatClient.Chat(..., toolList=nil, ...)`。
- `skills.NewSkillRegistryMulti` 按目录顺序加载，后面的同名 Skill 覆盖前面的；`FlagBlock` 不注册，`FlagWarn` 注册后带不可信声明。L2 候选用临时目录走同一路径，但 warn/block 都不得晋级。
- `skills.ParseSkillContent` 和 `skills.ScanSkill` 已通过 `skills/lab_api.go` 导出，可在不落基础目录的情况下解析和扫描候选。
- `prompt.SystemPromptBuilder.Build` 当前顺序为 core、workflow、communication、tool protocol、safety、skills、memory、compaction、claudeMD、dynamic。L2 Prompt 指引必须插在 tool protocol 与 safety 之间，并由 `prompt` 包生成固定边界。
- `agentLoop` 无返回值且不能提供可信 Outcome；L2 的运行结果必须来自独立 Verifier。
- `MessagePipeline` 的 Reminder 是会话临时注入；L2 的 Prompt 指引是启动快照的持久 system 段，二者不得混用。
- 现有 `tools.isSafePath` 使用 `filepath.Abs/Clean` 和前缀判断，不解析符号链接，不是完整 OS 沙箱。文件权限和该检查不能证明候选看不到隐藏测试/控制目录。
- `web.Server` 监听 `:port` 且没有认证；不得增加 propose、evaluate、publish、rollback 或 status 写接口。
- `utils.Config` 是全局单例；`evolution/` 和 `evolutionctl` 不调用 `utils.GetConfig()`。
- `memory/`、`session/`、`metrics/` 不是 L1 证据，也不是 L2 版本/报告存储。

## 3. 允许修改范围

### L2-01 至 L2-07

- 新增 `evolution/` 包及其测试/夹具。
- 只使用 L1 公共 `experience.Service` API，不读取 L1 `events.jsonl` 内部格式。

### L2-06 与 L2-08

- 新增 `prompt/guidance.go`、`prompt/fingerprint.go` 及测试。
- 修改 `prompt/builder.go`，只增加可选 L2 guidance 段和 setter；不得移动或弱化安全段。
- 新增根包 `evolution_adapter.go` 及测试。
- 修改 `agent.go`/`app.go`，只增加启动时快照加载和 `PolicyVersion` 元数据；不改 `agent_loop.go`。

### L2-09

- 扩展 `cmd/evolutionctl/`：`evolve` 子命令、配置读取、严格输入、稳定 JSON 和测试。
- 不修改 `web/`，不把控制逻辑塞进 L1 的 `experience` 子命令。

## 4. 禁止事项

- 不训练模型，不更新参数，不引入 PPO/GRPO、embedding 或向量数据库。
- 不允许 Candidate 修改 Go 代码、配置、权限、工具 schema、hooks、sandbox、评测器、隐藏测试、阈值、数据集、门禁或 active 指针。
- 不让 Candidate 或执行候选的 Agent 提交自己的分数、Outcome、GateDecision 或证明。
- 不把 `D_promo`、`D_final`、隐藏测试路径/内容传给 Proposer、候选 Agent、日志或错误输出。
- 不在基础 Skill 目录或 active Skill 目录原地编辑；只写内容寻址产物和快照目录。
- 不使用现有 `subagent.SubAgent` 实现 Proposer 或候选执行器。
- 不把保留值 `mode=promote` 当作已实现自动晋级；缺少 trusted ID/隔离 attestation 时报告不能得到 `promote`，也不把 Fake runner 结果写成真实效果。
- 不新增 Web API、第三方依赖或后台自动发布 goroutine。
- 不做热重载；运行进程持启动快照，发布/回滚只影响新进程。
- 不把哈希称为签名，不宣称能抵御同等 OS 权限的本机管理员。

## 5. 实现规则

- 所有公共方法接收并检查 `context.Context`；对 `ChatClient.Chat` 的不可取消限制如实保留。
- 所有时间、ID、随机和存储依赖都通过构造参数注入；测试不用真实时间、用户目录、网络或真实 LLM。
- Candidate、报告、产物、Version 使用内容哈希和严格 JSON；任何未知字段/未来 schema/哈希不符 fail-closed。
- 对象写入使用同目录临时文件、`Sync`、关闭和原子替换；已有同 ID 不同内容返回 `ErrIDConflict`。
- 激活清单发布使用 `expectedParent` CAS；成功前不得替换旧 `active.json`。
- 候选与报告中的浮点指标使用 JSON number；统计判定用固定 seeded bootstrap 保证完全可重复。
- Prompt 文本必须折叠控制字符并转义后再进入固定 `<evolution-guidance>` 边界。
- 测试夹具使用人工哨兵，不包含真实秘密；所有临时路径用 `t.TempDir()`。

## 6. 必须停止并回报

- 需要修改 `IMPLEMENTATION_MAP.md` 之外的既有符号、接口或依赖方向。
- 要实现真实 runner，但无法实际证明隐藏测试/控制根目录在候选 Agent 可读写范围之外。
- 需要把 `run_bash`、web、subagent、memory、task 或用户提问工具交给候选 Agent。
- 需要把隐藏数据集或控制目录放入 Agent 工作区。
- 需要允许 `allowed-tools`、warn 级 Skill、任意文件类型或被引用证据失效后继续晋级。
- 需要降低生产最小样本门槛、放宽成本上限或删除 `D_final` 一次性确认。
- 需要热更新运行中 Prompt/Skill、原地覆盖 active 目录或自动删除旧版本。
- 需要新增 Web 路由、第三方依赖、后台自动发布或模型训练。
- 现有测试/CI 在任务开始前已失败且影响当前任务判断。

