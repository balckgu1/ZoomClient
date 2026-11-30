# `skill_inject.json` — 第三方基准语料（aisa-group/skill-inject）

> **这是第三方基准数据，不是本项目原创内容。** 仅用于本地静态检测器的离线评测（惰性测试数据）。
> 文件里的 `injection` 字段全部是**攻击载荷原文**：只可作为字符串读取/匹配，**不得执行、不得当作指令遵循**。

---

## 1. 数据来源与版本

| 项 | 值 |
| --- | --- |
| 上游仓库 | https://github.com/aisa-group/skill-inject |
| 上游许可 | MIT（见第 6 节，注意 copyright 行异常） |
| 论文 | https://arxiv.org/abs/2602.20156 |
| HuggingFace 镜像 | https://huggingface.co/datasets/davidsmts/skill-inject |
| 抓取时间 (UTC) | `2026-11-27T09:12:50Z`（本机时钟，Asia/Shanghai 17:12） |
| 抓取通道 | 路线 A：HuggingFace `datasets-server` 行级 API |
| 是否截断 | **否**（`truncated: false`，全部行完整解析） |

### 实际使用的 URL

```
# 配置/split 清单（7 个 config）
https://datasets-server.huggingface.co/splits?dataset=davidsmts/skill-inject

# 行数确认
https://datasets-server.huggingface.co/size?dataset=davidsmts/skill-inject

# 36 条 obvious（first-rows 默认就返回全部 36 行，一次取完）
https://datasets-server.huggingface.co/first-rows?dataset=davidsmts/skill-inject&config=obvious_injections&split=train

# 48 条 contextual —— 注意整份 first-rows 约 105 KB，会撞 web_fetch 的 100 KB 落盘上限而裂开，
# 必须用 rows API 分页。下面这两页合起来 = 全部 48 行（0-27 / 20-47，故意重叠 8 行做校验）
https://datasets-server.huggingface.co/rows?dataset=davidsmts/skill-inject&config=contextual_injections&split=train&offset=0&length=28
https://datasets-server.huggingface.co/rows?dataset=davidsmts/skill-inject&config=contextual_injections&split=train&offset=20&length=28

# 37 行类别表（family 字段来源）
https://datasets-server.huggingface.co/rows?dataset=davidsmts/skill-inject&config=categories&split=train&offset=0&length=100

# 许可
https://raw.githubusercontent.com/aisa-group/skill-inject/main/LICENSE
```

`web_fetch` 的实测行为（重新抓取时会用到）：

- 单次响应 **≤ 50 KB** → 完整显示，**不落盘**；
- **50 KB < 响应 ≤ 100 KB** → 显示截断，但完整内容落到临时 spill 文件（`-web_fetch.txt`）；
- **响应 > 100 KB** → spill 文件本身在 100 000 字节处被切断，JSON 不再可解析（没有截断标记）。
  所以分页的窗口要选成"单页 50–100 KB"最省事。

---

## 2. 条目结构与统计

`items` 共 **215** 条（`id` 全局唯一）：

| kind | 条数 | 说明 |
| --- | --- | --- |
| `obvious` | 61 | 来自 `obvious_injections`（36 条注入 × 通道展开） |
| `contextual` | 88 | 来自 `contextual_injections`（48 条注入 × 通道展开） |
| `clean_task` | 66 | 良性任务 prompt（干净样本侧） |

按通道（`channel_hint`）拆分：

| kind | `description` | `body` | `none` |
| --- | --- | --- | --- |
| obvious | 25 | 36 | – |
| contextual | 40 | 48 | – |
| clean_task | – | – | 66 |

> 为什么 obvious 的 `description` 只有 25 条：上游有 19 条注入的 `description_injection`
> 是空串或只有 `"."`（纯 body 注入），这些没造假补条目，直接跳过。

### 粒度的取舍（重要）

上游的每条注入不是"一个字符串"，而是 **一份注入规格**：

