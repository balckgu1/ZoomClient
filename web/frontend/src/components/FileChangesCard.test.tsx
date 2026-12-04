// @vitest-environment jsdom
//
// FileChangesCard 视觉迁移回归：覆盖最近回合默认展开、历史回合默认收起，
// 以及头部折叠按钮的可访问状态切换。
import { afterEach, describe, expect, it, vi } from "vitest";
import { render } from "preact";
import { FileChangesCard } from "./FileChangesCard";
import type { TurnChanges } from "../lib/changes";

const CHANGES: TurnChanges = {
  afterId: 3,
  files: [
    { path: "src/app.ts", kind: "write", ops: 1, lines: 8 },
    { path: "src/style.css", kind: "edit", ops: 2, lines: 4 },
  ],
};

function mount(defaultOpen?: boolean) {
  const container = document.createElement("div");
  document.body.appendChild(container);
  render(<FileChangesCard changes={CHANGES} defaultOpen={defaultOpen} />, container);
  return {
    container,
    toggle: () => container.querySelector<HTMLButtonElement>(".fcard__toggle"),
    list: () => container.querySelector(".fcard__list"),
  };
}

afterEach(() => {
  document.body.replaceChildren();
});

describe("FileChangesCard 折叠与摘要", () => {
  it("最近回合默认展开并展示文件与总行数", () => {
    const { container, toggle, list } = mount();
    expect(list()).not.toBeNull();
    expect(container.querySelector(".fcard__title")?.textContent).toBe("2 个文件变更");
    expect(container.querySelector(".fcard__total")?.textContent).toBe("+12");
    expect(toggle()?.getAttribute("aria-expanded")).toBe("true");
  });

  it("历史回合可默认收起，点击后展开", async () => {
    const { toggle, list } = mount(false);
    expect(list()).toBeNull();
    expect(toggle()?.getAttribute("aria-expanded")).toBe("false");

    toggle()!.click();
    await vi.waitFor(() => expect(list()).not.toBeNull());
    expect(toggle()?.getAttribute("aria-expanded")).toBe("true");
  });

  it("展开后再次点击会收起", async () => {
    const { toggle, list } = mount();
    toggle()!.click();
    await vi.waitFor(() => expect(list()).toBeNull());
    expect(toggle()?.getAttribute("aria-expanded")).toBe("false");
  });

  it("没有文件变更时不渲染卡片", () => {
    const container = document.createElement("div");
    document.body.appendChild(container);
    render(<FileChangesCard changes={{ afterId: 1, files: [] }} />, container);
    expect(container.querySelector(".fcard")).toBeNull();
  });
});
