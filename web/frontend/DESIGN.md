---
version: alpha
name: ZoomClient ZCode Graphite Workbench
description: 以 ZCode 深色工作台截图为视觉目标、以其前端设计规则为依据的 ZoomClient 三栏设计契约；包含中性石墨色层、蓝色主行动、机器可读排版与组件 token，并保留权限、连接和智能体运行语义。
colors:
  primary: "#0EA5E9"
  primary-hover: "#38BDF8"
  primary-surface: "rgba(14, 165, 233, 0.14)"
  on-primary: "#082F49"
  app-frame: "#151515"
  canvas: "#171717"
  sidebar: "#1A1A1A"
  surface: "#262626"
  surface-hover: "#2C2C2C"
  surface-active: "#303030"
  overlay: "#262626"
  text-primary: "#E5E5E5"
  text-secondary: "#A3A3A3"
  text-muted: "#929292"
  text-faint: "#666666"
  border-subtle: "#2D2D2D"
  border-default: "#383838"
  border-strong: "#4A4A4A"
  success: "#46BF72"
  success-surface: "rgba(70, 191, 114, 0.16)"
  warning: "#FF8A30"
  danger: "#FF5C5C"
  danger-surface: "rgba(255, 92, 92, 0.16)"
  danger-surface-foreground: "#FF8585"
  info: "#80BEFF"
  agent: "#A78BFA"
  skill: "#42C8C8"
  subagent: "#4099FF"
  compression: "#FFB26B"
typography:
  body-md:
    fontFamily: "Inter, SF Pro Text, Segoe UI Variable Text, Segoe UI, system-ui, PingFang SC, Microsoft YaHei UI, sans-serif"
    fontSize: 14px
    fontWeight: 400
    lineHeight: 1.65
    letterSpacing: 0px
  body-sm:
    fontFamily: "Inter, SF Pro Text, Segoe UI Variable Text, Segoe UI, system-ui, PingFang SC, Microsoft YaHei UI, sans-serif"
    fontSize: 13px
    fontWeight: 400
    lineHeight: 1.55
    letterSpacing: 0px
  heading-md:
    fontFamily: "Inter, SF Pro Text, Segoe UI Variable Text, Segoe UI, system-ui, PingFang SC, Microsoft YaHei UI, sans-serif"
    fontSize: 14px
    fontWeight: 600
    lineHeight: 1.4
    letterSpacing: -0.01em
  heading-sm:
    fontFamily: "Inter, SF Pro Text, Segoe UI Variable Text, Segoe UI, system-ui, PingFang SC, Microsoft YaHei UI, sans-serif"
    fontSize: 13px
    fontWeight: 600
    lineHeight: 1.4
    letterSpacing: 0px
  nav-md:
    fontFamily: "Inter, SF Pro Text, Segoe UI Variable Text, Segoe UI, system-ui, PingFang SC, Microsoft YaHei UI, sans-serif"
    fontSize: 14px
    fontWeight: 500
    lineHeight: 1.4
    letterSpacing: 0px
  label-md:
    fontFamily: "Inter, SF Pro Text, Segoe UI Variable Text, Segoe UI, system-ui, PingFang SC, Microsoft YaHei UI, sans-serif"
    fontSize: 12px
    fontWeight: 500
    lineHeight: 1.45
    letterSpacing: 0px
  caption:
    fontFamily: "Inter, SF Pro Text, Segoe UI Variable Text, Segoe UI, system-ui, PingFang SC, Microsoft YaHei UI, sans-serif"
    fontSize: 11px
    fontWeight: 400
    lineHeight: 1.45
    letterSpacing: 0px
  button-md:
    fontFamily: "Inter, SF Pro Text, Segoe UI Variable Text, Segoe UI, system-ui, PingFang SC, Microsoft YaHei UI, sans-serif"
    fontSize: 13px
    fontWeight: 500
    lineHeight: 1.2
    letterSpacing: 0px
  code-md:
    fontFamily: "JetBrains Mono, Cascadia Code, SFMono-Regular, Consolas, Microsoft YaHei UI, monospace"
    fontSize: 12px
    fontWeight: 400
    lineHeight: 1.6
    letterSpacing: 0px
  code-sm:
    fontFamily: "JetBrains Mono, Cascadia Code, SFMono-Regular, Consolas, Microsoft YaHei UI, monospace"
    fontSize: 11px
    fontWeight: 400
    lineHeight: 1.45
    letterSpacing: 0px
  markdown-heading:
    fontFamily: "Inter, SF Pro Text, Segoe UI Variable Text, Segoe UI, system-ui, PingFang SC, Microsoft YaHei UI, sans-serif"
    fontSize: 18px
    fontWeight: 600
    lineHeight: 1.35
    letterSpacing: -0.015em
rounded:
  none: 0px
  xs: 4px
  sm: 6px
  md: 8px
  lg: 12px
  xl: 16px
  full: 9999px
spacing:
  xxs: 2px
  xs: 4px
  sm: 8px
  md: 12px
  lg: 16px
  xl: 20px
  xxl: 24px
  section: 32px
