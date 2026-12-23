import { describe, it, expect } from "vitest";
import { render, screen } from "@testing-library/react";
import * as skeletons from "./page-skeletons";

const pages = Object.entries(skeletons).filter(([name]) => name.endsWith("PageSkeleton") || name === "InboxHomeSkeleton" || name === "InboxDetailSkeleton");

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
      "EmailPageSkeleton", "InboxDetailSkeleton", "InboxHomeSkeleton", "SettingsPageSkeleton", "TeamsPageSkeleton", "WebhooksPageSkeleton",
    ]);
  });
});
