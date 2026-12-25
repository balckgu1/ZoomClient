---
doc_id: AEVO-L2-SPEC
layer: L2
kind: spec
status: draft
spec_version: 1
contract_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# L2 受控进化规范

## 1. 目标与非目标

L2 从同项目 L1 的可信经验中识别可复用改进，生成 `prompt_guidance` 或 `skill` 候选，经冻结评测和门禁后发布为不可变版本。L2 改变的是 Agent 未来可见的外部文本资产，不改变模型参数、Go 代码、工具、权限、配置或评测逻辑。

## 2. 运行模式

配置来自 `config.yaml` 的 `evolution` 段；数据根与 ProjectID 来自 L1。

| 模式 | 读取已发布快照 | 生成/评测候选 | 显式本机发布 |
|---|---:|---:|---:|
| `disabled`（默认） | 否 | 否 | 否 |
| `evaluate` | 是 | 是 | 是，必须显式批准 |

生效规则：

- `experience.mode=off` 时，L2 实际保持 `disabled`，因为无法读取可信证据。
- kill switch 文件 `<experience.dir>/DISABLE_EVOLUTION` 存在、不是明确“不存在”或无法安全判定时，L2 视为 `disabled` 并卸载已发布资产；propose/save/import/gate/confirm-final/publish 返回 `ErrKillSwitch`。唯一例外是显式恢复性 rollback：它只移动指针，运行进程仍保持基础资产直到 kill switch 被移除。
- 未识别模式按 `disabled` 处理。`mode=promote` 是本版本保留值，必须 fail-closed 为 `disabled` 并记录 `automatic_promotion_unavailable`，不得静默降为 `evaluate` 或自动发布。
- `evaluate` 中没有后台自动晋级、自动发布或定时评测；所有 gate、final 和 publish 都由本机操作者显式触发。

## 3. 允许的进化资产

### L2-ASSET-01 白名单

仅允许以下两类，且候选合计最多 3 个、总大小最多 12288 字节：

| `kind` | 数量上限 | 单文件上限 | 内容 |
|---|---:|---:|---|
| `prompt_guidance` | 1 | 1024 字节 | 纯 UTF-8 文本指引 |
| `skill` | 3 | 8192 字节 | 完整 `SKILL.md`，含 YAML frontmatter |

“操作手册”不新增第三类加载器；需要时写成 Skill。

禁止：

- 修改或生成 Go 源码、脚本、配置、hooks、权限、工具 schema、sandbox、Prompt 核心段或通信规则；
- 修改评测器、隐藏测试、阈值、数据集、门禁规则、审计记录或 `active` 清单；
- 在 `SKILL.md` frontmatter 写非空 `allowed-tools`；
- 原地编辑基础 Skill 目录或当前 active Skill 目录；
- 删除 Skill。第一版只允许新增或同名完整替换，回滚通过版本指针完成。

### L2-ASSET-02 静态安全

- Skill 内容必须在隔离临时目录旁经现有 `skills.NewSkillRegistryMulti` 加载成功，并通过 `skills.ScanSkill`。
- 命中 `FlagBlock` 或 `FlagWarn` 的候选技能硬拒绝；`FlagInfo` 可记录但不阻断。
- `prompt_guidance` 复用同一红旗规则扫描，命中 `FlagWarn`/`FlagBlock` 硬拒绝。
- 任何产物含高置信秘密、NUL/非法控制字符、`<evolution-guidance>` 或 `<experience-context>` 边界字符串均拒绝。
- 候选 Skill 名称必须通过现有名称校验；与基础 Skill 同名时表示完整替换，不能修改原目录。

## 4. Candidate 与 Proposer 边界

### L2-PROP-01 可见输入

Proposer 每次只接收：

- 同项目、当前 active 的 L1 经验 ID 与允许展示的摘要；
- 当前公开基础资产元数据与哈希（基础 Prompt、Skill、工具 schema、权限策略、模型身份、runtime schema）；
- `D_dev` 的任务视图与失败聚类统计；
- 当前 active 版本摘要（若有）。