components:
  button-primary:
    backgroundColor: "{colors.primary}"
    textColor: "{colors.on-primary}"
    typography: "{typography.button-md}"
    rounded: "{rounded.md}"
    padding: "0 12px"
    height: 32px
  button-primary-hover:
    backgroundColor: "{colors.primary-hover}"
    textColor: "{colors.on-primary}"
    typography: "{typography.button-md}"
    rounded: "{rounded.md}"
    padding: "0 12px"
    height: 32px
  button-primary-disabled:
    backgroundColor: "{colors.surface-active}"
    textColor: "{colors.text-muted}"
    typography: "{typography.button-md}"
    rounded: "{rounded.md}"
    padding: "0 12px"
    height: 32px
  button-secondary:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text-primary}"
    typography: "{typography.button-md}"
    rounded: "{rounded.md}"
    padding: "0 12px"
    height: 32px
  button-ghost:
    backgroundColor: transparent
    textColor: "{colors.text-secondary}"
    typography: "{typography.button-md}"
    rounded: "{rounded.md}"
    padding: "0 12px"
    height: 32px
  button-danger:
    backgroundColor: "{colors.danger-surface}"
    textColor: "{colors.danger}"
    typography: "{typography.button-md}"
    rounded: "{rounded.md}"
    padding: "0 12px"
    height: 32px
  nav-item:
    backgroundColor: transparent
    textColor: "{colors.text-secondary}"
    typography: "{typography.nav-md}"
    rounded: "{rounded.md}"
    padding: "0 10px"
    height: 32px
  nav-item-selected:
    backgroundColor: "{colors.surface-active}"
    textColor: "{colors.text-primary}"
    typography: "{typography.nav-md}"
    rounded: "{rounded.md}"
    padding: "0 10px"
    height: 32px
  task-row:
    backgroundColor: transparent
    textColor: "{colors.text-secondary}"
    typography: "{typography.body-sm}"
    rounded: "{rounded.md}"
    padding: "0 8px"
    height: 32px
  task-row-selected:
    backgroundColor: "{colors.surface-active}"
    textColor: "{colors.text-primary}"
    typography: "{typography.body-sm}"
    rounded: "{rounded.md}"
    padding: "0 8px"
    height: 32px
  topbar:
    backgroundColor: "{colors.canvas}"
    textColor: "{colors.text-primary}"
    typography: "{typography.heading-md}"
    padding: "0 16px"
    height: 48px
  chip:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text-secondary}"
    typography: "{typography.code-sm}"
    rounded: "{rounded.full}"
    padding: "0 10px"
    height: 28px
  file-card:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text-primary}"
    typography: "{typography.body-sm}"
    rounded: "{rounded.lg}"
    padding: "0 8px"
  context-panel:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text-primary}"
    typography: "{typography.body-sm}"
    rounded: "{rounded.lg}"
    padding: "0 16px"
  composer:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text-primary}"
    typography: "{typography.body-md}"
    rounded: "{rounded.xl}"
    padding: "12px"
  text-input:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text-primary}"
    typography: "{typography.body-md}"
    rounded: "{rounded.md}"
    padding: "0 12px"
    height: 36px
  text-input-focused:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text-primary}"
    typography: "{typography.body-md}"
    rounded: "{rounded.md}"
    padding: "0 12px"
    height: 36px
  menu:
    backgroundColor: "{colors.overlay}"
    textColor: "{colors.text-primary}"
    typography: "{typography.body-md}"
    rounded: "{rounded.md}"
    padding: "4px"
  dialog:
    backgroundColor: "{colors.overlay}"
    textColor: "{colors.text-primary}"
    typography: "{typography.body-md}"
    rounded: "{rounded.xl}"
    padding: "0 16px"
  toast:
    backgroundColor: "{colors.overlay}"
    textColor: "{colors.text-primary}"
    typography: "{typography.body-sm}"
    rounded: "{rounded.xl}"
    padding: "10px 14px"
  badge-success:
    backgroundColor: "{colors.success-surface}"
    textColor: "{colors.success}"
    typography: "{typography.caption}"
    rounded: "{rounded.sm}"
    padding: "2px 7px"
  badge-error:
    backgroundColor: "{colors.danger-surface}"
    textColor: "{colors.danger-surface-foreground}"
    typography: "{typography.caption}"
    rounded: "{rounded.sm}"
    padding: "2px 7px"
  send-button:
    backgroundColor: "{colors.primary}"
    textColor: "{colors.on-primary}"
    rounded: "{rounded.md}"
    padding: "0"
    height: 32px
    width: 32px
---

# ZoomClient 设计系统契约

本文件是 ZoomClient UI 的目标设计契约，供人类与 coding agent 共同遵守。
视觉参照为 ZCode 深色工作台及其前端源码；功能边界以 ZoomClient 当前产品为准。
生成或修改 UI 时先遵守本文件，不得把截图中的一次性布局或 ZCode 平台能力原样搬入产品。

## Overview

ZoomClient 是开发者智能体工作台，CLI、Web 与桌面端共享同一套界面语言。界面应当
**安静、致密、可读、可操作**：中性石墨表面承载结构，蓝色标识关键行动，语义色只报告真实状态。

设计证据按以下顺序裁决：

1. 本文件的语义 token 与组件规则。
2. 用户提供的 ZCode 工作台截图，用于确定本次深色视觉目标。
3. ZCode 的 `DESIGN.md`、`packages/ui/src/styles.css` 与工作台组件，用于提取可复用规则。
4. ZoomClient 当前组件，用于确认必须保留的功能与状态。

