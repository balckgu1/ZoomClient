// API_BASE 默认为同源（浏览器版）。桌面壳（Wails）的 assetserver 会缓冲响应、
// 无法承载 SSE 无限流，故壳在 index.html 注入 __ZC_BACKEND__ 指向进程内后端，
// 前端据此直连后端 origin（CORS 已放行 wails.localhost）。
export const API_BASE: string =
  (window as unknown as { __ZC_BACKEND__?: string }).__ZC_BACKEND__ ?? "";

const BASE = API_BASE;

// 默认请求超时：后端挂起时不让界面永久等待（模型连通性测试单独放宽）。
const DEFAULT_TIMEOUT_MS = 15000;

// request 统一的写请求入口：非 2xx 时抛出后端 error 字段；带超时中断。
// 无 body 的 POST/PUT/PATCH 仍发 "{}"，与旧行为保持一致（部分 handler 会解码 body）。
async function request(
  method: "POST" | "PUT" | "PATCH" | "DELETE",
  path: string,
  body?: Record<string, unknown>,
  timeoutMs: number = DEFAULT_TIMEOUT_MS
): Promise<Response> {
  const hasBody = method !== "DELETE";
  const res = await fetch(`${BASE}${path}`, {
    method,
    headers: hasBody ? { "Content-Type": "application/json" } : undefined,
    body: hasBody ? JSON.stringify(body ?? {}) : undefined,
    signal: AbortSignal.timeout(timeoutMs),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({ error: res.statusText }));
    throw new Error(err.error || res.statusText);
  }
  return res;
}

// get 统一的只读请求入口：失败抛出带 HTTP 状态码的错误，
// 便于调用方区分 404（如未落盘空会话）与其它错误。
async function get(path: string, timeoutMs: number = DEFAULT_TIMEOUT_MS): Promise<Response> {
  const res = await fetch(`${BASE}${path}`, { signal: AbortSignal.timeout(timeoutMs) });
  if (!res.ok) {
    const e = new Error(res.statusText) as Error & { status?: number };
    e.status = res.status;
    throw e;
  }
  return res;
}

const post = (path: string, body?: Record<string, unknown>) => request("POST", path, body);
const del = (path: string) => request("DELETE", path);
const patch = (path: string, body: Record<string, unknown>) => request("PATCH", path, body);
const put = (path: string, body: Record<string, unknown>) => request("PUT", path, body);

export async function sendChat(message: string): Promise<void> {
  await post("/api/chat", { message });
}

export async function sendClear(): Promise<void> {
  await post("/api/clear");
}

export async function sendCompact(): Promise<void> {
  await post("/api/compact");
}

export async function sendExit(): Promise<void> {
  await post("/api/exit");
}

export async function sendStop(): Promise<void> {
  await post("/api/stop");
}

export async function sendPermission(
  id: string,
  allow: boolean,
  reason: string = ""
): Promise<void> {
  await post("/api/permission", { id, allow, reason });
}

// respondQuestion 回答 ask_user_question 的提问；cancelled=true 表示用户跳过
export async function respondQuestion(
  id: string,
  answer: string,
  cancelled: boolean = false
): Promise<void> {
  await post("/api/question", { id, answer, cancelled });
}

// ─── 运行态 API ───

import type { RunStatus } from "../types";

// fetchStatus 查询后端运行态快照（GET /api/status）：
// busy / 激活会话 / 待决授权与提问，供断线重连与页面重载后恢复前端状态。
export async function fetchStatus(): Promise<RunStatus> {
  const res = await get("/api/status");
  return res.json();
}

// ─── 上下文占用 API ───

import type { ContextUsage } from "../types";

// fetchContextUsage 查询最近一次上下文占用快照（GET /api/context-usage）
export async function fetchContextUsage(): Promise<ContextUsage> {
  const res = await get("/api/context-usage");
  return res.json();
}

// ─── 上下文洞察 API ───

import type { ContextTimelineHead, ContextTimelineDetail } from "../types";

// fetchContextTimeline 查询洞察头部快照（GET /api/context/timeline）
export async function fetchContextTimeline(): Promise<ContextTimelineHead> {
  const res = await get("/api/context/timeline");
  return res.json();
}

// fetchContextTimelineDetail 按需拉取洞察详情（GET /api/context/timeline/detail），
// 仅在 Context 面板打开时调用。空集合兜底为 []：旧版后端可能序列化为 null。
export async function fetchContextTimelineDetail(): Promise<ContextTimelineDetail> {
  const res = await get("/api/context/timeline/detail");
  const d = (await res.json()) as ContextTimelineDetail;
  d.requests ??= [];
  d.events ??= [];
  d.nodes ??= [];
  d.archive ??= [];
  d.headers ??= [];
  return d;
}

