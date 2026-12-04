// src/lib/slash.test.ts
//
// 斜杠输入解析与菜单匹配的单元测试：
// 覆盖意图/参数切分、大小写不敏感技能查找、打分排序与技能提示词拼装。
import { describe, expect, it } from "vitest";
import type { SkillMeta } from "../types";
import {
  buildSlashItems, filterSlashItems, findSkill, parseSlashInput, skillPrompt, WEB_COMMANDS,
} from "./slash";

describe("parseSlashInput", () => {
  it("纯命令：head 小写、rest 为空", () => {
    expect(parseSlashInput("/CLEAR")).toEqual({ head: "/clear", name: "CLEAR", rest: "" });
  });
  it("技能 + 任务：按首个空白切分", () => {
    expect(parseSlashInput("/go-hids 帮我分析   数据")).toEqual({
      head: "/go-hids", name: "go-hids", rest: "帮我分析   数据",
    });
  });
  it("首尾空白被修剪", () => {
    expect(parseSlashInput("  /compact  ")).toEqual({ head: "/compact", name: "compact", rest: "" });
  });
});

describe("findSkill", () => {
  const skills: SkillMeta[] = [
    { name: "Go-Hids", description: "分析" },
    { name: "review", description: "审查" },
  ];
  it("大小写不敏感命中", () => {
    expect(findSkill(skills, "go-hids")?.name).toBe("Go-Hids");
  });
  it("未命中返回 undefined", () => {
    expect(findSkill(skills, "nope")).toBeUndefined();
  });
});

describe("filterSlashItems", () => {
  const skills: SkillMeta[] = [
    { name: "go-hids", description: "数据分析" },
    { name: "algo", description: "go 语言算法" },
  ];
  const items = buildSlashItems(skills);

  it("空查询原样返回（命令在前）", () => {
    expect(filterSlashItems(items, "")).toEqual(items);
    expect(items.slice(0, WEB_COMMANDS.length).every((i) => i.kind === "command")).toBe(true);
  });
  it("前缀命中优先于包含命中与说明命中", () => {
    const out = filterSlashItems(items, "go");
    expect(out[0].name).toBe("go-hids"); // 前缀
    expect(out.map((i) => i.name)).toContain("algo"); // 说明命中
  });
  it("无匹配返回空数组", () => {
    expect(filterSlashItems(items, "zzzz")).toEqual([]);
  });
});

describe("skillPrompt", () => {
  const skill: SkillMeta = { name: "demo", description: "" };
  it("无任务时要求载入并介绍技能", () => {
    expect(skillPrompt(skill, "")).toContain("load_skill");
    expect(skillPrompt(skill, "")).toContain("demo");
  });
  it("有任务时附带任务正文", () => {
    const p = skillPrompt(skill, "  做事  ");
    expect(p).toContain("load_skill");
    expect(p.endsWith("做事")).toBe(true);
  });
});