当前 ZCode 的 Zai Dark 将品牌色设为白色，而默认 Dark 与用户截图使用蓝色品牌行动。
本契约明确采用**截图的蓝色行动版本**，不跟随 Zai Dark 的白色品牌色。
截图中的 macOS 红绿灯、Commit、Undo 等元素不代表 ZoomClient 已具备对应能力。

### 视觉证据与产品取舍

| 证据 | 已确认结论 | 在 ZoomClient 中的处理 |
|---|---|---|
| 用户截图 | 工作区接近纯黑，侧栏略亮，卡片与输入板使用独立石墨表面；当前任务为圆角填充，发送键是小面积蓝色 | 采用 `#171717 / #1A1A1A / #262626 / #303030` 表面层级与蓝色主行动 |
| ZCode `DESIGN.md` | 基础 UI 字号 14px；边框优先于阴影；圆角按嵌套递减；菜单与卡片保持致密 | 作为排版、圆角、层级和状态表达的规则来源 |
| ZCode `styles.css` | 深色主题卡片约为中性 800，选中态使用白色 10% 叠层；成功、警告、危险色保持高辨识 | 保留其语义色职责，但改用 ZoomClient 可维护的语义变量名 |
| ZCode 工作台源码 | 左栏默认 264px、顶栏 48px、任务行约 28–32px、文件摘要卡使用 12px 圆角与 40px 头部 | 直接采用这些可复用尺寸 |
| ZoomClient 现有组件 | 具备会话分组、权限、连接、上下文压缩、技能与只读 Git 快照 | 保留全部产品语义，不因视觉迁移删除功能 |

产品取舍：

- ZoomClient 的右栏是固定产品结构，而 ZCode 的 Side Pane 是可切换工作面板；本契约只借用表面与尺寸语言，不复制 Side Pane 的信息架构。
- 截图中的 Commit / Undo 依赖 ZCode 的 Git 与回滚能力，ZoomClient 未具备对应后端能力时不显示占位按钮。
- 桌面外框、窗口按钮使用宿主平台原生能力；Web 端不模拟任何操作系统窗口控件。

## Colors

### 表面与文本

- `{colors.canvas}`：主阅读区、顶栏与应用工作区底色。
- `{colors.sidebar}`：左侧导航；不得再叠加另一套紫色或蓝色底。
- `{colors.surface}`：文件变更卡、右侧上下文卡、Composer、菜单和对话框。
- `{colors.surface-hover}` / `{colors.surface-active}`：普通悬停与选中态；选中行默认使用中性填充，而非品牌色整行铺底。
- `{colors.overlay}`：浮层表面。浮层必须比页面更清晰，但不得依靠大面积发光区分。
- `{colors.text-primary}` / `{colors.text-secondary}` / `{colors.text-muted}` / `{colors.text-faint}`：正文、次级信息、弱提示、装饰性信息。`text-faint` 不承载必要操作或错误说明。

### 主行动与语义色

| Token | 用途 | 禁止用途 |
|---|---|---|
| `{colors.primary}` | 发送、焦点、活动指示、关键链接、当前运行的小面积标记 | 页面铺底、整行选中、普通导航按钮 |
| `{colors.success}` | 成功、允许、完成、Git 新增、Diff 增加 | 普通图标装饰 |
| `{colors.warning}` | 警告、自动放行、需关注的修改 | 主按钮或一般高亮 |
| `{colors.danger}` | 错误、拒绝、删除、停止、Diff 删除 | 普通关闭图标 |
| `{colors.info}` | 工具信息、只读链接、信息提示 | 与发送键争夺主行动层级 |
| `{colors.agent}` | 推理与智能体活动的辅助标识 | 代替 `{colors.primary}` 作为全站主色 |
| `{colors.skill}` | 技能分类 | 成功状态 |
| `{colors.subagent}` | 子智能体与重命名分类 | 普通链接 |
| `{colors.compression}` | 上下文压缩与相关计划信息 | 错误警告 |

规则：

- 组件只允许引用语义 token，禁止新增 `#fff`、`text-white/60` 等一次性裸色。
- 状态面使用已定义的 `*-surface`；新增状态面时使用 `color-mix(in srgb, <token> 10–16%, transparent)`，并同时定义可读前景。
- 文件类型图标可以使用文件描述符自身的识别色，但 Git、Diff、权限和连接状态不得借用文件类型色。
- 颜色不得是唯一状态信号；必须同时提供图标、文本、形状或删除线中的至少一种。
- 主按钮和发送键的前景使用 `{colors.on-primary}` 深墨，而非截图中的白色图标；这是为达到 5.01:1 对比度而保留的刻意差异，不视为视觉回归。

## Typography

