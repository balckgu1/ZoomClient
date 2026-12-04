import { useState, useEffect, useCallback, useRef } from "preact/hooks";
import type {
  ChatMessage, PermissionAsk, SSEEvent, SessionMeta, ModelPreset,
  PermissionConfig, PermissionMode, ContextUsage, SkillMeta, TodoPlan,
  ContextTimelineHead, UserQuestion, GitStatus,
} from "../types";
import type { AgentPhase } from "./AgentStatus";
import { connectSSE } from "../lib/sse";
import { reconstructMessages } from "../lib/history";
import { extractFileOp } from "../lib/changes";
import { findSkill, parseSlashInput, skillPrompt } from "../lib/slash";
import {
  sendChat, sendClear, sendCompact, sendExit, sendStop, sendPermission, respondQuestion,
  fetchSessions, createSession, loadSession, activateSession, deleteSession, renameSession,
  fetchModels, addModel, selectModel, updateModel,
  fetchWorkDir, setWorkDir, fetchPermissionConfig, updatePermissionConfig,
  fetchContextUsage, fetchContextTimeline, fetchSkills, fetchGitStatus, fetchStatus, API_BASE,
} from "../lib/api";
import { StatusBar } from "./StatusBar";
import { MessageList } from "./MessageList";
import { Composer } from "./Composer";
import { PermissionDialog } from "./PermissionDialog";
import { QuestionDialog } from "./QuestionDialog";
import { ConfirmDialog } from "./ConfirmDialog";
import { WorkDirPanel } from "./WorkDirPanel";
import { PermissionPanel } from "./PermissionPanel";
import { Sidebar } from "./Sidebar";
import { ContextRail } from "./ContextRail";
import { SkillsPanel } from "./SkillsPanel";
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

// mergeSessionLists 合并磁盘会话与仅存在于前端的空会话，供列表刷新和删除后重建共用。
function mergeSessionLists(
  remote: SessionMeta[],
  previous: SessionMeta[],
  unsaved: ReadonlySet<string>
): SessionMeta[] {
  const merged = [...remote];
  const have = new Set(merged.map((s) => s.id));
  for (const s of previous) {
    if (unsaved.has(s.id) && !have.has(s.id)) {
      merged.unshift(s);
      have.add(s.id);
    }
  }
  return merged;
}