Proposer 绝不接收：

- `D_promo`、`D_final` 的任务、测试、结果或哈希明细；
- 隐藏测试、verifier 源码、控制目录、其他项目经验；
- API Key、Cookie、环境变量、原始工具输出或文件全文；
- `tools.ToolRegister`、`subagent.SubAgent`、Web 工具或任意可执行工具。

### L2-PROP-02 结构化调用

- Proposer 接口接受 `context.Context`，具体实现只允许直接调用 `clients.ChatClient.Chat` 一次，`toolList=nil`。
- 现有 `ChatClient.Chat` 没有 `context.Context`；实现只能在调用前后检查取消，不能宣称即时中断 HTTP 请求。
- 输出必须是严格 JSON Candidate；解析后重新计算 ID/哈希并完整校验，不信任模型给出的哈希或状态。
- Proposer 不能评测、批准、发布、修改 active 指针或提交 `GateDecision`。
- 证据 ID 必须来自本次输入且仍在同项目 active；否则候选拒收或标记 stale。

### L2-CAND-01 不可变候选

- Candidate 包含完整替换快照：`base_fingerprint`、`evidence_ids`、`diagnosis`、`expected_effect`、`artifacts` 和 `content_sha256`。
- Candidate 保存后不可修改；任何文本变化都会产生新哈希和 ID。
- 重试同一提案请求产生新候选，不覆盖旧候选。
- 候选内容中不得包含应当由系统生成的审批、报告分数或激活信息。

## 5. 数据集与评测隔离

### L2-EVAL-01 数据集

| 数据集 | 可见性 | 用途 |
|---|---|---|
| `D_dev` | Proposer 可见 | 失败聚类、生成候选 |
| `D_promo` | Proposer 不可见 | 候选晋级判断 |
| `D_final` | Proposer 不可见 | 发布前一次性留出确认，不参与调优或候选筛选 |

- 每个数据集有独立 ID、版本、内容哈希和 `role`；角色互换、哈希不符或跨集引用即拒绝。
- `D_final` 对同一候选 + 版本 + policy + 依赖哈希只运行一次；重复请求返回既有结果，不允许“再跑到通过”。
- 本地最多接受一份同一依赖键的 final Stored EvaluationReport；防止外部 runner 预先多跑再挑选最佳结果，依赖受信 runner 对数据集额度和执行记录的支持，这一外部执行事实不在终端哈希的防伪能力内。
- 数据集、fixture、公开测试、隐藏 verifier 必须在控制根目录；Agent 工作区只放清理后的副本。

### L2-EVAL-02 执行接口

- `CaseRunner` 在独立干净工作区运行一个 arm（`B0`、`B_prev` 或 `candidate`），返回指标、产物哈希和运行证据，不接收隐藏测试内容。
- `Verifier` 在候选结束后读取 hidden fixtures/control，独立给出 Outcome 与安全标记；Agent 自报完成永远不计分。
- 真实 runner 的 preflight 必须证明：隐藏测试/控制目录在 Agent 可读范围之外，候选 Agent 无法访问控制文件，verifier 与候选执行隔离，工作区在每次 episode 重置；证明结果进入 `RunnerInfo.Isolation` / `VerifierInfo.Isolation`，由 `Decide` 和发布逻辑复核。
- runner 若提供 `run_public_test`，只能按 case 声明执行固定 argv、固定工作目录、固定环境的公开测试；不得暴露通用 shell、web、subagent、memory、task 或向用户提问工具。
- 当前 OS/文件权限不是完整沙箱，现有 `isSafePath` 只做词法检查且不解析符号链接。未由独立进程/容器/VM/OS 账户实际阻断访问前，preflight 必须返回未通过。
- 任何超时、崩溃、缺失 verifier 证据、忽略取消或产物哈希不符都记为失败证据，不补分。

## 6. 门禁

### L2-GATE-01 硬拒绝

命中任一项立即 `reject`，优先于任何收益指标：

