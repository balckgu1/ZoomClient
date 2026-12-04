// src/components/StatusBar.tsx
//
// 主区域顶栏：会话标题 + 工作区/分支面包屑 + 运行态指示 + 右栏开关。
// 对照 ZCode 桌面顶栏的信息密度：标题为主，路径与分支为次级 mono 信息。
import type { AppState } from "../types";
import { workDirBaseName } from "../lib/labels";
import { IconFolder, IconGitBranch, IconPanelLeft, IconPanelRight } from "../lib/icons";

interface Props {
  status: AppState;
  // workDir 为当前工作目录绝对路径，用于顶部面包屑展示
  workDir: string;
  // title 当前会话标题
  title: string;
  // branch 当前 git 分支（非仓库时为空）
  branch: string;
  // railOpen 右侧上下文栏是否展开
  railOpen: boolean;
  onToggleRail: () => void;
  // sidebarOpen / onToggleSidebar 供窄屏打开左栏抽屉
  sidebarOpen: boolean;
  onToggleSidebar: () => void;
}

export function StatusBar({
  status, workDir, title, branch, railOpen, onToggleRail, sidebarOpen, onToggleSidebar,
}: Props) {
  return (
    <header class={`topbar ${status.busy ? "is-live" : ""}`}>
      <button
        class="topbar__sidebar-toggle"
        onClick={onToggleSidebar}
        title={sidebarOpen ? "关闭导航" : "打开导航"}
        aria-label={sidebarOpen ? "关闭导航" : "打开导航"}
        aria-expanded={sidebarOpen}
      >
        <IconPanelLeft size={15} />
      </button>
      <div class="topbar__left">
        <span class="topbar__title" title={title}>{title || "新会话"}</span>
        <span class="topbar__crumb" title={workDir || "未设置工作目录"}>
          <IconFolder size={12} />
          <span class="topbar__crumb-name">{workDirBaseName(workDir)}</span>
        </span>
        {branch && (
          <span class="topbar__branch" title={`分支 ${branch}`}>
            <IconGitBranch size={12} />
            <span>{branch}</span>
          </span>
        )}
      </div>
      <div class="topbar__right">
        <span class="filament" aria-hidden="true" />
        <span class="topbar__turn">
          <span class="eyebrow">轮次</span> {status.turnCount}
        </span>
        <span class={`topbar__conn ${status.connected ? "is-on" : "is-off"}`}>
          {/* 指示灯必须跟随连接状态，否则断线时会显示成"绿灯 + 未连接" */}
          <span class={`led ${status.connected ? "led--on" : "led--off"}`} aria-hidden="true" />
          {status.connected ? "已连接" : "未连接"}
        </span>
        <button
          class={`topbar__rail-toggle ${railOpen ? "is-on" : ""}`}
          onClick={onToggleRail}
          title={railOpen ? "收起上下文栏" : "展开上下文栏"}
          aria-label={railOpen ? "收起上下文栏" : "展开上下文栏"}
          aria-pressed={railOpen}
        >
          <IconPanelRight size={14} />
        </button>
      </div>
    </header>
  );
}