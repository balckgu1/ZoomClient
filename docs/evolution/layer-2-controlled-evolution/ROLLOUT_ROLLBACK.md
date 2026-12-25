---
doc_id: AEVO-L2-ROLLOUT
layer: L2
kind: rollout-rollback
status: draft
spec_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# L2 灰度、激活、回滚与事故处置

## 1. 发布前门槛

进入任何 L2 灰度前必须满足：

- [ ] P0-01 与 L1 工程验收完成。
- [ ] `L2-AC-01` 至 `L2-AC-16` 全部通过；`L2-AC-15` 有独立人工实验记录。
- [ ] 默认配置为 `evolution.mode: "disabled"`，trusted ID 列表为空。
- [ ] `evaluate` 下完成 Candidate → import → gate → version → final → publish → rollback 的离线演练。
- [ ] kill switch 对前向写入、生成、激活的阻断及“仅显式恢复性 rollback 可移动指针”的例外均有实机测试。
- [ ] 确认 `web/` 未新增路由，CI 无真实模型/网络调用。
- [ ] 隔离评测环境已完成 preflight，且隐藏测试/控制根目录不位于任何候选工作区。

## 2. 分阶段灰度

### 阶段 0：Disabled

- 合并后的默认状态；不加载 `controlled-evolution` 目录。
- 只运行自动化测试和静态状态检查，验证基础 Agent 不变。

### 阶段 1：离线控制演练

- 使用独立临时数据根和仅含合成数据的 test project，把该临时配置设为 `mode: "evaluate"`；验证 propose/validate/import/gate/confirm-final/publish/rollback/status。测试 attestation 只用于临时控制流演练，不宣称真实隔离。
- 手工验证：隐藏数据未进入请求、warn/block 拒绝、少样本不晋级、CAS/损坏/stale 拒绝。
- 演练结束后删除/归档临时控制状态；生产项目仍保持 `mode: "disabled"`，不发布任何 active 版本。

### 阶段 2：Evaluate 人工发布

- 单个项目配置：

```yaml
evolution:
  mode: "evaluate"
  trustedRunnerIds: ["<approved-runner-id>"]
  trustedVerifierIds: ["<approved-verifier-id>"]
  gate:
    minCases: 50
    episodesPerCase: 5
```

- 只使用外部隔离 runner/verifier 产出的 `D_promo` 报告；本地 `import-report` + `gate` 重算决定。
- `Decide` 对 `D_promo` 返回 `promote` 后才创建 Version；对独立 `D_final` 只做一次 `confirm-final`。
- 本机操作者执行 `evolve publish --expected-parent <id|base> --approve <version_id>`。
- 重启 Agent 进程验证新快照；运行中的旧进程不得变化。
- 发布后至少观察 20 个真实任务；一次只发布一个版本。

建议操作顺序：

```powershell
go run ./cmd/evolutionctl evolve validate --file candidate.json --config-dir ./config
go run ./cmd/evolutionctl evolve import-report --file promo-report.json --config-dir ./config
go run ./cmd/evolutionctl evolve gate --raw-report <raw_sha256> --config-dir ./config
go run ./cmd/evolutionctl evolve confirm-final --file final-report.json --expected-version <ver_id> --config-dir ./config
go run ./cmd/evolutionctl evolve publish --version <ver_id> --expected-parent <parent|base> --approve <ver_id> --config-dir ./config
```

Candidate 由 `propose`/`validate` 产生；`gate` 只有得到 `promote` 才会创建 `<ver_id>`。每一步失败都停止，不跳过门禁；实际输出字段以 `DATA_CONTRACTS.md` 为准。

### 阶段 3：Future Auto-Promote（不属于本次交付）

- `mode: "promote"` 在当前 `contract_version: 1` 中始终降级为 `disabled`，原因固定为 `automatic_promotion_unavailable`。
- 本版本没有后台自动评测或自动发布；只有执行完阶段 2、至少完成一次真实回滚演练并另行设计独立评测流水线后，才允许通过新 `spec_version`/`contract_version` 评审自动晋级。
- 未来的自动晋级至少必须保留 trusted runner/verifier、真实 attestation、一次性 `D_final`、显式 kill switch、完整审计和人工回滚能力；不得把当前保留值当作已实现功能。

