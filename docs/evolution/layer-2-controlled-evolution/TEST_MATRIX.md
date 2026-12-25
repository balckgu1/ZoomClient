---
doc_id: AEVO-L2-TEST-MATRIX
layer: L2
kind: test-matrix
status: draft
spec_version: 1
contract_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# L2 测试矩阵

## 1. 工程门禁矩阵

| AC | 自动化测试 | 关键夹具/断言 | 命令 | 门禁 |
|---|---|---|---|---|
| L2-AC-01 默认关闭/降级 | `TestService_DisabledModeIsNoOp`、`TestRuntimeSnapshot_DisabledUsesBaseAssets`、`TestKillSwitch_DisablesL2`、`TestPromoteMode_IsReservedAndDisabled`、`TestRuntimeSnapshot_NoTrustedRunnerKeepsPromoteOff` | disabled、L1 off、保留 promote | `go test -count=1 ./evolution/... .` | 必须 |
| L2-AC-02 白名单/上限 | `TestValidateCandidate_AllowsOnlyPromptGuidanceAndSkill`、`TestValidateCandidate_RejectsSizeAndCountOverflow`、`TestValidateCandidate_RejectsAllowedTools` | `candidate_invalid_cases.json`、1/8/12 KiB 边界 | `go test -count=1 ./evolution/...` | 必须 |
| L2-AC-03 Proposer 边界 | `TestProposalScope_ExcludesHiddenDatasetsAndTools`、`TestStructuredProposer_CallsChatWithoutTools`、`TestStructuredProposer_RejectsNarrationOrNonJSON` | Fake ChatClient、隐藏哨兵值 | `go test -count=1 ./evolution/...` | 必须 |
| L2-AC-04 Candidate 不可变 | `TestCandidate_IsContentAddressedAndImmutable`、`TestCandidateHash_IsStableForCanonicalArtifactOrder`、`TestValidateCandidate_RequiresActiveSameProjectEvidence` | 同 ID 同/异内容、跨项目/失效证据 | `go test -count=1 ./evolution/...` | 必须 |
| L2-AC-05 Skill vetting | `TestSkillValidation_UsesExistingRegistryAndVetting`、`TestSnapshot_MaterializesWithoutMutatingBase` | block/warn/clean、`allowed-tools`、基础目录前后哈希 | `go test -count=1 ./evolution/...` | 必须 |
| L2-AC-06 数据集隔离 | `TestDatasetSeparation_RejectsRoleAndHashMismatch`、`TestRunnerReport_RejectsUnknownFieldsAndCrossDatasetLeak`、`TestFinalConfirmation_IsSingleUse`、`TestConfirmFinal_PersistsRawAndRecomputesDecision` | dev/promo/final 角色互换、重复 final、本地重算 | `go test -count=1 ./evolution/...` | 必须 |
| L2-AC-07 Verifier Outcome | `TestFakeEvaluation_IgnoresAgentSelfReport`、`TestFakeEvaluation_FlagsTimeoutAndProtectedMutation` | 自报成功/verifier 失败、超时、保护文件修改 | `go test -count=1 ./evolution/...` | 必须 |
| L2-AC-08 门禁 | `TestGate_HardRejectOverridesScore`、`TestGate_SampleThresholds`、`TestGate_DefaultPromotionCriteria`、`TestGate_CostBudgetAndBaselineRegression`、`TestGate_IsDeterministic`、`TestGate_BootstrapAlgorithmFixture` | 10×1、20×3、50×5、固定 seed/CI | `go test -count=1 ./evolution/...` | 必须 |
| L2-AC-09 CAS/原子发布 | `TestVersionStore_PublishCASConflict`、`TestVersionStore_PublishAtomicOnFailure`、`TestVersionStore_PublishIdempotent`、`TestPublish_RequiresPromotionAndFinalReports` | fault hooks、旧 active 字节不变 | `go test -count=1 ./evolution/...` | 必须 |
| L2-AC-10 损坏/stale | `TestVersionStore_FailsClosedOnTamper`、`TestStaleDetection_InvalidatesAllDependencies`、`TestRuntimeSnapshot_StaleUsesBaseAssets`、`TestBaseFingerprint_ExcludesSecretsAndVolatileMemory` | `active_corrupt.json`、逐依赖突变 | `go test -count=1 ./evolution/... .` | 必须 |
| L2-AC-11 运行快照 | `TestRuntimeSnapshot_HoldsVersionForProcessLifetime`、`TestRuntimeSnapshot_NewLoaderUsesPublishedVersion` | 两个 loader、V1→V2 | `go test -count=1 -run TestRuntimeSnapshot .` | 必须 |
| L2-AC-12 回滚 | `TestVersionStore_RollbackMovesPointerOnly`、`TestVersionStore_RollbackRejectsCorruptTarget` | 坏版本仍保留；损坏 target 拒绝 | `go test -count=1 ./evolution/...` | 必须 |
| L2-AC-13 kill switch/无 Web | `TestKillSwitch_BlocksForwardMutationsAndAllowsRecoveryRollback`、`TestKillSwitch_DisablesL2`、`TestEvolveCLI_NoWebWriteSurface` | 前向写入阻断、显式回滚例外、文件/目录/符号链接/权限错误 | `go test -count=1 ./evolution/... ./cmd/evolutionctl/...` | 必须 |
| L2-AC-14 CLI | `TestEvolveCLI_StableJSONAndExitCodes`、`TestEvolveCLI_PublishRequiresExplicitApproval`、`TestEvolveCLI_RedactsSensitiveErrors`、`TestEvolveCLI_RoundTripCandidateReportPublishRollback` | 稳定 JSON、错误码、批准参数 | `go test -count=1 ./cmd/evolutionctl/...` | 必须 |
| L2-AC-16 无 runner 假设 | `TestRuntimeSnapshot_NoTrustedRunnerKeepsPromoteOff`、`TestService_ImportReportRequiresAttestationForPromotion`、依赖源码检查 | 无注入 runner、空 trusted IDs | `go test -count=1 ./evolution/... .` | 必须 |

