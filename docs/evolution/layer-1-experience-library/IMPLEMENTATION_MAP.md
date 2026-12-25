---
doc_id: AEVO-L1-IMPL-MAP
layer: L1
kind: implementation-map
status: draft
spec_version: 1
contract_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# L1 实现地图

## 1. 依赖方向

```text
main
  -> experience
  -> prompt
  -> clients / skills / tools / utils

cmd/evolutionctl
  -> experience
  -> clients
  -> go.yaml.in/yaml/v3（已存在依赖）

experience
  -> Go 标准库
```

`experience/` 不得导入 `main`、`web`、`tools`、`prompt`、`memory`、`session`、`metrics`、`evolution` 或 `utils`。根包适配器负责把现有类型转换为 L1 的允许清单输入。

## 2. 已存在接入点

| 状态 | 路径 | 已核实符号/事实 | L1 用途 |
|---|---|---|---|
| EXISTING | `go.mod` | `module zoomClient`、`go 1.26.0` | P0 版本基准 |
| EXISTING | `.github/workflows/test.yml` | 两个 job 使用 `go-version: "1.25"` | P0 改为 `go-version-file: go.mod` |
| EXISTING | `clients/client.go` | `ChatClient.Chat(model, messages, toolList, options)`，无 `ctx` | 只读边界事实；L1 不调用模型 |
| EXISTING | `agent.go` | `type AgentSession struct` | 增加可选 L1 服务、项目 ID、版本元数据 |
| EXISTING | `agent_loop.go` | `func agentLoop(s *AgentSession, stopCh <-chan struct{})` | 不修改；Outcome 不可信来源 |
| EXISTING | `prompt/pipeline.go` | `AssemblePayload`、`injectReminders` | 消费 OneShot Reminder |
| EXISTING | `prompt/reminder.go` | `Reminder`、`AddReminder`、`ClearOneShotReminders` | 唯一 Prompt 注入通道 |
| EXISTING | `repl.go` | Web `case "chat"`；CLI `runCLIREPL` | 在 `agentLoop` 前调用适配器 |
| EXISTING | `app.go` | `runApp`、`desktopDataDir` | 解析工作区、构造 L1、注入会话 |
| EXISTING | `utils/loadconfig.go` | `Config`、`InitConfigWithDir`、`GetConfig` | 增加 YAML 映射结构；仅根入口读取 |
| EXISTING | `memory/memory.go` | 用户/项目事实与抽取工具 | 不修改、不复用为存储 |
| EXISTING | `session/store.go` | `Save` 覆盖整个 JSON 文件 | 不修改、不模仿写入方式 |
| EXISTING | `metrics/metrics.go` | 记录原始 content、工具 input/output | 不作为经验或训练来源 |
| EXISTING | `web/server.go` | `:port` 监听且无认证 | 不新增任何 evolution 路由 |

## 3. 新增文件与职责

### `experience/`

| 路径 | 职责 |
|---|---|
| `experience/types.go` | 模式、配置、输入、Record、Event、Query、Hit 和公共接口 |
| `experience/errors.go` | 哨兵错误、固定原因码/错误码映射 |
| `experience/validate.go` | Outcome、字段上限、目标路径规范化、秘密扫描调用 |
| `experience/codec.go` | 严格 JSON、canonical hash、时间格式和事件编解码 |
| `experience/store.go` | `EventStore` 接口与 `FileStore`：锁、追加、`Sync`、重放、幂等 |
| `experience/service.go` | `NewService`、Capture、Recall、Get、Retire、Supersede |
| `experience/render.go` | 确定性 Prompt 块渲染、转义、UTF-8 字节预算 |
| `experience/pathscope.go` | 工作区/数据目录真实路径与符号链接重叠检查 |
| `experience/killswitch.go` | 检查 `<data-root>/DISABLE_EVOLUTION` |
| `experience/*_test.go` | 与 `TEST_MATRIX.md` 对应的包内测试 |
| `experience/testdata/` | 无秘密的合法/损坏 JSONL 夹具 |

### 根包适配

