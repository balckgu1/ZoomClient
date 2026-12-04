import type { SSEEvent } from "../types";

export type SSEHandler = (event: SSEEvent) => void;
export type StatusChangeHandler = (connected: boolean, retryCount?: number) => void;
export type DisconnectFn = () => void;

// 看门狗阈值：后端每 15s 推一次心跳，45s 无任何消息即判定连接已死。
// WebView2 休眠/恢复后可能出现半开连接——TCP 已断但 EventSource 不触发 onerror，
// 只有主动探测才能发现，否则界面会永远停留在"已连接"的假象里。
const WATCHDOG_TIMEOUT_MS = 45000;
const WATCHDOG_INTERVAL_MS = 5000;

/**
 * Connect to the SSE endpoint and invoke handler for each event.
 * Auto-reconnects with exponential backoff on disconnect.
 * Distinguishes initial connection failure from mid-session disconnect.
 */
export function connectSSE(
  url: string,
  onEvent: SSEHandler,
  onStatusChange?: StatusChangeHandler
): DisconnectFn {
  let es: EventSource | null = null;
  let retryDelay = 1000;
  let retryCount = 0;
  let stopped = false;
  let hasConnected = false;
  let lastMessageAt = Date.now();
  let watchdog: ReturnType<typeof setInterval> | null = null;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;

  function stopWatchdog() {
    if (watchdog) {
      clearInterval(watchdog);
      watchdog = null;
    }
  }

  function scheduleReconnect() {
    if (stopped) return;
    reconnectTimer = setTimeout(connect, retryDelay);
    retryDelay = Math.min(retryDelay * 2, 10000);
  }

  function connect() {
    if (stopped) return;
    es = new EventSource(url);
    lastMessageAt = Date.now();

    es.onopen = () => {
      retryDelay = 1000; // reset on successful connection
      retryCount = 0;
      hasConnected = true;
      onStatusChange?.(true, 0);
    };

    es.onmessage = (e) => {
      lastMessageAt = Date.now();
      try {
        const evt: SSEEvent = JSON.parse(e.data);
        onEvent(evt);
      } catch {
        console.warn("SSE parse error:", e.data);
      }
    };

    es.onerror = () => {
      retryCount += 1;
      // 用“是否曾成功连接”判断断线性质，比 readyState 更可靠（瞬时错误时 readyState 多为 CONNECTING）
      const wasConnected = hasConnected;
      es?.close();
      stopWatchdog();

      if (wasConnected) {
        console.warn(`SSE disconnected (retry #${retryCount}), reconnecting in ${retryDelay}ms...`);
      } else {
        console.warn(`SSE connection failed (attempt #${retryCount}), retrying in ${retryDelay}ms...`);
      }

      onStatusChange?.(false, retryCount);
      scheduleReconnect();
    };

    // 看门狗：超时未收到任何消息（含心跳）时强制重连
    stopWatchdog();
    watchdog = setInterval(() => {
      if (stopped || !es) return;
      if (Date.now() - lastMessageAt > WATCHDOG_TIMEOUT_MS) {
        console.warn("SSE watchdog: no message for 45s, forcing reconnect");
        es.close();
        stopWatchdog();
        retryCount += 1;
        onStatusChange?.(false, retryCount);
        scheduleReconnect();
      }
    }, WATCHDOG_INTERVAL_MS);
  }

  connect();

  return () => {
    stopped = true;
    stopWatchdog();
    if (reconnectTimer) clearTimeout(reconnectTimer);
    es?.close();
  };
}