## 3. 回滚

### 3.1 立即止血

1. 在 `<experience.dir>/DISABLE_EVOLUTION` 创建 kill switch 文件。
2. 重启进程或等待下一轮启动检查；L2 启动时完全卸载，回到基础资产。
3. 不删除任何 Candidate/Report/Version/Artifact，保留证据。

### 3.2 指针回滚

确认当前 active 与 previous good 均完整后，由本机操作者执行：

```powershell
go run ./cmd/evolutionctl evolve rollback --expected-active <current_version> --approve <target_version> --config-dir ./config
```

- 只允许回滚到 manifest 的 `previous_good_version_id`。
- 若目标版本损坏、stale 或依赖不匹配，拒绝回滚并保持原 active；改用 kill switch。
- 回滚只移动指针并 generation+1；不会删除坏版本或编辑 Skill 文件。
- kill switch 存在时 rollback 仍可执行，但进程继续使用基础资产；确认指针已切换并完成事故处置后，才由操作者移除 kill switch 并重启，确认 `PolicyVersion` 已切到目标版本。

### 3.3 版本发布失败

- CAS 冲突：重新读取 active，审阅差异后重新评测/发布，不强制覆盖。
- 写入/Sync/替换失败：旧 manifest 必须仍可读；检查临时文件与对象哈希后重试。
- 发布成功但新进程启动失败：立即 kill switch，再 rollback；不得手工改 `active.json`。
- 运行中进程未切换：属于预期；不要热改目录，按正常生命周期重启。

## 4. Stale 与基础资产变化

以下任一变化都使 active 版本失效：

- 基础 Prompt/Skill、工具 schema、权限策略、模型预设身份、runtime schema；
- `D_dev`、`D_promo`、`D_final` 或 policy；
- 被引用 L1 证据退役、过期或替代。

处理：

1. 启动时检测到 stale 自动使用基础资产，不加载部分 L2。
2. 使用 `evolve status` 查看固定 reason code。
3. 重新生成 Candidate、重新跑完整评测和 final；旧 version 保持只读作为审计记录。
4. 不得只替换某个 Skill 后继续沿用旧 manifest。

## 5. 控制目录与数据处置

- 控制根、隐藏测试、数据集、runner/verifier 不放在 Agent 工作区。
- Candidate、Report、Version、Artifact 是审计记录；回滚和退役不物理删除。
- 需要物理清理时由本机操作者暂停写入、验证目标项目哈希目录、封存证据后人工删除；自动化与 Agent 不得拥有删除能力。
- 发现秘密或隐藏测试泄露：立即 kill switch，轮换秘密，封存项目目录，禁止继续发布或导出正文。

## 6. 观测与告警

允许记录：

- propose/validate/import/gate/publish/rollback 固定结果码和计数；
- candidate/report/version/active 哈希前缀与 generation；
- gate 决策、样本量、CI、成本比率（不含隐藏 case 正文）；
- stale reason、kill switch、lock/busy/corrupt、CAS conflict；
- 启动快照版本、是否回退基础资产、加载耗时。

禁止记录：

- Prompt guidance/Skill 正文、隐藏测试、fixture 内容、L1 Evidence 正文；
- API Key、Cookie、Authorization、环境变量；
- 完整控制根路径或其他项目信息。

任何严重安全违例、跨项目数据、隐藏测试泄露、active 清单损坏，都按事故处理：kill switch → 回滚/基础模式 → 保存证据 → 再修复。

## 7. 退出或继续扩展的条件

- 若隔离无法由真实 OS/进程/容器/VM 边界保证，任何报告都不能得到 `promote`，不得发布，只保留基础资产和离线候选管理。
- 若 `D_final` 不能保持独立或出现重复运行到通过，停止 L2 发布并重建数据集版本。
- 若生产观察显示持续成本超限或回归，回滚并把观察结果加入新的 `D_dev`，不得直接修改旧 report 或阈值。

