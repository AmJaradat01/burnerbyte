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
