import { describe, it, expect } from "vitest";
import { render, screen } from "@testing-library/react";
import * as skeletons from "./page-skeletons";

const pages = Object.entries(skeletons).filter(([name]) => name.endsWith("PageSkeleton") || name === "InboxDetailSkeleton");

describe("page placeholders", () => {
  it.each(pages)("%s is busy, hidden from assistive technology and announced", (_, Component) => {
    const C = Component as () => React.ReactElement;
    const { container } = render(<C />);
    const root = container.firstElementChild as HTMLElement;
    expect(root).toHaveAttribute("data-route-loading");
    expect(root).toHaveAttribute("aria-busy", "true");
    const status = screen.getByRole("status");
    expect(status).toHaveAttribute("aria-live", "polite");
    expect(status.textContent).toMatch(/^Loading /);
    // Everything but the status is hidden, headings included.
    expect(screen.queryAllByRole("heading")).toHaveLength(0);
  });

  it("covers every page", () => {
    expect(pages.map(([n]) => n).sort()).toEqual([
      "AdminOrgsPageSkeleton", "ApiKeysPageSkeleton", "AuditPageSkeleton", "DashboardPageSkeleton", "DomainsPageSkeleton",
      "EmailPageSkeleton", "InboxDetailSkeleton", "InboxListPageSkeleton", "SettingsPageSkeleton", "TeamsPageSkeleton", "WebhooksPageSkeleton",
    ]);
  });
});

describe("settings placeholder", () => {
  // One row per section in the large-screen list, plus group label lines only
  // when there are two groups, as in SettingsNav.
  const rows = (container: HTMLElement) => container.querySelectorAll(".hidden.lg\\:block .items-start").length;
  const labels = (container: HTMLElement) => container.querySelectorAll(".hidden.lg\\:block p").length;

  it("defaults to a system admin's list: two groups of 2 and 3", () => {
    const { container } = render(<skeletons.SettingsPageSkeleton />);
    expect(rows(container)).toBe(5);
    expect(labels(container)).toBe(2);
  });

  it("follows the viewer's sections", () => {
    const { container } = render(<skeletons.SettingsPageSkeleton navGroups={[2]} />);
    expect(rows(container)).toBe(2);
    expect(labels(container)).toBe(0);
  });
});

describe("team-scoped list placeholders", () => {
  // The header stacks its team select and full-size button on phones, so the
  // action bars must be as tall as the button for the list not to move.
  it.each([
    ["ApiKeysPageSkeleton", skeletons.ApiKeysPageSkeleton],
    ["WebhooksPageSkeleton", skeletons.WebhooksPageSkeleton],
  ])("%s reserves full-height header actions", (_, C) => {
    const { container } = render(<C />);
    const actions = container.querySelectorAll("header > div:last-child > *");
    expect(actions).toHaveLength(2);
    actions.forEach((a) => expect(a).toHaveClass("h-10"));
  });

  it("API keys reserves the select-all bar and a wrapped summary line on phones", () => {
    const { container } = render(<skeletons.ApiKeysPageSkeleton />);
    expect(container.querySelectorAll("header .sm\\:hidden")).toHaveLength(1);
    expect(container.querySelector(".h-\\[38px\\].rounded-lg.border")).not.toBeNull();
  });

  it("the key list placeholder is the bar and the list, as the loaded page lays them out", () => {
    // Shown by loading.tsx, while permissions load and while the list loads:
    // the same two blocks every time.
    const { container } = render(<div data-testid="root"><skeletons.ApiKeyListSkeleton /></div>);
    const blocks = [...container.firstElementChild!.children];
    expect(blocks).toHaveLength(2);
    expect(blocks[0]).toHaveClass("h-[38px]", "rounded-lg", "border");
    expect(blocks[1].children).toHaveLength(3);
    const page = render(<skeletons.ApiKeysPageSkeleton />).container;
    const pageBlocks = page.querySelector("[aria-hidden='true']")!.children;
    expect(pageBlocks).toHaveLength(3); // header, bar, list
  });

  it.each([
    ["WebhooksPageSkeleton", skeletons.WebhooksPageSkeleton],
    ["AuditPageSkeleton", skeletons.AuditPageSkeleton],
  ])("%s reserves a second summary line on phones", (_, C) => {
    const { container } = render(<C />);
    expect(container.querySelectorAll("header .sm\\:hidden")).toHaveLength(1);
  });

  it("single-action headers keep their compact bars", () => {
    const { container } = render(<skeletons.DomainsPageSkeleton />);
    const actions = container.querySelectorAll("header > div:last-child > *");
    expect(actions).toHaveLength(1);
    expect(actions[0]).toHaveClass("h-8");
    expect(container.querySelectorAll("header .sm\\:hidden")).toHaveLength(0);
  });
});

describe("PlaceholderRoom", () => {
  it("lays the placeholder out invisibly under the result, in the same cell", () => {
    const { container, getByText } = render(
      <skeletons.PlaceholderRoom placeholder={<skeletons.WebhookListSkeleton />}>
        <p>Nothing here</p>
      </skeletons.PlaceholderRoom>,
    );
    const grid = container.firstElementChild!;
    expect(grid).toHaveClass("grid");
    const [room, result] = [...grid.children];
    expect(room).toHaveClass("invisible", "col-start-1", "row-start-1");
    expect(room).toHaveAttribute("aria-hidden", "true");
    expect(room.querySelector("[data-slot='skeleton']")).not.toBeNull();
    expect(result).toHaveClass("col-start-1", "row-start-1");
    expect(result).toContainElement(getByText("Nothing here"));
  });
});

describe("TWO_LINE_PHONE_DESCRIPTION", () => {
  it("keeps two lines' room below sm and one line from sm up", () => {
    expect(skeletons.TWO_LINE_PHONE_DESCRIPTION.split(" ")).toEqual(
      expect.arrayContaining(["min-h-10", "line-clamp-2", "sm:min-h-0", "sm:line-clamp-none"]),
    );
  });
});