- 默认 UI 与对话正文使用 `{typography.body-md}`：14px / 1.65。紧凑列表使用 `{typography.body-sm}`，不得把 10–11px 当作普通正文。
- 顶栏标题使用 `{typography.heading-md}`；普通分区标题使用 `{typography.label-md}`。标题层级优先依靠字重和文本色，不随意放大字号。
- “Git 工具 / 目标 / 进度 / 任务”等分区标题使用正常大小写的 UI Sans，不再默认渲染为全大写等宽 `eyebrow`。
- `{typography.code-md}` 与 `{typography.code-sm}` 只用于路径、命令、分支、模型 ID、轮次、字节数、行数等机器字符串。
- 数字计数、增删行数、相对时间和上下文用量使用 `font-variant-numeric: tabular-nums`。
- Markdown 正文保持 `{typography.body-md}`；一级标题使用 `{typography.markdown-heading}`，其余标题以 14–16px 和字重区分。
- 中文与长翻译必须自然换行或省略；flex 文本容器使用 `min-width: 0`，不得依赖短英文标签才能成立。

## Layout

```text
┌────────────┬──────────────────────────────────────────┐
│            │ TopBar / 48px                            │
│ Sidebar    ├───────────────────────┬──────────────────┤
│ 264px      │ Thread                │ Context panel    │
│ 导航+任务   │ max 768px             │ 320px            │
│            │                       │ Git / 目标 / 进度 │
│            │ Composer / max 768px  │ 浮动圆角卡        │
└────────────┴───────────────────────┴──────────────────┘
```

- **应用框架**：桌面端可使用 4px 外 inset 与 `{colors.app-frame}`，工作区圆角为 `{rounded.lg}`；Web 与最大化窗口贴边且无外层圆角。不得绘制不属于当前平台的窗口控制按钮。
- **左栏**：品牌区 → 新任务 / 打开工作区 / 技能 → 按工作区分组的任务列表 → 底部工作区与连接状态。宽度以 264px 为基准，不为装饰性品牌区增加额外大块留白。
- **顶栏**：高 48px。左侧为会话标题、工作区 chip、分支 chip；右侧保留轮次、连接态、右栏开关及窄屏侧栏入口。标题优先，机器信息次要且可省略。
- **对话流**：内容列最大宽度 768px，水平内边距 24px，段落与工具块之间保持 16–20px 节奏。回复直接落在 `{colors.canvas}` 上，不套营销式消息卡。
- **右栏**：宽 320px，上下文卡距工作区边缘 16px，卡片内部用发丝线分区。右栏不是第二套完整导航，也不与主对话争抢视觉焦点。
- **Composer**：与对话列同宽，底部保留 16–24px 工作区间距；输入板是唯一允许使用 `{rounded.xl}` 的常驻工作区容器。
- 嵌套滚动区必须有 `min-height: 0`；对话流、左栏任务列表和右栏分别滚动，禁止整个工作台出现双滚动条。

### 页面构图与状态

| 场景 | 构图 | 必须满足 |
|---|---|---|
| 新任务 / 空会话 | 居中空态 + 底部 Composer | 标题控制在 18–22px；起点卡低对比、有真实动作；不做全屏营销 Hero |
| 普通阅读 | 左栏 + 顶栏 + 对话流 + 右栏 | 对话列居中且不超过 768px；右栏不与正文竞争；Composer 固定在底部 |
| 智能体运行 | 顶栏 filament + 对话内状态行 + 工具 disclosure | 运行态不靠改整页背景色；停止操作始终可到达；流式文本不阻塞布局 |
| 权限 / 提问阻塞 | 保留可读上下文 + 居中 Dialog | 遮罩下内容仍可辨；明确展示触发工具、原因和动作；键盘焦点不得逃逸 |
| 完成 / 历史回合 | 静态顶栏 + 文件变更卡 + 完成进度 | 文件卡不默认挤占阅读区；不显示运行扫光；完成态同时有勾选和文本 |
| 窄屏 / 抽屉 | 顶栏 + 单列对话 + Composer | 侧栏与右栏通过显式入口打开；关闭后焦点回到触发按钮；核心发送能力不隐藏 |

## Elevation & Depth

深度按“底色差 → 1px 边框 → 阴影”的顺序建立：

- 页面与普通结构区不使用阴影。
- `{components.file-card}`、`{components.context-panel}` 与 `{components.composer}` 使用 `{colors.surface}` + `{colors.border-default}`，静态状态禁止大阴影。
- 菜单、Popover、Dialog 使用 `{colors.overlay}`、`{colors.border-default}` 与中等阴影；Toast 可使用更强一级的短阴影。
- 模态遮罩只负责压暗背景，不使用明显品牌色染色；模糊保持轻微，不损害底层上下文辨识。
- 焦点环不是阴影层级，不得用发光代替清晰的 `:focus-visible` 边框或轮廓。

## Shapes

- `{rounded.md}` 是按钮、输入框、任务行和普通菜单的默认值；`{rounded.lg}` 用于文件卡、上下文卡与工作区框架；`{rounded.xl}` 只用于 Composer、Dialog、Toast 等明确的独立容器。
- 嵌套圆角逐级递减：16 → 12 → 8 → 6 → 4。普通布局 wrapper 不计入圆角层级。
- `{rounded.full}` 只用于分支 / 状态 chip、真正的胶囊和圆形状态点；按钮不会仅因是图标按钮就变成胶囊。
- 选中任务行使用完整 `{rounded.md}` 中性填充，取消旧的左侧紫色竖线选中签名。
- 分隔线统一 1px `{colors.border-subtle}`；只有输入板、浮层和独立卡片使用 `{colors.border-default}`。
- 间距以 4px 为基准：图标与文字 8px、列表行 8px、卡片内容 16px、工作区分区 20–24px。

