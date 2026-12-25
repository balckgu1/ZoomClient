---
doc_id: AEVO-L2-IMPL-MAP
layer: L2
kind: implementation-map
status: draft
spec_version: 1
contract_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# L2 实现地图

## 1. 依赖方向

```text
main
  -> evolution
       -> experience
       -> clients
       -> skills
  -> prompt
  -> skills / tools（现有装配）

cmd/evolutionctl
  -> evolution
  -> experience
  -> clients
  -> skills
  -> go.yaml.in/yaml/v3（已存在）

evolution
  -> Go 标准库、experience、clients、skills
```

`evolution/` 不导入 `main`、`web`、`prompt`、`tools`、`subagent`、`memory`、`session`、`metrics` 或 `utils`。Prompt 指引的最终转义和渲染由 `prompt/` 负责，根适配器只传递已校验文本与哈希。

## 2. 已存在接入点

| 状态 | 路径 | 已核实符号/事实 | L2 用途 |
|---|---|---|---|
| EXISTING | `experience/service.go`（由 L1 新增） | `Get`、`Recall`、`Mode` | 同项目证据读取与失效检查 |
| EXISTING | `clients/client.go` | `ChatClient.Chat` 无 `ctx` | 结构化 Proposer 唯一模型入口 |
| EXISTING | `skills/skill_registry.go` | `NewSkillRegistryMulti`，后者覆盖同名 Skill | 候选 Skill 真实注册 vetting |
| EXISTING | `skills/lab_api.go` | `ParseSkillContent`、`ScanSkill`、`MaxSeverity` | 候选解析、vetting 与红旗读取 |
| EXISTING | `skills/skill.go` | `SkillManifest.AllowedTools` | 必须为空 |
| EXISTING | `prompt/builder.go` | `SystemPromptBuilder.Build` | 插入 L2 guidance 段 |
| EXISTING | `prompt/safety.go` | `safetySection` | 保持在 L2 guidance 之后 |
| EXISTING | `agent.go` | `AgentSession`、`PolicyVersion`（L1 增加） | 记录启动快照版本 |
| EXISTING | `app.go` | `runApp`、skill 加载、pipeline 构造 | 启动时加载快照并组装最终 Skill/Prompt |
| EXISTING | `subagent/subagent.go` | registry 含 `RunBashTool`、`WebFetchTool` | 明确禁止用于 Proposer/候选执行 |
| EXISTING | `web/server.go` | `:port` 监听且无认证 | 不新增任何路由 |
| EXISTING | `utils/loadconfig.go` | `Config` 全局单例 | 只加 YAML 字段；新包不读取全局 |

## 3. 新增 `evolution/` 文件

| 路径 | 职责 |
|---|---|
| `evolution/types.go` | 模式、配置、Candidate、Artifact、Version、Manifest、报告和枚举 |
| `evolution/errors.go` | 哨兵错误和固定原因码 |
| `evolution/assets.go` | 资产白名单、大小、`allowed-tools`、静态扫描、内容哈希 |
| `evolution/candidate.go` | Proposer 输入/输出、证据校验、Candidate 严格解码与派生 ID |
| `evolution/proposer.go` | 无工具 `StructuredProposer`、`ChatClient` 单次调用与严格 JSON 输出 |
| `evolution/fingerprint.go` | 基础资产、数据集、policy 和 active 依赖指纹 |
| `evolution/evaluation.go` | 数据集、CaseRunner/Verifier 接口、隔离 attestation、报告导入与一致性校验 |
| `evolution/gate.go` | `GatePolicy`、纯函数 `Decide(RunnerReport, GatePolicy)`、seeded cluster bootstrap |
| `evolution/store.go` | `VersionStore` 接口、内容寻址对象、CAS、原子发布/回滚 |
| `evolution/store_platform_unix.go` | POSIX rename 与目录 `Sync` |
| `evolution/store_platform_windows.go` | Windows 文件 `Sync`、`os.Rename` 替换语义 |
| `evolution/snapshot.go` | 启动快照校验、Skill 物化、Prompt guidance 返回、stale 判断 |
| `evolution/killswitch.go` | 共用 `<data-root>/DISABLE_EVOLUTION` |
| `evolution/service.go` | 组合 Propose、Validate、Import、Gate、Version、Publish、Rollback 用例 |
| `evolution/*_test.go` | 与 `TEST_MATRIX.md` 对应测试 |
| `evolution/testdata/` | Candidate/报告/损坏清单夹具，不含真实秘密 |

## 4. Prompt 与根适配文件

### `prompt/guidance.go`

- 唯一负责生成 `<evolution-guidance>` 边界、转义自由文本和确保安全段位于其后。
- 不读取 `evolution` 包，只接收 `versionID`、`assetSHA256`、已校验文本。

### `prompt/fingerprint.go`

- `BasePromptHash() string`：对固定 core/workflow/communication/tool protocol/safety/skill trust boundary 文本按固定顺序计算 SHA-256。
- 不包含当前工作目录、memory、模型名或运行时动态内容。

### `prompt/builder.go`

- 增加私有可选字段 `evolutionGuidance`。
- `Build` 在 `buildToolProtocol()` 与 `buildSafety()` 之间加入 `buildEvolutionGuidance()`。
- 增加 `SetEvolutionGuidance(versionID, assetSHA256, text string)`；空文本清空；该方法不追加到 `MessagePipeline` 的 Reminder 列表。

### `evolution_adapter.go`（根包）

