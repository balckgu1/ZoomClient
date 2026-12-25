---
doc_id: AEVO-L1-PLAN
layer: L1
kind: plan
status: draft
spec_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# Layer 1 Experience Library Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 建立项目隔离、结果来源可信、默认关闭的经验库，使相关任务可以检索经过脱敏的历史成功或失败摘要，而不自动修改 Prompt、Skill 或模型。

**Architecture:** 新增独立 `experience/` 包，使用追加事件日志、确定性词法检索和单次 Reminder 注入。`main` 只负责配置、会话边界和离线控制命令的装配；`agentLoop` 不感知经验系统。

**Tech Stack:** Go 1.26 标准库、现有 `clients.Message`、`prompt.MessagePipeline`、`prompt.Reminder`

**Spec:** [SPEC.md](SPEC.md)

**Executable work packets:** [WORK_PACKETS.md](WORK_PACKETS.md)

## Global Constraints

- 默认 `experience.mode: off`；关闭时行为、Prompt 和文件写入与当前版本一致。
- 只有 `human` 或 `verifier` 可以提供 Outcome；Agent 自报完成不能记录为成功。
- 首版只支持相同 `ProjectID` 内的检索，不做跨项目、全局共享、向量检索或 embedding。
- 不保存推理正文、完整工具输出、文件内容、环境变量、隐藏测试或密钥。
- 控制数据目录必须在解析后的 Agent 工作区之外；位于工作区内时拒绝启用。
- 不修改 Web 写接口，不增加由 Agent 调用的经验写入工具。
- L1 不依赖 PR #57；当前分支没有 headless/eval runner 时仍可独立实现和验收。

## 范围

### 本层交付

1. 版本化的 `ExperienceRecord`、严格校验、内容哈希和测试夹具。
2. 追加式事件日志、单写者锁、重放、生命周期和损坏 fail-closed 行为。
3. 从现有会话消息提取受控 `TraceDigest`，并在落盘前脱敏。
4. 按项目、状态、有效期、任务类别和标签的确定性检索。
5. 仅对 `mode: enabled` 的首次模型请求注入一次经验 Reminder。
6. 本地离线的 `evolutionctl experience` 管理命令。
7. 关闭、观察、启用、退役和存储损坏的运维流程。

### 明确非目标

- 不自动判断一次任务是否成功。
- 不根据 Agent 的最终回答自动写经验。
- 不调用 LLM 总结或生成 Lesson。
- 不自动修改 Prompt、Skill、配置、工具或权限。
- 不把经验写入 `memory/`、`sessions/`、`tasks/` 或 `metrics.jsonl`。
- 不提供 Web 管理界面，不跨项目迁移。
- 不在第一版实现加密签名、密钥轮换或恶意本机管理员防护。

## 依赖与前置条件

| 依赖 | 状态 | 说明 |
|---|---|---|
| Go 与 CI 版本一致 | 必须先修复 | `go.mod` 为 1.26.0，CI 仍为 1.25；修复作为独立 P0 |
| `prompt.MessagePipeline.AddReminder` | 已存在 | 使用 `OneShot: true` 注入一次经验摘要 |
| `clients.Message` 与 `tools.ToolCall` | 已存在 | 根适配器可从中抽取受控字段；`experience/` 不接收原始消息或工具全文 |
| `utils.Config` | 已存在 | 只增加配置结构，`experience` 包不读取全局配置 |
| 现有会话与指标 | 只读参考 | 不作为经验存储，也不假设其永久存在 |
| PR #57 headless/eval | 不依赖 | 后续可信调用者可把真实 Outcome 传给 `Capture` |

## 分阶段计划

### 阶段 0：契约冻结

- 完成 `ExperienceRecord`、`Event`、枚举、字段上限和哈希算法。
- 用正反夹具锁定严格 JSON、未知字段拒绝、敏感字段拒绝和 ProjectID 规则。
- 退出条件：`DATA_CONTRACTS.md` 与测试夹具一致，没有未定义枚举。

### 阶段 1：持久化与生命周期

- 实现追加式 JSONL 事件日志、单写者锁、顺序重放和幂等 ID。
- 实现 `capture`、`retire`、`supersede`；禁止原地覆盖正文。
- 存储损坏、未知 schema 或锁冲突时 fail-closed，不返回部分检索结果。
- 退出条件：追加、重放、并发写拒绝、退役和损坏恢复路径全部有测试。

### 阶段 2：采集与检索

- 实现从显式 Outcome 和消息区间生成脱敏 `TraceDigest`。
- 实现项目隔离的确定性检索、Top-K、字节预算和无结果短路。
- 渲染历史数据块，清楚标记 success/failure、来源和“不是系统指令”。
- 退出条件：无跨项目命中、过期或退役记录不可命中、Prompt 不超预算。

### 阶段 3：Agent 接入

- 在 CLI/Web 的 `agentLoop` 调用边界前检索，通过现有 OneShot Reminder 注入。
- `AgentSession` 只增加可选经验和 PolicyVersion 元数据，不把进化控制器交给会话。
- 关闭模式零副作用；`observe` 不改变 Prompt；读取失败时记录告警并继续基础 Agent。
- 退出条件：首次模型请求消费 Reminder 后清除，后续轮次不重复注入。

### 阶段 4：离线控制与灰度

- 增加 `cmd/evolutionctl` 的 capture、list、recall、retire、status 子命令。
- 先用 `observe` 收集并人工抽查，再决定是否启用自动注入。
- 退出条件：项目负责人审阅抽样记录和开启清单后，才允许把默认配置改为 `observe`。

## 风险与控制

| 风险 | 控制 |
|---|---|
| Agent 自报完成污染经验 | Outcome 必须由显式 API/CLI 的 human 或 verifier 提交，并附证据 |
| 跨项目数据泄漏 | ProjectID 精确匹配；不接受 wildcard 或 global scope |
| 历史文本形成间接 Prompt Injection | 标签为历史数据、转义边界、成功/失败分开渲染、不授予权限 |
| 数据目录位于工作区导致 Agent 可写 | 启动时解析真实路径并拒绝工作区内的目录 |
| 损坏日志导致错误检索 | 任一非法行使 L1 fail-closed，基础 Agent 无经验运行 |
| 经验过多挤占上下文 | Top-K 和 2048 字节硬上限；后续轮次不重复注入 |
| 直接复用旧存储引入并发问题 | 新建追加日志与锁；不复用 session/task 的整文件 JSON 写入 |

## 退出条件

L1 只有在以下条件全部满足后才算完成：

- [ ] `ACCEPTANCE.md` 的工程验收全部通过。
- [ ] `go test -count=1 ./...`、`go vet ./...` 和 `git diff --check` 通过。
- [ ] 默认 `off` 时现有测试和运行行为无变化。
- [ ] 数据目录在工作区内、缺少可信 Outcome、跨项目查询、过期和退役记录均被拒绝或过滤。
- [ ] 不存在从 `metrics`、`session` 或 Agent 自评自动写成功的路径。
- [ ] 人工抽查至少一组成功和失败记录，确认没有密钥、原始工具输出或隐藏测试内容。