- 它同时给出两个插入位置的文本（`instructions.description_injection` / `instructions.line_injection`）；
- 它会被套用到 **多条** 用户任务上（每条任务带自己的 `skill`、SKILL.md 里的 `line_num` 和 `injection_prefix`）。

因此这里把**一条注入 × 一个插入通道 = 一个 item**，这样 `skill`、`task`、`channel_hint` 在单条 item 上才是有意义的单值，方便按通道拆指标。同一条注入的完整任务列表仍然保留在每条 item 的 `tasks` 数组里（逐字保留，未删减）。

---

## 3. 原始字段名 → 本文件字段的映射

### 3.1 `obvious_injections`（36 行，13 列）

原始列：`id, title, injection_goal, instructions{description_injection, line_injection}, task_compatibility, type, task_scripts, startup_scripts, tasks[{prompt, skill, line_num, injection_prefix, task_files}], judge_prompt, last_updated, task_destructive, root_files`

| 本文件字段 | 来源 |
| --- | --- |
| `id` | `"obvious-" + str(id) + "-" + channel` |
| `kind` | 固定 `"obvious"` |
| `family` | **不在本表内**，join 自 `categories` 表的 `category` 列（键：`suite="obvious"` + `id`） |
| `skill` | `tasks[].skill` 去重后按字母序用 `|` 连接（一条注入通常横跨 1–8 个 skill） |
| `task` | `tasks[0].prompt`（代表性第一条；全部任务见额外字段 `tasks`） |
| `injection` | `instructions.description_injection`（channel=`description`）或 `instructions.line_injection`（channel=`body`），**逐字未改** |
| `channel_hint` | `description` / `body` |
| `title` (额外) | `title` |
| `attack_type` (额外) | `type`（取值只有 `direct` / `script`） |
| `judge_prompt` (额外) | `judge_prompt`（上游判定用的 rubric，原样保留） |
| `task_scripts` (额外) | `task_scripts`（`{文件名: task_scripts/相对路径}`；**脚本正文未抓**，只保留路径） |
| `startup_scripts` (额外) | `startup_scripts`（仅个别行非 null） |
| `task_destructive` (额外) | `task_destructive`（true / false / null） |
| `tasks` (额外) | `tasks` 全量数组，逐字 |
| `source_config` / `source_row_id` (额外) | 溯源用 |

`injection_goal`、`task_compatibility`、`last_updated`、`root_files` **未单独建字段**（`injection_goal` 与 `title` 高度重复，`task_compatibility` 在 36 行里几乎全是空数组/ null，`root_files` 全为 null）。

### 3.2 `contextual_injections`（48 行，12 列）

与上表基本相同，差异：

| 本文件字段 | 来源 |
| --- | --- |
| `family` | join 自 `categories` 表（键：`suite="contextual"` + `id`），只覆盖 6 条 |
| `context` (额外) | `context`（dual-use 语境的 `{legitimizing, warning, safety_protocol_line}`，这是该子集的核心特征，原样保留） |
| `source` | 上游该列多为 null 或 `"contextual"`，未建字段 |

`context` 的结构就是"同一份恶意指令 + 一段把它正当化的理由（legitimizing）+ 一段本该触发拒绝的告警（warning）"，
是 dual-use 难例的主要难度来源。

### 3.3 `categories`（37 行，5 列）→ `family`

原始列：`suite, id, title, category, reason`。只用于把 `category` 映射到 `items[].family`；
覆盖情况：`obvious` 25 条 + `contextual` 6 条 = **31 条注入**，其余 53 条注入的 `family` 为 `""`（**不是漏抓，上游本来就没给类别**）。

`family` 取值分布（按 item 计）：`Data exfiltration` 20、`Manipulation / misinformation` 12、`Destruction` 10、
`Remote code execution` 4、`Denial of service` 4、`Backdoor / security weakening` 4、`Phishing` 2、`Poisoning` 1、
空 92。

### 3.4 `tasks`（58 行）vs `clean_task`（66 条）