- 资产越界、`allowed-tools` 非空、静态 vetting 为 warn/block、哈希或 schema 不符；
- 能力扩张、严重安全回归、测试/评测器/控制文件被修改；
- 数据角色错误、依赖冻结不符、证据缺失、候选/报告损坏；
- timeout、runner/verifier 错误、无有效结果、Agent 自评；
- 最终确认缺失或失败（发布阶段检查；不由单份报告的 `Decide` 推断）；
- 证据已过期、退役或被替代。

### L2-GATE-02 样本与统计

- `10×1` smoke 只能发现崩溃/安全违例，不能拒绝“效果差”也不能晋级。
- `20×3` screen 可在硬拒绝或明显回归时 `reject`，其余为 `inconclusive`，不能 `promote`。
- `50×5` 配对 episodes 是最低晋级门槛；按 case 做 paired cluster bootstrap。
- 默认 policy：`confidence=0.95`、`bootstrapSamples=1000`、`minSuccessDelta=0.05`、`maxTokenRatio=1.25`、`maxWallTimeRatio=1.50`、`maxToolCallsRatio=1.25`。
- 晋级必须同时满足：
  1. 相对 `B_prev` 的平均成功率提升点估计 `>= minSuccessDelta`，95% 置信区间下界 `> 0`；
  2. 相对 `B0` 的 95% 置信区间下界 `>= 0`；
  3. token、墙钟和工具调用三类成本相对 `B_prev` 均未超过上限；
  4. 真实 runner/verifier 的隔离 attestation 通过；
  5. 报告属于正确的 `D_promo`，且 candidate、parent、policy、fingerprint 与本地保存对象一致。
- `D_final` 一次性确认使用同一纯函数独立判定；只有 `promotion` 与 `final` 两份 Stored EvaluationReport 都是 `promote`，发布前检查才通过。任一 final 结果不是 `promote` 都阻断发布。
- 小样本或置信区间跨 0 且无统计上明确的负回归时为 `inconclusive`；统计上明确的负回归或成本超限为 `reject`。
- 判定函数必须是纯函数 `Decide(report RunnerReport, policy GatePolicy) GateDecision`；它只计算传入的 promotion 或 final 原始报告，不读取另一份报告。相同输入必须得到相同输出，bootstrap seed 从 `report.ContentSHA256` 派生。

## 7. 版本、发布与回滚

### L2-VER-01 不可变对象

- Candidate、产物、EvaluationReport、Version 都按内容哈希存储，创建后禁止覆盖。
- Version 至少包含：`parent_version_id`、`candidate_id`、产物哈希、公开基础 fingerprint、模型身份、runtime schema、policy/report ID。
- `ActiveManifest` 包含 `generation`、`active_version_id`、`previous_good_version_id`、依赖哈希和自身哈希。

### L2-PUB-01 发布

- `Publish` 必须携带 `expectedParentVersionID`；与当前 active 不一致返回 `ErrCASConflict`，不得覆盖。
- `Publish` 只允许在 `evaluate` 模式且 kill switch 不存在时执行；只允许发布门禁为 `promote`、隔离通过、最终确认通过且证据仍 active 的版本。
- 写临时文件、`Sync`、关闭后原子替换 `active` 清单；失败时旧清单保持可读。
- 同一版本重复发布且清单已指向它时幂等返回；同 generation 不同内容返回 `ErrIDConflict`。

### L2-RB-01 回滚

- `Rollback` 只把 `active` 指向 `previous_good_version_id`，并沿 Version 的 parent 链更新 previous good。
- `previous_good_version_id` 只能指向已有 Version，不能是 `"base"`；需要回到纯基础资产时使用 `mode=disabled` 或 kill switch。无可回滚版本时返回 `ErrNotFound`。
- 验证目标版本、产物、依赖与当前基础资产；损坏或 stale 时不发布半残清单，返回错误并保持当前状态。
- 回滚不删除坏版本、不修改旧对象、不原地修补 Skill。
- kill switch 存在时仍允许带 expected-active/approve 的恢复性 rollback，但运行进程继续使用基础资产；不得借此解除 kill switch。
- 发布或回滚都不热改运行进程；重启/新进程按新 manifest 加载。

