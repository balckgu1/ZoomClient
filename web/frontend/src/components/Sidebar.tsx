import { useState } from "preact/hooks";
import type { SessionMeta } from "../types";
import { workDirBaseName } from "../lib/labels";
import {
  IconBolt, IconClose, IconFolder, IconPlus, IconPencil, IconTrash, IconBook,
} from "../lib/icons";

interface SidebarProps {
  sessions: SessionMeta[];
  currentId: string;
  // runningId 为正在执行回合的会话；其它空闲会话仍可正常删除
  runningId: string;
  // connected 用于底部展示连接状态
  connected: boolean;
  // workDir 用于底部展示当前工作目录
  workDir: string;
  // open 控制窄屏抽屉是否展开；桌面端无视觉影响
  open?: boolean;
  // onClose 关闭窄屏抽屉；桌面端不渲染入口
  onClose?: () => void;
  onSelect: (id: string) => void;
  onNew: () => void;
  onDelete: (id: string) => void;
  onRename: (id: string, title: string) => void;
  // onOpenWorkDir 打开工作目录切换面板
  onOpenWorkDir: () => void;
  // onOpenSkills 打开技能目录面板
  onOpenSkills: () => void;
}

// formatRelativeTime 把会话更新时间压成侧栏可扫描的短标签。
function formatRelativeTime(iso: string): string {
  const timestamp = Date.parse(iso);
  if (!Number.isFinite(timestamp)) return "";
  const seconds = Math.max(0, Math.floor((Date.now() - timestamp) / 1000));
  if (seconds < 60) return "刚刚";
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes} 分`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours} 时`;
  const days = Math.floor(hours / 24);
  if (days < 7) return `${days} 天`;
  return new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric" }).format(timestamp);
}

// groupByWorkspace 按工作目录把会话分成若干组：同一工作区的会话归为一组，
// 类似 Codex 按工作区组织对话。组顺序依据后端返回的 updated_at 倒序遍历首次出现的顺序
// （即最近更新的工作区在前），组内保持后端顺序（每条会话仍按更新时间倒序）。
function groupByWorkspace(sessions: SessionMeta[]) {
  const groups: { label: string; title: string; items: SessionMeta[] }[] = [];
  const byWorkDir = new Map<string, { label: string; title: string; items: SessionMeta[] }>();
  for (const sess of sessions) {
    const wd = sess.workdir || "";
    let g = byWorkDir.get(wd);
    if (!g) {
      g = {
        label: wd ? workDirBaseName(wd) : "未设置工作区",
        title: wd,
        items: [],
      };
      byWorkDir.set(wd, g);
      groups.push(g);
    }
    g.items.push(sess);
  }
  return groups;
}

