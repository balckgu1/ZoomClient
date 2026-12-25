---
doc_id: AEVO-L2-WORK-PACKETS
layer: L2
kind: work-packets
status: draft
spec_version: 1
contract_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# Layer 2 Controlled Evolution Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use `superpowers:subagent-driven-development` (recommended) or `superpowers:executing-plans` to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 实现只进化 Prompt 指引与 Skill 的受控闭环，具备证据隔离、独立评测契约、统计门禁、不可变版本、CAS 发布、启动快照和回滚。

**Architecture:** 新建 `evolution/` 领域包；`prompt/` 只增加安全边界内的 guidance 插槽；根适配器在启动时加载一次快照；`evolutionctl evolve` 提供本机离线控制。真实 runner 不在本层实现，CI 只使用确定性 Fake。

**Tech Stack:** Go 1.26 标准库、现有 `experience`/`clients`/`skills`、现有 YAML v3 依赖。

**Spec:** [SPEC.md](SPEC.md)  
**Contracts:** [DATA_CONTRACTS.md](DATA_CONTRACTS.md)  
**Map:** [IMPLEMENTATION_MAP.md](IMPLEMENTATION_MAP.md)

## Global Constraints

- 仅在 L1 工程验收通过后执行本计划。
- 默认 `disabled`；无 trusted IDs/隔离证明时不得产生 `promote` 发布。
- 候选只允许 `prompt_guidance` 与 `skill`；不修改代码、配置、权限、工具、评测器或隐藏测试。
- Proposer 不使用 `subagent.SubAgent`，不接收工具列表，不读取隐藏数据集。
- 所有对象内容寻址且不可变；active 只有 CAS 原子替换；运行进程不热重载。
- 测试只用 `t.TempDir()`、Fake `ChatClient`、确定性时钟和 Fake runner/verifier；不访问网络或真实模型。
- 每个任务包先写失败测试，再写最小实现；完成后按 `AI-CHANGE-PROTOCOL.md` 报告。

---

### L2-01: 资产白名单、Candidate 与内容哈希

**Maps:** L2-AC-01、L2-AC-02、L2-AC-04。  
**Files:**
- Create: `evolution/types.go`
- Create: `evolution/errors.go`
- Create: `evolution/assets.go`
- Create: `evolution/candidate.go`
- Create: `evolution/fingerprint.go`
- Create: `evolution/candidate_test.go`
- Create: `evolution/testdata/candidate_invalid_cases.json`

**Interfaces:**
- Consumes: 无；仅标准库。
- Produces: `DATA_CONTRACTS.md` 第 1、3、4 节全部类型、错误和 `ValidateCandidate`。

**Steps:**

- [ ] 写失败测试：

```go
func TestValidateCandidate_AllowsOnlyPromptGuidanceAndSkill(t *testing.T)
func TestValidateCandidate_RejectsSizeAndCountOverflow(t *testing.T)
func TestValidateCandidate_RejectsAllowedTools(t *testing.T)
func TestCandidate_IsContentAddressedAndImmutable(t *testing.T)
func TestCandidateHash_IsStableForCanonicalArtifactOrder(t *testing.T)
```

表驱动覆盖：Go 文件、config、permissions、tools、hooks、evaluator、hidden tests、`allowed-tools: run_bash`、2 个 Prompt guidance、重复的 `(kind,name)`、4 个 Artifact、Total=12289、Prompt=1025、Skill=8193、未知字段、重复 JSON 键、尾随数据、非法 UTF-8/控制字符/边界标签/秘密。合法最小候选必须产生 `cand_<64hex>`。

- [ ] 运行 `go test -count=1 ./evolution/...`，预期 FAIL：包和符号不存在。
- [ ] 创建 `types.go`/`errors.go`，逐字实现 `DATA_CONTRACTS.md` 的类型和哨兵错误。
- [ ] 在 `assets.go` 实现白名单、大小、UTF-8/控制字符/边界字符串/秘密检查、稳定排序和 exact-byte SHA-256。
- [ ] 在 `candidate.go` 实现严格 JSON 解码、规范化 EvidenceIDs、`FinalizeCandidate`、派生 ID 和不可变比较。
- [ ] 在 `fingerprint.go` 实现 `BaseFingerprint.Validate()`、`CandidateFingerprint.Validate()` 和 SHA 字段格式检查。
- [ ] 运行 `go test -count=1 ./evolution/...`；预期 PASS。
- [ ] 运行 `go vet ./evolution/...` 和 `git diff --check`。
- [ ] 完成证据记录：拒绝矩阵、合法样例哈希、夹具路径。

