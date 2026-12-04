import { useEffect, useRef, useCallback, useMemo } from "preact/hooks";
import type { ChatMessage } from "../types";
import type { AgentPhase } from "./AgentStatus";
import { UserMessage } from "./UserMessage";
import { AssistantMessage } from "./AssistantMessage";
import { ReasoningBlock } from "./ReasoningBlock";
import { ToolCallCard } from "./ToolCallCard";
import { AgentStatus } from "./AgentStatus";
import { FileChangesCard } from "./FileChangesCard";
import { collectTurnChanges } from "../lib/changes";
import {
  IconBook, IconBug, IconHammer, IconPulse, IconAlert, IconBot,
} from "../lib/icons";
import type { ComponentChildren } from "preact";

interface Props {
  messages: ChatMessage[];
  agentPhase: AgentPhase;
  toolName?: string;
  // sessionId 当前展示的会话 id：切换时复位跟随滚动状态并定位到底部
  sessionId?: string;
  // onSuggestion 点击空状态推荐卡片时触发，直接把起始提示词发送给智能体
  onSuggestion?: (prompt: string) => void;
}

// 空状态起点卡：四张 2×2 网格，仅图标着色，靠发丝线而非彩色描边分区。
// 每张卡点下去就是一句初始提示词，让"完全空白"变成"从哪开始"。
const STARTS: { icon: ComponentChildren; tone: string; title: string; desc: string; prompt: string }[] = [
  {
    icon: <IconPulse size={16} />,
    tone: "explore",
    title: "探索并理解代码",
    desc: "梳理项目结构与关键模块",
    prompt: "请帮我梳理这个项目的整体结构和关键模块。",
  },
  {
    icon: <IconHammer size={16} />,
    tone: "build",
    title: "构建新功能",
    desc: "从零实现一个功能、应用或工具",
    prompt: "我想新增一个功能，请先帮我确认需求，再给出实现方案。",
  },
  {
    icon: <IconBook size={16} />,
    tone: "review",
    title: "审查代码",
    desc: "审查改动并提出优化建议",
    prompt: "请审查当前代码，指出潜在问题并给出修改建议。",
  },
  {
    icon: <IconBug size={16} />,
    tone: "fix",
    title: "修复问题",
    desc: "定位并修复 Bug 或失败用例",
    prompt: "请帮我定位并修复当前存在的问题或失败的测试。",
  },
];

// renderMessage 按消息角色分发到对应的展示组件。
function renderMessage(msg: ChatMessage) {
  switch (msg.role) {
    case "user":
      return <UserMessage key={msg._id} content={msg.content} />;
    case "assistant":
      return <AssistantMessage key={msg._id} content={msg.content} streaming={msg.streaming} />;
    case "reasoning":
      return <ReasoningBlock key={msg._id} content={msg.content} />;
    case "tool_call":
      return (
        <ToolCallCard
          key={msg._id}
          name={msg.name}
          args={msg.args}
          result={msg.result}
          isError={msg.isError}
        />
      );
    case "sub_agent":
      return (
        <div key={msg._id} class="msg-note msg-note--sub">
          <IconBot size={13} />
          <span class="msg-note__body">子智能体：{msg.prompt}</span>
        </div>
      );
    case "hook_blocked":
      return (
        <div key={msg._id} class="msg-note msg-note--block">
          <IconAlert size={13} />
          <span class="msg-note__body">钩子拦截：{msg.tool}（{msg.reason}）</span>
        </div>
      );
    case "system":
      return (
        <div key={msg._id} class="msg-note">
          <IconPulse size={13} />
          <span class="msg-note__body">{msg.content}</span>
        </div>
      );
    default:
      return null;
  }
}

export function MessageList({ messages, agentPhase, toolName, sessionId, onSuggestion }: Props) {
  const listRef = useRef<HTMLElement>(null);
  const innerRef = useRef<HTMLDivElement>(null);
  const userScrolledUp = useRef(false);

  // 回合文件变更汇总：按 afterId 索引，渲染时插在对应消息之后
  const turnChanges = useMemo(() => collectTurnChanges(messages), [messages]);
  const changesByAfterId = useMemo(
    () => new Map(turnChanges.map((tc) => [tc.afterId, tc])),
    [turnChanges]
  );
  const latestChangeId = turnChanges[turnChanges.length - 1]?.afterId;

  // 判断用户是否在底部附近（距离底部 80px 以内视为"在底部"）
  const isNearBottom = useCallback(() => {
    const el = listRef.current;
    if (!el) return true;
    return el.scrollHeight - el.scrollTop - el.clientHeight < 80;
  }, []);

  // 监听用户手动滚动
  useEffect(() => {
    const el = listRef.current;
    if (!el) return;
    const handleScroll = () => {
      userScrolledUp.current = !isNearBottom();
    };
    el.addEventListener("scroll", handleScroll, { passive: true });
    return () => el.removeEventListener("scroll", handleScroll);
  }, [isNearBottom]);

  // 切换会话：复位跟随状态并定位到底部（不同会话的滚动位置互不牵连）
  useEffect(() => {
    userScrolledUp.current = false;
    const el = listRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [sessionId]);

  // 自动滚动：观察内容容器的高度变化（打字机揭示、新消息、卡片展开都会触发），
  // 仅在用户处于底部附近时跟随。打字机已下沉到消息组件本地播放，App 不再逐帧
  // 重渲染，这里用 ResizeObserver 替代"依赖内容量 key 的 effect"感知增长。
  // 直接写 scrollTop 而不是 scrollIntoView({behavior:"smooth"})：后者每帧启动一次
  // 平滑滚动动画，高频调用会互相打断，反而更抖。
  useEffect(() => {
    const el = listRef.current;
    const inner = innerRef.current;
    if (!el || !inner) return;
    const ro = new ResizeObserver(() => {
      if (!userScrolledUp.current) el.scrollTop = el.scrollHeight;
    });
    ro.observe(inner);
    return () => ro.disconnect();
  }, []);

  return (
    <main class="thread" ref={listRef}>
      <div class="thread__inner" ref={innerRef}>
        {/* 空状态：起点卡 2×2 + 一句 "/" 提示 */}
        {messages.length === 0 && agentPhase === "idle" && (
          <div class="empty">
            <span class="empty__mark"><IconPulse size={20} /></span>
            <h2 class="empty__title">今天想做点什么？</h2>
            <p class="empty__desc">选一个起点，或直接在下方输入你的需求。</p>

            <div class="empty__grid">
              {STARTS.map((s) => (
                <button
                  key={s.title}
                  class={`start start--${s.tone}`}
                  onClick={() => onSuggestion?.(s.prompt)}
                >
                  <span class="start__icon">{s.icon}</span>
                  <span class="start__body">
                    <span class="start__title">{s.title}</span>
                    <span class="start__desc">{s.desc}</span>
                  </span>
                </button>
              ))}
            </div>

            <p class="empty__hint">
              键入 <code>/</code> 调出命令与技能
            </p>
          </div>
        )}

        {messages.flatMap((msg) => {
          const node = renderMessage(msg);
          const tc = changesByAfterId.get(msg._id);
          return tc
            ? [node, <FileChangesCard key={`fc-${tc.afterId}`} changes={tc} defaultOpen={tc.afterId === latestChangeId} />]
            : [node];
        })}
        <AgentStatus phase={agentPhase} toolName={toolName} />
        {/* 尾部占位：保留 flex gap 带来的底部留白（滚动定位已改为直接设置 scrollTop） */}
        <div />
      </div>
    </main>
  );
}
