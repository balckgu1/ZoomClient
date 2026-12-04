// @vitest-environment jsdom
//
// WorkDirPanel 组件测试：覆盖桌面（Wails 绑定）与纯 Web 两种环境下的目录选择行为，
// 以及取消选择、对话框异常、手动输入提交等边界路径。
import { describe, it, expect, vi, afterEach } from "vitest";
import { render } from "preact";
import { WorkDirPanel } from "./WorkDirPanel";

interface MountOptions {
  current?: string;
  onSave?: (path: string) => void;
  onClose?: () => void;
}

// mount 渲染面板到独立容器，返回常用元素访问器
function mount(opts: MountOptions = {}) {
  const { current = "D:\\old", onSave = () => {}, onClose = () => {} } = opts;
  const container = document.createElement("div");
  document.body.appendChild(container);
  render(<WorkDirPanel current={current} onSave={onSave} onClose={onClose} />, container);
  return {
    container,
    input: () => container.querySelector("input") as HTMLInputElement,
    // 选择按钮位于输入框所在行，按位置而非文本查询（选择中文本会变化）
    browseButton: () =>
      container.querySelector(".field__row button") as HTMLButtonElement | null,
  };
}

// mockBridge 注入 Wails 桌面绑定，返回 BrowseDirectory 的 mock 以便断言
function mockBridge(impl?: (defaultDir: string) => Promise<string>) {
  const browse = vi.fn(impl ?? (() => Promise.resolve("D:\\picked")));
  window.go = { main: { DesktopBridge: { BrowseDirectory: browse } } };
  return browse;
}

// flush 等待挂载 effect 与状态重渲染完成（jsdom 下 Preact 经 rAF/宏任务调度）
function flush() {
  return new Promise((r) => setTimeout(r, 50));
}

afterEach(() => {
  delete window.go;
  document.body.replaceChildren();
});

describe("WorkDirPanel 目录选择", () => {
  it("纯 Web 环境（无 Wails 绑定）不显示选择按钮", () => {
    const { browseButton } = mount();
    expect(browseButton()).toBeNull();
  });

  it("桌面环境点击选择按钮，以当前目录为初始目录并回填选中路径", async () => {
    const browse = mockBridge();
    const { input, browseButton } = mount();
    const btn = browseButton();
    expect(btn).not.toBeNull();

    btn!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    await vi.waitFor(() => expect(input().value).toBe("D:\\picked"));
    expect(browse).toHaveBeenCalledWith("D:\\old");
  });

  it("用户取消选择（返回空串）时保持原路径不变", async () => {
    mockBridge(() => Promise.resolve(""));
    const { input, browseButton } = mount();
    browseButton()!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    // 等待浏览态结束（按钮重新可用）后断言路径未被覆盖
    await vi.waitFor(() => expect(browseButton()!.disabled).toBe(false));
    expect(input().value).toBe("D:\\old");
  });

  it("对话框调用失败时展示错误信息", async () => {
    mockBridge(() => Promise.reject(new Error("boom")));
    const { container, browseButton } = mount();
    browseButton()!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    await vi.waitFor(() => {
      expect(container.querySelector(".field__error")?.textContent).toContain("boom");
    });
  });

  it("手动输入后点击应用提交路径（原有行为回归）", async () => {
    const onSave = vi.fn();
    const onClose = vi.fn();
    const { container, input } = mount({ onSave, onClose });
    // 先等挂载 useEffect 同步当前目录，再输入，否则 effect 会把路径重置回旧值
    await flush();
    input().value = "D:\\new";
    input().dispatchEvent(new Event("input", { bubbles: true }));
    await flush();

    const apply = container.querySelector(".btn--primary") as HTMLButtonElement;
    apply.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    expect(onSave).toHaveBeenCalledWith("D:\\new");
    expect(onClose).toHaveBeenCalled();
  });
});
