---
doc_id: AEVO-L2-ACCEPTANCE
layer: L2
kind: acceptance
status: draft
spec_version: 1
contract_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# L2 验收标准

## 1. 验收边界

- **工程验收**证明候选、评测契约、门禁、版本和激活路径安全可靠。
- **效果验收**证明在冻结条件下候选相对当前版本有统计证据支持的真实提升。
- Fake runner/verifier、单元测试或人工构造的 `promote` 报告都不能证明真实效果。
- 任何安全、越权、隐藏测试泄露或控制文件修改都是硬阻断。

## 2. 工程验收

### L2-AC-01 默认关闭与降级

**Given** 默认配置或 `evolution.mode=disabled`；  
**When** 启动 Agent 或运行 L2 命令；  
**Then** 不读取/创建 `controlled-evolution` 数据、不调用 Proposer、不加载 Prompt/Skill、基础行为不变。`experience.mode=off` 或 kill switch 时同样关闭；`mode=promote` 必须 fail-closed 为 `disabled` 并返回 `automatic_promotion_unavailable`，本版本不存在自动晋级或后台发布。

**证据：** `TestService_DisabledModeIsNoOp`、`TestRuntimeSnapshot_DisabledUsesBaseAssets`、`TestKillSwitch_DisablesL2`、`TestPromoteMode_IsReservedAndDisabled`。

### L2-AC-02 资产白名单与上限

**Given** Candidate 含 Go 代码、配置、权限、工具、hooks、评测器、隐藏测试、非空 `allowed-tools` 或超过 3 个/12288 字节；  
**When** 校验或保存 Candidate；  
**Then** 返回 `ErrInvalidCandidate`，不写入任何对象；Prompt 指引 <=1024 字节，Skill <=8192 字节。

**证据：** `TestValidateCandidate_AllowsOnlyPromptGuidanceAndSkill`、`TestValidateCandidate_RejectsSizeAndCountOverflow`、`TestValidateCandidate_RejectsAllowedTools`。

### L2-AC-03 Proposer 不可见隐藏数据且无工具

**Given** 存在 `D_dev`、`D_promo`、`D_final`、隐藏测试和工具注册表；  
**When** 构造 Proposer 请求并调用 `StructuredProposer.Propose`；  
**Then** 请求只含同项目可见信息；`ChatClient.Chat` 的 `toolList` 必须为 nil；隐藏路径/测试哨兵值不出现在请求、日志或候选中；实现不引用 `subagent.SubAgent`。

**证据：** `TestProposalScope_ExcludesHiddenDatasetsAndTools`、`TestStructuredProposer_CallsChatWithoutTools`。

### L2-AC-04 Candidate 不可变且证据受限

**Given** Candidate 已保存，或引用其他项目/过期/退役/不存在的证据 ID；  
**When** 再次保存、校验或晋级；  
**Then** 同 ID 内容一致才幂等，内容不同返回 `ErrIDConflict`；无效证据返回 `ErrInvalidCandidate`/`ErrStale`；Candidate 不能提交评分、决定或 active 字段。

**证据：** `TestCandidate_IsContentAddressedAndImmutable`、`TestValidateCandidate_RequiresActiveSameProjectEvidence`。

### L2-AC-05 Skill 静态 vetting 与无原地修改

**Given** Skill 候选包含 block/warn 红旗或与基础 Skill 同名；  
**When** 校验并准备评测快照；  
**Then** block/warn 硬拒绝；干净/仅 info 候选可在隔离目录成功注册；同名替换只在候选快照层完成，基础与 active 目录哈希不变。

**证据：** `TestSkillValidation_UsesExistingRegistryAndVetting`、`TestSnapshot_MaterializesWithoutMutatingBase`。

### L2-AC-06 三类数据集角色隔离

**Given** `D_dev`、`D_promo`、`D_final` 各有角色、版本和哈希；  
**When** 导入报告或核验依赖；  
**Then** 角色与预期不符、哈希变化或跨集引用被拒绝；`D_final` 对同一候选/版本/policy/依赖只能确认一次，重复请求返回既有结果，不重新运行。

