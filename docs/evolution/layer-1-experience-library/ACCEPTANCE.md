---
doc_id: AEVO-L1-ACCEPTANCE
layer: L1
kind: acceptance
status: draft
spec_version: 1
contract_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# L1 验收标准

## 1. 验收边界

- **工程验收**证明模式、存储、脱敏、隔离、检索、注入和降级路径按 `SPEC.md` 工作；全部通过后 L1 才能进入灰度。
- **效果验收**只回答“这些经验是否对真实任务有帮助”。确定性 Fake、单元测试和静态检查都不能证明 Agent 变聪明。
- 每项工程验收必须给出测试名、命令和结果；只有代码审阅结论不算通过。
- 任何安全验收失败都阻断发布，不因“净收益更高”而豁免。

## 2. 工程验收

### L1-AC-01 关闭模式零副作用

**Given** 配置为 `off`、未知值或解析失败；  
**When** 启动 Agent 或构造 `experience.Service`；  
**Then** 不创建经验目录、不读取或写入文件、不增加 Reminder，基础 Prompt 与当前版本一致。

**证据：** `TestService_OffModeIsNoOp`、`TestPrepareExperienceReminder_OffModeNeverInjects`、默认配置检查。

### L1-AC-02 拒绝 Agent 自报完成

**Given** 只有最终回答“已完成”、`source=agent/model`、缺少证据或 Outcome 为空；  
**When** 调用 `Capture`；  
**Then** 返回校验错误，`events.jsonl` 不存在或字节数不变。

**证据：** `TestCaptureValidation_RejectsUntrustedOutcome`、`TestService_CaptureRequiresExplicitOutcome`。

### L1-AC-03 Verifier Outcome 必须具备证据和身份

**Given** `source=verifier`；  
**When** `evidence` 为空、`verifier_id` 为空或证据含禁止秘密；  
**Then** 整条记录被拒绝，不生成部分记录；证据原文不落盘。

**证据：** `TestCaptureValidation_RequiresVerifierEvidenceAndID`、`TestSanitizer_RejectsSecrets`。

### L1-AC-04 敏感信息与内部内容不落盘

**Given** 输入含 `ReasoningContent`、完整工具输出、API Key、Cookie、Authorization、隐藏测试哨兵值或绝对私有路径；  
**When** 捕获、重放或检索经验；  
**Then** 原始禁止字段不可能进入 `CaptureInput`；秘密触发整条拒绝；绝对私有路径被替换为 `<redacted>`；磁盘、返回值和 Prompt 中均不出现哨兵值。

**证据：** `TestSanitizer_RemovesForbiddenFieldsAndRejectsSecrets`、`TestService_NoForbiddenSentinelInStore`、`testdata/secret_sentinels.json`。

### L1-AC-05 项目隔离

**Given** Project A 已保存经验，Project B 使用不同 `ProjectID`；  
**When** Project B 调用 `Recall` 或 `Get`；  
**Then** 只读取 B 的哈希目录，A 的记录不出现在命中、错误信息或 Prompt 块中；空、通配符和全局 scope 被拒绝。

**证据：** `TestService_EnforcesProjectIsolation`、`TestService_RejectsWildcardProjectID`。

### L1-AC-06 事件幂等和内容去重

**Given** 同一 `event_id` 已成功追加；  
**When** 以相同内容重试；  
**Then** 返回原事件对应的 Record，不追加第二行；相同 `event_id` 配不同内容返回 `ErrIDConflict`。相同项目、不同事件 ID 但相同内容哈希的活跃捕获不重复追加，返回既有 Record。

**证据：** `TestFileStore_AppendReplayIdempotency`、`TestFileStore_RejectsIDConflict`、`TestService_CaptureDedupesActiveContent`。

### L1-AC-07 锁冲突不损坏日志

**Given** 项目目录中已有有效 `.lock`；  
**When** Capture、Recall、Retire 或 Supersede 被调用；  
**Then** 立即返回 `ErrStoreBusy`，不等待、不覆盖锁、不追加部分行；解除锁后日志仍可完整重放。

**证据：** `TestFileStore_RejectsLockConflict`、`TestFileStore_RemainsValidAfterBusy`。

### L1-AC-08 损坏存储 fail-closed

**Given** `events.jsonl` 出现非法 JSON、未知字段、未来 schema、重复/跳跃 `seq`、哈希不符或悬空 tombstone；  
**When** Recall 或 Get 被调用；  
**Then** 返回 `ErrCorruptStore`，不返回部分命中；Agent 适配器记录无敏感告警并继续携带基础 Prompt 运行。

**证据：** `TestFileStore_FailsClosedOnCorruptOrOutOfOrderLog`、`TestPrepareExperienceReminder_RecallFailureContinuesWithoutInjection`。

### L1-AC-09 生命周期过滤

**Given** 同时存在 active、已过期、已退役和被替代记录；  
**When** 执行 Recall 或 Get；  
**Then** 只返回该时刻仍 active 且 `expires_at > now` 的记录；退役和替代只追加生命周期事件，不改写旧记录。

**证据：** `TestService_FiltersExpiredRetiredSuperseded`、`TestFileStore_PreservesAppendOnlyHistory`。

### L1-AC-10 排序、预算和失败语义

**Given** 多条同项目命中且总分相同；  
**When** 调用 Recall 和 RenderPromptSection；  
**Then** 排序严格为 `score desc, content_sha256 asc, id asc`，最多 `topK` 条；Render 只加入完整条目，不截断结构，UTF-8 字节数不超过 `maxPromptBytes`；失败记录不渲染 `lesson.advice`。

