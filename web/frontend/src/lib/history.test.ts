// src/lib/history.test.ts
//
// reconstructMessages / previewArgs / contentToStr 的单元测试：
// 覆盖工具卡重建、按 id 回填结果、回退匹配、空 content 轮次与截断口径。
import { describe, expect, it } from "vitest";
import type { PersistedMessage } from "../types";
import { contentToStr, previewArgs, reconstructMessages } from "./history";

// 递增 id 生成器，模拟 App 的 genId
function makeGenId() {
  let n = 0;
  return () => ++n;
}

describe("contentToStr", () => {
  it("字符串原样返回", () => {
    expect(contentToStr("abc")).toBe("abc");
  });
  it("null/undefined 返回空串", () => {
    expect(contentToStr(null)).toBe("");
    expect(contentToStr(undefined)).toBe("");
  });
  it("数组序列化为 JSON", () => {
    expect(contentToStr([{ type: "text", text: "x" }])).toBe('[{"type":"text","text":"x"}]');
  });
});

describe("previewArgs", () => {
  it("空参数返回空串", () => {
    expect(previewArgs(undefined)).toBe("");
    expect(previewArgs({})).toBe("");
  });
  it("短参数完整序列化", () => {
    expect(previewArgs({ filename: "a" })).toBe('{"filename":"a"}');
  });
  it("超长按码点截断（中文不被切半）", () => {
    const s = previewArgs({ content: "中".repeat(200) });
    // 120 个码点 + 省略号；截断处不应出现替换字符 U+FFFD
    expect(s.endsWith("…")).toBe(true);
    expect(s).not.toContain("\uFFFD");
    expect(Array.from(s).length).toBe(121);
  });
});

describe("reconstructMessages", () => {
  it("空输入返回空数组", () => {
    expect(reconstructMessages(undefined, makeGenId())).toEqual([]);
    expect(reconstructMessages([], makeGenId())).toEqual([]);
  });

  it("user/assistant 文本与 reasoning 依次重建", () => {
    const raw: PersistedMessage[] = [
      { role: "user", content: "你好" },
      { role: "assistant", content: "回复", reasoning_content: "推理" },
    ];
    const out = reconstructMessages(raw, makeGenId());
    expect(out.map((m) => m.role)).toEqual(["user", "reasoning", "assistant"]);
    expect(out[1].role === "reasoning" && out[1].content).toBe("推理");
  });

  it("调用工具的空 content 轮次不渲染空气泡", () => {
    const raw: PersistedMessage[] = [
      { role: "user", content: "t" },
      {
        role: "assistant", content: "",
        tool_calls: [{ id: "c1", name: "write_file", arguments: { filename: "a.go", content: "x\ny" } }],
      },
      { role: "tool", content: "ok", tool_call_id: "c1" },
    ];
    const out = reconstructMessages(raw, makeGenId());
    expect(out.map((m) => m.role)).toEqual(["user", "tool_call"]);
    const card = out[1];
    if (card.role !== "tool_call") throw new Error("unreachable");
    expect(card.callId).toBe("c1");
    expect(card.result).toBe("ok");
    // 文件摘要从完整参数提取（args 是截断预览，不可解析）
    expect(card.file).toEqual({ path: "a.go", lines: 2 });
  });

  it("tool 结果按 tool_call_id 精确回填（并行调用不错配）", () => {
    const raw: PersistedMessage[] = [
      {
        role: "assistant", content: "",
        tool_calls: [
          { id: "c1", name: "read_file", arguments: { filename: "a" } },
          { id: "c2", name: "read_file", arguments: { filename: "b" } },
        ],
      },
      { role: "tool", content: "rb", tool_call_id: "c2" },
      { role: "tool", content: "ra", tool_call_id: "c1", is_error: true },
    ];
    const out = reconstructMessages(raw, makeGenId());
    const cards = out.filter((m) => m.role === "tool_call");
    expect(cards[0].role === "tool_call" && cards[0].result).toBe("ra");
    expect(cards[0].role === "tool_call" && cards[0].isError).toBe(true);
    expect(cards[1].role === "tool_call" && cards[1].result).toBe("rb");
  });

  it("缺 id 时回退到最近一张未决卡片", () => {
    const raw: PersistedMessage[] = [
      { role: "assistant", content: "", tool_calls: [{ name: "read_file", arguments: {} }] },
      { role: "tool", content: "r" },
    ];
    const out = reconstructMessages(raw, makeGenId());
    expect(out[0].role === "tool_call" && out[0].result).toBe("r");
  });

  it("system 等其它角色跳过", () => {
    const raw: PersistedMessage[] = [
      { role: "system", content: "s" },
      { role: "user", content: "u" },
    ];
    expect(reconstructMessages(raw, makeGenId())).toHaveLength(1);
  });
});