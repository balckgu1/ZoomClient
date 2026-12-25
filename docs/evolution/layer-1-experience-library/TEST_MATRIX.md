---
doc_id: AEVO-L1-TEST-MATRIX
layer: L1
kind: test-matrix
status: draft
spec_version: 1
contract_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# L1 测试矩阵

## 1. 自动化门禁矩阵

| 需求/AC | 自动化测试 | 关键输入或夹具 | 命令 | 门禁 |
|---|---|---|---|---|
| L1-AC-01 关闭零副作用 | `TestService_OffModeIsNoOp`、`TestPrepareExperienceReminder_OffModeNeverInjects` | 空 `t.TempDir()`、Fake Clock/ID | `go test -count=1 ./experience/... .` | 必须 |
| L1-AC-02 拒绝自报 | `TestCaptureValidation_RejectsUntrustedOutcome`、`TestService_CaptureRequiresExplicitOutcome` | `agent`/`model`/空证据 | `go test -count=1 ./experience/...` | 必须 |
| L1-AC-03 Verifier 证据 | `TestCaptureValidation_RequiresVerifierEvidenceAndID`、`TestSanitizer_RejectsSecrets` | verifier 缺 ID、空证据、秘密证据 | `go test -count=1 ./experience/...` | 必须 |
| L1-AC-04 禁止内容不落盘 | `TestSanitizer_RemovesForbiddenFieldsAndRejectsSecrets`、`TestService_NoForbiddenSentinelInStore` | `testdata/secret_sentinels.json` | `go test -count=1 ./experience/...` | 必须 |
| L1-AC-05 项目隔离 | `TestService_EnforcesProjectIsolation`、`TestService_RejectsWildcardProjectID` | Project A/B、通配符 | `go test -count=1 ./experience/...` | 必须 |
| L1-AC-06 幂等/去重 | `TestFileStore_AppendReplayIdempotency`、`TestFileStore_RejectsIDConflict`、`TestService_CaptureDedupesActiveContent` | 相同/冲突事件 ID | `go test -count=1 ./experience/...` | 必须 |
| L1-AC-07 锁冲突 | `TestFileStore_RejectsLockConflict`、`TestFileStore_RemainsValidAfterBusy` | 预置 `.lock` | `go test -count=1 ./experience/...` | 必须 |
| L1-AC-08 损坏 fail-closed | `TestFileStore_FailsClosedOnCorruptOrOutOfOrderLog`、`TestPrepareExperienceReminder_RecallFailureContinuesWithoutInjection` | `corrupt_unknown_field.jsonl`、`corrupt_duplicate_key.jsonl`、`corrupt_seq.jsonl`、`future_schema.jsonl` | `go test -count=1 ./experience/... .` | 必须 |
| L1-AC-09 生命周期 | `TestService_FiltersExpiredRetiredSuperseded`、`TestFileStore_PreservesAppendOnlyHistory` | 固定时间、retire/supersede | `go test -count=1 ./experience/...` | 必须 |
| L1-AC-10 排序/预算 | `TestService_RecallProducesDeterministicOrderAndTopK`、`TestRenderPromptSection_RespectsByteBudgetAndWholeRecords`、`TestRenderPromptSection_NeverRendersFailureAdvice` | 同分记录、UTF-8 边界、失败记录 | `go test -count=1 ./experience/...` | 必须 |
| L1-AC-11 注入边界 | `TestRenderPromptSection_EscapesBoundaries`、`TestRenderPromptSection_RemovesControls` | `</experience-context>`、`<system>` | `go test -count=1 ./experience/...` | 必须 |
| L1-AC-12 observe 不注入 | `TestPrepareExperienceReminder_ObserveNeverInjects` | observe + 有命中 | `go test -count=1 -run TestPrepareExperienceReminder .` | 必须 |
| L1-AC-13 enabled 单次 | `TestPrepareExperienceReminder_EnabledAddsOneShot`、`TestPrepareExperienceReminder_NoHitNoReminder` | 真实 `MessagePipeline` | `go test -count=1 -run TestPrepareExperienceReminder .` | 必须 |
| L1-AC-14 目录作用域 | `TestResolveDataDir_RejectsWorkspaceOverlap`、`TestResolveDataDir_AllowsSiblingDirectory` | 工作区、子目录、符号链接 | `go test -count=1 ./experience/...` | 必须 |
| L1-AC-15 写失败不推进 | `TestService_WriteFailureDoesNotAdvance`、`TestFileStore_AppendErrorLeavesCorruptLogFailClosed` | Fake Store、注入 writer | `go test -count=1 ./experience/...` | 必须 |
| L1-AC-16 CLI 契约 | `TestEvolutionCLI_StableJSONAndExitCodes`、`TestEvolutionCLI_DoesNotExposeSecrets`、`TestEvolutionCLI_ProjectIsolation` | `t.TempDir()` 配置 | `go test -count=1 ./cmd/evolutionctl/...` | 必须 |

## 2. 补充安全用例

| 风险 | 必测断言 |
|---|---|
| 路径穿越 | ProjectID 只经 SHA-256 进入路径；非法 hash 不进入文件系统 |
| 符号链接 | 数据根指向工作区真实路径时拒绝 |
| 日志泄漏 | 所有返回错误只含固定错误码/短语，不含 Evidence、Prompt、路径 |
| 陈旧锁 | 不解锁、不删除、不等待；报告 `store_busy` |
| 并发写 | 两个 Append 至少一个得到 `ErrStoreBusy`，日志随后仍可完整重放 |
| 未来格式 | `schema_version != 1` 返回 `ErrCorruptStore` |
| Prompt 膨胀 | 任意输入下 `len([]byte(section)) <= maxPromptBytes` |
| Reminder 重放 | 第一次模型请求后 OneShot 清理，工具后续轮次无经验块 |
| 非 UTF-8 | 截断不产生非法 UTF-8 |

## 3. 真实模型效果测试（手工）

真实模型测试不进入默认 CI，不使用仓库中的真实凭据。

| 测试 | 样本 | 变量 | 观测指标 | 结论限制 |
|---|---:|---|---|---|
| `L1-EFF-01` 数据抽查 | 20 条（10 成功/10 失败） | 无 | 可信度、无秘密、质量 | 人工抽查，不外推 |
| `L1-EFF-02` 检索相关性 | 20 个任务 | 人工相关集合 | Precision@K、无结果率、字节数 | 只评价检索，不评价模型收益 |
| `L1-EFF-03` 行为对照 | 20 对任务 | off vs enabled，AB/BA 交替 | 成功率、轮数、工具数、token、延迟 | 只报告数据集内观察结果 |

运行记录必须冻结：提交、模型/预设、Prompt 版本、Skill 哈希、配置、任务集哈希、Outcome 来源。禁止将测试结论写入默认评测门禁或声称通用提升。

## 4. 全量验证命令

```powershell
go test -count=1 ./experience/...
go test -count=1 ./cmd/evolutionctl/...
go test -count=1 ./...
go vet ./...
git diff --check
```

Linux CI：

```bash
go test -race -count=1 ./...
```

只有 P0 工作包修改 README 和 workflow，不需要跑前端测试；L1 默认不修改前端。

