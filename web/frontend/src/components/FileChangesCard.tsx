// src/components/FileChangesCard.tsx
//
// 回合文件变更汇总卡：一个回合内智能体成功写入/编辑的文件清单，
// 对应 ZCode 对话流中的 "N files changed" 卡片。行数展示为整文件写入
// 语义的行数（工具本身是全量写入），不做虚假的 diff 统计。
import { useState } from "preact/hooks";
import type { TurnChanges } from "../lib/changes";
import { IconChevronRight, IconFile } from "../lib/icons";

interface Props {
  changes: TurnChanges;
  // defaultOpen 由消息列表按“是否最近回合”决定，历史回合默认收起
  defaultOpen?: boolean;
}

// baseName 截取路径最后一段，完整路径放 title 供悬停查看。
function baseName(path: string): string {
  const normalized = path.replace(/[\\/]+$/, "");
  const idx = Math.max(normalized.lastIndexOf("/"), normalized.lastIndexOf("\\"));
  return idx >= 0 ? normalized.slice(idx + 1) : normalized;
}

export function FileChangesCard({ changes, defaultOpen = true }: Props) {
  const { files } = changes;
  const [open, setOpen] = useState(defaultOpen);
  if (files.length === 0) return null;
  const totalLines = files.reduce((sum, file) => sum + file.lines, 0);

  return (
    <div class="fcard">
      <div class="fcard__head">
        <button
          class="fcard__toggle"
          aria-expanded={open}
          aria-label={open ? "收起文件变更" : "展开文件变更"}
          onClick={() => setOpen((value) => !value)}
        >
          <span class="fcard__chev"><IconChevronRight size={13} /></span>
          <IconFile size={13} />
          <span class="fcard__title">{files.length} 个文件变更</span>
          <span class="fcard__total"><b>+{totalLines}</b></span>
        </button>
        <span class="fcard__sub">本回合写入</span>
      </div>
      {open && (
        <div class="fcard__list">
          {files.map((f) => (
            <div key={f.path} class="fcard__row" title={f.path}>
              <span class={`fcard__dot fcard__dot--${f.kind}`} />
              <span class="fcard__name">{baseName(f.path)}</span>
              {f.ops > 1 && <span class="fcard__ops">×{f.ops}</span>}
              <span class={`fcard__badge fcard__badge--${f.kind}`}>
                {f.kind === "write" ? "写入" : "编辑"}
              </span>
              <span class="fcard__lines">+{f.lines}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}