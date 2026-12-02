import { useState, useEffect, useCallback, useRef } from "preact/hooks";
import type {
  ChatMessage, PermissionAsk, SSEEvent, SessionMeta, ModelPreset,
  PermissionConfig, PermissionMode, ContextUsage, SkillMeta, TodoPlan,
  ContextTimelineHead, UserQuestion,
} from "../types";
import type { AgentPhase } from "./AgentStatus";
import { connectSSE } from "../lib/sse";
import { reconstructMessages } from "../lib/history";
import { findSkill, parseSlashInput, skillPrompt } from "../lib/slash";
import {
  sendChat, sendClear, sendCompact, sendExit, sendStop, sendPermission, respondQuestion,
  fetchSessions, createSession, loadSession, activateSession, deleteSession, renameSession,
  fetchModels, addModel, selectModel, updateModel,
  fetchWorkDir, setWorkDir, fetchPermissionConfig, updatePermissionConfig,
  fetchContextUsage, fetchSkills,
} from "../lib/api";
import { StatusBar } from "./StatusBar";
import { MessageList } from "./MessageList";
import { Composer } from "./Composer";
import { PermissionDialog } from "./PermissionDialog";
import { QuestionDialog } from "./QuestionDialog";
import { WorkDirPanel } from "./WorkDirPanel";
import { PermissionPanel } from "./PermissionPanel";
import { Sidebar } from "./Sidebar";
import { TodoPlanProgress } from "./TodoPlanProgress";
import { ContextPanel } from "./ctx/ContextPanel";
import { IconAlert, IconCheck, IconSpark } from "../lib/icons";

// ToastTone 是轻提示的三种语气：普通消息、成功、失败。
type ToastTone = "info" | "ok" | "error";

// ToastItem 队列条目：文本 + 语气。
interface ToastItem {
  text: string;
  tone: ToastTone;
}

