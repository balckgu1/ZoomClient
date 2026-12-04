import { useEffect, useMemo, useState } from "preact/hooks";
import { memo } from "preact/compat";
import { marked } from "marked";
import DOMPurify from "dompurify";

// Configure marked for GFM and line breaks
marked.setOptions({
  gfm: true,
  breaks: true,
});

// 外链一律在新标签打开：应用本身是单页界面，点击 <a href> 在原标签导航会把整个
// 会话界面替换成目标页面。用 hook 在消毒后补属性，而不是用正则改写 HTML。
DOMPurify.addHook("afterSanitizeAttributes", (node) => {
  if (node.tagName === "A" && node.getAttribute("href")) {
    node.setAttribute("target", "_blank");
    node.setAttribute("rel", "noopener noreferrer");
  }
});

interface Props {
  content: string;
  streaming?: boolean;
}

// typewriterPace 按文本长度决定播放速度：长文本快进、短文本慢读。
// 返回每个 16ms tick 推进的字符数（导出供单测）。
export function typewriterPace(len: number): number {
  const msPerChar = len > 1000 ? 5 : len > 500 ? 8 : 15;
  return Math.max(1, Math.round(16 / msPerChar));
}

// AssistantMessage —— 智能体回复：满宽纯正文，不戴气泡不戴头像。
//
// 打字机在本组件内部播放：content 一次性给到全文，streaming=true 时用本地
// state 逐字揭示。逐字更新只重渲染本组件，不再驱动 App 全树每 16ms 重渲染；
// 父级把 streaming 置 false（tool_call / done / stop）时立即展示全文，
// 天然消除"延迟启动与结束事件竞态"导致的空气泡问题。
//
// 流式揭示期间用纯文本渲染，避免每帧重新解析 Markdown（性能优化）。
export const AssistantMessage = memo(function AssistantMessage({ content, streaming }: Props) {
  // revealed 为已揭示的字符数；仅在 streaming 期间由本地定时器推进
  const [revealed, setRevealed] = useState(0);

  useEffect(() => {
    if (!streaming) return;
    setRevealed(0);
    const perTick = typewriterPace(content.length);
    const timer = setInterval(() => {
      setRevealed((n) => {
        const next = Math.min(content.length, n + perTick);
        if (next >= content.length) clearInterval(timer);
        return next;
      });
    }, 16);
    return () => clearInterval(timer);
  }, [content, streaming]);

  // done：父级已结束流式，或本地播放已追平全文
  const done = !streaming || revealed >= content.length;

  // marked 不做任何 HTML 转义（<img src=x onerror=...>、<iframe>、javascript: 链接
  // 都会原样输出），而这里的内容来自模型——模型会读网页、读文件、跑工具，
  // 一条 prompt injection 就足以让恶意标签进入 innerHTML 并执行脚本。
  // 所以必须先用 DOMPurify 消毒，再交给 dangerouslySetInnerHTML。
  const html = useMemo(() => {
    if (!done) return null;
    try {
      const raw = marked.parse(content || "") as string;
      // USE_PROFILES 只放行 HTML 语法，顺带丢掉 svg/mathml 这类已知的 mXSS 载体
      return DOMPurify.sanitize(raw, { USE_PROFILES: { html: true } });
    } catch {
      // 解析失败时退回纯文本分支（Preact 渲染文本会自动转义），绝不直接回填原文
      return null;
    }
  }, [content, done]);

  return (
    <div class="msg-assistant">
      {html === null ? (
        <>
          <span class="md-plaintext">{done ? content || "" : content.slice(0, revealed)}</span>
          {!done && <span class="caret" aria-hidden="true" />}
        </>
      ) : (
        <div class="md-content" dangerouslySetInnerHTML={{ __html: html }} />
      )}
    </div>
  );
});