---

### L2-02: 不可变 VersionStore、CAS 发布与回滚

**Maps:** L2-AC-01、L2-AC-09、L2-AC-10、L2-AC-12。  
**Files:**
- Create: `evolution/store.go`
- Create: `evolution/store_platform_unix.go`
- Create: `evolution/store_platform_windows.go`
- Create: `evolution/store_test.go`
- Create: `evolution/testdata/active_corrupt.json`

**Interfaces:**
- Consumes: L2-01 的 Candidate、Version、ActiveManifest、哈希和错误。
- Produces: `NewFileVersionStore`、`VersionStore` 全部方法。

**Steps:**

- [ ] 写失败测试：

```go
func TestVersionStore_PublishCASConflict(t *testing.T)
func TestVersionStore_PublishAtomicOnFailure(t *testing.T)
func TestVersionStore_PublishIdempotent(t *testing.T)
func TestVersionStore_FailsClosedOnTamper(t *testing.T)
func TestVersionStore_RollbackMovesPointerOnly(t *testing.T)
func TestVersionStore_RollbackRejectsCorruptTarget(t *testing.T)
func TestVersionStore_RejectsIDConflict(t *testing.T)
```

使用 `t.TempDir()` 和包内 fault hooks 注入短写、rename 前失败、Sync 失败。断言失败前后 `active.json` 字节完全相同；回滚后坏版本文件仍在且哈希不变。

- [ ] 运行 `go test -count=1 ./evolution/...`，预期 FAIL：`FileVersionStore` 不存在。
- [ ] 实现独占 `.lock`、严格 JSON、`SaveCandidate/SaveRawReport/SaveReport/SaveVersion` 内容寻址和同 ID 冲突检测；`LoadRawReport` 必须重算并核对哈希。
- [ ] 实现 `Publish`：校验 `expectedParentVersionID`（无 manifest 时 `"base"`）、写同目录临时文件、文件 `Sync`、原子替换、平台目录同步。
- [ ] 实现 `Rollback`：校验 `expectedActiveVersionID`、目标对象和依赖，移指针并 generation+1，不删除坏版本。
- [ ] 实现 `FindReports`，按报告元数据过滤并验证每个对象哈希。
- [ ] 运行：

```powershell
go test -count=1 ./evolution/...
go test -race -count=1 ./evolution/...
go vet ./evolution/...
git diff --check
```

- [ ] 预期全部 PASS。
- [ ] 完成证据记录：CAS/写入失败注入、损坏夹具、回滚前后清单元数据。

---

### L2-03: 无工具 Proposer 与证据可见性

**Maps:** L2-AC-03、L2-AC-04、L2-AC-16。  
**Files:**
- Create: `evolution/proposer.go`
- Create: `evolution/proposer_test.go`
- Create: `evolution/service.go`
- Create: `evolution/service_test.go`

**Interfaces:**
- Consumes: `clients.ChatClient`、L1 `experience.Service.Get`、L2-01 Candidate。
- Produces: `StructuredProposer`、`ProposalDraft`、`ProposalRequest`、`Service.Propose(ProposalDraft)`。

**Steps:**

- [ ] 写失败测试：

```go
func TestProposalScope_ExcludesHiddenDatasetsAndTools(t *testing.T)
func TestStructuredProposer_CallsChatWithoutTools(t *testing.T)
func TestStructuredProposer_RejectsNarrationOrNonJSON(t *testing.T)
func TestValidateCandidate_RequiresActiveSameProjectEvidence(t *testing.T)
func TestValidateCandidate_RejectsParentVersionMismatch(t *testing.T)
func TestService_DisabledModeIsNoOp(t *testing.T)
```

在 `proposer_test.go` 定义 Fake `clients.ChatClient`，记录每次参数；断言 `toolList == nil`、只调用一次、请求 JSON 不含隐藏哨兵值。`experience.Service` 用 `t.TempDir()` 或接口 Fake 返回同项目/异项目/失效证据。

