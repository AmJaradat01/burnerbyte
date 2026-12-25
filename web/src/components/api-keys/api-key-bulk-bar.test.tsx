import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { ApiKeyBulkBar, ApiKeyViewOnlyBar } from "./api-key-bulk-bar";

describe("ApiKeyBulkBar", () => {
  it("selects every revocable key on the page", () => {
    const onSelectedChange = vi.fn();
    render(<ApiKeyBulkBar selectable={["a", "b"]} selected={new Set()} onSelectedChange={onSelectedChange} onRevoke={vi.fn()} pending={false} />);
    fireEvent.click(screen.getByRole("checkbox", { name: "Select all keys on this page" }));
    expect(onSelectedChange).toHaveBeenCalledWith(new Set(["a", "b"]));
  });

  it("stays in place with select-all turned off when nothing can be revoked", () => {
    render(<ApiKeyBulkBar selectable={[]} selected={new Set()} onSelectedChange={vi.fn()} onRevoke={vi.fn()} pending={false} />);
    expect(screen.getByRole("checkbox", { name: "Select all keys on this page" })).toBeDisabled();
    expect(screen.getByText("0 selected")).toBeInTheDocument();
  });
});

describe("ApiKeyViewOnlyBar", () => {
  it("says the viewer cannot change the keys, on one line", () => {
    render(<ApiKeyViewOnlyBar />);
    const text = screen.getByText(/View only/);
    expect(text).toHaveClass("truncate");
    expect(text.textContent).toBe("View only: team leads and org admins manage keys");
  });
});