// ─── Session API ───

import type { SessionMeta, SessionRecord } from "../types";

export async function fetchSessions(): Promise<SessionMeta[]> {
  const res = await get("/api/sessions");
  return res.json();
}

export async function createSession(): Promise<SessionMeta> {
  const res = await post("/api/sessions");
  return res.json();
}

// loadSession 只读地拉取会话记录（GET 不再切换后端活跃会话）。
// 失败时抛出带 HTTP 状态码的错误，便于调用方区分 404（未落盘空会话）与其它错误。
export async function loadSession(id: string): Promise<SessionRecord> {
  const res = await get(`/api/sessions/${encodeURIComponent(id)}`);
  return res.json();
}

// activateSession 请求后端把活跃会话切换为指定 id（POST /api/sessions/{id}）。
// 后端以命令形式串行执行；未落盘的空会话也会被正确激活。
export async function activateSession(id: string): Promise<void> {
  await post(`/api/sessions/${encodeURIComponent(id)}`);
}

export async function deleteSession(id: string): Promise<void> {
  await del(`/api/sessions/${encodeURIComponent(id)}`);
}

export async function renameSession(id: string, title: string): Promise<void> {
  await patch(`/api/sessions/${encodeURIComponent(id)}`, { title });
}

// ─── Model API ───

import type { ModelPreset, ModelsResponse } from "../types";

export async function fetchModels(): Promise<ModelsResponse> {
  const res = await get("/api/models");
  return res.json();
}

export async function addModel(preset: ModelPreset): Promise<void> {
  await post("/api/models", preset as unknown as Record<string, unknown>);
}

export async function selectModel(name: string): Promise<void> {
  await post("/api/model/select", { name });
}

export async function deleteModel(name: string): Promise<void> {
  await del(`/api/models/${encodeURIComponent(name)}`);
}

// testModel 连通性测试要真实请求一次 LLM，超时放宽到 60s
export async function testModel(preset: ModelPreset): Promise<{ status: string; message: string }> {
  const res = await request("POST", "/api/models/test", preset as unknown as Record<string, unknown>, 60000);
  return res.json();
}

export async function updateModel(name: string, preset: ModelPreset): Promise<void> {
  await put(`/api/models/${encodeURIComponent(name)}`, preset as unknown as Record<string, unknown>);
}

// ─── 工作目录 API ───

import type { PermissionConfig, PermissionMode, PermissionRule } from "../types";

// fetchWorkDir 查询当前工作目录（GET /api/workdir）
export async function fetchWorkDir(): Promise<string> {
  const res = await get("/api/workdir");
  const data = await res.json();
  return (data.path as string) || "";
}

// setWorkDir 请求切换工作目录（POST /api/workdir）。
// 注意：后端将切换动作投递给 REPL 循环串行执行，本请求仅返回"已接受"，
// 真正的成功/失败结果通过 SSE 的 info/error 事件反馈，前端应据此刷新显示。
export async function setWorkDir(path: string): Promise<void> {
  await post("/api/workdir", { path });
}

// ─── Git 状态 API ───

import type { GitStatus } from "../types";

// fetchGitStatus 拉取当前工作目录的只读 git 快照（GET /api/git/status），
// 供工作台右侧上下文栏展示分支与变更。非 git 仓库时返回 is_repo=false。
export async function fetchGitStatus(): Promise<GitStatus> {
  const res = await get("/api/git/status");
  const data = (await res.json()) as GitStatus;
  data.files ??= [];
  return data;
}

// ─── 权限配置 API ───

// fetchPermissionConfig 查询当前权限配置（GET /api/permission/config）
export async function fetchPermissionConfig(): Promise<PermissionConfig> {
  const res = await get("/api/permission/config");
  return res.json();
}

// updatePermissionConfig 运行时更新权限模式与规则（PUT /api/permission/config），
// 后端同步生效并返回最新快照。
export async function updatePermissionConfig(cfg: {
  mode: PermissionMode;
  deny_rules: PermissionRule[];
  allow_rules: PermissionRule[];
}): Promise<PermissionConfig> {
  const res = await put("/api/permission/config", cfg as unknown as Record<string, unknown>);
  return res.json();
}

// ─── 技能目录 API ───

import type { SkillMeta } from "../types";

// fetchSkills 拉取全部已加载 skill 的元信息（GET /api/skills），供输入框 "/" 扩展框使用。
//
// 后端约定 skills 恒为数组，这里仍兜底一次 null：技能目录属于可选能力，
// 拉取失败或旧版二进制缺字段时退化为空列表，不应让整个输入框报错。
export async function fetchSkills(): Promise<SkillMeta[]> {
  const res = await get("/api/skills");
  const data = await res.json();
  return (data.skills as SkillMeta[]) || [];
}