- [ ] 运行 `go test -count=1 ./evolution/...`，预期 FAIL：Proposer/Service 不存在。
- [ ] 在 `proposer.go` 实现 `StructuredProposer`：
  - 构造固定 system + 严格 JSON user 消息；
  - 直接调用 `ChatClient.Chat(model, messages, nil, options)`；
  - 调用前后检查 ctx；
  - 只接受完整 JSON，不接受 Markdown fence 或额外说明。
- [ ] Service 从 `ProposalDraft` 重新加载同项目 active L1 摘要、`D_dev` 视图、基础资产摘要和当前 active parent，组装 `ProposalRequest` 并计算请求哈希；提供单元测试证明隐藏字段不在结构体中。
- [ ] 在 `service.go` 实现 Propose 用例：校验模式/kill switch/证据与当前 active parent、调用 Proposer、本地重算 Candidate 哈希并保存；active 变化后旧候选返回 stale。
- [ ] 在任何代码路径中都不引用 `subagent` 包；用测试/依赖图检查确认。
- [ ] 运行 `go test -count=1 ./evolution/...`，`go vet ./evolution/...`，`git diff --check`。
- [ ] 完成证据记录：Fake Chat 调用参数、工具列表 nil、隐藏哨兵值缺席、证据失效用例。

---

### L2-04: 数据集隔离与确定性评测契约

**Maps:** L2-AC-06、L2-AC-07、L2-AC-08（输入）、L2-AC-15、L2-AC-16。  
**Files:**
- Create: `evolution/evaluation.go`
- Create: `evolution/evaluation_test.go`
- Create: `evolution/testdata/report_invalid_cases.json`

**Interfaces:**
- Consumes: L2-01 CandidateFingerprint、L1 证据接口。
- Produces: `CaseRunner`、`Verifier`、`IsolationAttestation`、`RunnerReport`、`ValidateRunnerReport`、报告导入用例。

**Steps:**

- [ ] 写失败测试：

```go
func TestDatasetSeparation_RejectsRoleAndHashMismatch(t *testing.T)
func TestFakeEvaluation_IgnoresAgentSelfReport(t *testing.T)
func TestFakeEvaluation_FlagsTimeoutAndProtectedMutation(t *testing.T)
func TestRunnerReport_RejectsUnknownFieldsAndCrossDatasetLeak(t *testing.T)
func TestService_ImportReportRequiresAttestationForPromotion(t *testing.T)
```

Fake runner/verifier 只存在于 `_test.go`，使用固定 case/arm/seed。构造 Agent 自报成功但 Verifier 失败、超时、保护文件修改、缺证据、trusted ID 不匹配、重复 JSON 键和非法 UTF-8 等输入。

- [ ] 运行 `go test -count=1 ./evolution/...`，预期 FAIL：评测类型不存在。
- [ ] 实现 `RunnerReport` 严格解码、schema/角色/哈希/计数/有限浮点/arm episode 一致性校验。
- [ ] 定义 `RunRequest` 不含 hidden tests；`RunOutput` 中 Agent 自报字段不进入结果结构或校验路径。
- [ ] 实现 `VerifierResult` 合并规则：只有独立 Verifier 的 Outcome 能计入 successes。
- [ ] 实现 `import-report` 用例：严格校验 `RunnerReport`、重算 `RawSHA256`、拒绝外部 decision，并保存 `SaveRawReport`；本用例不计算门禁。
- [ ] 断言 trusted runner/verifier ID 与完整 `IsolationAttestation` 缺失时不产生 `promote`。
- [ ] 运行 `go test -count=1 ./evolution/...`，`go vet ./evolution/...`，`git diff --check`。
- [ ] 完成证据记录：Fake runner/verifier 边界、角色/attestation 拒绝矩阵、夹具路径。

---

### L2-05: 纯函数门禁与 paired cluster bootstrap

**Maps:** L2-AC-08、L2-AC-06（最终留出）、L2-AC-16。  
**Files:**
- Create: `evolution/gate.go`
- Create: `evolution/gate_test.go`
- Modify: `evolution/service.go`
- Modify: `evolution/service_test.go`

**Interfaces:**
- Consumes: L2-04 `RunnerReport`、`GatePolicy`。
- Produces: `Decide(report, policy) GateDecision`、`GatePolicySHA256`、最终确认单次用例。

**Steps:**

- [ ] 写失败测试：