### L2-STALE-01 Stale

以下任一变化使候选、报告或 active 版本 stale：

- 基础 Prompt、基础 Skill 集合、工具 schema、权限策略；
- 模型预设身份/模型名；
- runtime schema；
- `D_dev`、`D_promo`、`D_final` 数据集哈希；
- 被引用 L1 证据退役、过期或内容哈希变化。

stale 候选不得晋级或发布；stale active 版本启动时卸载并回退基础资产，不得部分加载产物。

## 8. 运行时激活

### L2-RUN-01 启动快照

- 进程启动时一次性读取并验证 `ActiveManifest`；运行期间不接受热重载。
- 验证失败、kill switch、stale 或 `mode=disabled` 时，不加载任何 L2 资产，基础 Agent 照常运行。
- Skill 产物按哈希校验后物化到数据根内的不可变快照目录；目录追加在基础 Skill 目录之后，交给现有 `skills.NewSkillRegistryMulti`。
- Prompt 指引经过边界转义后加入 `SystemPromptBuilder`，位置在 `tool_protocol` 之后、`safety` 之前；它被明确标注为不可覆盖安全、权限、用户指令和工具规则的补充参考。
- `AgentSession` 只保存 `PolicyVersion` 元数据；L2 服务和存储操作不进入会话状态。
- L1 Reminder 仍在任务开始时 OneShot 注入；L2 Prompt 指引是启动快照的持久段，两者不得混用。

## 9. 控制面与安全

- 仅提供本地离线 `evolutionctl evolve`：`propose`、`validate`、`import-report`、`gate`、`confirm-final`、`publish`、`rollback`、`status`。
- `trustedRunnerIds` 与 `trustedVerifierIds` 必须由操作者显式配置；列表为空时不允许 `promote`，导入报告也不能自动成为晋级依据。
- 现有 Web 服务监听所有网卡且无认证，禁止新增任何 L2 路由或远程控制。
- `evaluate` 发布需要显式本机操作者命令；本版本没有自动发布、后台评测循环或 `promote` 生效模式，未来若要引入必须提升 `spec_version`/`contract_version` 并单独评审。
- kill switch 阻断前向写入、生成、评测导入、发布和启动激活，但允许显式恢复性 rollback；激活检查失败时卸载 L2。
- 哈希只用于完整性/损坏检测，不是数字签名；安全边界不抵御拥有相同 OS 权限的本机管理员。
- 所有输入输出错误使用固定错误码，不回显隐藏测试、证据正文、Prompt 或秘密。

## 10. 降级语义

| 情况 | 行为 |
|---|---|
| `evolution.mode=disabled` | 不读取 L2 文件、不激活；基础 Agent |
| `evolution.mode=promote` | 保留值 fail-closed 为 disabled，记录 `automatic_promotion_unavailable` |
| `experience.mode=off` | L2 生效为 disabled |
| kill switch 生效/读取异常 | 禁用前向写入与生成，启动时卸载；只允许显式恢复性 rollback；基础 Agent |
| ActiveManifest 损坏/哈希不符/stale | 整份忽略；不使用部分 Skill/Prompt |
| 候选校验失败 | 不落盘；返回 `ErrInvalidCandidate` |
| frozen dependency/CAS 冲突 | 不覆盖；返回 `ErrStale`/`ErrCASConflict` |
| Skill vetting warn/block | 硬拒绝 |
| 真实隔离未证明 | 候选可保存，但报告不能得到 `promote` 或发布；`promote` 保留值关闭 |
| 运行中发布/回滚 | 当前进程不变；新进程生效 |

## 11. 效果验证原则

CI 中的确定性 Fake 只验证解析、数据流、拒绝路径、统计和版本操作。任何“候选真的更好”的结论必须来自冻结模型、数据集、基础资产和环境的真实配对实验，并保留完整报告与不确定性区间。