export function App() {
  // 按会话维护独立的消息缓冲区：切换会话只改变"显示哪个缓冲"，不丢弃任何会话的实时状态。
  // 这是修复"切走再切回后工具调用/思考态丢失"的核心——旧实现用单一全局 messages 数组，
  // 每次切换都从磁盘整体替换，既丢在途状态又对有损历史无法还原工具卡片。
  const [buffers, setBuffers] = useState<Record<string, ChatMessage[]>>({});
  const [turnCounts, setTurnCounts] = useState<Record<string, number>>({});
  const [connected, setConnected] = useState(false);
  const [busy, setBusy] = useState(false);
  // stopping 表示停止请求已受理但当前回合尚未结束；此时仍禁止发送新消息。
  const [stopping, setStopping] = useState(false);
  const stoppingRef = useRef(false);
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
  // historyLoads：各会话在途的历史加载 Promise。handleSend 先等它完成再追加乐观消息，
  // 避免后端已落盘该消息时"历史重建 + 乐观消息"合并出重复的首条用户气泡。
  const historyLoads = useRef<Map<string, Promise<void>>>(new Map());
  // historyFailedRef：历史加载失败的会话；即使已是当前会话，也允许再次点击触发重试。
  const historyFailedRef = useRef<Set<string>>(new Set());
  // unsavedNewRef：新建但尚未落盘的空会话 id 集合。后端 Save 跳过空会话，List 不返回它们，
  // 前端需保留这些条目，避免"新任务"后侧栏丢高亮。落盘（首轮保存）后从集合移除。
  const unsavedNewRef = useRef<Set<string>>(new Set());
  // droppedRef：SSE 是否经历过断线，用于在重连成功时重新对齐后端状态。
  const droppedRef = useRef(false);
  // Toast 队列：多条提示排队依次展示。
  // tone 决定图标与描边色——成功、失败、普通消息不该长成同一个样子。
  const [toastQueue, setToastQueue] = useState<ToastItem[]>([]);
  const [currentToast, setCurrentToast] = useState<ToastItem | null>(null);

  // skills 为后端已加载的技能目录，驱动输入框 "/" 扩展框的技能分区
  const [skills, setSkills] = useState<SkillMeta[]>([]);
  // showSkills 控制技能目录模态面板
  const [showSkills, setShowSkills] = useState(false);
  // skillsPrefill 从技能面板"使用"回填输入框的文本；seq 保证重复点击同一技能也生效
  const [skillsPrefill, setSkillsPrefill] = useState<{ text: string; seq: number } | null>(null);

  // 右侧上下文栏：git 快照 + 展开态（展开态持久化到 localStorage）。
  // 窄屏默认收起，避免首次打开时浮层遮住对话。
  const [git, setGit] = useState<GitStatus | null>(null);
  const [railOpen, setRailOpen] = useState<boolean>(() => {
    try {
      if (window.innerWidth <= 1180) return false;
      return localStorage.getItem("zc.rail") !== "0";
    } catch {
      return true;
    }
  });
  const [sidebarOpen, setSidebarOpen] = useState(false);

  // Esc 关闭窄屏导航抽屉。
  useEffect(() => {
    if (!sidebarOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setSidebarOpen(false);
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [sidebarOpen]);

  // 窄屏右栏以浮层呈现时，Esc 同样可以关闭。
  useEffect(() => {
    if (!railOpen || window.innerWidth > 1180) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setRailOpen(false);
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [railOpen]);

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
  // deleteTarget 为待删除确认的会话 id（null 表示无待确认删除）
  const [deleteTarget, setDeleteTarget] = useState<string | null>(null);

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

  // 打字机播放已下沉到 AssistantMessage 组件内部（本地 state 逐字揭示），
  // App 只在 assistant / tool_call / done / stop 时更新一次缓冲，
  // 不再持有定时器——既消除了"延迟启动与 finish 竞态"，也避免每 16ms 全树重渲染。

  // Message ID counter for stable React keys
  const nextMsgId = useRef(0);
  const genId = useCallback(() => { nextMsgId.current += 1; return nextMsgId.current; }, []);

  // 同步 buffersRef 镜像，供回调中读取最新缓冲而无需加入依赖
  useEffect(() => { buffersRef.current = buffers; }, [buffers]);

  // updateRunning 把一次消息变更应用到"运行会话"的缓冲区。
  // SSE 事件通过它写入，保证运行会话的内容不会串到当前正在查看的其它会话。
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

  // flushStreaming 立即结束运行会话中所有在播的打字机：
  // 把 streaming 标记置 false，AssistantMessage 收到后一次性展示全文。
  // 在 tool_call / done / stop 时调用，保证后续内容不会排在未播完的文本前面。
  const flushStreaming = useCallback(() => {
    updateRunning((prev) =>
      prev.some((m) => m.role === "assistant" && m.streaming)
        ? prev.map((m): ChatMessage => (m.role === "assistant" && m.streaming ? { ...m, streaming: false } : m))
        : prev
    );
  }, [updateRunning]);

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
      const remote = list || [];
      // 已落盘的会话从"未落盘新会话"集合移除
      const have = new Set(remote.map((s) => s.id));
      unsavedNewRef.current.forEach((id) => {
        if (have.has(id)) unsavedNewRef.current.delete(id);
      });
      // 保留尚未落盘的新会话条目，避免后端列表刷新后侧栏丢高亮
      setSessions((prev) => mergeSessionLists(remote, prev, unsavedNewRef.current));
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

  // refreshCtxHead 拉取上下文洞察头部快照。与 refreshContextUsage 一样属于
  // "会话级"状态：切换/激活会话后必须重拉，否则右栏与洞察面板会残留上一会话的数据。
  const refreshCtxHead = useCallback(async () => {
    try {
      setCtxHead(await fetchContextTimeline());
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

  // refreshGit 拉取工作目录的只读 git 快照，驱动右侧上下文栏。
  // 非仓库/后端未就绪时保持 null，右栏渲染对应空态。
  const refreshGit = useCallback(async () => {
    try {
      setGit(await fetchGitStatus());
    } catch {
      // ignore
    }
  }, []);

  // recoverRunState 以后端 /api/status 为准对齐运行态。
  // SSE 广播在订阅缓冲满时非阻塞丢弃：done 丢失会让前端永久卡 busy，
  // permission_ask / user_question 丢失会让后端永久等待一个前端从未看到的弹窗。
  // 首屏、重连与 busy 看门狗都调用本函数兜底恢复。
  //
  // busy 只覆盖回合运行期；activate/new/clear/compact 的阻塞记忆抽取期间 busy=false
  // 但 processing=true。仅当两者都为空时才判定"后端真空闲"并解锁，
  // 否则会把"卡在命令里"误判为"任务已结束"（bug：输入后任务直接结束）。
  const recoverRunState = useCallback(async () => {
    try {
      const st = await fetchStatus();
      const rid = st.record_id || "";
      if (st.busy && rid) {
        // 页面重载/断线期间回合仍在跑：恢复运行会话标记，让后续事件有处可写
        runningSessionId.current = rid;
        busyRef.current = true;
        setBusy(true);
        setAgentPhase("thinking");
      } else if (!st.busy && !st.processing && (busyRef.current || stoppingRef.current)) {
        // 后端空闲且无排队处理：done 事件被丢了，按后端事实解锁
        busyRef.current = false;
        setBusy(false);
        stoppingRef.current = false;
        setStopping(false);
        setAgentPhase("idle");
        setCurrentToolName("");
      } else if ((st.busy || st.processing) && busyRef.current) {
        // 后端仍在处理（如切换/新建会话的同步记忆抽取），保持忙碌指示，不误判结束
        setAgentPhase("thinking");
      }
      // 状态接口是完整快照：待决项已消失时必须清空本地弹窗，
      // 否则断线期间被其它客户端处理的授权/提问会永久残留。
      const perm = st.pending_permissions?.[0];
      setPermission(perm
        ? { id: perm.id, tool: perm.tool, args: perm.args, reason: perm.reason }
        : null);
      const q = st.pending_questions?.[0];
      if (q) {
        let options: string[] = [];
        try {
          options = JSON.parse(q.options);
        } catch {
          options = [];
        }
        setQuestion({
          id: q.id, question: q.question, header: q.header,
          options: Array.isArray(options) ? options : [],
        });
      } else {
        setQuestion(null);
      }
    } catch {
      // 后端不可达时保持现状，交由 SSE 重连流程处理
    }
  }, []);

  // busy 看门狗：运行期间每 10s 对一次后端状态，
  // 即使 SSE 连着但 done 被丢弃，也能在有限时间内解锁而不是永久卡死。
  useEffect(() => {
    if (!busy) return;
    const timer = setInterval(() => { void recoverRunState(); }, 10000);
    return () => clearInterval(timer);
  }, [busy, recoverRunState]);

  // toggleRail 切换右栏并持久化偏好
  const toggleRail = useCallback(() => {
    setRailOpen((open) => {
      const next = !open;
      try { localStorage.setItem("zc.rail", next ? "1" : "0"); } catch { /* ignore */ }
      return next;
    });
  }, []);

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
        refreshGit();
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
        // 先结束上一条在播的打字机，再一次性入队全文。
        // 逐字播放由 AssistantMessage 组件本地完成，App 不再持有定时器，
        // 事件密集到达（如重连回放）时也不会出现"空气泡/播放在 done 之后"的竞态。
        flushStreaming();
        const msg: ChatMessage = {
          _id: genId(), role: "assistant", content: d.content, streaming: true,
        };
        updateRunning((prev) => [...prev, msg]);
        setAgentPhase("streaming");
      } else if (type === "reasoning") {
        const msg: ChatMessage = { _id: genId(), role: "reasoning", content: d.content };
        updateRunning((prev) => [...prev, msg]);
        setAgentPhase("thinking");
      } else if (type === "tool_call") {
        flushStreaming();
        // 文件摘要由后端从完整参数提取后随事件附带（args 是 120 字符截断预览，
        // 写文件类参数必然超长、无法解析）；旧后端无 file 字段时回退尝试解析 args。
        const rawFile = (evt.data as Record<string, unknown>).file as
          | { path?: unknown; lines?: unknown } | undefined;
        const file = rawFile && typeof rawFile.path === "string"
          ? { path: rawFile.path, lines: typeof rawFile.lines === "number" ? rawFile.lines : 0 }
          : extractFileOp(d.name, d.args) ?? undefined;
        const msg: ChatMessage = {
          _id: genId(), role: "tool_call", callId: d.id, name: d.name, args: d.args, file,
        };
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
        flushStreaming();
        busyRef.current = false;
        setBusy(false);
        stoppingRef.current = false;
        setStopping(false);
        setAgentPhase("idle");
        setCurrentToolName("");
        // 轮次计数归属到运行会话
        const sid = runningSessionId.current;
        if (sid) {
          setTurnCounts((prev) => ({ ...prev, [sid]: (prev[sid] ?? 0) + 1 }));
        }
        refreshSessions();
        // 回合结束后刷新 git 快照：本轮的文件写入应反映到右栏变更列表
        refreshGit();
      }
    }
  }, [showToast, refreshSessions, refreshGit, flushStreaming, updateRunning]);

  // Connect SSE on mount + load sessions + load models + workdir + permission
  useEffect(() => {
    const disconnect = connectSSE(API_BASE + "/api/events", handleSSEEvent, (connected) => {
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
        refreshCtxHead();
        refreshGit();
        void recoverRunState();
      }
    });
    refreshSessions();
    refreshModels();
    refreshWorkDir();
    refreshPermission();
    refreshContextUsage();
    refreshCtxHead();
    refreshSkills();
    refreshGit();
    void recoverRunState();
    return disconnect;
  }, [handleSSEEvent, refreshSessions, refreshModels, refreshWorkDir, refreshPermission, refreshContextUsage, refreshCtxHead, refreshSkills, refreshGit, recoverRunState]);

  // Send a chat message.
  // 返回是否真正提交成功：Composer 据此决定清空还是保留草稿（拒发/失败不丢输入）。
  const handleSend = useCallback(
    async (message: string): Promise<boolean> => {
      // 没有选中会话时必须拦下：updateRunning 依赖 runningSessionId，空 id 会直接
      // 丢弃本轮所有事件，而后端仍会跑完一整轮（白烧 token），用户看到的是
      // "消息发出去了但界面毫无反应"。
      if (!currentSessionId) {
        showToast("请先新建或选择一个会话", "error");
        return false;
      }
      // 后端同一时刻只跑一个回合：任何会话运行期间都不允许再次发起，避免串台与 409。
      if (busyRef.current) {
        showToast("智能体正在运行，请稍候…", "error");
        return false;
      }
      // 标记运行会话：本轮所有 SSE 事件都写入该会话缓冲
      runningSessionId.current = currentSessionId;
      busyRef.current = true;
      setBusy(true);
      setAgentPhase("thinking");
      // 先等该会话在途的历史加载完成，再追加乐观消息，避免合并出重复首条
      const pendingLoad = historyLoads.current.get(currentSessionId);
      if (pendingLoad) await pendingLoad;
      const msgId = genId();
      const userMsg: ChatMessage = { _id: msgId, role: "user", content: message };
      updateRunning((prev) => [...prev, userMsg]);
      // 确保后端活跃会话与当前所选一致（例如“别的会话运行中时切换过来”的场景），
      // 否则消息会落到上一次激活的会话上。activate 走 CmdCh，FIFO 保证先激活后对话。
      if (activatedIdRef.current !== currentSessionId) {
        try {
          await activateSession(currentSessionId);
          activatedIdRef.current = currentSessionId;
          refreshContextUsage();
          refreshCtxHead();
        } catch {
          /* 忽略：activate 失败时交由 sendChat 的错误处理兜底 */
        }
      }
      try {
        await sendChat(message);
        return true;
      } catch (err) {
        busyRef.current = false;
        setBusy(false);
        setAgentPhase("idle");
        // 回滚乐观插入的用户消息：后端并未接收该消息
        updateRunning((prev) => prev.filter((m) => !(m.role === "user" && m._id === msgId)));
        showToast(`发送失败：${err}`, "error");
        return false;
      }
    },
    [showToast, updateRunning, currentSessionId, refreshContextUsage, refreshCtxHead]
  );

  // handleSlashCommand 处理输入框提交上来的斜杠行。
  //
  // 首个 token 决定意图：
  //   · /clear、/compact、/exit 是 Web 模式真正接了后端分支的内置命令，就地执行；
  //   · 命中已加载技能名时，翻译成一条"先 load_skill 再干活"的普通对话消息发出去——
  //     技能正文不在上下文里，必须由模型主动调工具载入；
  //   · 其余一律提示未知命令，不静默丢弃用户输入。
  const handleSlashCommand = useCallback(
    async (cmd: string): Promise<boolean> => {
      const { head, name, rest } = parseSlashInput(cmd);
      // 这些命令在后端要等当前回合结束（REPL 单循环）才执行；运行中提交会造成前后端不一致
      // （例如 /clear 会立即清空本地缓冲，随后本轮剩余事件又写回）。故忙时直接拦下。
      if (busyRef.current && (head === "/clear" || head === "/compact" || head === "/exit")) {
        showToast("当前回合进行中，请稍后再试", "error");
        return false;
      }
      try {
        if (head === "/context") {
          setShowContext(true);
          return true;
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
          return true;
        }
        if (head === "/compact") {
          await sendCompact();
          return true;
        }
        if (head === "/exit") {
          await sendExit();
          showToast("会话正在结束…");
          return true;
        }
        const skill = findSkill(skills, name);
        if (skill) {
          return await handleSend(skillPrompt(skill, rest));
        }
        showToast(`未知命令：${head}`, "error");
        return false;
      } catch (err) {
        showToast(`命令执行失败：${err}`, "error");
        return false;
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
      // 空会话不落盘、后端列表暂不含：先乐观插入并标记，refreshSessions 据此保留
      unsavedNewRef.current.add(meta.id);
      setSessions((prev) => [meta, ...prev]);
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

  // Ctrl/Cmd+N 新建任务（与侧栏快捷键提示一致）。
  // 浏览器可能保留该组合键，桌面 WebView 内可正常拦截。
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && e.key.toLowerCase() === "n") {
        e.preventDefault();
        void handleNewSession();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [handleNewSession]);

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
          // 加载 Promise 登记到 historyLoads：handleSend 会先等它完成再追加乐观消息，
          // 防止后端已落盘该消息时合并出重复的首条用户气泡。
          if (!historyLoadedRef.current.has(target)) {
            historyFailedRef.current.delete(target);
            const load = (async () => {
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
                  historyFailedRef.current.add(target);
                  showToast(`加载会话失败：${err}`, "error");
                }
              }
            })();
            historyLoads.current.set(target, load);
            await load;
            historyLoads.current.delete(target);
          }

          // 仍是最新目标且空闲时，确保后端活跃会话切换为该会话
          if (selectTarget.current === target && !busyRef.current) {
            try {
              await activateSession(target);
              activatedIdRef.current = target;
              // 会话级状态随激活重拉，避免占用仪表/洞察面板残留上一会话数据
              refreshContextUsage();
              refreshCtxHead();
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
  }, [genId, showToast, refreshContextUsage, refreshCtxHead]);

  // handleSelectSession 供点击调用：选中当前会话是无操作，其余交给 selectSession。
  const handleSelectSession = useCallback((id: string) => {
    if (id === currentSessionId && !historyFailedRef.current.has(id)) return;
    selectSession(id);
  }, [currentSessionId, selectSession]);

  // handleDeleteSession 打开应用内确认弹窗（WebView2 下原生 confirm 不稳定）。
  // 真正删除在 confirmDeleteSession 中执行，保证可取消、可防连点。
  const handleDeleteSession = useCallback((id: string) => {
    if (busyRef.current && runningSessionId.current === id) {
      showToast("运行中的会话不可删除，请等待回合结束", "error");
      return;
    }
    setDeleteTarget(id);
  }, [showToast]);

  const confirmDeleteSession = useCallback(async () => {
    const id = deleteTarget;
    setDeleteTarget(null);
    if (!id) return;
    // 弹窗打开后回合可能已由其它客户端启动，确认时必须再次校验运行态。
    if (busyRef.current && runningSessionId.current === id) {
      showToast("运行中的会话不可删除，请等待回合结束", "error");
      return;
    }
    try {
      await deleteSession(id);
      // 空会话可能只存在于前端，删除后必须同步移除，否则下次刷新会将其重新合并。
      unsavedNewRef.current.delete(id);
      setSessions((prev) => prev.filter((s) => s.id !== id));
      // 清除该会话的前端缓存，避免残留
      setBuffers((prev) => { const n = { ...prev }; delete n[id]; return n; });
      setTurnCounts((prev) => { const n = { ...prev }; delete n[id]; return n; });
      if (id === currentSessionId) {
        const list = await fetchSessions();
        const remote = list || [];
        const remaining = mergeSessionLists(
          remote,
          sessions.filter((s) => s.id !== id),
          unsavedNewRef.current
        );
        setSessions((prev) => mergeSessionLists(
          remote,
          prev.filter((s) => s.id !== id),
          unsavedNewRef.current
        ));
        if (remaining.length > 0) {
          handleSelectSession(remaining[0].id);
        } else {
          handleNewSession();
        }
      } else {
        await refreshSessions();
      }
    } catch (err) {
      showToast(`删除失败：${err}`, "error");
    }
  }, [deleteTarget, currentSessionId, sessions, refreshSessions, handleSelectSession, handleNewSession, showToast]);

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

  // 首屏自动选中会话：优先选运行中的会话（重载后能直接看到在途内容），
  // 否则选第一个；统一走 selectSession，保证“加载历史 + 激活后端”一致。
  useEffect(() => {
    if (!currentSessionId && sessions.length > 0) {
      const rid = runningSessionId.current;
      const target = rid && sessions.some((s) => s.id === rid) ? rid : sessions[0].id;
      selectSession(target);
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
  // 回合进行中时切换会排在当前回合之后，明确告知用户"回合结束后生效"，避免误以为切换失败。
  const handleWorkDirSave = useCallback(async (path: string) => {
    try {
      await setWorkDir(path);
      if (busyRef.current) {
        showToast("已提交，当前回合结束后生效…");
      } else {
        showToast("已提交工作目录切换请求…");
      }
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
      // 向上抛出：面板据此保留打开状态与用户的编辑内容，不能假装保存成功
      throw err;
    }
  }, [showToast]);

  // 停止请求仅表示后端已收到信号；回合在下一个安全点退出后才算真正结束。
  // 等待 done / 状态快照期间保持 busy，避免用户立即重发触发 409 或跨回合状态竞态。
  const handleStop = useCallback(async () => {
    if (stoppingRef.current) return;
    stoppingRef.current = true;
    setStopping(true);
    try {
      await sendStop();
      flushStreaming();
      showToast("正在停止生成…");
    } catch (err) {
      stoppingRef.current = false;
      setStopping(false);
      showToast(`停止失败：${err}`, "error");
    }
  }, [flushStreaming, showToast]);

  // handleCompact 主动触发一次完整上下文压缩；
  // 压缩结果与最新占用快照经 SSE 的 compact / context_usage 事件回推
  const handleCompact = useCallback(async () => {
    try {
      await sendCompact();
    } catch (err) {
      showToast(`压缩失败：${err}`, "error");
    }
  }, [showToast]);

  // 当前会话标题：顶栏与右栏"目标"共用
  const currentTitle = sessions.find((s) => s.id === currentSessionId)?.title ?? "";

  return (
    <div class="app-layout">
      <Sidebar
        sessions={sessions}
        currentId={currentSessionId}
        runningId={busy ? runningSessionId.current : ""}
        connected={connected}
        workDir={workDir}
        open={sidebarOpen}
        onClose={() => setSidebarOpen(false)}
        onSelect={(id) => {
          setSidebarOpen(false);
          handleSelectSession(id);
        }}
        onNew={() => {
          setSidebarOpen(false);
          handleNewSession();
        }}
        onDelete={handleDeleteSession}
        onRename={handleRenameSession}
        onOpenWorkDir={() => {
          setSidebarOpen(false);
          setShowWorkDir(true);
        }}
        onOpenSkills={() => {
          setSidebarOpen(false);
          setShowSkills(true);
        }}
      />
      {sidebarOpen && (
        <button
          class="sidebar-scrim"
          aria-label="关闭导航"
          onClick={() => setSidebarOpen(false)}
        />
      )}
      <div class="app-main">
        <StatusBar
          status={{ messages, model, connected, busy: viewingRunning && busy, turnCount, pendingPermission: permission }}
          workDir={workDir}
          title={currentTitle}
          branch={git?.is_repo ? git.branch : ""}
          railOpen={railOpen}
          onToggleRail={toggleRail}
          sidebarOpen={sidebarOpen}
          onToggleSidebar={() => setSidebarOpen((value) => !value)}
        />
        <div class="workbench">
          <div class="workspace">
            <TodoPlanProgress plan={todoPlan} />
            <MessageList
              messages={messages}
              agentPhase={displayPhase}
              toolName={displayTool}
              sessionId={currentSessionId}
              onSuggestion={handleSend}
            />
            <Composer
              disabled={busy}
              busy={viewingRunning && busy}
              stopping={viewingRunning && stopping}
              workDir={workDir}
              permissionMode={permissionConfig.mode}
              models={models}
              activeModel={activeModel}
              contextUsage={contextUsage}
              skills={skills}
              prefill={skillsPrefill}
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
          </div>
          {railOpen && (
            <ContextRail
              git={git}
              plan={todoPlan}
              title={currentTitle}
              turnCount={turnCount}
              model={model || activeModel}
              workDir={workDir}
              onRefreshGit={refreshGit}
            />
          )}
        </div>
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
        {deleteTarget && (
          <ConfirmDialog
            title="删除会话"
            body="确定要删除这个会话吗？该操作不可撤销，会话历史将被永久移除。"
            confirmLabel="删除"
            danger
            onConfirm={confirmDeleteSession}
            onCancel={() => setDeleteTarget(null)}
          />
        )}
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
        {showSkills && (
          <SkillsPanel
            skills={skills}
            onClose={() => setShowSkills(false)}
            onUse={(name) => setSkillsPrefill((p) => ({ text: `/${name} `, seq: (p?.seq ?? 0) + 1 }))}
          />
        )}
      </div>
    </div>
  );
}