- `buildBaseFingerprint(...)`：计算基础 Prompt、基础 Skill 集合、工具 schema、权限策略、模型预设身份、runtime schema 的哈希。
- `prepareEvolutionRuntime(...)`：读取并验证 ActiveManifest，返回 `RuntimeSnapshot`。
- `applyEvolutionRuntime(...)`：若快照有效，将 Skill 快照目录追加到 `skills.NewSkillRegistryMulti` 的目录列表，并设置 Prompt guidance；否则只使用基础目录。
- 基础目录、模型、工具或权限变化导致 stale 时返回原因码并回退基础资产，不报错退出。

## 5. 现有文件修改点

### `utils/loadconfig.go`

在 `Config` 增加：

```go
Evolution EvolutionConfig `mapstructure:"evolution"`
```

`EvolutionConfig` 只保存 YAML 原始值；从 `main` 转换为 `evolution.Config`。不把 `evolution` 包导入 `utils`。

### `config/config.yaml.example`

增加默认 `mode: "disabled"`、空 trusted ID 列表和默认 gate 值；取值见 `DATA_CONTRACTS.md`。

### `app.go`

顺序固定为：

1. 读取基础 Skill 目录并构造基础 fingerprints 所需输入。
2. 在工作区解析之后初始化 L2 数据根和 kill switch。
3. 调用 `prepareEvolutionRuntime`；仅验证成功且模式允许时得到快照。
4. 将快照 Skill 目录追加在基础目录之后构造最终 `SkillRegistry`。
5. 构造 `SystemPromptBuilder` 和 `MessagePipeline`，应用 Prompt guidance。
6. 构造 `AgentSession`，设置 `PolicyVersion`。

运行进程不监听 active 文件、不热重载。启动失败或 stale 时保持基础目录与空 guidance。

### `agent.go`

只使用 L1 已增加的 `PolicyVersion string`；不把 `VersionStore`、`CaseRunner` 或 Candidate 放入 `AgentSession`。

## 6. 离线 CLI

| 路径 | 职责 |
|---|---|
| `cmd/evolutionctl/main.go` | 在现有 `experience` 外增加 `evolve` 子命令分发 |
| `cmd/evolutionctl/evolve_commands.go` | propose、validate、import-report、gate、confirm-final、publish、rollback、status |
| `cmd/evolutionctl/evolution_config.go` | 读取 `evolution` 段、转换 trusted IDs/gate，不读全局配置 |
| `cmd/evolutionctl/*_test.go` | 稳定 JSON、退出码和批准门槛测试 |

命令边界：

- `propose`：只生成并保存 Candidate；不评测、不发布。
- `import-report`：严格导入外部 `RunnerReport`；不含或忽略自报 decision。
- `gate`：调用纯 `Decide` 并保存 `EvaluationReport`。
- `confirm-final`：只接受 `D_final` 和匹配的 expected version；保存 Raw、本地重算 `Decide` 并保存 Stored EvaluationReport，同一依赖只能一次，不调用 runner。
- `publish`：要求门禁 promote、最终确认 promote、显式 `--approve`、CAS parent 和 trusted IDs。
- `rollback`：要求 `--expected-active` 和显式本机操作。
- `status`：只读报告 active/previous、stale、kill switch、锁与对象完整性问题。
- `mode=promote` 是保留值，`EffectiveMode` 固定返回 `disabled`/`automatic_promotion_unavailable`；不提供后台自动发布。

## 7. 存储布局

```text
<data-root>/
  DISABLE_EVOLUTION
  controlled-evolution/
    projects/
      <project_id_sha256>/
        .lock
        active.json
        artifacts/<artifact_sha256>.data
        raw-reports/<raw_sha256>.json
        candidates/<candidate_id>.json
        reports/<report_id>.json
        versions/<version_id>.json
        snapshots/<version_id>/skills/<skill-name>/SKILL.md
```

- 所有 JSON 对象不可变；同 ID 不同哈希返回冲突。
- `active.json` 是唯一被原子替换的清单；generation 单调递增。
- 快照目录由已校验产物物化；已有快照先逐文件验证哈希，不原地修改。
- 临时文件必须位于目标同目录，命名为 `.tmp-*`，成功后原子替换并清理。

## 8. 真实 Runner 的最低边界（本层不提供实现）

任何后续 `CaseRunner` 实现必须满足：

- 每次 episode 从控制根复制可信 fixture 到全新临时工作区；
- 拒绝复制符号链接或设备文件；
- 注册最小工具集：只读、编辑、目录列举和 case 声明的固定公开测试；禁止 `run_bash`、web、subagent、memory、task 和 ask-user；
- 公开测试以固定 argv、固定 cwd、清理后的环境、超时执行，不接受模型构造的 shell 命令；
- 隐藏测试、verifier、数据集和控制文件留在独立进程/容器/VM/OS 账户中，并由 preflight 实际证明隔离；
- 返回 workspace 哈希、保护文件检查、指标和错误码，不返回隐藏测试内容；
- Verifier 独立产出 Outcome，不读取 Agent 自报结果。

未注入满足上述条件的 runner 时，`evolutionctl` 只能管理导入报告，`promote` 必须关闭。

## 9. 禁止改动

- `web/` 全部文件。
- `agent_loop.go`。
- `skills/skill_registry.go`、`skills/skill_vetter.go` 的规则和加载语义。
- `subagent/`。
- `memory/`、`session/`、`task/`、`metrics/`。
- `clients.ChatClient` 接口。
- 现有基础 Prompt 的核心/安全/工具/通信文本与顺序，除新增 guidance 插槽外。

