import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, render } from "@testing-library/react";

let pathname = "/a";
vi.mock("next/navigation", () => ({ usePathname: () => pathname }));

import { PageProgress } from "./page-progress";
import { DomainsPageSkeleton } from "@/components/skeletons/page-skeletons";

describe("PageProgress", () => {
  beforeEach(() => { vi.useFakeTimers(); pathname = "/a"; });
  afterEach(() => vi.useRealTimers());

  it("shows a decorative bar after a navigation and hides it again", () => {
    const { container } = render(<PageProgress />);
    const bar = container.firstElementChild as HTMLElement;
    expect(bar).toHaveAttribute("aria-hidden", "true");
    act(() => { vi.advanceTimersByTime(600); });
    expect(container).toBeEmptyDOMElement();
  });

  it("stays hidden while a page placeholder is on screen", () => {
    const { container } = render(<><PageProgress /><DomainsPageSkeleton /></>);
    expect(container.querySelector(".fixed")).toBeNull();
  });

  it("stops a running bar when the next page shows a placeholder", () => {
    const { container, rerender } = render(<PageProgress />);
    expect(container.querySelector(".fixed")).not.toBeNull();
    pathname = "/b";
    rerender(<><PageProgress /><DomainsPageSkeleton /></>);
    expect(container.querySelector(".fixed")).toBeNull();
  });
});
