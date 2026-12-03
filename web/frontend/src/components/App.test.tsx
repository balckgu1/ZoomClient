// @vitest-environment jsdom
//
// App 会话与运行态回归测试：通过模拟 API/SSE 驱动真实组件交互，
// 覆盖运行中删除、停止锁、空会话删除、历史重试和待决弹窗快照恢复。
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render } from "preact";
import { App } from "./App";
import * as api from "../lib/api";
import { connectSSE } from "../lib/sse";
import type { SSEHandler, StatusChangeHandler } from "../lib/sse";
import type {
  ContextTimelineHead,
  ContextUsage,
  RunStatus,
  SessionMeta,
  SessionRecord,
} from "../types";

vi.mock("../lib/sse", () => ({ connectSSE: vi.fn() }));

vi.mock("../lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/api")>();
  return {
    ...actual,
    sendChat: vi.fn(),
    sendClear: vi.fn(),
    sendCompact: vi.fn(),
    sendExit: vi.fn(),
    sendStop: vi.fn(),
    sendPermission: vi.fn(),
    respondQuestion: vi.fn(),
    fetchSessions: vi.fn(),
    createSession: vi.fn(),
    loadSession: vi.fn(),
    activateSession: vi.fn(),
    deleteSession: vi.fn(),
    renameSession: vi.fn(),
    fetchModels: vi.fn(),
    addModel: vi.fn(),
    selectModel: vi.fn(),
    updateModel: vi.fn(),
    fetchWorkDir: vi.fn(),
    setWorkDir: vi.fn(),
    fetchPermissionConfig: vi.fn(),
    updatePermissionConfig: vi.fn(),
    fetchContextUsage: vi.fn(),
    fetchContextTimeline: vi.fn(),
    fetchSkills: vi.fn(),
    fetchGitStatus: vi.fn(),
    fetchStatus: vi.fn(),
  };
});

const apiMock = vi.mocked(api);
const sseMock = vi.mocked(connectSSE);

let container: HTMLDivElement;
let onSSEEvent: SSEHandler | null = null;
let onSSEStatus: StatusChangeHandler | null = null;
let newSessionSeq = 0;

const EMPTY_USAGE: ContextUsage = {
  limit_bytes: 1000,
  total_bytes: 0,
  system_prompt_bytes: 0,
  skills_bytes: 0,
  skills_count: 0,
  tools_bytes: 0,
  messages_bytes: 0,
};

const EMPTY_HEAD: ContextTimelineHead = {
  limit_bytes: 1000,
  current: { system: 0, skills: 0, tools: 0, user: 0, inject: 0, assistant: 0, tool: 0, total: 0 },
  counts: { turns: 0, steps: 0, human_inputs: 0, compactions: 0, prunes: 0, injects: 0 },
  detail_rev: 0,
};

// makeSession 构造与后端列表结构一致的会话元数据。
function makeSession(id: string, title = id): SessionMeta {
  return {
    id,
    title,
    created_at: "2026-12-03T00:00:00Z",
    updated_at: "2026-12-03T00:00:00Z",
    turn_count: 0,
    workdir: "D:\\work",
  };
}

// makeRecord 构造可重建消息历史的完整会话记录。
function makeRecord(id: string, messages: SessionRecord["messages"] = []): SessionRecord {
  return { ...makeSession(id), model: "test-model", messages };
}

// makeStatus 构造运行态快照，并允许各测试覆盖指定字段。
function makeStatus(patch: Partial<RunStatus> = {}): RunStatus {
  return {
    model: "test-model",
    turn_count: 0,
    busy: false,
    processing: false,
    session_id: "runtime",
    record_id: "a",
    workdir: "D:\\work",
    permission_mode: "default",
    pending_permissions: [],
    pending_questions: [],
    ...patch,
  };
}

// mountApp 挂载真实 App，保留其全部状态副作用。
function mountApp() {
  render(<App />, container);
}

// findSession 按可见标题定位侧栏会话。
function findSession(title: string): HTMLElement | undefined {
  return Array.from(container.querySelectorAll<HTMLElement>(".sidebar__item"))
    .find((item) => item.querySelector(".sidebar__title")?.textContent === title);
}