// Sidebar —— 左侧导航栏：品牌区 + 主操作导航 + 按工作区分组的任务列表 + 底部状态。
export function Sidebar({
  sessions,
  currentId,
  runningId,
  connected,
  workDir,
  open = false,
  onClose,
  onSelect,
  onNew,
  onDelete,
  onRename,
  onOpenWorkDir,
  onOpenSkills,
}: SidebarProps) {
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editTitle, setEditTitle] = useState("");

  const groups = groupByWorkspace(sessions);

  // startRename 进入某条会话的重命名编辑态
  const startRename = (id: string, title: string) => {
    setEditingId(id);
    setEditTitle(title);
  };

  // confirmRename 提交重命名（空标题忽略）
  const confirmRename = () => {
    if (editingId && editTitle.trim()) {
      onRename(editingId, editTitle.trim());
    }
    setEditingId(null);
  };

  // 回车确认、Esc 取消。
  // 输入法是异步挂起的：用中文/日文输入法选词时按 Enter 只是确认候选词，
  // 事件仍会冒泡到 keydown，若不拦下会直接提交半截标题。
  const handleKeyDown = (e: KeyboardEvent) => {
    if (e.isComposing || e.keyCode === 229) return;
    if (e.key === "Enter") confirmRename();
    if (e.key === "Escape") setEditingId(null);
  };

  return (
    <aside class={`sidebar ${open ? "is-open" : ""}`}>
      {/* 品牌区 */}
      <div class="sidebar__brand">
        <span class="sidebar__mark"><IconBolt size={15} /></span>
        <span class="sidebar__name">ZoomClient</span>
        <span class="sidebar__mode">web</span>
        {onClose && (
          <button class="sidebar__close" onClick={onClose} aria-label="关闭导航" title="关闭导航">
            <IconClose size={15} />
          </button>
        )}
      </div>

      {/* 主操作导航：新任务 / 打开工作区 / 技能 */}
      <nav class="sidebar__nav">
        <button class="sidebar__nav-item sidebar__nav-item--primary" onClick={onNew}>
          <IconPlus size={14} />
          <span>新任务</span>
          <kbd class="kbd">Ctrl N</kbd>
        </button>
        <button class="sidebar__nav-item" onClick={onOpenWorkDir}>
          <IconFolder size={14} />
          <span>打开工作区</span>
        </button>
        <button class="sidebar__nav-item" onClick={onOpenSkills}>
          <IconBook size={14} />
          <span>技能</span>
        </button>
      </nav>

      {/* 任务列表 */}
      <div class="sidebar__scroll">
        <div class="sidebar__section-label">
          <span class="eyebrow">任务</span>
        </div>
        {groups.length === 0 && (
          <div class="sidebar__empty">暂无会话，点击上方"新任务"开始</div>
        )}
        {groups.map((group) => (
          // key 用完整路径而非 basename：不同磁盘下同名目录（E:\a\app 与 C:\b\app）
          // 的 label 相同，用 label 做 key 会冲突导致渲染复用错乱
          <div key={group.title} class="sidebar__group">
            <div class="sidebar__group-label" title={group.title}>
              <IconFolder size={11} />
              <span class="sidebar__group-name">{group.label}</span>
              <span class="sidebar__group-count">{group.items.length}</span>
            </div>
            {group.items.map((s) => (
              <div
                key={s.id}
                class={`sidebar__item ${s.id === currentId ? "is-active" : ""}`}
                role="button"
                tabIndex={0}
                aria-current={s.id === currentId ? "page" : undefined}
                onClick={() => onSelect(s.id)}
                onKeyDown={(e) => {
                  if (e.target !== e.currentTarget) return;
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    onSelect(s.id);
                  }
                }}
              >
                {editingId === s.id ? (
                  <input
                    class="sidebar__rename"
                    value={editTitle}
                    onInput={(e) => setEditTitle((e.target as HTMLInputElement).value)}
                    onKeyDown={handleKeyDown}
                    onBlur={confirmRename}
                    onClick={(e) => e.stopPropagation()}
                    autoFocus
                  />
                ) : (
                  <>
                    {s.id === runningId && (
                      <span class="sidebar__running" role="status" aria-label="运行中" />
                    )}
                    <span class="sidebar__title">{s.title}</span>
                    <span class="sidebar__meta" title={s.updated_at}>
                      {formatRelativeTime(s.updated_at)}
                    </span>
                    <div class="sidebar__tools">
                      <button
                        class="sidebar__tool"
                        title="重命名"
                        aria-label="重命名"
                        onClick={(e) => {
                          e.stopPropagation();
                          startRename(s.id, s.title);
                        }}
                      >
                        <IconPencil size={12} />
                      </button>
                      <button
                        class="sidebar__tool sidebar__tool--danger"
                        title={s.id === runningId ? "运行中的会话不可删除" : "删除"}
                        aria-label={s.id === runningId ? "运行中的会话不可删除" : "删除"}
                        disabled={s.id === runningId}
                        onClick={(e) => {
                          e.stopPropagation();
                          onDelete(s.id);
                        }}
                      >
                        <IconTrash size={12} />
                      </button>
                    </div>
                  </>
                )}
              </div>
            ))}
          </div>
        ))}
      </div>

      {/* 底部状态区 */}
      <div class="sidebar__foot">
        <div class="sidebar__foot-row" title={workDir || "未设置工作目录"}>
          <IconFolder size={12} />
          <span class="sidebar__foot-text">{workDirBaseName(workDir)}</span>
        </div>
        <div class="sidebar__foot-row">
          <span class={`led ${connected ? "led--on" : "led--off"}`} />
          <span class="sidebar__foot-text">{connected ? "已连接" : "未连接"}</span>
        </div>
      </div>
    </aside>
  );
}
