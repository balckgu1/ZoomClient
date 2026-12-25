---
doc_id: AEVO-L1-ROLLOUT
layer: L1
kind: rollout-rollback
status: draft
spec_version: 1
verified_commit: b647b4c
owner: codex-pm
---

# L1 灰度、回滚与数据处置

## 1. 发布前门槛

以下条件全部满足后，L1 代码才可合并到主分支：

- [ ] `P0-01` 完成，CI 的 Go 版本直接读取 `go.mod`。
- [ ] `L1-AC-01` 至 `L1-AC-16` 全部通过。
- [ ] 默认配置仍为 `mode: "off"`，旧配置无需新增字段即可启动。
- [ ] 至少一份合法日志完成 append → 重放 → Recall → Retire 的离线 smoke。
- [ ] 人工核对测试夹具和日志，无真实秘密或用户路径。
- [ ] `go test -count=1 ./...`、`go vet ./...`、`git diff --check` 通过；Linux `-race` 通过。

## 2. 分阶段灰度

### 阶段 0：Off

- 合并后默认状态；所有项目 `mode: "off"`。
- 只确认现有 CLI/Web 测试与行为不变，不创建数据根目录。

### 阶段 1：Observe

- 仅一个项目、一个操作者显式改为 `mode: "observe"`。
- 捕获至少 20 条可信 Outcome（建议 10 成功/10 失败）；在 `observe` 下只通过 `evolutionctl` 运行 `list/recall` 和人工抽查。
- 检查：无跨项目命中、无秘密、无绝对私有路径、无损坏/锁冲突、`status` 正常。
- `observe` 不允许修改 Prompt；如果观察到 Prompt 变化，立即回滚并视为阻断缺陷。

### 阶段 2：Enabled 小流量

先使用保守参数：

```yaml
experience:
  mode: "enabled"
  retentionDays: 14
  topK: 1
  maxPromptBytes: 512
```

- 只在一个项目启用；运行至少 20 个任务并留存人工/独立 verifier Outcome。
- 每个任务确认：最多一次 Reminder、块头边界正确、后续工具轮次不重复、基础 Prompt/权限/工具不变。
- 观察平均注入字节、无结果率、Prompt 注入失败率和模型任务表现。
- 达标后再考虑 `topK: 3`、`maxPromptBytes: 2048`；每次只改一个参数。

## 3. 回滚

### 3.1 快速关闭

按影响范围从快到慢：

1. **单项目关闭**：把该项目配置改回 `mode: "off"` 或 `"observe"`，重启进程。`observe` 可继续离线查数据但不注入。
2. **全机立即冻结**：在数据根目录创建 `<data-root>/DISABLE_EVOLUTION`。运行中的进程在下一次 public 方法调用时返回 `ErrKillSwitch`；Agent 捕获后不注入并继续基础运行。
3. **代码回滚**：回退 L1 提交，保留默认 `off` 配置；不要删除用户数据目录，除非按 3.3 完成确认。

### 3.2 损坏或锁异常

- 损坏存储：立即置 `off` 或创建 kill switch；保存整个项目目录副本供诊断，禁止让 Agent 继续把损坏日志当部分命中。
- 陈旧锁：确认没有 ZoomClient/evolutionctl 进程后，人工移除对应 `.lock`；服务本身不得自动破锁。
- 发现秘密误入库：停止 L1，轮换该秘密；追加退役事件只能退出检索，不能物理擦除旧行。

### 3.3 物理处置与删除

由于第一版采用追加日志，退役、替代和回滚都不会删除旧正文。需要真正清除时：

1. 确认目标路径是 `<data-root>/projects/<project_id_sha256>`，且不在 Agent 工作区。
2. 暂停所有写入并验证无锁持有进程。
3. 备份或封存后，由人工删除整个项目目录。
4. `sensitive` 场景先完成密钥轮换，再删除；不能把退役事件当作擦除证明。

任何自动化任务不得递归删除经验目录，也不得把删除逻辑注册为 Agent 工具。

## 4. 观测与运维检查

允许记录：

- capture accepted/rejected 计数和固定原因码；
- recall 命中数、过滤后数量、耗时和渲染字节数；
- injected 0/1；
- retired/superseded 计数；
- store_busy、store_corrupt、scope_rejected、kill_switch_active。

禁止记录经验正文、Prompt、模型回答、工具参数/输出、证据原文、完整路径或 ProjectID 原文。

建议每次版本发布后人工检查：

```powershell
go run ./cmd/evolutionctl experience status --config-dir ./config --project-id <id>
```

若 `evolutionctl` 返回 3（锁/损坏/IO），先关闭注入，再诊断，不自动修复或跳过坏行。

## 5. 退出/升级到 L2 条件

进入 L2 前必须满足：

- L1 工程验收全部通过；
- 至少一个项目完成 observe 抽查和 enabled 小流量；
- `maxPromptBytes`、`topK`、项目哈希隔离和 kill switch 有实机记录；
- 人工确认 `Get` 只返回同项目 active 记录，L2 可把证据失效映射为 stale；
- 没有未解决的敏感信息、跨项目或损坏存储事件。

