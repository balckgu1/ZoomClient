// src/lib/changes.test.ts
//
// extractFileOp / collectTurnChanges 的单元测试：
// 覆盖参数形态兼容、截断 args 回退、回合切分与失败调用排除。
import { describe, expect, it } from "vitest";
import type { ChatMessage } from "../types";
import { collectTurnChanges, extractFileOp } from "./changes";

describe("extractFileOp", () => {
  it("解析完整 JSON 字符串参数", () => {
    const op = extractFileOp("write_file", JSON.stringify({ filename: "a.py", content: "x\ny\n" }));
    expect(op).toEqual({ path: "a.py", lines: 2 });
  });

  it("兼容参数对象（历史重建形态）", () => {
    const op = extractFileOp("edit_file", { filename: "b.ts", content: "1\n2\n3" });
    expect(op).toEqual({ path: "b.ts", lines: 3 });
  });

  it("非写文件工具返回 null", () => {
    expect(extractFileOp("read_file", { filename: "a" })).toBeNull();
  });

  it("截断的非法 JSON 返回 null", () => {
    expect(extractFileOp("write_file", '{"filename":"a.py","content":"xxxx')).toBeNull();
  });

  it("缺 filename 返回 null", () => {
    expect(extractFileOp("write_file", { content: "x" })).toBeNull();
  });

  it("无 content 时行数为 0", () => {
    expect(extractFileOp("write_file", { filename: "a" })).toEqual({ path: "a", lines: 0 });
  });
});

// msg 构造助手：最小化工具卡字段
function tool(id: number, name: string, file?: { path: string; lines: number }, result?: string, isError?: boolean): ChatMessage {
  return { _id: id, role: "tool_call", name, args: "", file, result, isError };
}

describe("collectTurnChanges", () => {
  it("按 user 消息切分回合，各回合独立汇总", () => {
    const msgs: ChatMessage[] = [
      { _id: 1, role: "user", content: "t1" },
      tool(2, "write_file", { path: "a.py", lines: 2 }, "ok"),
      tool(3, "write_file", { path: "b.py", lines: 5 }, "ok"),
      { _id: 4, role: "assistant", content: "done" },
      { _id: 5, role: "user", content: "t2" },
      tool(6, "edit_file", { path: "a.py", lines: 9 }, "ok"),
    ];
    const cards = collectTurnChanges(msgs);
    expect(cards).toHaveLength(2);
    expect(cards[0].afterId).toBe(4);
    expect(cards[0].files.map((f) => f.path)).toEqual(["a.py", "b.py"]);
    expect(cards[1].afterId).toBe(6);
    expect(cards[1].files[0].kind).toBe("edit");
  });

  it("同一文件多次操作合并计数", () => {
    const msgs: ChatMessage[] = [
      { _id: 1, role: "user", content: "t1" },
      tool(2, "write_file", { path: "a.py", lines: 2 }, "ok"),
      tool(3, "edit_file", { path: "a.py", lines: 4 }, "ok"),
    ];
    const cards = collectTurnChanges(msgs);
    expect(cards[0].files).toHaveLength(1);
    expect(cards[0].files[0].ops).toBe(2);
    expect(cards[0].files[0].kind).toBe("edit");
    expect(cards[0].files[0].lines).toBe(4);
  });

  it("排除失败与在途调用", () => {
    const msgs: ChatMessage[] = [
      { _id: 1, role: "user", content: "t1" },
      tool(2, "write_file", { path: "a.py", lines: 2 }, "err", true),
      tool(3, "write_file", { path: "b.py", lines: 2 }),
    ];
    expect(collectTurnChanges(msgs)).toHaveLength(0);
  });

  it("无 file 字段时回退解析完整 args", () => {
    const msgs: ChatMessage[] = [
      { _id: 1, role: "user", content: "t1" },
      { _id: 2, role: "tool_call", name: "write_file", args: JSON.stringify({ filename: "c.py", content: "z" }), result: "ok" },
    ];
    const cards = collectTurnChanges(msgs);
    expect(cards[0].files[0].path).toBe("c.py");
  });

  it("无写操作的回合不产卡", () => {
    const msgs: ChatMessage[] = [
      { _id: 1, role: "user", content: "t1" },
      tool(2, "read_file", undefined, "ok"),
    ];
    expect(collectTurnChanges(msgs)).toHaveLength(0);
  });

  // 回归：实时 SSE 的 args 是 120 字符截断预览（必然解析失败），
  // 变更卡必须依赖事件附带的 file 摘要仍然产出
  it("截断 args + file 摘要（实时 SSE 形态）仍产卡", () => {
    const msgs: ChatMessage[] = [
      { _id: 1, role: "user", content: "t1" },
      {
        _id: 2, role: "tool_call", name: "write_file",
        args: '{"filename":"d.py","content":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa…',
        file: { path: "d.py", lines: 40 }, result: "ok",
      },
    ];
    const cards = collectTurnChanges(msgs);
    expect(cards).toHaveLength(1);
    expect(cards[0].files[0]).toMatchObject({ path: "d.py", lines: 40, kind: "write" });
  });
});