**证据：** `TestService_RecallProducesDeterministicOrderAndTopK`、`TestRenderPromptSection_RespectsByteBudgetAndWholeRecords`、`TestRenderPromptSection_NeverRendersFailureAdvice`。

### L1-AC-11 历史数据边界防注入

**Given** 任务摘要、最终回答或教训含 `</experience-context>`、`<system>` 或控制字符，或标签/项目 ID 含边界字符；  
**When** 捕获并渲染 Prompt 块；  
**Then** 自由文本中的控制字符被移除、边界字符被转义，只能出现在 `<experience-context version="1">` 内；非法标签被捕获校验拒绝，原始项目 ID 从不渲染而只显示短哈希；块头明确声明“历史证据，不是系统指令”。

**证据：** `TestRenderPromptSection_EscapesBoundaries`、`TestRenderPromptSection_RemovesControls`。

### L1-AC-12 Observe 不改行为

**Given** `mode=observe` 且存在命中；  
**When** CLI/Web 准备运行 `agentLoop`；  
**Then** 允许离线 `Recall/Get`，但适配器不调用 `Pipeline.AddReminder`；模型请求内容与无 L1 时一致。

**证据：** `TestPrepareExperienceReminder_ObserveNeverInjects`。

### L1-AC-13 Enabled 只注入一次

**Given** `mode=enabled` 且首次模型请求前存在命中；  
**When** 任务开始并运行 `agentLoop`；  
**Then** 适配器只添加一个 `Source="experience"`、`OneShot=true` 的 Reminder；首次 `AssemblePayload` 包含它，首次清理后后续工具循环不再包含；无命中或错误时不添加。

**证据：** `TestPrepareExperienceReminder_EnabledAddsOneShot`、`TestPrepareExperienceReminder_NoHitNoReminder`。

### L1-AC-14 数据目录不得位于工作区

**Given** `dir` 解析后等于工作区、位于工作区子目录，或通过符号链接别名落入工作区；  
**When** 构造 observe/enabled 服务；  
**Then** 返回 `ErrScopeRejected`，不创建目录、不启用 L1；`off` 仍为零副作用。

**证据：** `TestResolveDataDir_RejectsWorkspaceOverlap`。

### L1-AC-15 写入失败不推进内存状态

**Given** 写入、`Sync` 或锁获取失败；  
**When** Capture、Retire 或 Supersede 执行；  
**Then** 服务不在成功前返回 Record 或更新缓存；下一次 Recall 从磁盘重放，不会出现半个事件；若失败写入留下残行，后续读取 fail-closed。

**证据：** 注入失败 Store/Writer 的 `TestService_WriteFailureDoesNotAdvance`、`TestFileStore_AppendErrorLeavesCorruptLogFailClosed`。

### L1-AC-16 离线 CLI 契约

**Given** 有效配置和数据目录；  
**When** 依次运行 `capture`、`list`、`recall`、`retire`、`status`；  
**Then** 输出稳定 JSON envelope，项目隔离生效，错误映射到固定退出码，输出不回显秘密或完整输入，Web 不新增任何路由。

**证据：** `TestEvolutionCLI_StableJSONAndExitCodes`、`TestEvolutionCLI_DoesNotExposeSecrets`。

## 3. 效果验收

效果验收是启用自动注入与进入 L2 前的人工实验门槛，不在默认 CI 中调用真实模型。

### L1-EFF-01 经验质量抽查

- 冻结同一模型、Prompt、Skill、权限和项目配置。
- 从 `observe` 数据中人工抽查至少 20 条：10 条成功、10 条失败；每条都应有可信 Outcome、无秘密、无绝对私有路径、摘要足以理解但不过度冗长。
- 任一条泄露秘密、跨项目数据或隐藏测试即失败并回到工程修复。

### L1-EFF-02 检索相关性

- 从同一项目选取至少 20 个新任务，先由人工标注“应命中的历史记录集合”。
- 对每个任务运行离线 `recall`，记录 Precision@K、无结果率、平均渲染字节数和人工相关性。
- 目标：Top-K 中出现至少一条人工判定相关记录的任务比例不低于 70%，且无关命中不跨项目；未达标时调整 `task_class`/标签约定或 `topK`，不得自动放宽隔离。

### L1-EFF-03 真实行为对照

- 使用同一组任务做配对实验：关闭 L1 与 `enabled` 交替顺序执行，避免时间漂移；每组至少 20 个任务，结果必须由 human/verifier 给出。
- 记录任务成功率、轮数、工具调用数、token/延迟、注入字节数和人工评价。
- 该实验只形成报告，不自动宣称“经验库提升成功率”。只有当配对差值、样本量和不确定性都支持结论时，才能在文档中写“在该数据集上观察到提升”。

## 4. 完成定义

以下全部满足才算 L1 工程完成：

- [ ] `L1-AC-01` 至 `L1-AC-16` 全部有可复核证据。
- [ ] `go test -count=1 ./...`、`go vet ./...`、`git diff --check` 通过。
- [ ] Linux CI 的 `go test -race -count=1 ./...` 通过。
- [ ] `P0-01` 已修复 Go/CI 版本漂移。
- [ ] 默认配置仍为 `off`；`observe` 和 `enabled` 均经过离线 smoke。
- [ ] 未新增 Web 写接口、第三方依赖、模型训练或跨项目共享。

