// src/components/SkillsPanel.tsx
//
// 技能目录面板（模态）：列出后端已加载的全部 skill 元信息。
// 与输入框 "/" 扩展框互补——这里供浏览与了解，真正使用仍通过
// "/技能名 任务描述" 让模型调用 load_skill 载入正文。
import { useEffect } from "preact/hooks";
import type { SkillMeta } from "../types";
import { IconBook } from "../lib/icons";

interface Props {
  skills: SkillMeta[];
  onClose: () => void;
  // onUse 点击"使用"后回填 "/name " 到输入框（由 App 聚焦输入板）
  onUse: (name: string) => void;
}

export function SkillsPanel({ skills, onClose, onUse }: Props) {
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onClose]);

  return (
    <div class="modal-overlay" onClick={onClose}>
      <div
        class="panel-dialog panel-dialog--wide"
        onClick={(e) => e.stopPropagation()}
        onKeyDown={(e) => { if (e.key === "Escape") onClose(); }}
      >
        <div class="panel-dialog__header">
          <h3>技能目录（{skills.length}）</h3>
          <button class="panel-dialog__close" onClick={onClose} title="关闭" aria-label="关闭">&times;</button>
        </div>

        <div class="panel-dialog__body skills">
          {skills.length === 0 && (
            <p class="field__hint">尚未加载任何技能。把 SKILL.md 目录放入配置的技能路径后重启即可。</p>
          )}
          {skills.map((s) => (
            <div key={s.name} class="skills__item">
              <span class="skills__icon"><IconBook size={14} /></span>
              <div class="skills__body">
                <div class="skills__name">
                  {s.name}
                  {s.metadata?.version && <span class="skills__ver">v{s.metadata.version}</span>}
                </div>
                <div class="skills__desc">{s.description || "暂无描述"}</div>
              </div>
              <button
                class="btn btn--ghost skills__use"
                onClick={() => { onUse(s.name); onClose(); }}
              >
                使用
              </button>
            </div>
          ))}
        </div>

        <div class="panel-dialog__footer">
          <span class="field__hint">提示：输入框键入 /技能名 + 空格 + 任务描述 即可调用</span>
          <button class="btn btn--primary" onClick={onClose}>关闭</button>
        </div>
      </div>
    </div>
  );
}