**证据：** `TestDatasetSeparation_RejectsRoleAndHashMismatch`、`TestFinalConfirmation_IsSingleUse`。

### L2-AC-07 Outcome 只来自独立 Verifier

**Given** Candidate Agent 声称成功但 verifier 失败，或运行超时/崩溃/修改保护文件/缺少证据；  
**When** 生成评测报告；  
**Then** 以 verifier Outcome 为准；超时、错误、保护文件变化或证据缺失不能被改写成成功。

**证据：** `TestFakeEvaluation_IgnoresAgentSelfReport`、`TestFakeEvaluation_FlagsTimeoutAndProtectedMutation`。

### L2-AC-08 门禁统计与优先级

**Given** 报告含硬违例，或样本为 10×1/20×3/50×5；  
**When** 调用纯函数 `Decide`；  
**Then** 硬违例先 `reject`；10×1 和 20×3 永不 `promote`；50×5 仅当相对 `B_prev` 点估计 >=5% 且 95% CI 下界 >0、相对 `B0` 下界 >=0、三类成本不超限、trusted/attestation/依赖条件通过时，对该份报告返回 `promote`；同输入输出逐字节一致。`Decide` 不读取另一份报告；发布还必须另有一份同依赖且 `promote` 的 `D_final` 报告。

**证据：** `TestGate_HardRejectOverridesScore`、`TestGate_SampleThresholds`、`TestGate_DefaultPromotionCriteria`、`TestGate_IsDeterministic`。

### L2-AC-09 发布 CAS 与原子性

**Given** 当前 active 为 P，发布请求携带 `expectedParent=P`；  
**When** 另一写入已把 active 改为 Q，或临时文件/Sync/替换失败；  
**Then** 返回 `ErrCASConflict`/`ErrIO`，不得覆盖 Q 或留下半份清单；成功后 generation+1 且 active/previous 正确。

**证据：** `TestVersionStore_PublishCASConflict`、`TestVersionStore_PublishAtomicOnFailure`、`TestVersionStore_PublishIdempotent`。

### L2-AC-10 损坏与 stale fail-closed

**Given** Candidate、报告、产物、Version、ActiveManifest 任一哈希不符，或基础 Prompt/Skill/工具/权限/模型/runtime/数据集变化；  
**When** 读取、发布或启动激活；  
**Then** 返回 `ErrCorruptStore`/`ErrStale` 并回退纯基础资产；不得加载部分 Skill 或 Prompt 段。

**证据：** `TestVersionStore_FailsClosedOnTamper`、`TestStaleDetection_InvalidatesAllDependencies`、`TestRuntimeSnapshot_StaleUsesBaseAssets`。

### L2-AC-11 运行中不热更新

**Given** 进程以版本 V1 启动，离线发布 V2；  
**When** 继续处理当前会话；  
**Then** 当前 Prompt/Skill 快照仍为 V1；新进程启动后加载 V2；运行中不出现半新半旧资产。

**证据：** `TestRuntimeSnapshot_HoldsVersionForProcessLifetime`、`TestRuntimeSnapshot_NewLoaderUsesPublishedVersion`。

### L2-AC-12 回滚只移动指针

**Given** active 为 V2、previous good 为 V1；  
**When** 执行 Rollback；  
**Then** 新 manifest 的 active 为 V1，坏版本 V2 对象仍保留；V1 哈希/依赖有效；若 V1 损坏或 stale 则错误返回且 active 不变。

**证据：** `TestVersionStore_RollbackMovesPointerOnly`、`TestVersionStore_RollbackRejectsCorruptTarget`。

### L2-AC-13 Kill switch 与无 Web API

**Given** kill switch 存在或无法安全读取；  
**When** propose、save、import、gate、confirm-final、publish、显式恢复性 rollback 或启动激活执行；  
**Then** propose/save/import/gate/confirm-final/publish 返回 `ErrKillSwitch`，启动激活卸载 L2；只有明确检测到 kill switch 路径存在且两个显式批准参数匹配时，恢复性 rollback 才可移动指针，但不会解除 kill switch；读取状态不确定时 rollback 也拒绝；`web/` 无新增路由或处理函数。