```go
func TestGate_HardRejectOverridesScore(t *testing.T)
func TestGate_SampleThresholds(t *testing.T)
func TestGate_DefaultPromotionCriteria(t *testing.T)
func TestGate_CostBudgetAndBaselineRegression(t *testing.T)
func TestGate_IsDeterministic(t *testing.T)
func TestGate_BootstrapAlgorithmFixture(t *testing.T)
func TestFinalConfirmation_IsSingleUse(t *testing.T)
func TestConfirmFinal_PersistsRawAndRecomputesDecision(t *testing.T)
```

构造 10×1、20×3、50×5 表；50×5 promotion 夹具明确指定每个 case 的 5 个 episode 和期望 CI。`TestGate_BootstrapAlgorithmFixture` 固定 Raw 哈希并断言 seed、下界、上界精确值。

- [ ] 运行 `go test -count=1 ./evolution/...`，预期 FAIL：`Decide` 不存在。
- [ ] 按 `DATA_CONTRACTS.md` 第 6 节实现纯函数 `Decide(report RunnerReport, policy GatePolicy)`，不读时钟/文件/全局随机，也不读取另一份 report。
- [ ] 实现固定 xorshift、BigEndian seed、floor percentile、比率零值规则和固定 reason code 顺序。
- [ ] 在 `service.go` 增加 `GateRawReport`、`CreateVersion`、`ConfirmFinal`：`GateRawReport` 读取 Raw、调用 `Decide` 并保存 Stored EvaluationReport；promotion 为 `promote` 时创建 Version；`ConfirmFinal` 校验 final Raw 与 expected version、保存 Raw、重新调用 `Decide` 并保存 Stored EvaluationReport，按依赖键查重，永不重复调用 runner 换取更好结果。
- [ ] 运行 `go test -count=1 ./evolution/...`，`go vet ./evolution/...`，`git diff --check`。
- [ ] 完成证据记录：三个样本档位、硬拒绝优先级、确定性哈希、final 单次结果。

---

### L2-06: Skill vetting、快照物化与 Prompt guidance 插槽

**Maps:** L2-AC-05、L2-AC-10、L2-AC-11。  
**Files:**
- Create: `evolution/snapshot.go`
- Create: `prompt/guidance.go`
- Create: `prompt/fingerprint.go`
- Create: `prompt/guidance_test.go`
- Create: `evolution/snapshot_test.go`
- Modify: `prompt/builder.go`

**Interfaces:**
- Consumes: `skills.NewSkillRegistryMulti`、`skills.ParseSkillContent`、`skills.ScanSkill`、Version/Artifact。
- Produces: `MaterializeSnapshot`、`SetEvolutionGuidance`、`BasePromptHash`。

**Steps:**

- [ ] 写失败测试：

```go
func TestSkillValidation_UsesExistingRegistryAndVetting(t *testing.T)
func TestSnapshot_MaterializesWithoutMutatingBase(t *testing.T)
func TestSnapshot_FailsClosedOnArtifactHashMismatch(t *testing.T)
func TestPromptGuidance_IsEscapedAndBeforeSafety(t *testing.T)
func TestBasePromptHash_IsStable(t *testing.T)
```

使用 `t.TempDir()` 基础 Skill 和 snapshot 根；计算前后目录哈希证明基础目录不变。Prompt 测试断言 `<evolution-guidance` 位于 `safetySection` 之前，恶意 `</evolution-guidance>` 被转义。

- [ ] 运行 `go test -count=1 ./evolution/... ./prompt/...`，预期 FAIL：快照/guidance 符号不存在。
- [ ] 实现 Skill 候选验证：写临时 `<name>/SKILL.md`，调用 `skills.NewSkillRegistryMulti` 和 `skills.ScanSkill`；warn/block 拒绝，验证 `AllowedTools==""`。
- [ ] 实现 `MaterializeSnapshot`：逐 Artifact 校验哈希/大小，0700/0600 写入 `snapshots/<version>/skills/...`；已有目录重验不覆盖。
- [ ] 在 `prompt/guidance.go` 实现固定边界与转义；在 `prompt/builder.go` 增加字段/setter，并在 `buildToolProtocol()` 与 `buildSafety()` 之间构建。
- [ ] 在 `prompt/fingerprint.go` 实现 `BasePromptHash`，只哈希固定基础文本。
- [ ] 运行 `go test -count=1 ./evolution/... ./prompt/...`，`go vet ./...`，`git diff --check`。
- [ ] 完成证据记录：基础目录前后哈希、vetting flags、Prompt 段顺序、转义样例。