// deleteButton 返回指定会话的删除按钮。
function deleteButton(title: string): HTMLButtonElement | null {
  return findSession(title)?.querySelector<HTMLButtonElement>(".sidebar__tool--danger") ?? null;
}

// createUnsavedSession 通过侧栏按钮创建一个尚未落盘的空会话。
async function createUnsavedSession(title: string) {
  container.querySelector<HTMLButtonElement>(".sidebar__nav-item--primary")!.click();
  await vi.waitFor(() => expect(findSession(title)).not.toBeUndefined());
}

// confirmDelete 通过应用内确认框删除指定会话。
async function confirmDelete(title: string) {
  deleteButton(title)!.click();
  await vi.waitFor(() => {
    expect(container.querySelector<HTMLButtonElement>(".panel-dialog .btn--danger")).not.toBeNull();
  });
  container.querySelector<HTMLButtonElement>(".panel-dialog .btn--danger")!.click();
}

// setDraft 模拟用户在输入板中起草消息。
function setDraft(text: string) {
  const input = container.querySelector<HTMLTextAreaElement>("#composer-input")!;
  input.value = text;
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

// pressEnter 模拟输入板上的 Enter 提交。
function pressEnter() {
  container.querySelector<HTMLTextAreaElement>("#composer-input")!
    .dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
}

// emitDone 模拟当前回合的 SSE 完成事件。
function emitDone() {
  onSSEEvent!({ ch: "agent", data: { type: "done" } });
}

// reconnect 模拟 SSE 断线并成功重连，驱动状态快照恢复。
function reconnect() {
  onSSEStatus!(false, 1);
  onSSEStatus!(true, 0);
}

// flush 等待 Preact 状态队列与短 Promise 链完成。
function flush() {
  return new Promise((resolve) => setTimeout(resolve, 30));
}

beforeEach(() => {
  vi.resetAllMocks();
  vi.stubGlobal("ResizeObserver", class {
    observe() {}
    unobserve() {}
    disconnect() {}
  });
  document.body.replaceChildren();
  container = document.createElement("div");
  document.body.appendChild(container);
  onSSEEvent = null;
  onSSEStatus = null;
  newSessionSeq = 0;

  sseMock.mockImplementation((_url, onEvent, onStatus) => {
    onSSEEvent = onEvent;
    onSSEStatus = onStatus ?? null;
    return vi.fn();
  });

  apiMock.fetchSessions.mockResolvedValue([]);
  apiMock.createSession.mockImplementation(async () => {
    newSessionSeq += 1;
    return makeSession(`new-${newSessionSeq}`, `空会话 ${newSessionSeq}`);
  });
  apiMock.loadSession.mockImplementation(async (id) => makeRecord(id));
  apiMock.activateSession.mockResolvedValue(undefined);
  apiMock.deleteSession.mockResolvedValue(undefined);
  apiMock.renameSession.mockResolvedValue(undefined);
  apiMock.fetchModels.mockResolvedValue({ models: [], active: "" });
  apiMock.addModel.mockResolvedValue(undefined);
  apiMock.selectModel.mockResolvedValue(undefined);
  apiMock.updateModel.mockResolvedValue(undefined);
  apiMock.fetchWorkDir.mockResolvedValue("D:\\work");
  apiMock.setWorkDir.mockResolvedValue(undefined);
  apiMock.fetchPermissionConfig.mockResolvedValue({
    mode: "default",
    interactive: false,
    deny_rules: [],
    allow_rules: [],
  });
  apiMock.updatePermissionConfig.mockImplementation(async (cfg) => ({ ...cfg, interactive: false }));
  apiMock.fetchContextUsage.mockResolvedValue(EMPTY_USAGE);
  apiMock.fetchContextTimeline.mockResolvedValue(EMPTY_HEAD);
  apiMock.fetchSkills.mockResolvedValue([]);
  apiMock.fetchGitStatus.mockResolvedValue({ is_repo: false, branch: "", files: [], added: 0, deleted: 0 });
  apiMock.fetchStatus.mockResolvedValue(makeStatus());
  apiMock.sendChat.mockResolvedValue(undefined);
  apiMock.sendClear.mockResolvedValue(undefined);
  apiMock.sendCompact.mockResolvedValue(undefined);
  apiMock.sendExit.mockResolvedValue(undefined);
  apiMock.sendStop.mockResolvedValue(undefined);
  apiMock.sendPermission.mockResolvedValue(undefined);
  apiMock.respondQuestion.mockResolvedValue(undefined);
});

afterEach(() => {
  render(null, container);
  container.remove();
  vi.unstubAllGlobals();
});

describe("App 会话与运行态回归", () => {
  it("运行期间只禁止删除运行会话，其它会话仍可删除", async () => {
    apiMock.fetchSessions.mockResolvedValue([makeSession("a", "运行会话"), makeSession("b", "空闲会话")]);
    apiMock.fetchStatus.mockResolvedValue(makeStatus({ busy: true, record_id: "a" }));
    mountApp();

    await vi.waitFor(() => expect(deleteButton("运行会话")?.disabled).toBe(true));
    expect(deleteButton("空闲会话")?.disabled).toBe(false);
    deleteButton("运行会话")!.click();
    expect(apiMock.deleteSession).not.toHaveBeenCalled();
    expect(container.querySelector(".panel-dialog")).toBeNull();
  });

  it("停止后保持发送锁，收到 done 才允许继续发送", async () => {
    apiMock.fetchSessions.mockResolvedValue([makeSession("a", "运行会话")]);
    apiMock.fetchStatus.mockResolvedValue(makeStatus({ busy: true, record_id: "a" }));
    mountApp();
    await vi.waitFor(() => expect(container.querySelector('button[aria-label="停止生成"]')).not.toBeNull());
    setDraft("下一步");

    container.querySelector<HTMLButtonElement>('button[aria-label="停止生成"]')!.click();
    await vi.waitFor(() => {
      const button = container.querySelector<HTMLButtonElement>('button[aria-label="正在停止"]');
      expect(button?.disabled).toBe(true);
    });
    pressEnter();
    expect(apiMock.sendChat).not.toHaveBeenCalled();

    emitDone();
    await vi.waitFor(() => {
      const button = container.querySelector<HTMLButtonElement>('button[aria-label="发送"]');
      expect(button?.disabled).toBe(false);
    });
    container.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click();
    await vi.waitFor(() => expect(apiMock.sendChat).toHaveBeenCalledWith("下一步"));
  });

  it("停止后状态快照确认空闲也会解除发送锁", async () => {
    apiMock.fetchSessions.mockResolvedValue([makeSession("a", "运行会话")]);
    apiMock.fetchStatus.mockReset();
    apiMock.fetchStatus
      .mockResolvedValueOnce(makeStatus({ busy: true, record_id: "a" }))
      .mockResolvedValue(makeStatus({ busy: false, processing: false, record_id: "a" }));
    mountApp();
    await vi.waitFor(() => expect(container.querySelector('button[aria-label="停止生成"]')).not.toBeNull());
    setDraft("下一步");
    container.querySelector<HTMLButtonElement>('button[aria-label="停止生成"]')!.click();
    await vi.waitFor(() => expect(container.querySelector('button[aria-label="正在停止"]')).not.toBeNull());

    reconnect();
    await vi.waitFor(() => {
      const button = container.querySelector<HTMLButtonElement>('button[aria-label="发送"]');
      expect(button?.disabled).toBe(false);
    });
  });

  it("停止请求失败时允许重试且不会提前解除运行锁", async () => {
    apiMock.fetchSessions.mockResolvedValue([makeSession("a", "运行会话")]);
    apiMock.fetchStatus.mockResolvedValue(makeStatus({ busy: true, record_id: "a" }));
    apiMock.sendStop.mockRejectedValueOnce(new Error("network")).mockResolvedValueOnce(undefined);
    mountApp();
    await vi.waitFor(() => expect(container.querySelector('button[aria-label="停止生成"]')).not.toBeNull());
    setDraft("下一步");

    container.querySelector<HTMLButtonElement>('button[aria-label="停止生成"]')!.click();
    // 初始按钮也满足可用条件，必须等待 reject 的 catch 分支真正执行后再重试。
    await vi.waitFor(() => expect(container.textContent).toContain("停止失败"));
    await vi.waitFor(() => {
      const button = container.querySelector<HTMLButtonElement>('button[aria-label="停止生成"]');
      expect(button?.disabled).toBe(false);
    });
    pressEnter();
    expect(apiMock.sendChat).not.toHaveBeenCalled();

    container.querySelector<HTMLButtonElement>('button[aria-label="停止生成"]')!.click();
    await vi.waitFor(() => expect(container.querySelector('button[aria-label="正在停止"]')).not.toBeNull());
    expect(apiMock.sendStop).toHaveBeenCalledTimes(2);
  });

  it("删除非当前空会话后不会被列表刷新重新合并", async () => {
    mountApp();
    await createUnsavedSession("空会话 1");
    await createUnsavedSession("空会话 2");

    await confirmDelete("空会话 1");
    await vi.waitFor(() => expect(findSession("空会话 1")).toBeUndefined());
    await flush();
    expect(apiMock.deleteSession).toHaveBeenCalledWith("new-1");
    expect(findSession("空会话 2")).not.toBeUndefined();
  });

  it("删除当前空会话时保留并选中其它本地空会话", async () => {
    mountApp();
    await createUnsavedSession("空会话 1");
    await createUnsavedSession("空会话 2");

    await confirmDelete("空会话 2");
    await vi.waitFor(() => {
      expect(findSession("空会话 1")?.classList.contains("is-active")).toBe(true);
    });
    expect(findSession("空会话 2")).toBeUndefined();
    expect(apiMock.createSession).toHaveBeenCalledTimes(2);
  });

  it("历史加载失败后再次点击当前会话会重试", async () => {
    apiMock.fetchSessions.mockResolvedValue([makeSession("a", "历史会话")]);
    apiMock.loadSession.mockReset();
    apiMock.loadSession
      .mockRejectedValueOnce(Object.assign(new Error("load failed"), { status: 500 }))
      .mockResolvedValueOnce(makeRecord("a", [{ role: "user", content: "重新加载成功" }]));
    mountApp();

    await vi.waitFor(() => expect(apiMock.loadSession).toHaveBeenCalledTimes(1));
    await vi.waitFor(() => expect(apiMock.activateSession).toHaveBeenCalledWith("a"));
    await flush();
    findSession("历史会话")!.click();

    await vi.waitFor(() => expect(apiMock.loadSession).toHaveBeenCalledTimes(2));
    await vi.waitFor(() => expect(container.textContent).toContain("重新加载成功"));
  });

  it("重连状态快照会清除已失效的权限和提问弹窗", async () => {
    apiMock.fetchSessions.mockResolvedValue([makeSession("a", "历史会话")]);
    apiMock.fetchStatus.mockReset();
    apiMock.fetchStatus
      .mockResolvedValueOnce(makeStatus({
        pending_permissions: [{ id: "p1", tool: "run_bash", args: "{}", reason: "需要执行命令" }],
      }))
      .mockResolvedValueOnce(makeStatus({
        pending_questions: [{ id: "q1", question: "请选择下一步", header: "等待回答", options: "[\"继续\"]" }],
      }))
      .mockResolvedValue(makeStatus());
    mountApp();

    await vi.waitFor(() => expect(container.querySelector(".permission-dialog")).not.toBeNull());
    reconnect();
    await vi.waitFor(() => expect(container.querySelector(".question-dialog")).not.toBeNull());
    expect(container.querySelector(".permission-dialog:not(.question-dialog)")).toBeNull();

    reconnect();
    await vi.waitFor(() => expect(container.querySelector(".question-dialog")).toBeNull());
    expect(container.querySelector(".permission-dialog")).toBeNull();
  });
});
