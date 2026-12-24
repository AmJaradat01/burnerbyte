import { describe, it, expect, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn(), back: vi.fn() }),
  usePathname: () => "/",
}));

import { CommandPalette, openCommandPalette } from "./command-palette";

describe("command palette", () => {
  it("opens from another part of the app", () => {
    render(<CommandPalette />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    act(() => openCommandPalette());
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("still toggles with Ctrl+K", () => {
    render(<CommandPalette />);
    act(() => { fireEvent.keyDown(window, { key: "k", ctrlKey: true }); });
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });
});
