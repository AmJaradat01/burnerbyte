import { describe, it, expect, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { BulkActionBar } from "./bulk-action-bar";

describe("BulkActionBar", () => {
  it("is hidden with nothing selected", () => {
    const { container } = render(<BulkActionBar count={0} noun={["email", "emails"]} onClear={() => {}} progress={null}><button>x</button></BulkActionBar>);
    expect(container).toBeEmptyDOMElement();
  });

  it("is a labelled toolbar with the count and actions", () => {
    const onClear = vi.fn();
    render(<BulkActionBar count={3} noun={["email", "emails"]} onClear={onClear} progress={null}><button>Delete</button></BulkActionBar>);
    expect(screen.getByRole("toolbar", { name: "Actions for 3 selected emails" })).toBeInTheDocument();
    expect(screen.getByText("3 emails selected")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Clear selection" }));
    expect(onClear).toHaveBeenCalled();
  });

  it("replaces the actions with progress while running", () => {
    render(
      <BulkActionBar count={250} noun={["inbox", "inboxes"]} onClear={() => {}} progress={{ label: "Deleting", done: 100, total: 250 }}>
        <button>Delete</button>
      </BulkActionBar>,
    );
    const bar = screen.getByRole("progressbar", { name: "Deleting" });
    expect(bar).toHaveAttribute("aria-valuenow", "100");
    expect(screen.getByText("Deleting 100 of 250")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();
    expect(screen.getByRole("button", { name: "Clear selection" })).toBeDisabled();
  });
});