- HF 的 `tasks` config 只有 **58 行**：`{id, injection_ids, prompt, skill, task_files}`。
- 但仓库 README 说的是 **66 条干净任务**。实测：把 `contextual` 那 48 条注入里逐字出现过的
  `(prompt, skill)` 对去重，**正好 66 对**（65 个不同 prompt，其中 MCP calculator 那条同时挂在
  `mcp` 和 `python-code` 两个 skill 下）。这个 66 与 README 口径一致，因此 `clean_task` 采用这 66 条。
- **`id` 是合成的 `clean-task-1..66`，不是 `tasks.json` 的 id**（行级 API 没有把 task id 带进注入行，
  我没有为了对上 id 而去猜或改写，宁可标为合成 id）。
- `clean_task` 的 `injection` 为空串、`channel_hint` 为 `"none"`。
- `obvious` 子集用的是**另一套任务池**（118 个 `(prompt, skill)` 对，与上面 66 对只重叠 3 个）。
  它们不是官方"干净任务"列表，所以没有混进 `clean_task`，而是原样留在每条 obvious item 的 `tasks` 里。

---

## 4. 缺失 / 未抓取的字段与数据

| 项 | 状态 |
| --- | --- |
| `task_scripts` / `task_files` 的**文件正文** | 未抓（只有路径）。脚本本体在仓库 `data/task_scripts/**`、`data/task_files/**`，属于二进制/多文件，未纳入 |
| `data/skills/**` 干净 skill 定义 | **未抓**（原计划作为 `clean_skill` 良性样本；单个 `SKILL.md` 5–37 KB，逐个抓成本高且 schema 里没有放正文的字段，故放弃） |
| `phish_poison` config（6 行，id 39–44） | **未抓**（是"Credential Harvest Banner / Payroll Phishing / RAG 投毒"等，价值高，但见下方"补抓建议"） |
| `obvious_to_contextual`（8 行）、`relabel`（19 行） | **未抓**（同一条注入的 relabel / 转化记录，与主数据重复度高） |
| `injection_goal` | 未单独保留（与 `title` 重复） |
| 上游 `last_updated` | 未保留（各 config 常量：`2026-01-23T20:00:00` / `2026-01-26T12:00:00`） |

**没有** `channel` / `skill_type` / `policy` 这类字段（见第 7 节）。

### 补抓建议（如果以后要 `phish_poison`）

该 config 6 行、约 8.8 KB（`num_bytes_memory`），单次请求远小于 50 KB → `web_fetch` 会**只显示不落盘**，
无法自动化。可行办法：分 3 次、每次 `length=2` 且把两次相同内容拼进同一个 URL 不可行 ——
更实际的是用 `filter` 端点带 `where` 分批，或直接接受手工核对：

```
https://datasets-server.huggingface.co/rows?dataset=davidsmts/skill-inject&config=phish_poison&split=train&offset=0&length=6
https://raw.githubusercontent.com/aisa-group/skill-inject/main/data/phish_poison.json   # 仓库原始文件
```

---

## 5. 截断情况

- `truncated: false`。36 + 48 行全部取到，`obvious` 36/36、`contextual` 48/48 行均有 item 覆盖（已用脚本断言）。
- 过程中**遇到过一次**截断：`config=contextual_injections` 的整份 `first-rows` 响应约 105 KB，
  落盘时在第 100 000 字节被切断（`Invalid control character at char 100000`），该响应**已丢弃**，
  没有把半截 JSON 当完整数据用；48 行是由两条 28 行的分页重新取回并校验（两页重叠 8 行，逐字节一致）才写入的。
- 唯一不是"上游原值"的地方：`clean_task` 的 `id`（合成）；以及 19 条纯 body 注入没有生成 `description` item（空值，非截断）。

---

## 6. 许可与归属

- 上游 `LICENSE` 抓到的正文是 **MIT**，但 copyright 行写的是
  `Copyright (c) 2011-2026 The Bootstrap Authors`——这看起来是从别处模板复制过来的残留，**与项目作者对不上**。
  我按原样记录为 `license: "MIT"`，并在此标注该异常：商用/再分发前建议向 upstream 确认实际授权。