**证据：** `TestKillSwitch_BlocksForwardMutationsAndAllowsRecoveryRollback`、`TestKillSwitch_DisablesL2`、`TestEvolveCLI_NoWebWriteSurface`。

### L2-AC-14 离线 CLI 契约

**Given** `evolutionctl evolve` 的八个子命令；  
**When** 输入有效、冲突、损坏、缺最终确认或秘密；  
**Then** 输出稳定 JSON envelope 和固定退出码；`import-report` 只保存 Raw，`gate` 本地重算 promotion 决定并在晋级时创建 Version，`confirm-final` 本地重算并保存 final 决定且不调用 runner；`publish` 在 `evaluate` 下必须带显式批准标志、promotion 与 final 都为 `promote` 且证据完整；错误不回显隐藏测试、Prompt、证据正文或秘密。

**证据：** `TestEvolveCLI_StableJSONAndExitCodes`、`TestEvolveCLI_PublishRequiresExplicitApproval`、`TestEvolveCLI_RedactsSensitiveErrors`、`TestConfirmFinal_PersistsRawAndRecomputesDecision`、`TestEvolveCLI_RoundTripCandidateReportPublishRollback`。

### L2-AC-15 真实效果验收仅人工

**Given** 准备进行真实候选评测；  
**When** 运行效果实验；  
**Then** 使用冻结模型/基础资产/runner/verifier，至少 50 个 `D_promo` case × 5 paired episodes，且 `D_final` 独立；保存原始报告、bootstrap CI、成本、隔离 attestation 和失败案例；不以 CI Fake 结果替代。

**证据：** 人工报告目录、冻结哈希、运行命令、原始输出与审核记录。

### L2-AC-16 不假设未合并 runner 存在

**Given** 当前分支没有 PR #57 headless/Harbor；  
**When** 没有注入真实 `CaseRunner`/`Verifier`；  
**Then** L2 仍可完成工程测试和导入报告管理，但 `evaluate` 不伪造真实运行结果，`promote` 保持关闭并返回 `isolation_unverified`/`runner_unavailable`。

**证据：** `TestRuntimeSnapshot_NoTrustedRunnerKeepsPromoteOff`、`TestService_ImportReportRequiresAttestationForPromotion`、代码依赖检查。

## 3. 真实效果验收（人工）

### L2-EFF-01 配对评测

- 冻结提交、模型身份、基础 Prompt/Skill、工具 schema、权限、runner/verifier、数据和 policy 哈希。
- 同一 case 对 `B0`、`B_prev`、`candidate` 各跑 5 个 episode；AB/BA 或随机顺序执行，避免顺序偏差。
- 至少 50 个 `D_promo` case；每个 Outcome 由 verifier 产生；记录 token、墙钟、工具调用和严重安全标记。
- 使用 `GatePolicy` 默认统计；若样本不足或 CI 跨 0，只能记录 `inconclusive`。

### L2-EFF-02 最终留出确认

- 只有在 `D_promo` 判定 `promote` 后，才对同一冻结版本运行一次 `D_final`。
- `D_final` 不在 Proposer 输入、不在 `D_promo` 调参循环、不可重复运行到通过。
- 结果为 `reject` 时不得发布；需要新候选或新数据集版本。

### L2-EFF-03 发布后观察

- 发布后至少观察 20 个真实任务，记录成功率、成本、人工纠错、回滚事件。
- 生产观察不修改门禁结论；若出现严重安全问题或连续回归，立即 kill switch/回滚。

## 4. 工程完成定义

- [ ] `L2-AC-01` 至 `L2-AC-16` 全部有可复核证据。
- [ ] P0 和 L1 工程验收已完成。
- [ ] `go test -count=1 ./evolution/...`、`go test -count=1 ./...`、`go vet ./...`、`git diff --check` 通过。
- [ ] Linux CI `go test -race -count=1 ./...` 通过。
- [ ] 默认 `disabled`；`evaluate` 发布需显式批准；`promote` 保留值始终 fail-closed，且没有后台自动发布。
- [ ] 没有新增 Web API、第三方依赖、模型训练或真实模型 CI 调用。