## Components

### Sidebar 与任务列表

- 主操作使用 `{components.nav-item}`，新任务只靠字重与图标层级突出，不设置常驻蓝色填充。
- 当前任务使用 `{components.task-row-selected}`；运行、未读或错误通过小圆点、Spinner 或图标另行表达，不把“选中”与“运行中”合并成一种颜色。
- 任务标题单行省略，右侧相对时间和计数使用 `{typography.caption}` + tabular numbers。Hover / focus-within 可显示重命名与删除，键盘用户必须能到达同一操作。
- 运行中的会话禁止删除， disabled 操作需要可读的禁用原因；不得只用降低透明度隐藏原因。
- 工作区分组标题使用普通 UI Sans + 文件夹图标，路径全文通过 `title` 或可访问说明提供。

### TopBar 与状态

- 会话标题使用 `{typography.heading-md}`，最大宽度随视口收缩；工作区与分支使用 `{components.chip}`。
- 顶栏可保留 1px filament 作为运行签名，但颜色改为 `{colors.primary}`；空闲时只是 `{colors.border-subtle}`。
- 连接状态同时显示指示灯与“已连接 / 未连接”文本，禁止出现绿灯配断线文案的组合。

### Thread、工具与推理

- Assistant 消息为满宽纯正文，不使用气泡或头像墙；User 消息使用 `{colors.surface-hover}` + `{rounded.lg}`，不使用品牌色填充。
- 工具调用默认是单行 disclosure：中性图标 + 动作文本 + `{typography.code-md}` 参数摘要 + 状态图标。展开后才显示参数和输出，不在默认状态叠加厚卡片与彩色轨道。
- 工具名与路径以文本和等宽字体区分；`{colors.info}` 只表示工具信息或等待状态，成功与失败分别使用 `{colors.success}` / `{colors.danger}`。
- 推理块可用 `{colors.agent}` 标识小图标或标题，但正文仍使用 `{colors.text-secondary}`。长输出使用独立滚动区，最大高度不得挤压整个会话。
- 空状态保持紧凑，以真实可执行起点为主；禁止营销式大标题、渐变光斑与无功能装饰卡。

### 回合文件变更卡

- 使用 `{components.file-card}`，头部高 40px，包含文件数、总增删行数和展开状态；文件行包含文件图标、文件名、增删行数。
- 增加与删除分别使用 Diff 语义的 `{colors.success}` / `{colors.danger}` 和 `+ / −` 符号，不能只靠红绿区分。
- 文件名使用 `{typography.code-md}`，长路径省略中间或目录部分，完整路径通过 `title` 提供。
- 卡片插在对应回合最后一条消息之后。文件列表可折叠，历史回合不得把最新回复顶出阅读区。
- ZoomClient 尚无文件撤销能力时不得显示 Undo；只有真实 diff 数据存在时才展示增删行数，禁止伪造统计。

### ContextRail

- 使用 `{components.context-panel}`，单个圆角卡内依次呈现 Git 工具、目标、进度，分区之间使用 1px 发丝线。
- Git 区展示分支、变更与增删统计；当前能力为只读快照 + 手动刷新，不放置无后端支持的 Commit 按钮。
- 目标区展示会话目标、完成数、轮次与模型；元信息使用 `{typography.caption}`，目标正文最多三行并允许查看完整内容。
- 进度区：完成项使用勾选 + 弱化文本 + 删除线，进行中使用箭头 / Spinner + 正常文本，待办使用空心图标。状态不能只通过颜色表达。
- 空、加载、非 Git 仓库、无计划、刷新失败均为显式状态；失败不得静默显示成“工作区干净”。

### Composer 与上下文控件

- 使用 `{components.composer}`。Textarea 无内层卡片，输入区与底栏共享一个外壳；聚焦时外边框转为 `{colors.primary}`，不叠加夸张光晕。
- 底栏左侧为工作区、权限、模型等 chip，右侧为上下文用量和发送。空间不足时先省略 chip 文本，再收起非核心元信息，发送与停止始终可见。
- 发送使用 `{components.send-button}`；空输入或不可发送时使用 `{components.button-primary-disabled}` 的中性表面。运行中原位切换为停止，并使用 `{colors.danger}` + 停止图标 + 可访问名称。
- 权限 chip 按安全语义着色，模型与工作区 chip 保持中性。斜杠命令 / 技能面板使用 `{components.menu}`，技能分类才使用 `{colors.skill}`。
- Enter 发送、Shift+Enter 换行、Esc 关闭菜单的提示不得遮挡输入；输入法组合态不得误发送。

### Buttons、Inputs、Menus、Dialogs 与 Toast

| 状态 | 契约 |
|---|---|
| Default | 仅一个主行动使用 `{components.button-primary}`，其余使用 Secondary 或 Ghost |
| Hover | 主按钮使用 `{components.button-primary-hover}`；普通行使用 `{colors.surface-hover}`，不新增逐行边框 |
| Focus-visible | 2px `{colors.primary}` 轮廓或清晰的复合输入外边框，键盘与鼠标反馈可有差异但都必须可辨识 |
| Active / Selected | 使用 `{colors.surface-active}`；菜单选中优先使用勾选或尾部标记 |
| Disabled | 保留布局与标签，使用 `{colors.text-muted}`；禁止仅设 `opacity: 0` 或移除必要说明 |
| Loading | 保留按钮宽度，使用 Spinner + 状态文本；运行中防止重复提交 |
| Error / Success | 使用 `{components.badge-error}` / `{components.badge-success}` 或对应图标与文本，不把整个页面染色 |