---

### L2-07: Stale、依赖指纹、kill switch 与批准边界

**Maps:** L2-AC-01、L2-AC-06、L2-AC-09、L2-AC-10、L2-AC-13、L2-AC-16。  
**Files:**
- Create: `evolution/killswitch.go`
- Create: `evolution/killswitch_test.go`
- Modify: `evolution/fingerprint.go`
- Modify: `evolution/service.go`
- Modify: `evolution/service_test.go`

**Interfaces:**
- Consumes: 既有 L1 kill switch 约定、L2-01/02/04/05 类型。
- Produces: `CheckStale`、`Service.Publish`、`Service.Rollback`、`EffectiveMode`。

**Steps:**

- [ ] 写失败测试：

```go
func TestStaleDetection_InvalidatesAllDependencies(t *testing.T)
func TestKillSwitch_BlocksForwardMutationsAndAllowsRecoveryRollback(t *testing.T)
func TestKillSwitch_DisablesL2(t *testing.T)
func TestPublish_RequiresPromotionAndFinalReports(t *testing.T)
func TestPublish_RechecksEvidenceStillActive(t *testing.T)
func TestPromoteMode_IsReservedAndDisabled(t *testing.T)
```

逐个改变 prompt、skill、tool、permission、model、runtime、dev/promo/final dataset、policy 字段；每个变化都必须返回 `ErrStale` 或对应 reason。kill switch 覆盖 propose/save/import/gate/final/publish 的前向阻断、启动降级以及显式恢复性 rollback 的唯一例外。

- [ ] 运行 `go test -count=1 ./evolution/...`，预期 FAIL：stale/publish/kill switch 逻辑缺失。
- [ ] 实现共享 `<data-root>/DISABLE_EVOLUTION` 检查；存在、目录、符号链接或非 NotFound 错误均视为 active。rollback 仅在明确 lstat 到存在的 kill switch 且两个显式批准参数匹配时放行，其他读取异常继续阻断。
- [ ] 实现 `CheckStale`：比较 candidate、promotion/final report、version、active dependencies 与当前 fingerprints/数据集哈希。
- [ ] 实现 `Publish` 前置顺序：kill switch → `evaluate` 模式 → explicit approval → promotion report → version/final report → trusted attestation → evidence active → stale → store CAS。
- [ ] 实现 `EffectiveMode`：`experience.mode=off`、kill switch、未知模式或保留值 `promote` 时返回 `disabled` 与固定原因码；`promote` 永不生效。
- [ ] 运行 `go test -count=1 ./evolution/...`，`go vet ./...`，`git diff --check`。
- [ ] 完成证据记录：全依赖 stale 表、kill switch 覆盖命令、publish 前置顺序。

---

### L2-08: 根包启动快照与 Skill/Prompt 装配

**Maps:** L2-AC-01、L2-AC-10、L2-AC-11、L2-AC-13、L2-AC-16。  
**Files:**
- Create: `evolution_adapter.go`
- Create: `evolution_adapter_test.go`
- Modify: `utils/loadconfig.go`
- Modify: `config/config.yaml.example`
- Modify: `app.go`
- Modify: `agent.go`（仅复用 L1 的 `PolicyVersion`）

**Interfaces:**
- Consumes: `evolution.PrepareRuntimeSnapshot`、`skills.NewSkillRegistryMulti`、`prompt.SetEvolutionGuidance`、工具/权限/模型配置。
- Produces: `buildBaseFingerprint`、`prepareEvolutionRuntime`、`applyEvolutionRuntime`。

**Steps:**

- [ ] 写失败测试：

```go
func TestRuntimeSnapshot_DisabledUsesBaseAssets(t *testing.T)
func TestRuntimeSnapshot_StaleUsesBaseAssets(t *testing.T)
func TestRuntimeSnapshot_HoldsVersionForProcessLifetime(t *testing.T)
func TestRuntimeSnapshot_NewLoaderUsesPublishedVersion(t *testing.T)
func TestRuntimeSnapshot_NoTrustedRunnerKeepsPromoteOff(t *testing.T)
func TestBaseFingerprint_ExcludesSecretsAndVolatileMemory(t *testing.T)
```

