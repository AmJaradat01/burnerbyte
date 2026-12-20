import { describe, it, expect, vi, afterEach } from "vitest";
import { renderHook } from "@testing-library/react";
import { useKeyboardShortcuts, shouldIgnoreShortcut } from "./use-keyboard-shortcuts";

function press(key: string, init: KeyboardEventInit = {}, target: EventTarget = document.body) {
  const e = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init });
  target.dispatchEvent(e);
  return e;
}

function mount(html: string) {
  const host = document.createElement("div");
  host.innerHTML = html;
  document.body.appendChild(host);
  return host;
}

describe("shouldIgnoreShortcut / useKeyboardShortcuts", () => {
  afterEach(() => {
    document.body.innerHTML = "";
  });

  it("runs the shortcut and claims the key", () => {
    const down = vi.fn();
    renderHook(() => useKeyboardShortcuts({ ArrowDown: down }));
    const e = press("ArrowDown");
    expect(down).toHaveBeenCalledTimes(1);
    expect(e.defaultPrevented).toBe(true);
  });

  it("leaves the default alone when the handler did nothing", () => {
    renderHook(() => useKeyboardShortcuts({ ArrowDown: () => false }));
    expect(press("ArrowDown").defaultPrevented).toBe(false);
  });

  it.each([
    ["input", "<input id=t>"],
    ["textarea", "<textarea id=t></textarea>"],
    ["select", "<select id=t><option>a</option></select>"],
    ["contenteditable", '<div contenteditable="true"><span id=t>x</span></div>'],
    ["role=textbox", '<div role="textbox" id=t tabindex=0></div>'],
  ])("ignores keys typed into a %s", (_name, html) => {
    const down = vi.fn();
    renderHook(() => useKeyboardShortcuts({ ArrowDown: down, j: down }));
    const host = mount(html);
    const t = host.querySelector("#t")!;
    expect(press("ArrowDown", {}, t).defaultPrevented).toBe(false);
    press("j", {}, t);
    expect(down).not.toHaveBeenCalled();
  });

  it("ignores keys while a modal dialog or menu is open, wherever focus is", () => {
    const down = vi.fn();
    renderHook(() => useKeyboardShortcuts({ ArrowDown: down }));
    const dialog = mount('<div role="dialog" aria-modal="true"><button id=b>ok</button></div>');
    press("ArrowDown", {}, dialog.querySelector("#b")!);
    press("ArrowDown");
    dialog.remove();
    const menu = mount('<div role="menu"><div role="menuitem" id=m tabindex=0>x</div></div>');
    press("ArrowDown", {}, menu.querySelector("#m")!);
    expect(down).not.toHaveBeenCalled();
    menu.remove();
    press("ArrowDown");
    expect(down).toHaveBeenCalledTimes(1);
  });

  it("ignores modifier combinations and already-handled events", () => {
    const down = vi.fn();
    renderHook(() => useKeyboardShortcuts({ ArrowDown: down, "?": down }));
    press("ArrowDown", { ctrlKey: true });
    press("ArrowDown", { metaKey: true });
    press("ArrowDown", { altKey: true });
    press("ArrowDown", { shiftKey: true });
    const handled = new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true });
    handled.preventDefault();
    document.body.dispatchEvent(handled);
    expect(down).not.toHaveBeenCalled();
    // Shift is still fine for printable shortcuts such as "?".
    press("?", { shiftKey: true });
    expect(down).toHaveBeenCalledTimes(1);
  });

  it("is exported for other page-level handlers", () => {
    const e = new KeyboardEvent("keydown", { key: "j" });
    Object.defineProperty(e, "target", { value: document.body });
    expect(shouldIgnoreShortcut(e)).toBe(false);
  });
});