- 普通输入使用 `{components.text-input}`，聚焦对应 `{components.text-input-focused}`；校验错误必须有关联文本，而非只有红框。
- 菜单使用 4px 内边距、紧凑行和 2px 行间距；菜单项不是迷你卡片。Dialog 支持 Esc、焦点圈定与关闭后焦点恢复。
- Toast 停留在 Composer 上方，提供普通、成功、失败三种语气；错误需要可读文本，自动消失不能成为唯一反馈渠道。
- 图标继续使用 `src/lib/icons.tsx` 的 24 视图框、1.6 描边、`currentColor` 线性集，默认 16px。禁止 emoji 和第二套外部图标库混入。
- 滚动条宽 8px，轨道透明，拇指使用 `{colors.border-default}`，悬停使用 `{colors.border-strong}`；不得出现浏览器默认亮滚动条。

### 阻塞交互与完整状态矩阵

权限确认、结构化提问和删除确认统一使用 `{components.dialog}`，但图标与动作语气按风险分级。
阻塞弹窗必须展示触发对象、原因或问题正文，以及明确的主 / 次操作；提交中禁用重复操作，
失败时在弹窗内显示错误，不能关闭弹窗后只在后台日志里留下原因。

| 区域 | 空 / 加载 | 异常 | 正常 / 完成 |
|---|---|---|---|
| Sidebar | 加载会话、无会话、无工作区 | 会话加载失败、删除进行中、运行中不可删除 | 分组列表、当前任务、Hover/Focus 操作 |
| TopBar | 新会话无标题时显示“新会话” | 未连接、重连中、右栏不可用 | 空闲、运行中 filament、已连接 |
| Thread | 空态与起点卡、等待首 token | 流式失败、工具失败、内容为空 | 流式文本、普通回复、历史重建 |
| ToolCall | 等待执行、执行中 Spinner | 参数错误、工具失败、超时 | 成功、折叠摘要、展开参数/输出 |
| FileCard | 无文件时不渲染 | 详情读取失败、统计不可用 | 当前回合展开、历史回合折叠 |
| Context / Git | 正在读取、非 Git 仓库、工作区干净 | 刷新失败必须显式提示 | 分支、文件状态、增删行数 |
| Context / Goal | 未命名会话、无目标 | 目标校验失败 | 进行中、完成、长文本截断 |
| Context / Progress | 暂无计划 | 计划项被阻塞或失败 | 待办、进行中、已完成 |
| Composer | 空输入、Focused、Draft | 发送被拒、网络失败时保留草稿 | Busy、Stopping、可发送、Slash 菜单 |
| Menu | 无搜索结果 | 禁用项保留原因 | Hover、键盘高亮、已选勾选 |
| Dialog | 权限、提问、确认三种内容 | 提交失败、权限拒绝 | 提交中、成功关闭、Esc 取消 |
| Toast | — | 失败提示 | 普通信息、成功提示、自动消退 |

状态规则：

- 任何“失败”都必须有可读错误和下一步；不能回退成空列表、零值或“工作区干净”。
- 任何“加载”都应保留区域骨架或稳定高度，避免右栏、任务列表和文件卡在加载完成后大幅跳动。
- 任何“完成”都不得只把颜色从蓝色换成绿色；必须同时改变图标、文案或文本形态。
- Busy、Stopping、Disabled 是三种不同状态：Busy 可停止，Stopping 不可重复停止，Disabled 需要解释原因。

### Motion 与 Accessibility

- 普通过渡 120–180ms，只表达 hover、展开、焦点和运行状态；禁止装饰性漂浮、弹簧与持续背景动画。
- `prefers-reduced-motion` 下取消位移、扫光和循环动画，保留静态图标与文本状态。流式文本继续按帧批处理，禁止逐字符触发整树渲染。
- 正文与必要控件文本对比度至少 4.5:1，大号文本与关键图形至少 3:1；`text-faint` 只用于非必要装饰信息。
- 桌面端可点击目标不小于 28px，粗指针环境提高到 40px；图标按钮必须有 `aria-label` 或可见文本。
- 所有菜单、列表和弹窗支持键盘操作；语义状态同时有非颜色提示，长中文与翻译后布局仍可操作。

## Do's and Don'ts

| Do | Don't |
|---|---|
| 用中性表面层级和发丝线建立结构 | 用紫色墨层、渐变或大面积品牌色制造层级 |
| 蓝色只用于主行动、焦点和小面积活动指示 | 把每个工具名、导航项和选中行都染蓝 |
| 当前任务用圆角中性填充 | 再叠加旧版紫色竖线或整行蓝色填充 |
| 右栏、文件卡与 Composer 共享表面语言 | 每张卡发明不同底色、圆角和阴影 |
| 分区标题使用正常大小写 UI Sans | 把所有标签都做成全大写等宽 eyebrow |
| 等宽字体只服务技术字符串 | 用等宽字体渲染整段正文 |
| 保留真实权限、连接、加载和错误状态 | 为像截图而添加无功能的 Commit / Undo |
| 复用 `src/lib/icons.tsx` 与现有组件 | 引入 emoji、外部图标库或一次性营销组件 |

