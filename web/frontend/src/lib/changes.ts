// src/lib/changes.ts
//
// 从消息流中按"回合"聚合文件变更：两条 user 消息之间为一个回合，
// 回合内成功完成的 write_file / edit_file 工具调用汇总成一张变更卡，
// 插在该回合最后一条消息之后（对应 ZCode 的 "N files changed" 汇总卡）。
import type { ChatMessage } from "../types";

// FileChange 单个文件在一个回合内的变更汇总。
export interface FileChange {
  path: string;
  // kind 取最后一次操作：write=整文件写入，edit=编辑
  kind: "write" | "edit";
  // ops 为该回合内对此文件的成功操作次数
  ops: number;
  // lines 为最后一次写入内容的行数（整文件写入语义，非 diff 行数）
  lines: number;
}

// TurnChanges 一个回合的变更汇总；afterId 标记卡片应插在哪条消息之后。
export interface TurnChanges {
  afterId: number;
  files: FileChange[];
}

// parseFileArgs 从工具调用参数中提取文件路径与写入内容行数。
// 兼容完整 JSON 字符串与参数对象（历史重建）两种形态；
// 解析失败时返回 null，该条调用不计入汇总（宁缺毋错）。
// 注意：实时 SSE 与历史重建的 args 都是截断预览，写文件类调用几乎必然解析失败；
// 实时流的可靠来源是 tool_call 事件附带的 file 字段（后端从完整参数提取）。
export function extractFileOp(
  name: string,
  args: string | Record<string, unknown> | undefined
): { path: string; lines: number } | null {
  if (name !== "write_file" && name !== "edit_file") return null;
  let obj: Record<string, unknown>;
  if (typeof args === "string") {
    try {
      obj = JSON.parse(args) as Record<string, unknown>;
    } catch {
      return null;
    }
  } else {
    obj = args ?? {};
  }
  const path = (obj.filename ?? obj.path ?? obj.file) as string | undefined;
  if (!path || typeof path !== "string") return null;
  const content = typeof obj.content === "string" ? obj.content : "";
  // 去掉一个尾换行再计数，避免 "a\nb\n" 被算成 3 行
  const lines = content ? content.replace(/\n$/, "").split("\n").length : 0;
  return { path, lines };
}

// collectTurnChanges 扫描消息流，产出每个含文件变更回合的汇总卡数据。
// 只统计已拿到成功结果的调用：在途/失败的调用不展示，避免虚报变更。
export function collectTurnChanges(messages: ChatMessage[]): TurnChanges[] {
  const result: TurnChanges[] = [];
  let files = new Map<string, FileChange>();
  let lastId = -1;

  const flush = () => {
    if (files.size > 0 && lastId >= 0) {
      result.push({ afterId: lastId, files: [...files.values()] });
    }
    files = new Map();
  };

  for (const msg of messages) {
    if (msg.role === "user") {
      // 新回合开始：先结算上一回合
      flush();
      lastId = msg._id;
      continue;
    }
    lastId = msg._id;
    if (msg.role !== "tool_call") continue;
    if (msg.result === undefined || msg.isError) continue;
    // 优先用事件附带/入库时提取的结构化摘要；缺失时回退解析 args（仅短参数可能命中）
    const parsed = msg.file ?? extractFileOp(msg.name, msg.args);
    if (!parsed) continue;
    const kind = msg.name === "write_file" ? "write" : "edit";
    const prev = files.get(parsed.path);
    files.set(parsed.path, {
      path: parsed.path,
      kind,
      ops: (prev?.ops ?? 0) + 1,
      lines: parsed.lines,
    });
  }
  flush();
  return result;
}