# ZoomClient Agent 自进化升级文档

> **状态：** Draft v0.1，等待项目负责人审阅后进入实现  
> **基线提交：** `b647b4c`  
> **分支：** `balckgu1/探索项目方向`  
> **项目经理：** Codex  
> **程序员/技术负责人：** DeepSeekHarness

这套文档把“不训练模型也能让 Agent 自进化”这一目标拆成两个可以独立交付、独立验收的升级层：

| 层 | 目标 | 是否改变 Agent 行为 | 默认状态 |
|---|---|---|---|
| L1 经验库 | 保存有可信结果的任务经验，并在相关任务开始时只读检索 | 可以影响一次提示上下文 | 关闭 |
| L2 受控进化 | 从失败经验生成 Prompt 指引或 Skill 候选，独立评测后版本化发布 | 只有通过门禁并激活后才改变 | 关闭 |

这里不训练基础模型。所谓“自进化”是指：

```text
执行任务 -> 独立结果 -> 保存摘要 -> 检索经验
-> 分析失败 -> 生成候选 -> 独立评测 -> 晋级或拒绝 -> 可回滚
```

模型参数始终不更新。L1/L2 可以进化知识、提示指引和 Skill，**不能进化权限、工具、评测器或发布规则**。

## 先决条件

1. 当前 `go.mod` 要求 Go `1.26.0`，但 `.github/workflows/test.yml` 和 README 仍使用 Go `1.25`。实现前先用一个独立、经过批准的基础任务修复版本漂移，否则 CI 结果不能作为升级层验收证据。
2. 当前分支不包含 PR #57 的 headless、Harbor 或评测运行器。L1 不依赖这些能力；L2 只定义可注入的 `CaseRunner`/`Verifier` 接口，CI 使用确定性假实现，不把未合并代码写成既成事实。
3. 现有 `memory/` 保存用户和项目事实，`metrics/` 记录原始 LLM 和工具内容，`session/` 保存完整会话，三者都不能直接充当经验库或训练轨迹库。
4. 第一版只提供本地离线控制能力，不增加 Web 自进化写接口。现有 Web 服务缺少认证且监听所有网卡，不适合承载发布权限。

## 文档结构

### 共享文档

- [GLOSSARY.md](GLOSSARY.md)：统一术语和状态，避免“经验、轨迹、候选、版本”等词在不同包中含义漂移。
- [AI-CHANGE-PROTOCOL.md](AI-CHANGE-PROTOCOL.md)：AI 修改代码的全局流程、允许范围、停止条件和验证命令。
- [EXPERT_PANEL.md](EXPERT_PANEL.md)：专家团角色、共同结论、关键取舍和仍需真实证据证明的事项。

### L1 经验库

- [PLAN.md](layer-1-experience-library/PLAN.md)：目标、阶段、依赖、风险和退出条件。
- [SPEC.md](layer-1-experience-library/SPEC.md)：规范性行为、接口、失败语义和安全边界。
- [ACCEPTANCE.md](layer-1-experience-library/ACCEPTANCE.md)：工程验收、效果验收和 Given/When/Then 场景。
- [AI_CONTEXT.md](layer-1-experience-library/AI_CONTEXT.md)：已核实的仓库事实、禁止事项和阅读顺序。
- [IMPLEMENTATION_MAP.md](layer-1-experience-library/IMPLEMENTATION_MAP.md)：现有/新增路径、符号、依赖方向和接入点。
- [DATA_CONTRACTS.md](layer-1-experience-library/DATA_CONTRACTS.md)：记录、事件、字段限制、哈希和兼容规则。
- [WORK_PACKETS.md](layer-1-experience-library/WORK_PACKETS.md)：可逐包执行的 TDD 任务。
- [TEST_MATRIX.md](layer-1-experience-library/TEST_MATRIX.md)：需求、测试、夹具、命令与门禁追踪。
- [ROLLOUT_ROLLBACK.md](layer-1-experience-library/ROLLOUT_ROLLBACK.md)：默认关闭、灰度、禁用、回滚和数据处置。

### L2 受控进化

- [PLAN.md](layer-2-controlled-evolution/PLAN.md)：候选生成、独立评测、晋级和回滚的阶段计划。
- [SPEC.md](layer-2-controlled-evolution/SPEC.md)：资产白名单、数据集隔离、门禁、版本和失败语义。
- [ACCEPTANCE.md](layer-2-controlled-evolution/ACCEPTANCE.md)：工程门禁、真实效果实验规则和晋级判定。
- [AI_CONTEXT.md](layer-2-controlled-evolution/AI_CONTEXT.md)：已核实的接入事实、错误做法和停止条件。
- [IMPLEMENTATION_MAP.md](layer-2-controlled-evolution/IMPLEMENTATION_MAP.md)：候选、评测、版本、加载器和离线控制入口。
- [DATA_CONTRACTS.md](layer-2-controlled-evolution/DATA_CONTRACTS.md)：Candidate、EvalCase、EvaluationReport 和 ActiveManifest。
- [WORK_PACKETS.md](layer-2-controlled-evolution/WORK_PACKETS.md)：从契约到回滚演练的 TDD 任务包。
- [TEST_MATRIX.md](layer-2-controlled-evolution/TEST_MATRIX.md)：反作弊、防泄漏、门禁、故障注入和证据矩阵。
- [ROLLOUT_ROLLBACK.md](layer-2-controlled-evolution/ROLLOUT_ROLLBACK.md)：模式切换、原子激活、回滚、漂移和 kill switch。

## 权威边界

- `PLAN` 只负责方向和顺序，不重复字段和接口全文。
- `SPEC` 是行为与安全边界的唯一权威。
- `DATA_CONTRACTS` 是序列化格式、枚举和限制的唯一权威。
- `IMPLEMENTATION_MAP` 是路径、符号和依赖方向的唯一权威。
- `TEST_MATRIX` 把需求 ID 映射到可执行证据。
- 如果代码现实与 `IMPLEMENTATION_MAP` 不一致，AI 修改者必须停止并回报，不能自行猜测新设计。

## 验收原则

工程验收和真实效果验收必须分开：

- **工程验收**证明功能、状态机、故障路径和防泄漏规则正确，可以进入下一阶段。
- **效果验收**证明真实模型在冻结数据上确实更好，决定候选是否晋级。
- 确定性 Fake Policy 只能证明系统可工作，不能宣称“Agent 变聪明了”。
- 样本不足、模型版本漂移或结果无统计结论时，不得晋级。

## 推荐实施顺序

```text
P0 修复 Go/CI 版本漂移并记录基线
-> L1-01 至 L1-07
-> L1 效果观察，确认没有跨项目泄漏和提示污染
-> L2-01 至 L2-09
-> L2 evaluate 模式离线演练
-> 获得独立隔离评测能力后，才另行评审是否需要新契约支持自动晋级
```

本文件集只定义升级方案，不表示对应代码已经获准实现或已经完成。
