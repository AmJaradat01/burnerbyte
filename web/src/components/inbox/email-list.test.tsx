import { describe, it, expect, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { EmailList, senderLabel } from "./email-list";
import { DEFAULT_EMAIL_FILTERS, type EmailFilters } from "@/lib/email-filters";
import type { EmailSummary } from "@/types";

const email = (patch: Partial<EmailSummary> = {}): EmailSummary => ({
  id: "e1", from_address: "otp@bank.example", from_name: "Bank Alerts", subject: "Your code 482913",
  snippet: "Use 482913 to sign in", has_attachments: false, is_read: false, size_bytes: 100,
  received_at: new Date().toISOString(), ...patch,
});

function renderList(props: Partial<Parameters<typeof EmailList>[0]> = {}, filters: Partial<EmailFilters> = {}) {
  const handlers = {
    onSearchInput: vi.fn(), onFiltersChange: vi.fn(), onClearFilters: vi.fn(), onPageChange: vi.fn(),
    onSelect: vi.fn(), onRetry: vi.fn(), onToggleChecked: vi.fn(), onTogglePage: vi.fn(),
  };
  render(
    <EmailList
      emails={[email()]} totalEmails={1} totalPages={1} filters={{ ...DEFAULT_EMAIL_FILTERS, ...filters }}
      searchInput={filters.q ?? ""} selectedEmailId={null} isLoading={false} isFetching={false} isError={false}
      checked={new Set()} pageState="none" bulkBar={null} {...handlers} {...props}
    />,
  );
  return handlers;
}

describe("EmailList", () => {
  it("prefers the display name and falls back to the address", () => {
    expect(senderLabel({ from_address: "jane.doe@x.test", from_name: "" })).toBe("Jane Doe");
    expect(senderLabel({ from_address: "a@x.test", from_name: "Ada" })).toBe("Ada");
  });

  it("highlights the search in sender, subject and snippet", () => {
    renderList({}, { q: "4829" });
    const marks = screen.getAllByText("4829", { selector: "mark" });
    expect(marks).toHaveLength(2);
    renderList({}, { q: "bank" });
    expect(screen.getAllByText("Bank", { selector: "mark" }).length).toBeGreaterThan(0);
  });

  it("toggles filters through pressed buttons", () => {
    const h = renderList();
    fireEvent.click(screen.getByRole("button", { name: "Unread" }));
    expect(h.onFiltersChange).toHaveBeenCalledWith({ read: "unread", page: 1 });
    fireEvent.click(screen.getByRole("button", { name: /Attachments/ }));
    expect(h.onFiltersChange).toHaveBeenCalledWith({ attachments: true, page: 1 });
    fireEvent.click(screen.getByRole("button", { name: /Change sort order/ }));
    expect(h.onFiltersChange).toHaveBeenCalledWith({ sort: "oldest", page: 1 });
    expect(screen.getByRole("button", { name: "All" })).toHaveAttribute("aria-pressed", "true");
  });

  it("passes Shift through for range selection without opening the email", () => {
    const h = renderList();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select email from Bank Alerts/ }), { shiftKey: true });
    expect(h.onToggleChecked).toHaveBeenCalledWith("e1", true);
    expect(h.onSelect).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("checkbox", { name: "Select all emails on this page" }));
    expect(h.onTogglePage).toHaveBeenCalled();
  });

  it("shows a no-results state with a way out when filters exclude everything", () => {
    const h = renderList({ emails: [], totalEmails: 0 }, { q: "nothing", attachments: true });
    expect(screen.getByText("No emails match these filters")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(h.onClearFilters).toHaveBeenCalled();
  });

  it("shows the waiting state for an empty, unfiltered inbox", () => {
    renderList({ emails: [], totalEmails: 0 });
    expect(screen.getByText("No emails yet")).toBeInTheDocument();
  });
});
