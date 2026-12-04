import { useEffect, useState } from "preact/hooks";

// ConfirmDialog 的 props
interface Props {
  title: string;
  body: string;
  // confirmLabel 确认按钮文案（如“删除”）；danger 为 true 时按钮用危险色
  confirmLabel?: string;
  cancelLabel?: string;
  danger?: boolean;
  onConfirm: () => void | Promise<void>;
  onCancel: () => void;
}

// ConfirmDialog —— 应用内确认弹窗，替代 WebView2 下不可靠的原生 window.confirm。
// 复用 modal-overlay 体系，保持与 PermissionDialog 一致的视觉与交互（Esc/遮罩取消）。
export function ConfirmDialog({
  title, body, confirmLabel = "确认", cancelLabel = "取消", danger = false,
  onConfirm, onCancel,
}: Props) {
  // submitting 在途锁：确认提交期间禁用按钮，防止连点重复触发
  const [submitting, setSubmitting] = useState(false);

  const handleConfirm = async () => {
    if (submitting) return;
    setSubmitting(true);
    try {
      await onConfirm();
    } finally {
      setSubmitting(false);
    }
  };

  const handleKeyDown = (e: KeyboardEvent) => {
    if (e.key === "Escape") onCancel();
    if (e.key === "Enter") void handleConfirm();
  };

  // 焦点尚未进入弹窗时也允许 Esc 取消。
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !submitting) onCancel();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onCancel, submitting]);

  return (
    <div class="modal-overlay" onClick={onCancel}>
      <div class="panel-dialog" onClick={(e) => e.stopPropagation()} onKeyDown={handleKeyDown}>
        <div class="panel-dialog__header">
          <h3>{title}</h3>
        </div>
        <div class="panel-dialog__body">
          <p class="field__hint">{body}</p>
        </div>
        <div class="panel-dialog__footer">
          <button class="btn btn--ghost" onClick={onCancel} disabled={submitting}>
            {cancelLabel}
          </button>
          <button
            class={`btn ${danger ? "btn--danger" : "btn--primary"}`}
            onClick={() => void handleConfirm()}
            disabled={submitting}
          >
            {submitting ? "处理中…" : confirmLabel}
          </button>
        </div>
      </div>
    </div>
  );
}