| 路径 | 职责 |
|---|---|
| `experience_adapter.go` | 配置转换、项目 ID 解析、构造服务、Recall→Reminder、无敏感告警 |
| `experience_adapter_test.go` | `off/observe/enabled` 注入与降级测试 |

### 离线控制

| 路径 | 职责 |
|---|---|
| `cmd/evolutionctl/main.go` | 参数解析、稳定 JSON 输出、退出码 |
| `cmd/evolutionctl/config.go` | 读取 `config.yaml` 的 `experience` 段；不调用 `utils.GetConfig()` |
| `cmd/evolutionctl/experience_commands.go` | `capture/list/recall/retire/status` |
| `cmd/evolutionctl/*_test.go` | 使用 `t.TempDir()` 的 CLI 契约测试 |

## 4. 必须修改的现有文件

### `utils/loadconfig.go`

在 `Config` 中加入：

```go
Experience ExperienceConfig `mapstructure:"experience"`
```

`ExperienceConfig` 只保存 YAML 原始字段：`Mode string`、`Dir string`、`RetentionDays int`、`TopK int`、`MaxPromptBytes int`、`ProjectID string`。不要从 `utils` 导入 `experience`。

### `config/config.yaml.example`

加入 L1 配置段，默认 `mode: "off"`；字段名和范围与 `DATA_CONTRACTS.md` 完全一致。

### `agent.go`

只给 `AgentSession` 增加可空元数据：

```go
Experience          *experience.Service
ExperienceProjectID string
PolicyVersion       string
```

不要增加经验存储、排序、渲染或 Outcome 状态字段。

### `app.go`

1. 工作区解析完成后，转换 `cfg.Experience`。
2. 解析项目 ID；空值按 Git origin 或无凭据真实路径生成。
3. 构造 `*experience.Service`；配置错误时记录固定告警并保持 L1 不可用，不阻断基础 Agent。
4. 把服务、项目 ID 和版本写入 `AgentSession`。

### `repl.go`

- Web：在追加 `cmd.Message` 后、`agentLoop(s, stopCh)` 前调用 `prepareExperienceReminder`。
- CLI：在追加 `input` 后、`agentLoop(s, nil)` 前调用同一函数。
- 函数无返回值；任何 Recall/作用域/损坏/锁错误只产生无敏感日志，随后照常运行基础 Agent。
- 不在回合结束时自动 Capture。

## 5. Prompt 注入顺序

```text
用户消息加入 State.Messages
  -> prepareExperienceReminder
       -> Service.Recall（仅 enabled）
       -> RenderPromptSection
       -> Pipeline.AddReminder(Source="experience", OneShot=true)
  -> agentLoop
       -> AssemblePayload（注入 Reminder）
       -> ClearOneShotReminders
       -> 首次模型请求
       -> 后续工具循环不再携带该 Reminder
```

`observe` 可以离线执行 `Recall`，但 `prepareExperienceReminder` 必须在调用前检查 `Mode() == ModeEnabled`，不得添加 Reminder。

## 6. 数据目录

```text
<data-root>/                         # experience.dir；默认 <UserConfigDir>/zoomclient/evolution
  DISABLE_EVOLUTION                  # 可选 kill switch
  projects/
    <project_id_sha256>/
      events.jsonl
      .lock
```

- `experience.off` 不创建上述任何路径。
- `observe/enabled` 在首次写入时创建项目目录；读取不存在的项目返回空，不创建目录。
- 项目哈希与原始 ProjectID 不混用；磁盘只出现 64 位小写 SHA-256。
- 所有路径必须在 `filepath.Abs` 后检查包含关系；对已存在部分和最近存在祖先执行 `EvalSymlinks`，避免符号链接绕过。

## 7. 禁止改动

- `agent_loop.go`、`prompt/pipeline.go`、`prompt/reminder.go` 的核心语义。
- `memory/`、`session/`、`task/`、`metrics/`。
- `web/` 所有文件。
- `clients.ChatClient` 接口。
- `skills/` 和 `subagent/`。
- PR #57 相关文件或未合并分支内容。