export function App() {
  // 按会话维护独立的消息缓冲区：切换会话只改变"显示哪个缓冲"，不丢弃任何会话的实时状态。
  // 这是修复"切走再切回后工具调用/思考态丢失"的核心——旧实现用单一全局 messages 数组，
  // 每次切换都从磁盘整体替换，既丢在途状态又对有损历史无法还原工具卡片。
  const [buffers, setBuffers] = useState<Record<string, ChatMessage[]>>({});
  const [turnCounts, setTurnCounts] = useState<Record<string, number>>({});
  const [connected, setConnected] = useState(false);
  const [busy, setBusy] = useState(false);
  const [model, setModel] = useState("");
  const [permission, setPermission] = useState<PermissionAsk | null>(null);
  // ask_user_question 提问弹窗：同一时刻最多一个待回答问题（工具串行执行）
  const [question, setQuestion] = useState<UserQuestion | null>(null);

  // runningSessionId：当前正在跑 agentLoop 的会话 id。SSE 事件与打字机都写入该会话缓冲，
  // 即使用户此刻正在查看别的会话，运行会话的流式内容也能持续累积、切回即恢复。
  const runningSessionId = useRef<string>("");
  // busyRef：busy 的 ref 镜像，供 useCallback（如 handleSelectSession）同步读取，
  // 避免把 busy 放进依赖导致回调频繁重建。
  const busyRef = useRef(false);
  // buffersRef：buffers 的 ref 镜像，供会话选择 worker 判断目标会话是否已有缓存。
  const buffersRef = useRef<Record<string, ChatMessage[]>>({});
  // activatedIdRef：后端当前已激活的会话 id 镜像。发送前据此判断是否需要先激活，
  // 避免“别的会话运行中时切换过来的会话”在下次发送时落到错误会话。
  const activatedIdRef = useRef<string>("");
  // 会话选择的串行化控制：只处理“最新目标”，防止并发切换互相覆盖后端活跃会话。
  const selectTarget = useRef<string>("");
  const selecting = useRef(false);
  // historyLoadedRef：已完成历史重建的会话集合。用“是否加载过”而非“buffer 是否存在”判断，
  // 避免“点开会话立刻发送”产生的乐观消息阻断历史加载。
  const historyLoadedRef = useRef<Set<string>>(new Set());
  // droppedRef：SSE 是否经历过断线，用于在重连成功时重新对齐后端状态。
  const droppedRef = useRef(false);
  // Toast 队列：多条提示排队依次展示。
  // tone 决定图标与描边色——成功、失败、普通消息不该长成同一个样子。
  const [toastQueue, setToastQueue] = useState<ToastItem[]>([]);
  const [currentToast, setCurrentToast] = useState<ToastItem | null>(null);

  // skills 为后端已加载的技能目录，驱动输入框 "/" 扩展框的技能分区
  const [skills, setSkills] = useState<SkillMeta[]>([]);

  // Session state
  const [sessions, setSessions] = useState<SessionMeta[]>([]);
  const [currentSessionId, setCurrentSessionId] = useState("");

  // Model state
  const [models, setModels] = useState<ModelPreset[]>([]);
  const [activeModel, setActiveModel] = useState("");

  // 工作目录与权限配置状态（来自后端，可运行时修改）
  const [workDir, setWorkDirState] = useState("");
  const [permissionConfig, setPermissionConfig] = useState<PermissionConfig>({
    mode: "default" as PermissionMode,
    interactive: false,
    deny_rules: [],
    allow_rules: [],
  });
  // 控制面板模态框的显示
  const [showWorkDir, setShowWorkDir] = useState(false);
  const [showPermission, setShowPermission] = useState(false);

  // Agent phase state (for status indicator)
  const [agentPhase, setAgentPhase] = useState<AgentPhase>("idle");
  const [currentToolName, setCurrentToolName] = useState<string>("");

  // 上下文窗口占用快照（后端 SSE 推送 + 首屏拉取）
  const [contextUsage, setContextUsage] = useState<ContextUsage | null>(null);

  // 上下文洞察：头部快照由 SSE context_timeline 事件维护，面板打开时按 detailRev 重拉详情
  const [ctxHead, setCtxHead] = useState<ContextTimelineHead | null>(null);
  const [showContext, setShowContext] = useState(false);

  // 当前任务计划（模型调用 todo tool 后由后端推送）。
  // 仅当模型实际使用了 todo tool 时为非空，此时顶部渲染计划进度条；否则为 null 不显示。
  const [todoPlan, setTodoPlan] = useState<TodoPlan | null>(null);

  // Typewriter effect refs
  //
  // 打字机按消息 _id 定位目标消息而不是数组下标：下标在并发追加（reasoning / tool_call）
  // 或 /clear 清空之后会失效，把内容写到别的消息行上；按 id 更新天然幂等，也不会写错位置。
  const typewriterTimer = useRef<ReturnType<typeof setInterval> | null>(null);
  const pendingText = useRef<string>("");
  const currentIndex = useRef<number>(0);
  const streamingMsgId = useRef<number>(-1);

  // Message ID counter for stable React keys
  const nextMsgId = useRef(0);
  const genId = useCallback(() => { nextMsgId.current += 1; return nextMsgId.current; }, []);

  // 同步 buffersRef 镜像，供回调中读取最新缓冲而无需加入依赖
  useEffect(() => { buffersRef.current = buffers; }, [buffers]);

  // updateRunning 把一次消息变更应用到"运行会话"的缓冲区。
  // SSE 事件与打字机都通过它写入，保证运行会话的内容不会串到当前正在查看的其它会话。
  const updateRunning = useCallback((fn: (msgs: ChatMessage[]) => ChatMessage[]) => {
    const sid = runningSessionId.current;
    if (!sid) return;
    setBuffers((prev) => ({ ...prev, [sid]: fn(prev[sid] ?? []) }));
  }, []);

  // ─── 显示态派生：始终展示"当前选中会话"的缓冲与运行状态 ───
  const messages = currentSessionId ? (buffers[currentSessionId] ?? []) : [];
  const turnCount = currentSessionId ? (turnCounts[currentSessionId] ?? 0) : 0;
  // 仅当查看的正是运行中的会话时，才展示"思考中/流式"等实时相位与当前工具名；
  // 查看其它会话时应显示为 idle，避免把别的会话的运行态误显示到这里。
  const viewingRunning = !!currentSessionId && currentSessionId === runningSessionId.current;
  const displayPhase: AgentPhase = viewingRunning ? agentPhase : "idle";
  const displayTool = viewingRunning ? currentToolName : "";

  // withAssistantContent 把 _id 匹配的 assistant 消息内容替换为指定文本。
  // 目标已被移除（例如打字机播放期间执行了 /clear）时原样返回，调用方无需额外判断。
  const withAssistantContent = useCallback(
    (msgs: ChatMessage[], id: number, content: string, streaming: boolean): ChatMessage[] =>
      msgs.map((m): ChatMessage => (m.role === "assistant" && m._id === id ? { ...m, content, streaming } : m)),
    []
  );

  // Finish typewriter: flush remaining text immediately
  const finishTypewriter = useCallback(() => {
    if (typewriterTimer.current) {
      clearInterval(typewriterTimer.current);
      typewriterTimer.current = null;
    }
    const remaining = pendingText.current;
    const idx = currentIndex.current;
    const msgId = streamingMsgId.current;
    if (msgId > 0 && idx < remaining.length) {
      updateRunning((prev) => withAssistantContent(prev, msgId, remaining, false));
    }
    currentIndex.current = 0;
    pendingText.current = "";
    streamingMsgId.current = -1;
  }, [updateRunning, withAssistantContent]);

  // showToast 入队一条轻提示。tone 缺省为 info，只有明确的成败才需要指定。
  const showToast = useCallback((text: string, tone: ToastTone = "info") => {
    setToastQueue((prev) => [...prev, { text, tone }]);
  }, []);

  // Toast 出队：当前没有展示项时才取下一条。
  //
  // 必须与"到点关闭"拆成两个 effect。若在同一次 effect 里既 setCurrentToast 又登记
  // timer，这个 setState 会使该 effect 的依赖变化，下一次 run 之前会先执行上一次的
  // cleanup，把刚登记的 timer 清掉；而新一轮 run 又因为 currentToast 非空直接返回，
  // 再也不登记 timer。结果是提示永久停留、队列彻底堵死。
  useEffect(() => {
    if (currentToast !== null || toastQueue.length === 0) return;
    const [next, ...rest] = toastQueue;
    setCurrentToast(next);
    setToastQueue(rest);
  }, [currentToast, toastQueue]);

  // Toast 到点关闭：只依赖当前展示项，清空后由上面的 effect 取用下一条。
  useEffect(() => {
    if (currentToast === null) return;
    const timer = setTimeout(() => setCurrentToast(null), 3000);
    return () => clearTimeout(timer);
  }, [currentToast]);

  // Refresh session list from backend
  const refreshSessions = useCallback(async () => {
    try {
      const list = await fetchSessions();
      setSessions(list || []);
    } catch {
      // ignore
    }
  }, []);

  // Refresh model list from backend
  const refreshModels = useCallback(async () => {
    try {
      const resp = await fetchModels();
      setModels(resp.models || []);
      setActiveModel(resp.active || "");
    } catch {
      // ignore
    }
  }, []);

  // refreshWorkDir 拉取当前工作目录
  const refreshWorkDir = useCallback(async () => {
    try {
      const dir = await fetchWorkDir();
      setWorkDirState(dir);
    } catch {
      // ignore
    }
  }, []);

  // refreshPermission 拉取当前权限配置快照
  const refreshPermission = useCallback(async () => {
    try {
      const cfg = await fetchPermissionConfig();
      setPermissionConfig(cfg);
    } catch {
      // ignore
    }
  }, []);

  // refreshContextUsage 拉取上下文占用快照缓存（首屏与 SSE 重连后兜底）
  const refreshContextUsage = useCallback(async () => {
    try {
      const usage = await fetchContextUsage();
      setContextUsage(usage);
    } catch {
      // ignore
    }
  }, []);

  // refreshSkills 拉取已加载的技能目录（GET /api/skills），驱动 "/" 扩展框。
  // skill 属于可选能力：目录拉取失败时保持空列表即可，不打扰用户。
  const refreshSkills = useCallback(async () => {
    try {
      const list = await fetchSkills();
      setSkills(list || []);
    } catch {
      // ignore
    }
  }, []);

  // Start typewriter effect for a given assistant message (按 _id 定位)
  const startTypewriter = useCallback((fullText: string, msgId: number) => {
    // Clear any existing timer
    if (typewriterTimer.current) clearInterval(typewriterTimer.current);
    pendingText.current = fullText;
    currentIndex.current = 0;
    streamingMsgId.current = msgId;
    setAgentPhase("streaming");

    // 批处理：~16ms 一个 tick，每 tick 按视觉速度推进多个字符、只 setState 一次，
    // 避免逐字符更新带来的高频全量重渲染。
    const msPerChar = fullText.length > 1000 ? 5 : fullText.length > 500 ? 8 : 15;
    const perTick = Math.max(1, Math.round(16 / msPerChar));

    typewriterTimer.current = setInterval(() => {
      const text = pendingText.current;
      const next = Math.min(text.length, currentIndex.current + perTick);
      currentIndex.current = next;
      if (next >= text.length) {
        // Done streaming
        if (typewriterTimer.current) clearInterval(typewriterTimer.current);
        typewriterTimer.current = null;
        updateRunning((prev) => withAssistantContent(prev, msgId, text, false));
        streamingMsgId.current = -1;
        setAgentPhase("idle");
        return;
      }
      updateRunning((prev) => withAssistantContent(prev, msgId, text.slice(0, next), true));
    }, 16);
  }, [updateRunning, withAssistantContent]);

  // Handle incoming SSE events
  const handleSSEEvent = useCallback((evt: SSEEvent) => {
    const d = evt.data as Record<string, string>;

    if (evt.ch === "system") {
      const event = d.event;
      if (event === "ready") {
        setModel(d.model || "");
        showToast("会话已开始");
      } else if (event === "info") {
        showToast(d.message || "");
      } else if (event === "error") {
        showToast(`错误 [${d.scope}]：${d.message}`, "error");
      } else if (event === "compact") {
        const before = d.before_bytes || "?";
        const after = d.after_bytes || "?";
        showToast(`已压缩上下文：${before} → ${after} 字节`, "ok");
      } else if (event === "permission_ask") {
        setPermission({
          id: d.id,
          tool: d.tool,
          args: d.args,
          reason: d.reason,
        });
      } else if (event === "user_question") {
        // 结构化提问：options 以 JSON 字符串下发，解析失败时按无选项处理
        let options: string[] = [];
        try {
          options = typeof d.options === "string" ? JSON.parse(d.options) : [];
        } catch {
          options = [];
        }
        setQuestion({
          id: d.id,
          question: d.question,
          header: d.header,
          options: Array.isArray(options) ? options : [],
        });
      } else if (event === "session_end") {
        showToast("会话已结束");
      } else if (event === "session_renamed") {
        const id = d.id;
        const title = d.title;
        setSessions((prev) =>
          prev.map((s) => (s.id === id ? { ...s, title } : s))
        );
      } else if (event === "workdir_changed") {
        // 工作目录切换成功后由后端回推，更新本地显示
        setWorkDirState(d.path || "");
        showToast(`工作目录已切换：${d.path || ""}`, "ok");
      } else if (event === "context_usage") {
        // 上下文占用快照：后端每轮/压缩/清空后推送，驱动右下角指示器
        const usage = d.usage as unknown as ContextUsage | undefined;
        if (usage) setContextUsage(usage);
      } else if (event === "context_timeline") {
        // 上下文洞察头部快照：驱动洞察面板按 detailRev 增量刷新
        const head = (evt.data as Record<string, unknown>).head as ContextTimelineHead | undefined;
        if (head) setCtxHead(head);
      }
      return;
    }

    if (evt.ch === "phase") {
      if (d.state === "thinking") {
        // // AgentStatus 显示三点呼吸动画 + "思考中…"
        setAgentPhase("thinking");
        // 清空工具名（已不属于处理工具阶段）
        setCurrentToolName("");
      } else if (d.state === "memory") {
        // 回合生成已结束、同步记忆抽取进行中：显示“记忆更新中…”，busy 保持到 done 事件
        setAgentPhase("memory");
        setCurrentToolName("");
      }
      return;
    }

    if (evt.ch === "agent") {
      const type = d.type;
      if (type === "assistant") {
        // Finish any ongoing typewriter first
        finishTypewriter();
        const fullText = d.content;
        // 先构造好消息（含唯一 _id）再入队，然后单独启动打字机。
        // setState 的 updater 必须是纯函数：在里面调 genId() 或 setTimeout 属于副作用，
        // 一旦被重复执行（重渲染、未来的并发/重放）就会重复计时甚至写重复消息。
        const msgId = genId();
        const msg: ChatMessage = { _id: msgId, role: "assistant", content: "", streaming: true };
        updateRunning((prev) => [...prev, msg]);
        // 等这次更新渲染出来后再开始逐字播放
        setTimeout(() => startTypewriter(fullText, msgId), 0);
      } else if (type === "reasoning") {
        const msg: ChatMessage = { _id: genId(), role: "reasoning", content: d.content };
        updateRunning((prev) => [...prev, msg]);
        setAgentPhase("thinking");
      } else if (type === "tool_call") {
        finishTypewriter();
        const msg: ChatMessage = { _id: genId(), role: "tool_call", callId: d.id, name: d.name, args: d.args };
        updateRunning((prev) => [...prev, msg]);
        setAgentPhase("handling");
        setCurrentToolName(d.name || "");
      } else if (type === "tool_result") {
        updateRunning((prev) => {
          const updated = [...prev];
          // 优先按 call id 精确匹配（同名并行工具不会错配）；旧后端无 id 时回退按名。
          const rid = typeof d.id === "string" ? d.id : "";
          const isErr = (evt.data as Record<string, unknown>).is_error === true;
          for (let i = updated.length - 1; i >= 0; i--) {
            const m = updated[i];
            if (m.role !== "tool_call" || m.result !== undefined) continue;
            const hit = rid ? m.callId === rid : m.name === d.name;
            if (hit) {
              updated[i] = { ...m, result: d.content, isError: isErr };
              break;
            }
          }
          return updated;
        });
        // After tool result, back to thinking if still busy
        setAgentPhase("thinking");
        setCurrentToolName("");
      } else if (type === "sub_agent") {
        const msg: ChatMessage = { _id: genId(), role: "sub_agent", prompt: d.prompt };
        updateRunning((prev) => [...prev, msg]);
      } else if (type === "hook_blocked") {
        const msg: ChatMessage = { _id: genId(), role: "hook_blocked", tool: d.tool, reason: d.reason };
        updateRunning((prev) => [...prev, msg]);
      } else if (type === "todo_panel") {
        // 后端推送任务计划：items 为结构化条目数组，驱动顶部计划进度条。
        // items 为空数组时视为未生成计划，清空进度条（不渲染）。
        const rawItems = (evt.data.items as unknown) ?? null;
        const items = Array.isArray(rawItems) ? rawItems as TodoPlan["items"] : [];
        setTodoPlan(items.length > 0 ? { items } : null);
      } else if (type === "done") {
        finishTypewriter();
        busyRef.current = false;
        setBusy(false);
        setAgentPhase("idle");
        setCurrentToolName("");
        // 轮次计数归属到运行会话
        const sid = runningSessionId.current;
        if (sid) {
          setTurnCounts((prev) => ({ ...prev, [sid]: (prev[sid] ?? 0) + 1 }));
        }
        refreshSessions();
      }
    }
  }, [showToast, refreshSessions, finishTypewriter, startTypewriter, updateRunning]);

  // Connect SSE on mount + load sessions + load models + workdir + permission
  useEffect(() => {
    const disconnect = connectSSE("/api/events", handleSSEEvent, (connected) => {
      setConnected(connected);
      if (!connected) {
        droppedRef.current = true;
      } else if (droppedRef.current) {
        // 重连成功：重新对齐后端状态，弥补断线期间可能丢失的事件
        droppedRef.current = false;
        refreshSessions();
        refreshWorkDir();
        refreshPermission();
        refreshContextUsage();
      }
    });
    refreshSessions();
    refreshModels();
    refreshWorkDir();
    refreshPermission();
    refreshContextUsage();
    refreshSkills();
    return disconnect;
  }, [handleSSEEvent, refreshSessions, refreshModels, refreshWorkDir, refreshPermission, refreshContextUsage, refreshSkills]);

  // Send a chat message
  const handleSend = useCallback(
    async (message: string) => {
      // 没有选中会话时必须拦下：updateRunning 依赖 runningSessionId，空 id 会直接
      // 丢弃本轮所有事件，而后端仍会跑完一整轮（白烧 token），用户看到的是
      // "消息发出去了但界面毫无反应"。
      if (!currentSessionId) {
        showToast("请先新建或选择一个会话", "error");
        return;
      }
      // 后端同一时刻只跑一个回合：任何会话运行期间都不允许再次发起，避免串台与 409。
      if (busyRef.current) {
        showToast("智能体正在运行，请稍候…", "error");
        return;
      }
      // 标记运行会话：本轮所有 SSE 事件与打字机都写入该会话缓冲
      runningSessionId.current = currentSessionId;
      busyRef.current = true;
      setBusy(true);
      setAgentPhase("thinking");
      const msgId = genId();
      const userMsg: ChatMessage = { _id: msgId, role: "user", content: message };
      updateRunning((prev) => [...prev, userMsg]);
      // 确保后端活跃会话与当前所选一致（例如“别的会话运行中时切换过来”的场景），
      // 否则消息会落到上一次激活的会话上。activate 走 CmdCh，FIFO 保证先激活后对话。
      if (activatedIdRef.current !== currentSessionId) {
        try {
          await activateSession(currentSessionId);
          activatedIdRef.current = currentSessionId;
        } catch {
          /* 忽略：activate 失败时交由 sendChat 的错误处理兜底 */
        }
      }
      try {
        await sendChat(message);
      } catch (err) {
        busyRef.current = false;
        setBusy(false);
        setAgentPhase("idle");
        // 回滚乐观插入的用户消息：后端并未接收该消息
        updateRunning((prev) => prev.filter((m) => !(m.role === "user" && m._id === msgId)));
        showToast(`发送失败：${err}`, "error");
      }
    },
    [showToast, updateRunning, currentSessionId]
  );

  // handleSlashCommand 处理输入框提交上来的斜杠行。
  //
  // 首个 token 决定意图：
  //   · /clear、/compact、/exit 是 Web 模式真正接了后端分支的内置命令，就地执行；
  //   · 命中已加载技能名时，翻译成一条"先 load_skill 再干活"的普通对话消息发出去——
  //     技能正文不在上下文里，必须由模型主动调工具载入；
  //   · 其余一律提示未知命令，不静默丢弃用户输入。
  const handleSlashCommand = useCallback(
    async (cmd: string) => {
      const { head, name, rest } = parseSlashInput(cmd);
      // 这些命令在后端要等当前回合结束（REPL 单循环）才执行；运行中提交会造成前后端不一致
      // （例如 /clear 会立即清空本地缓冲，随后本轮剩余事件又写回）。故忙时直接拦下。
      if (busyRef.current && (head === "/clear" || head === "/compact" || head === "/exit")) {
        showToast("当前回合进行中，请稍后再试", "error");
        return;
      }
      try {
        if (head === "/context") {
          setShowContext(true);
          return;
        }
        if (head === "/clear") {
          await sendClear();
          const sid = currentSessionId;
          if (sid) {
            setBuffers((prev) => ({ ...prev, [sid]: [] }));
            setTurnCounts((prev) => ({ ...prev, [sid]: 0 }));
          }
          setTodoPlan(null);
          showToast("已清空历史", "ok");
          return;
        }
        if (head === "/compact") {
          await sendCompact();
          return;
        }
        if (head === "/exit") {
          await sendExit();
          showToast("会话正在结束…");
          return;
        }
        const skill = findSkill(skills, name);
        if (skill) {
          await handleSend(skillPrompt(skill, rest));
          return;
        }
        showToast(`未知命令：${head}`, "error");
      } catch (err) {
        showToast(`命令执行失败：${err}`, "error");
      }
    },
    [showToast, currentSessionId, skills, handleSend]
  );

  // Handle permission dialog response
  const handlePermissionResolve = useCallback(
    async (allow: boolean, reason: string) => {
      if (!permission) return;
      try {
        await sendPermission(permission.id, allow, reason);
        // 仅在成功后关闭弹窗：失败时保留弹窗供重试，否则后端 WaitForPermission 会永久阻塞。
        setPermission(null);
      } catch (err) {
        showToast(`权限响应失败：${err}`, "error");
      }
    },
    [permission, showToast]
  );

  // Handle question dialog answer
  const handleQuestionAnswer = useCallback(
    async (answer: string, cancelled: boolean) => {
      if (!question) return;
      try {
        await respondQuestion(question.id, answer, cancelled);
        // 仅在成功后关闭弹窗：失败时保留弹窗供重试，否则后端会永久等待该回答。
        setQuestion(null);
      } catch (err) {
        showToast(`回答提交失败：${err}`, "error");
      }
    },
    [question, showToast]
  );

  // ─── Session actions ───

  const handleNewSession = useCallback(async () => {
    try {
      const meta = await createSession();
      setCurrentSessionId(meta.id);
      setBuffers((prev) => ({ ...prev, [meta.id]: [] }));
      setTurnCounts((prev) => ({ ...prev, [meta.id]: 0 }));
      setTodoPlan(null);
      // 后端 new_session 命令会激活该会话；同步 ref 并让在途 worker 收敛到新目标
      activatedIdRef.current = meta.id;
      selectTarget.current = meta.id;
      historyLoadedRef.current.add(meta.id); // 空会话无需加载历史
      await refreshSessions();
    } catch (err) {
      showToast(`创建会话失败：${err}`, "error");
    }
  }, [refreshSessions, showToast]);

  // selectSession 串行化地切换会话：无缓存时先只读拉取历史重建缓冲，再请求后端激活；
  // 全程只处理“最新目标”，并发切换时丢弃过期结果，保证“最后请求的最后执行”，
  // 从而让后端活跃会话稳定落在用户最终选择的会话上。
  const selectSession = useCallback((id: string) => {
    selectTarget.current = id;
    setCurrentSessionId(id);
    // 计划不随会话历史持久化：切换后清空，待该会话下次调用 todo tool 时由后端重新推送。
    setTodoPlan(null);

    void (async () => {
      if (selecting.current) return; // 已有 worker 在跑，它会读取最新目标
      selecting.current = true;
      try {
        for (;;) {
          const target = selectTarget.current;
          if (!target) break;

          // 历史未重建过才拉取（GET 只读）。用 historyLoadedRef 判断，避免乐观首条消息阻断加载。
          if (!historyLoadedRef.current.has(target)) {
            try {
              const record = await loadSession(target);
              // 拉取期间目标可能已变化：仅当仍是最新目标时应用，避免写入过期会话
              if (selectTarget.current === target) {
                const rebuilt = reconstructMessages(record.messages, genId);
                setBuffers((prev) => {
                  const existing = prev[target];
                  // 已有乐观/实时消息时置于历史之后，避免丢失首条消息
                  const merged = existing && existing.length ? [...rebuilt, ...existing] : rebuilt;
                  return { ...prev, [target]: merged };
                });
                setTurnCounts((prev) => ({ ...prev, [target]: record.turn_count || 0 }));
                historyLoadedRef.current.add(target);
              }
            } catch (err) {
              if ((err as { status?: number }).status === 404) {
                // 未落盘的空会话：视为已加载（空），稍后 activate 按空会话处理
                historyLoadedRef.current.add(target);
              } else {
                showToast(`加载会话失败：${err}`, "error");
              }
            }
          }

          // 仍是最新目标且空闲时，确保后端活跃会话切换为该会话
          if (selectTarget.current === target && !busyRef.current) {
            try {
              await activateSession(target);
              activatedIdRef.current = target;
            } catch {
              /* 忽略：仅用于同步后端活跃会话 */
            }
          }

          if (selectTarget.current === target) break; // 处理完最新目标，收工
        }
      } finally {
        selecting.current = false;
      }
    })();
  }, [genId, showToast]);

  // handleSelectSession 供点击调用：选中当前会话是无操作，其余交给 selectSession。
  const handleSelectSession = useCallback((id: string) => {
    if (id === currentSessionId) return;
    selectSession(id);
  }, [currentSessionId, selectSession]);

  const handleDeleteSession = useCallback(async (id: string) => {
    if (!confirm("确定要删除这个会话吗？")) return;
    try {
      await deleteSession(id);
      // 清除该会话的前端缓存，避免残留
      setBuffers((prev) => { const n = { ...prev }; delete n[id]; return n; });
      setTurnCounts((prev) => { const n = { ...prev }; delete n[id]; return n; });
      if (id === currentSessionId) {
        // Refresh and select latest
        const list = await fetchSessions();
        setSessions(list || []);
        if (list.length > 0) {
          handleSelectSession(list[0].id);
        } else {
          handleNewSession();
        }
      } else {
        await refreshSessions();
      }
    } catch (err) {
      showToast(`删除失败：${err}`, "error");
    }
  }, [currentSessionId, refreshSessions, handleSelectSession, handleNewSession, showToast]);

  const handleRenameSession = useCallback(async (id: string, title: string) => {
    try {
      await renameSession(id, title);
      setSessions((prev) =>
        prev.map((s) => (s.id === id ? { ...s, title } : s))
      );
    } catch (err) {
      showToast(`重命名失败：${err}`, "error");
    }
  }, [showToast]);

  // 首屏自动选中第一个会话；统一走 selectSession，保证“加载历史 + 激活后端”一致。
  useEffect(() => {
    if (!currentSessionId && sessions.length > 0) {
      selectSession(sessions[0].id);
    }
  }, [sessions, currentSessionId, selectSession]);

  // ─── Model actions ───

  const handleModelSelect = useCallback(async (name: string) => {
    try {
      await selectModel(name);
      setActiveModel(name);
      setModel(name);
      showToast(`正在切换到模型"${name}"…`);
    } catch (err) {
      showToast(`切换模型失败：${err}`, "error");
    }
  }, [showToast]);

  const handleModelAdd = useCallback(async (preset: ModelPreset) => {
    try {
      await addModel(preset);
      await refreshModels();
      showToast(`已添加模型"${preset.name}"`, "ok");
    } catch (err) {
      showToast(`添加模型失败：${err}`, "error");
    }
  }, [refreshModels, showToast]);

  const handleModelEdit = useCallback(async (name: string, preset: ModelPreset) => {
    try {
      await updateModel(name, preset);
      await refreshModels();
      showToast(`已更新模型"${name}"`, "ok");
    } catch (err) {
      showToast(`编辑模型失败：${err}`, "error");
    }
  }, [refreshModels, showToast]);

  // handleWorkDirSave 提交工作目录切换请求。
  // 后端串行处理，成功/失败通过 SSE 的 workdir_changed / error 事件反馈。
  const handleWorkDirSave = useCallback(async (path: string) => {
    try {
      await setWorkDir(path);
      showToast("已提交工作目录切换请求…");
    } catch (err) {
      showToast(`切换工作目录失败：${err}`, "error");
    }
  }, [showToast]);

  // handlePermissionSave 运行时更新权限模式与规则，后端同步生效并返回最新快照。
  const handlePermissionSave = useCallback(async (cfg: {
    mode: PermissionMode;
    deny_rules: PermissionConfig["deny_rules"];
    allow_rules: PermissionConfig["allow_rules"];
  }) => {
    try {
      const updated = await updatePermissionConfig(cfg);
      setPermissionConfig(updated);
      showToast("权限配置已更新", "ok");
    } catch (err) {
      showToast(`更新权限配置失败：${err}`, "error");
    }
  }, [showToast]);

  // Handle stop button
  const handleStop = useCallback(async () => {
    try {
      await sendStop();
      finishTypewriter();
      busyRef.current = false;
      setBusy(false);
      setAgentPhase("idle");
      setCurrentToolName("");
      showToast("已停止生成");
    } catch (err) {
      showToast(`停止失败：${err}`, "error");
    }
  }, [finishTypewriter, showToast]);

  // handleCompact 主动触发一次完整上下文压缩；
  // 压缩结果与最新占用快照经 SSE 的 compact / context_usage 事件回推
  const handleCompact = useCallback(async () => {
    try {
      await sendCompact();
    } catch (err) {
      showToast(`压缩失败：${err}`, "error");
    }
  }, [showToast]);

  return (
    <div class="app-layout">
      <Sidebar
        sessions={sessions}
        currentId={currentSessionId}
        connected={connected}
        workDir={workDir}
        onSelect={handleSelectSession}
        onNew={handleNewSession}
        onDelete={handleDeleteSession}
        onRename={handleRenameSession}
      />
      <div class="app-main">
        <TodoPlanProgress plan={todoPlan} />
        <StatusBar
          status={{ messages, model, connected, busy: viewingRunning && busy, turnCount, pendingPermission: permission }}
          workDir={workDir}
        />
        <MessageList
          messages={messages}
          agentPhase={displayPhase}
          toolName={displayTool}
          onSuggestion={handleSend}
        />
        {currentToast && (
          <div class={`toast ${currentToast.tone === "ok" ? "toast--ok" : currentToast.tone === "error" ? "toast--error" : ""}`}>
            {currentToast.tone === "ok"
              ? <IconCheck size={14} />
              : currentToast.tone === "error"
                ? <IconAlert size={14} />
                : <IconSpark size={14} />}
            <span>{currentToast.text}</span>
          </div>
        )}
        {permission && (
          <PermissionDialog permission={permission} onResolve={handlePermissionResolve} />
        )}
        {question && (
          <QuestionDialog question={question} onAnswer={handleQuestionAnswer} />
        )}
        <Composer
          disabled={busy}
          busy={viewingRunning && busy}
          workDir={workDir}
          permissionMode={permissionConfig.mode}
          models={models}
          activeModel={activeModel}
          contextUsage={contextUsage}
          skills={skills}
          onSend={handleSend}
          onSlashCommand={handleSlashCommand}
          onStop={handleStop}
          onOpenWorkDir={() => setShowWorkDir(true)}
          onOpenPermission={() => setShowPermission(true)}
          onSelectModel={handleModelSelect}
          onAddModel={handleModelAdd}
          onEditModel={handleModelEdit}
          onCompact={handleCompact}
          onOpenContext={() => setShowContext(true)}
        />
        {showWorkDir && (
          <WorkDirPanel
            current={workDir}
            onSave={handleWorkDirSave}
            onClose={() => setShowWorkDir(false)}
          />
        )}
        {showPermission && (
          <PermissionPanel
            config={permissionConfig}
            onSave={handlePermissionSave}
            onClose={() => setShowPermission(false)}
          />
        )}
        {showContext && (
          <ContextPanel head={ctxHead} onClose={() => setShowContext(false)} />
        )}
      </div>
    </div>
  );
}
