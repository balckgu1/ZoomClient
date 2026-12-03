// src/components/FileChangesCard.tsx
//
// 回合文件变更汇总卡：一个回合内智能体成功写入/编辑的文件清单，
// 对应 ZCode 对话流中的 "N files changed" 卡片。行数展示为整文件写入
// 语义的行数（工具本身是全量写入），不做虚假的 diff 统计。
import type { TurnChanges } from "../lib/changes";
import { IconFile } from "../lib/icons";

interface Props {
  changes: TurnChanges;
}

// baseName 截取路径最后一段，完整路径放 title 供悬停查看。
function baseName(path: string): string {
  const normalized = path.replace(/[\\/]+$/, "");
  const idx = Math.max(normalized.lastIndexOf("/"), normalized.lastIndexOf("\\"));
  return idx >= 0 ? normalized.slice(idx + 1) : normalized;
}

export function FileChangesCard({ changes }: Props) {
  const { files } = changes;
  if (files.length === 0) return null;
  return (
    <div class="fcard">
      <div class="fcard__head">
        <IconFile size={13} />
        <span class="fcard__title">{files.length} 个文件变更</span>
        <span class="fcard__sub">本回合写入</span>
      </div>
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
    </div>
  );
}