import { describe, expect, it } from "vitest";
import { render } from "@testing-library/react";
import { Switch } from "./switch";

function thumbOf(container: HTMLElement) {
  const thumb = container.querySelector('[data-slot="switch-thumb"]');
  if (!thumb) throw new Error("no thumb");
  return thumb;
}

describe("Switch", () => {
  it("sizes the thumb from the root's data-size, which the thumb does not carry", () => {
    for (const size of ["default", "sm"] as const) {
      const { container, unmount } = render(<Switch size={size} aria-label="x" />);
      const root = container.querySelector('[data-slot="switch"]')!;
      const thumb = thumbOf(container);
      expect(root.getAttribute("data-size")).toBe(size);
      expect(thumb.hasAttribute("data-size")).toBe(false);
      // Every size rule on the thumb must go through the root's group.
      const cls = thumb.className.split(/\s+/);
      expect(cls.some((c) => c.startsWith("data-[size="))).toBe(false);
      expect(cls).toContain(`group-data-[size=${size}]/switch:${size === "sm" ? "size-3" : "size-5"}`);
      expect(root.className).toContain("group/switch");
      unmount();
    }
  });

  it("marks on and off on the thumb so both positions are styled", () => {
    const off = render(<Switch aria-label="off" />);
    expect(thumbOf(off.container).getAttribute("data-state")).toBe("unchecked");
    off.unmount();
    const on = render(<Switch aria-label="on" defaultChecked />);
    expect(thumbOf(on.container).getAttribute("data-state")).toBe("checked");
  });
});
