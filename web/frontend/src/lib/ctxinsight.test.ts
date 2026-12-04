// src/lib/ctxinsight.test.ts
//
// 上下文洞察纯逻辑的单元测试：尺寸格式化、轮聚合、增量变换、
// 历史表面重建（seq/gone 判定）与请求头纪元查找。
import { describe, expect, it } from "vitest";
import type { ContextTimelineDetail, CtxRequestRecord, CtxSurfaceNode } from "../types";
import {
  aggregateByTurn, aliveNodesAt, buildTrendBars, fmtBytes, headerForStep, pctOf,
} from "./ctxinsight";

describe("fmtBytes / pctOf", () => {
  it("按量级格式化", () => {
    expect(fmtBytes(512)).toBe("512 B");
    expect(fmtBytes(2048)).toBe("2.0 KB");
    expect(fmtBytes(5 * 1024 * 1024)).toBe("5.00 MB");
  });
  it("非法输入兜底为 0 B", () => {
    expect(fmtBytes(-1)).toBe("0 B");
    expect(fmtBytes(NaN)).toBe("0 B");
  });
  it("整体无效时百分比为 0", () => {
    expect(pctOf(10, 0)).toBe(0);
    expect(pctOf(50, 200)).toBe(25);
  });
});

// req 构造助手：只填测试关心的字段
function req(seq: number, turn: number, total: number): CtxRequestRecord {
  return {
    seq, time: 0, turn, step: 1, header_seq: 0,
    system: 0, skills: 0, tools: 0, user: 0, inject: 0, assistant: 0, tool: 0, total,
  };
}

describe("aggregateByTurn / buildTrendBars", () => {
  const reqs = [req(1, 1, 100), req(2, 1, 200), req(3, 2, 150)];

  it("轮聚合取每轮最后一步", () => {
    const out = aggregateByTurn(reqs);
    expect(out.map((r) => r.seq)).toEqual([2, 3]);
  });
  it("轮模式携带轮内步数", () => {
    const bars = buildTrendBars(reqs, "turn", "total");
    expect(bars[0].stepCount).toBe(2);
    expect(bars[1].stepCount).toBe(1);
  });
  it("delta 模式首柱为自身 total，其后为净变化", () => {
    const bars = buildTrendBars(reqs, "step", "delta");
    expect(bars.map((b) => b.net)).toEqual([100, 100, -50]);
  });
  it("total 模式 net 即 total", () => {
    const bars = buildTrendBars(reqs, "step", "total");
    expect(bars.map((b) => b.net)).toEqual([100, 200, 150]);
  });
});

describe("aliveNodesAt", () => {
  function node(seq: number, gone?: number): CtxSurfaceNode {
    return { seq, time: 0, cat: "user", bytes: 10, gone };
  }
  const detail = {
    rev: 1, requests: [], events: [], headers: [],
    nodes: [node(1), node(3, 5)],
    archive: [node(2, 4)],
  } as ContextTimelineDetail;

  it("seq < reqSeq 且未被移除的节点存活", () => {
    // node2 的 gone=4：在 reqSeq=4 时已被移除（gone 须 > reqSeq 才存活）
    const out = aliveNodesAt(detail, 4);
    expect(out.map((n) => n.seq)).toEqual([1, 3]);
  });
  it("gone <= reqSeq 的节点已被移除", () => {
    const out = aliveNodesAt(detail, 5);
    expect(out.map((n) => n.seq)).toEqual([1]);
  });
  it("结果按 seq 升序合并表面与归档", () => {
    const out = aliveNodesAt(detail, 3);
    expect(out.map((n) => n.seq)).toEqual([1, 2]);
  });
});

describe("headerForStep", () => {
  const headers = [
    { seq: 1, time: 0, system_bytes: 1, skills_bytes: 0, tools_bytes: 0 },
    { seq: 10, time: 0, system_bytes: 2, skills_bytes: 0, tools_bytes: 0 },
  ];
  it("取最后一个 seq <= reqSeq 的纪元", () => {
    expect(headerForStep(headers, 12)?.system_bytes).toBe(2);
    expect(headerForStep(headers, 5)?.system_bytes).toBe(1);
  });
  it("早于所有纪元返回 undefined", () => {
    expect(headerForStep(headers, 0)).toBeUndefined();
  });
});