## Responsive Behavior

- **> 1180px**：完整三栏，右栏宽 320px；阅读列保持 768px 上限，不随超宽屏无限拉宽。
- **≤ 1180px**：隐藏 ContextRail，顶栏保留显式开关；Git、目标和进度可通过同一开关以浮层或抽屉访问，不得直接丢失。
- **≤ 900px**：Sidebar 转为带遮罩抽屉，顶栏提供侧栏入口；对话与 Composer 保持完整功能， Escape 关闭抽屉。
- **≤ 680px**：依次隐藏分支 chip、轮次和 Composer 下方快捷键提示；工作区与权限仍可通过对应面板访问。顶栏和 Composer 水平内边距降为 12px。
- **窄屏 / 移动 Web**：去掉桌面外框架与圆角，模态宽度不超过视口，菜单不得溢出；可编辑输入在 iOS 需要时使用 16px 防缩放字号。
- 响应式只改变布局、密度和可见性，不改变语义色、组件身份或操作含义。

## Design QA Acceptance

视觉迁移只有在真实浏览器中完成以下检查后才算通过；`tsc`、单元测试和构建成功都不替代视觉验收。

| 检查项 | 通过标准 |
|---|---|
| Token | 普通组件不再引用 mauve 作为主色；无新增裸色；mauve 只出现在 agent / 推理辅助语义 |
| 表面层级 | 页面 `#171717`、侧栏 `#1A1A1A`、卡片/Composer `#262626`、选中 `#303030` 一眼可区分 |
| 排版 | 对话正文 14px；任务与元信息 13px 以下；分区标题为正常大小写 UI Sans；技术值使用 mono |
| 左栏 | 264px；当前任务无紫色竖线；运行任务不可删除；编辑标题时 Enter / Esc / 输入法行为正确 |
| 顶栏 | 48px；标题、工作区、分支截断稳定；运行、连接、隐藏右栏状态清楚且不重叠 |
| 对话流 | 768px 阅读列居中；用户消息、Markdown、代码块、工具展开和失败输出无横向溢出 |
| 文件卡 | 12px 圆角、40px 头部；折叠不顶动最新回复；增删符号与数字均可见；无伪造 Undo |
| 右栏 | 320px 浮动卡；Git / 目标 / 进度加载、空、错误、完成态齐全；刷新与开关可键盘操作 |
| Composer | 16px 圆角；聚焦、Busy、Stopping、Disabled、Slash 菜单正确；发送键始终可达 |
| 响应式 | 1440×900、1180、900、680 宽度下逐项检查，无控件重叠、截断关键操作或双滚动条 |
| 无障碍 | 键盘可完成导航、切换、发送、关闭弹窗；Focus-visible 可见；状态不只依赖颜色 |
| 一致性 | 菜单、Dialog、Toast、按钮沿用同一 surface / radius / border 语言；没有引入第二套组件风格 |

必须实际走查以下路径：

1. 新建任务 → 空态 → 输入并发送 → 流式回复 → 工具执行 → 完成。
2. 打开权限确认 → 允许 / 拒绝 → 回到原会话，焦点与草稿不丢失。
3. 运行中切换会话 → 返回运行会话，运行状态和流式内容仍在。
4. 展开文件变更卡 → 查看长路径 → 折叠 → 下一回合不继承旧展开状态。
5. 展开右栏 → 刷新 Git → 收起右栏 → 窄屏重新打开上下文入口。
6. 键盘走完左栏、顶栏、Composer、菜单与 Dialog，确认 Esc 与焦点恢复。

## Implementation Mapping

本契约的数值在 frontmatter 中定义；实现时统一映射到 `src/style.css` 的 `:root`，组件不得另写一套色值。

| DESIGN token | CSS 变量 | 迁移要求 |
|---|---|---|
| `colors.canvas / sidebar / surface / surface-hover / surface-active` | `--ink-0 … --ink-4` | 由紫色 Catppuccin 墨层改为中性石墨层 |
| `colors.border-subtle / border-default / border-strong` | `--line-1 / --line-2 / --line-3` | 保持发丝线层级 |
| `colors.text-primary … text-faint` | `--fg-1 … --fg-4` | 文本层级不变，更新数值 |
| `colors.primary / on-primary` | 新增 `--primary / --on-primary` | 替代 mauve 的主按钮、焦点与发送职责 |
| `colors.agent / info / skill / subagent / success / warning / compression / danger` | `--mauve / --blue / --teal / --sapphire / --green / --yellow / --peach / --red` | 保留既有语义变量名，按新角色使用 |
| `rounded.xs … rounded.xl` | `--radius-xs … --radius-xl` | 新尺度为 4 / 6 / 8 / 12 / 16px |
| 布局尺寸 | `--sidebar-w: 264px`、`--context-w: 320px`、`--measure: 768px`、`--topbar-h: 48px` | 右栏由通长分栏改为浮动卡片 |

### 目标 CSS Token 导出

以下代码是 `src/style.css` 的实现基线。`--mauve / --blue / --teal / --sapphire / --green /
--yellow / --peach / --red` 继续作为现有组件的语义变量名，但值更新为 ZCode 语义色；
交互主色统一新增 `--primary`，不再由 `--mauve` 兼任。

