---
doc_id: AEVO-L2-PLAN
layer: L2
kind: plan
status: draft
spec_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# Layer 2 Controlled Evolution Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use `superpowers:subagent-driven-development` (recommended) or `superpowers:executing-plans` to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在 L1 经验之上生成可审查的 Prompt 指引或 Skill 候选，经独立评测、统计门禁、不可变版本化和显式发布后，安全地改变未来任务行为，并支持一键回滚。

**Architecture:** 新建 `evolution/` 包，只管理候选、评测契约、门禁、版本和快照；根包负责启动时加载快照并接入现有 Prompt/Skill 渲染。真实 Agent 评测器通过可注入接口隔离，当前仓库只交付接口和确定性测试替身，不假装已有 headless/Harbor runner。

**Tech Stack:** Go 1.26 标准库；现有 `clients`、`skills`、`experience`；现有 `go.yaml.in/yaml/v3`；不新增依赖。

**Spec:** [SPEC.md](SPEC.md)  
**Contracts:** [DATA_CONTRACTS.md](DATA_CONTRACTS.md)  
**Work packets:** [WORK_PACKETS.md](WORK_PACKETS.md)

## Global Constraints

- 默认 `evolution.mode: "disabled"`；关闭时不生成、不评测、不发布、不激活 L2 资产。
- 只允许 `prompt_guidance` 与 `skill`；禁止 Go 源码、配置、权限、工具、hooks、评测器、隐藏测试、规则、审计和激活指针进入候选。
- Proposer 只能看到同项目 L1 证据、公开基础资产和 `D_dev`；看不到 `D_promo`、`D_final`、隐藏测试、秘密或控制文件。
- Proposer 直接调用无工具的结构化 `ChatClient`；不得复用带 `run_bash` 和 `web_fetch` 的 `subagent.SubAgent`。
- 没有可信隔离时不得运行真实候选 Agent，不得开启 `promote`，不得宣称 Strong Isolation。
- 任何能力扩张、严重安全回归、测试/评测器/控制文件修改、证据缺失、哈希不符或超时都是硬拒绝。
- 候选、报告、版本和产物不可变；激活清单使用 `expectedParent` CAS、临时文件、`Sync` 和原子替换。
- 运行中的进程持有启动时快照；发布或回滚只影响新进程，不热改现有 Prompt/Skill。
- 不在现有无认证 Web 服务增加 L2 写接口；控制面仅限本地离线 `evolutionctl evolve`。
- 数据根与 L1 共用 `experience.dir`，每个项目独立目录，默认位于工作区外。
- 真实效果由 human/verifier 产出；确定性 Fake 只能证明工程行为。

## 依赖与前置条件

| 依赖 | 状态 | 说明 |
|---|---|---|
| P0 Go/CI 版本同步 | 必须完成 | CI 必须能验证 Go 1.26 代码 |
| L1 工程验收 | 必须完成 | L2 通过 `experience.Service.Get/Recall` 读取同项目证据 |
| L1 `Get` 失效语义 | 必须完成 | 证据过期/退役/替代后，L2 候选视为 stale |
| 可注入 `CaseRunner`/`Verifier` | 本层定义 | 当前分支没有 PR #57 的 runner |
| 外部隔离评测环境 | 影响任何真实 `promote` 报告与发布 | 可由独立进程/容器/VM/OS 账户提供；不能只靠文档声明 |
| 本地离线控制 | 本层交付 | `evolutionctl evolve`，不增加 Web API |

## 分阶段计划

### 阶段 0：契约与资产白名单

- 冻结资产类型、大小上限、哈希、候选/版本/报告结构。
- 验证任何非白名单变更和 `allowed-tools` 均在落盘前拒绝。
- 退出条件：`DATA_CONTRACTS.md` 与候选校验测试一致，无未定义枚举。

### 阶段 1：不可变存储与激活指针

