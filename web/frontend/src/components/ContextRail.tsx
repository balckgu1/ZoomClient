// src/components/ContextRail.tsx
//
// 工作台右侧上下文栏（对照 ZCode 桌面右栏）：
//   Git 工具 —— 当前分支、变更文件与增删行数（来自 /api/git/status 只读快照）
//   目标     —— 当前会话标题 + 计划完成度 / 轮次 / 模型
//   进度     —— todo 工具推送的任务计划清单
// 全部为只读展示 + 一个手动刷新入口，不承载任何写操作。
import type { GitStatus, TodoPlan } from "../types";
import {
  IconGitBranch, IconRefresh, IconTarget, IconCheck, IconCircle, IconProgress, IconFolder,
} from "../lib/icons";

interface Props {
  git: GitStatus | null;
  plan: TodoPlan | null;
  title: string;
  turnCount: number;
  model: string;
  workDir: string;
  onRefreshGit: () => void;
}

// gitStatusTone 把 porcelain 状态映射到语义色类名。
function gitStatusTone(status: string): string {
  switch (status) {
    case "added": return "add";
    case "deleted": return "del";
    case "untracked": return "new";
    case "renamed": return "mov";
    default: return "mod";
  }
}

// gitStatusLabel 状态的中文短标签。
function gitStatusLabel(status: string): string {
  switch (status) {
    case "added": return "新增";
    case "deleted": return "删除";
    case "untracked": return "未跟踪";
    case "renamed": return "重命名";
    default: return "修改";
  }
}

export function ContextRail({ git, plan, title, turnCount, model, workDir, onRefreshGit }: Props) {
  const items = plan?.items ?? [];
  const done = items.filter((i) => i.status === "completed").length;

  return (
    <aside class="crail">
      {/* ── Git 工具 ── */}
      <section class="crail__section">
        <div class="crail__head">
          <span class="eyebrow">Git 工具</span>
          <button class="crail__icon-btn" onClick={onRefreshGit} title="刷新 Git 状态" aria-label="刷新 Git 状态">
            <IconRefresh size={12} />
          </button>
        </div>

        {git === null ? (
          <div class="crail__empty">正在读取仓库状态…</div>
        ) : !git.is_repo ? (
          <div class="crail__empty">当前工作目录不是 Git 仓库</div>
        ) : (
          <>
            <div class="crail__row" title={workDir}>
              <IconGitBranch size={13} />
              <span class="crail__branch">{git.branch || "—"}</span>
            </div>
            <div class="crail__row">
              <IconFolder size={13} />
              <span class="crail__label">变更</span>
              <span class="crail__nums">
                <b class="crail__add">+{git.added}</b>
                <b class="crail__del">-{git.deleted}</b>
              </span>
            </div>
            {git.files.length > 0 && (
              <div class="crail__files">
                {git.files.slice(0, 12).map((f) => (
                  <div key={f.path} class="crail__file" title={`${f.path}（${gitStatusLabel(f.status)}）`}>
                    <span class={`crail__dot crail__dot--${gitStatusTone(f.status)}`} />
                    <span class="crail__file-name">{f.path}</span>
                    {(f.added > 0 || f.deleted > 0) && (
                      <span class="crail__file-nums">
                        {f.added > 0 && <i class="crail__add">+{f.added}</i>}
                        {f.deleted > 0 && <i class="crail__del">-{f.deleted}</i>}
                      </span>
                    )}
                  </div>
                ))}
                {git.files.length > 12 && (
                  <div class="crail__more">… 另有 {git.files.length - 12} 个文件</div>
                )}
              </div>
            )}
            {git.files.length === 0 && <div class="crail__empty">工作区干净</div>}
          </>
        )}
      </section>

      {/* ── 目标 ── */}
      <section class="crail__section">
        <div class="crail__head">
          <span class="eyebrow">目标</span>
          {items.length > 0 && done === items.length && (
            <span class="crail__done">完成</span>
          )}
        </div>
        <div class="crail__goal">
          <IconTarget size={14} />
          <span class="crail__goal-text">{title || "未命名会话"}</span>
        </div>
        <div class="crail__meta">
          {items.length > 0 && <span>{done}/{items.length} 计划</span>}
          <span>{turnCount} 轮</span>
          {model && <span class="crail__model" title={model}>{model}</span>}
        </div>
      </section>

      {/* ── 进度 ── */}
      <section class="crail__section crail__section--grow">
        <div class="crail__head">
          <span class="eyebrow">进度</span>
          {items.length > 0 && <span class="crail__count">{done}/{items.length}</span>}
        </div>
        {items.length === 0 ? (
          <div class="crail__empty">
            暂无任务计划。智能体使用 todo 工具拆解任务后，进度会实时显示在这里。
          </div>
        ) : (
          <div class="crail__plan">
            {items.map((item) => (
              <div key={item.id} class={`crail__plan-item is-${item.status}`}>
                <span class="crail__plan-icon">
                  {item.status === "completed"
                    ? <IconCheck size={13} />
                    : item.status === "in_progress"
                      ? <IconProgress size={13} />
                      : <IconCircle size={13} />}
                </span>
                <span class="crail__plan-text">
                  {item.content}
                  {item.status === "in_progress" && item.progressLabel && (
                    <em class="crail__plan-label">{item.progressLabel}</em>
                  )}
                </span>
              </div>
            ))}
          </div>
        )}
      </section>
    </aside>
  );
}