```css
:root {
  /* 表面：app frame -> canvas -> sidebar -> surface */
  --app-frame: #151515;
  --ink-0: #171717;
  --ink-1: #1A1A1A;
  --ink-2: #262626;
  --ink-3: #2C2C2C;
  --ink-4: #303030;

  /* 边框 */
  --line-1: #2D2D2D;
  --line-2: #383838;
  --line-3: #4A4A4A;

  /* 文本 */
  --fg-1: #E5E5E5;
  --fg-2: #A3A3A3;
  --fg-3: #929292;
  --fg-4: #666666;

  /* 主行动 */
  --primary: #0EA5E9;
  --primary-hover: #38BDF8;
  --on-primary: #082F49;
  --primary-surface: rgba(14, 165, 233, 0.14);

  /* 语义状态 */
  --mauve: #A78BFA;    /* agent：推理与智能体活动 */
  --blue: #80BEFF;     /* info：工具与信息 */
  --teal: #42C8C8;     /* skill：技能 */
  --sapphire: #4099FF; /* subagent：子智能体 */
  --green: #46BF72;    /* success：成功、新增 */
  --yellow: #FF8A30;   /* warning：警告 */
  --peach: #FFB26B;    /* compression：压缩 */
  --red: #FF5C5C;      /* danger：错误、删除 */
  --success-surface: rgba(70, 191, 114, 0.16);
  --danger-surface: rgba(255, 92, 92, 0.16);
  --danger-surface-foreground: #FF8585;

  /* 圆角 */
  --radius-xs: 4px;
  --radius-sm: 6px;
  --radius-md: 8px;
  --radius-lg: 12px;
  --radius-xl: 16px;

  /* 布局与字体 */
  --sidebar-w: 264px;
  --context-w: 320px;
  --measure: 768px;
  --topbar-h: 48px;
  --ui-font-size: 14px;
  --font-ui: "Inter", "SF Pro Text", "Segoe UI Variable Text", "Segoe UI", system-ui,
             "PingFang SC", "HarmonyOS Sans SC", "Microsoft YaHei UI", "Microsoft YaHei", sans-serif;
  --font-mono: "JetBrains Mono", "Cascadia Code", "SFMono-Regular", ui-monospace,
               Consolas, "Microsoft YaHei UI", monospace;
  --ease: cubic-bezier(0.32, 0.72, 0, 1);
}
```

旧语义色不得直接删除；先更新数值与职责，再逐组件把 mauve 交互职责迁移到 `--primary`。
`--mauve` 仍可用于推理、智能体图标等辅助标识，但不得继续承担发送、焦点和选中主色。

### 现有实现迁移表

| 项目 | 当前实现 | 目标 |
|---|---|---|
| 基础字号 | 13px 正文 | 14px 正文 / 13px 紧凑列表 |
| 交互主色 | mauve | `--primary` 蓝色；mauve 仅保留 agent 语义 |
| 左栏宽度 | 256px | 264px |
| 右栏 | 300px 通长分栏 | 320px 浮动上下文卡，距边缘 16px |
| 顶栏 | 52px，半透明模糊 | 48px，实心 canvas；运行 filament 改蓝色 |
| 圆角 | 14 / 10 / 7 / 5 | 12 / 8 / 6 / 4，Composer 使用 16 |
| 当前任务 | 抬升底 + 左侧 mauve 竖线 | 中性圆角填充；运行状态另用小圆点 |
| 工具与推理 | 彩色左轨 + 展开卡片 | 默认单行 disclosure，展开后显示输出区 |
| 文件变更卡 | `--ink-1` + 紧凑行 | `--ink-2`、12px 圆角、40px 头部 |
| Composer | 顶部渐变、`--ink-2` 输入板 | 独立 `--ink-2` 外壳、16px 圆角，周围保持透明 |
| 用户消息 | `--ink-3`、单角小圆角气泡 | `--ink-3`、统一 12px 圆角，不使用主色 |

组件落点：`Sidebar.tsx`、`StatusBar.tsx`、`MessageList.tsx`、`ToolCallCard.tsx`、
`FileChangesCard.tsx`、`ContextRail.tsx`、`Composer.tsx` 与 `src/style.css`。
图标只从 `src/lib/icons.tsx` 扩展。实施视觉迁移后必须运行前端构建与实际浏览器 Design QA；
仅通过 TypeScript 检查不能视为视觉验收完成。

## Known Gaps

- **Light theme**：`needs-design-decision`。当前证据只确定深色目标；新增浅色主题时必须重新定义完整语义 token 对，不得简单反转深色色值。
- **Blocking dialogs**：权限确认与结构化提问必须由用户显式处理，因此不响应普通 Esc 取消；Esc 仅关闭设置、技能、工作目录等非阻塞面板。
- **右栏写操作**：ZoomClient 当前只定义只读 Git 快照与刷新。Commit、Undo、Diff 回放等能力在后端契约明确前不进入视觉稿。
- **Visual baseline**：仓库尚未保存经设计确认的截图基线；当前视觉验收依据 ZCode 参考图、本文件和本地浏览器检查，后续应补入 `.design-qa/expected/` 防止回归。