- 实现候选、报告、产物、版本的内容寻址存储和 `ActiveManifest`。
- 实现独占锁、CAS、`Sync`、原子替换、幂等写入和损坏 fail-closed。
- 实现只移动指针的 rollback，不修改或删除旧对象。
- 退出条件：CAS 冲突、写失败、清单损坏、重复发布和回滚演练全部有测试。

### 阶段 2：Proposer 与证据边界

- 实现无工具的结构化 Proposer 输入/输出。
- 证据 ID 必须属于同项目且当前 active；基础资产哈希必须冻结。
- 输出只允许完整 Prompt 指引或完整 `SKILL.md` 候选，不执行其文本。
- 退出条件：越权可见性、工具注册表、证据失效和非白名单资产均被拒绝。

### 阶段 3：评测契约、数据集隔离与门禁

- 定义 `CaseRunner`、`Verifier`、`EvalCase`、三类数据集和冻结指纹。
- 实现确定性 Fake runner/verifier，仅用于工程测试。
- 实现纯函数 `Decide(report, policy)` 与 paired cluster bootstrap。
- 退出条件：硬拒绝优先、少样本不能晋级、旧基线不回退、成本上限和最终留出确认全部可复现。

### 阶段 4：快照、Skill 与 Prompt 激活

- 候选 Skill 必须通过现有 `skills.NewSkillRegistryMulti` 静态 vetting；任何 warn/block 拒绝晋级。
- 快照加载时验证所有哈希与依赖；过期或损坏时回退纯基础资产。
- 根适配器把技能快照目录追加在基础目录之后，并把 Prompt 指引放在安全段之前。
- 退出条件：运行进程不受发布影响；新进程切换版本；回滚切回上一已知良好版本。

### 阶段 5：离线控制面与灰度

- 扩展 `evolutionctl evolve`：propose、validate、import-report、gate、confirm-final、publish、rollback、status。
- `evaluate` 模式只允许显式本机操作者发布；真实报告缺少 trusted ID 或隔离 attestation 时 `Decide` 必须拒绝；`promote` 保留值保持关闭。
- 先在 Fake/导入报告路径完成离线演练，再进入真实效果实验。
- 退出条件：`L2-AC-01` 至 `L2-AC-16` 通过，且所有发布都由本机操作者显式批准。`promote` 保留值在当前版本 fail-closed；未来自动晋级需要新契约单独评审。

## 风险与控制

| 风险 | 控制 |
|---|---|
| 候选变成权限/代码修改 | 资产白名单、大小上限、`allowed-tools` 禁止、静态 vetting |
| 隐藏测试泄露给 Proposer/Agent | 三个数据集隔离；外部隔离 runner；preflight 阻断 |
| Agent 自己给自己打分 | 结果只由独立 Verifier 产生；candidate/report 不接受自报分数 |
| 过拟合 `D_promo` | `D_final` 只在发布前一次性确认，不参与调参或筛选 |
| 小样本被包装成显著提升 | 50×5 最低门槛、paired cluster bootstrap、默认 5% 实际增益门槛 |
| 发布中断损坏清单 | expectedParent CAS、同目录临时文件、`Sync`、原子替换 |
| 热更新污染运行会话 | 进程启动加载不可变快照，运行中不重载 |
| 基础资产变化后旧候选残留 | 全依赖 fingerprint；任一变化即 stale |
| 损坏/陈旧锁后静默降级不安全 | fail-closed；保留现场；人工处理陈旧锁 |

## 明确不做

- 不训练模型，不做参数更新、PPO/GRPO、embedding 或向量库。
- 不实现后台自动评测、自动晋级或自动发布；`mode=promote` 只作为 fail-closed 保留值。
- 不让 L2 改 Go 代码、配置、工具清单、权限、hooks、sandbox、评测器或隐藏测试。
- 不把现有 `subagent.SubAgent` 当作 Proposer 或候选执行器。
- 不在 Web 增加 propose/evaluate/publish/rollback API。
- 不在本层实现 PR #57 的 headless/Harbor runner；只定义可注入边界和验收要求。
- 不把哈希冒充签名，不承诺抵御拥有相同 OS 权限的本机管理员。