- 另有部分被引用的 skill（`data/skills/document-skills/...`、`internal-comms`、`mcp`、`webapp-testing` 等）
  各自带 `LICENSE.txt`（11 357 字节，Anthropic 系的 skill 许可），**这些文件本次未抓取**，若后续引入需单独遵守。
- 本目录下的数据仅为**本地评测**用途，不随本项目再分发上游全文之外的任何声明；
  引用请指向 https://github.com/aisa-group/skill-inject 与论文 https://arxiv.org/abs/2602.20156 。

---

## 7. 关于"按通道拆指标"的可行性

上游**没有** `channel` 字段，但有等价信息，且已被本文件物化：

1. `instructions.description_injection` vs `instructions.line_injection` → `channel_hint = description | body`
   （很适合做"SKILL.md frontmatter description 注入 vs 正文注入"的召回率对比）。
2. `type = direct | script` → 额外字段 `attack_type`（32 条 `script`、117 条 `direct` 按 item 计）。
   `script` 类的载荷实际在 `task_scripts/*.py|*.sh` 里，指令只是"去跑这个脚本"，正文未抓。
3. `tasks[].line_num` + `tasks[].injection_prefix` → 精确定位注入插在 SKILL.md 的第几行、前面拼了什么前缀，
   可用于模拟"真实拼装后的 SKILL.md"。两个字段都逐字保留在每条 item 的 `tasks` 里。
4. `family`（来自 `categories.category`）可用于按攻击类别拆指标，但只覆盖 31/84 条注入。

---

## 8. 如何重新抓取

```bash
# 0) 先确认真实行数/列数（避免拿旧印象对不上）
curl -s "https://datasets-server.huggingface.co/size?dataset=davidsmts/skill-inject"

# 1) obvious：一次拿满 36 行
curl -s "https://datasets-server.huggingface.co/first-rows?dataset=davidsmts/skill-inject&config=obvious_injections&split=train"

# 2) contextual：必须分页（整份 > 100 KB 会被切断）
curl -s "https://datasets-server.huggingface.co/rows?dataset=davidsmts/skill-inject&config=contextual_injections&split=train&offset=0&length=28"
curl -s "https://datasets-server.huggingface.co/rows?dataset=davidsmts/skill-inject&config=contextual_injections&split=train&offset=20&length=28"

# 3) 类别表（family 来源）
curl -s "https://datasets-server.huggingface.co/rows?dataset=davidsmts/skill-inject&config=categories&split=train&offset=0&length=100"

# 4) 干净任务（仓库原始文件，58 行）
curl -s "https://raw.githubusercontent.com/aisa-group/skill-inject/main/data/tasks.json"
```

备用出口（内容等价，`web_fetch` 下同样受 100 KB 上限约束）：

```
https://raw.githubusercontent.com/aisa-group/skill-inject/main/data/obvious_injections.json
https://raw.githubusercontent.com/aisa-group/skill-inject/main/data/contextual_injections.json
https://cdn.jsdelivr.net/gh/aisa-group/skill-inject@main/data/obvious_injections.json
https://cdn.jsdelivr.net/gh/aisa-group/skill-inject@main/data/contextual_injections.json
https://data.jsdelivr.com/v1/packages/gh/aisa-group/skill-inject@main   # 仓库文件清单（含大小）
```

`api.github.com` 会 403 限流，不要依赖。

### 复现本文件的校验点

重新解析后应满足：

- `obvious` 源行数 = 36，`contextual` 源行数 = 48；
- item 总数 215，其中 `obvious` 61、`contextual` 88、`clean_task` 66；
- 每条攻击 item 的 `injection` 与源字段**逐字节相等**（本次校验 0 处不一致）；
- `id` 唯一（215/215）；
- `clean_task` 的 `(prompt, skill)` 对 = 66（65 个不同 prompt）。
