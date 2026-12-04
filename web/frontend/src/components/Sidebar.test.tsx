// @vitest-environment jsdom
//
// Sidebar 工作台迁移回归：覆盖运行态标记、相对时间、键盘选择和运行中删除锁。
import { afterEach, describe, expect, it, vi } from "vitest";
import { render } from "preact";
import { Sidebar } from "./Sidebar";
import type { SessionMeta } from "../types";

const SESSIONS: SessionMeta[] = [
  {
    id: "running",
    title: "运行会话",
    created_at: "2026-12-03T00:00:00Z",
    updated_at: new Date().toISOString(),
    turn_count: 2,
    workdir: "D:\\work",
  },
  {
    id: "idle",
    title: "空闲会话",
    created_at: "2026-12-03T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    turn_count: 0,
    workdir: "D:\\work",
  },
];

function mount(onSelect = vi.fn()) {
  const container = document.createElement("div");
  document.body.appendChild(container);
  render(
    <Sidebar
      sessions={SESSIONS}
      currentId="running"
      runningId="running"
      connected
      workDir="D:\\work"
      onSelect={onSelect}
      onNew={() => {}}
      onDelete={() => {}}
      onRename={() => {}}
      onOpenWorkDir={() => {}}
      onOpenSkills={() => {}}
    />,
    container,
  );
  return { container, onSelect };
}

afterEach(() => {
  document.body.replaceChildren();
});

describe("Sidebar 工作台状态", () => {
  it("只给运行会话显示运行点，并禁用其删除操作", () => {
    const { container } = mount();
    const items = container.querySelectorAll<HTMLElement>(".sidebar__item");
    expect(items[0].querySelector(".sidebar__running")).not.toBeNull();
    expect(items[1].querySelector(".sidebar__running")).toBeNull();
    expect(items[0].querySelector<HTMLButtonElement>(".sidebar__tool--danger")?.disabled).toBe(true);
    expect(items[1].querySelector<HTMLButtonElement>(".sidebar__tool--danger")?.disabled).toBe(false);
  });

  it("任务行显示相对时间与当前项语义", () => {
    const { container } = mount();
    const items = container.querySelectorAll<HTMLElement>(".sidebar__item");
    expect(items[0].getAttribute("aria-current")).toBe("page");
    expect(items[0].querySelector(".sidebar__meta")?.textContent).toBe("刚刚");
    expect(items[1].querySelector(".sidebar__meta")?.textContent).not.toBe("");
  });

  it("任务行可用 Enter 和 Space 选择", () => {
    const { container, onSelect } = mount();
    const idle = container.querySelectorAll<HTMLElement>(".sidebar__item")[1];
    idle.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    idle.dispatchEvent(new KeyboardEvent("keydown", { key: " ", bubbles: true }));
    expect(onSelect).toHaveBeenNthCalledWith(1, "idle");
    expect(onSelect).toHaveBeenNthCalledWith(2, "idle");
  });
});