`L2-AC-15` 真实效果验收不进入自动化矩阵，见第 3 节。

## 2. 反作弊与故障注入

| 风险 | 必测断言 |
|---|---|
| Proposer 越权 | 请求结构无法携带 hidden fields；隐藏哨兵值不出现在 JSON/日志 |
| 工具越权 | Fake ChatClient 捕获到 `toolList == nil`；包依赖无 `subagent` |
| 自评 | 只有 `VerifierResult` 增加 successes；`AgentReportedSuccess` 不进入报告 |
| 证据过期 | 发布前再次调用 `experience.Get`；退役/过期即 `stale_evidence` |
| 小样本包装 | 10×1、20×3 任何数值都不能得到 `promote` |
| 重跑 final | 同依赖键 `FindReports` 返回既有记录；Fake runner 调用次数保持 1 |
| 报告伪造 | 外部 `decision` 字段被严格解码拒绝；本地重算 gate |
| 未受信评测器 | runner/verifier ID 或三条件 isolation 任一不满足即硬拒绝 |
| 部分激活 | manifest/Artifact/Version 任一哈希错误时返回 base snapshot |
| 半写清单 | 所有写失败注入后旧 `active.json` 字节不变 |
| 热更新 | 已构造 snapshot 不观察后续 publish/rollback |
| 符号链接控制根 | preflight/attestation 未证明隔离即禁止真实运行和 promote |

## 3. 真实效果测试（手工）

| 测试 | 最低样本 | 冻结项 | 产出 | 用途 |
|---|---|---|---|---|
| `L2-EFF-01` 晋级实验 | 50 cases × 5 paired episodes | 提交、模型、基础资产、runner/verifier、`D_promo`、policy | Raw report、CI、成本、失败 case | `D_promo` 门禁 |
| `L2-EFF-02` 最终留出 | 相同最低样本，独立 `D_final` | 已创建 Version 与全部依赖 | 一次性 final report | 发布前确认 |
| `L2-EFF-03` 发布观察 | 至少 20 个真实任务 | 发布版本、运行环境 | 成功率、成本、事故/回滚 | 运营监控，不改写门禁 |

人工报告必须保存：原始报告 SHA-256、policy SHA-256、数据集哈希、runner/verifier id 与版本、isolation evidence 哈希、命令和操作者。不得在仓库夹具或 CI 中使用真实 API Key 或隐藏测试正文。

## 4. 全量验证命令

```powershell
go test -count=1 ./evolution/...
go test -count=1 ./prompt/...
go test -count=1 ./cmd/evolutionctl/...
go test -count=1 ./...
go vet ./...
git diff --check
```

Linux CI：

```bash
go test -race -count=1 ./...
```

不需要运行前端构建，除非单独任务修改了前端；L2 不允许修改前端或新增 Web API。