构造两个独立 adapter/loader 模拟两个进程：先加载 V1，再发布 V2；第一个 snapshot 保持 V1，第二个为 V2。断言 PermissionConfig/模型 API Key 不进入 fingerprint。

- [ ] 运行 `go test -count=1 -run 'TestRuntimeSnapshot|TestBaseFingerprint' .`，预期 FAIL：adapter 不存在。
- [ ] 在 `utils/loadconfig.go` 增加 `EvolutionConfig` 映射，不导入 `evolution`。
- [ ] 在 `evolution_adapter.go` 实现基础指纹、启动快照加载、错误降级和最终 Skill/Prompt 应用。
- [ ] 修改 `app.go`：基础 Skill 目录 → 加载快照 → 追加 snapshot skill 目录 → 构造最终 registry/pipeline → 设置 `PolicyVersion`。
- [ ] 保持运行期间只读已加载 registry/builder；不注册文件监听或后台重载。
- [ ] 在 `config/config.yaml.example` 写入默认 `disabled`、空 trusted IDs 和默认 gate 值。
- [ ] 运行 `go test -count=1 -run 'TestRuntimeSnapshot|TestBaseFingerprint' .`、`go test -count=1 ./...`、`go vet ./...`、`git diff --check`。
- [ ] 完成证据记录：两进程版本切换、stale 回退、Skill 目录顺序、Prompt 顺序。

---

### L2-09: `evolutionctl evolve` 离线控制面

**Maps:** L2-AC-13、L2-AC-14、L2-AC-16。  
**Files:**
- Create: `cmd/evolutionctl/evolve_commands.go`
- Create: `cmd/evolutionctl/evolution_config.go`
- Create: `cmd/evolutionctl/evolve_commands_test.go`
- Modify: `cmd/evolutionctl/main.go`

**Interfaces:**
- Consumes: `evolution.Service`、`VersionStore`、`GatePolicy`、L1 `experience.Service`。
- Produces: `evolve propose|validate|import-report|gate|confirm-final|publish|rollback|status` 与稳定 JSON/退出码。

**Steps:**

- [ ] 写失败测试：

```go
func TestEvolveCLI_StableJSONAndExitCodes(t *testing.T)
func TestEvolveCLI_PublishRequiresExplicitApproval(t *testing.T)
func TestEvolveCLI_RedactsSensitiveErrors(t *testing.T)
func TestEvolveCLI_NoWebWriteSurface(t *testing.T)
func TestEvolveCLI_RoundTripCandidateReportPublishRollback(t *testing.T)
```

`runEvolveCLI` 接受可注入 Fake Chat/Store/Clock/IDs，不启动子进程或网络。Round-trip 使用 Fake runner 只保存在测试包，断言命令顺序与每个退出码。

- [ ] 运行 `go test -count=1 ./cmd/evolutionctl/...`，预期 FAIL：`evolve` 子命令缺失。
- [ ] 扩展 `main.go` 分发，新增八个命令；错误输出只含固定 code/message。
- [ ] 读取 `evolution` YAML 并执行生产配置下界校验；不读取 `utils.GetConfig()`。
- [ ] `publish` 强制 `--expected-parent` 与 `--approve == version_id`；`rollback` 强制 `--expected-active` 与 `--approve == target_version_id`，并在 kill switch 下保持唯一恢复性写入。
- [ ] `gate` 从 `raw-reports` 读取并保存决策，promotion 晋级时返回 `version_id`；`confirm-final` 只接受 `role=final` 和匹配的 `--expected-version`，保存 Raw 与本地重算的 Stored EvaluationReport，同依赖已有记录直接返回，不调用 runner。
- [ ] `status` 报告 active/previous、generation、stale、kill switch、对象损坏；不输出 Artifact 正文或隐藏路径。
- [ ] 用源码/路由测试确认 `web/` 没有新增 evolve handler。
- [ ] 运行：

```powershell
go test -count=1 ./cmd/evolutionctl/...
go test -count=1 ./evolution/... ./prompt/...
go test -count=1 ./...
go vet ./...
git diff --check
```

- [ ] 预期全部 PASS。
- [ ] 完成证据记录：八命令 JSON 样例、退出码、显式批准、轮转/回滚演练。

