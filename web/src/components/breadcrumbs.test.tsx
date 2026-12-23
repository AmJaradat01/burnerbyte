import { describe, it, expect, vi } from "vitest";
import { render, screen } from "@testing-library/react";

const nav = vi.hoisted(() => ({ pathname: "/" }));
vi.mock("next/navigation", () => ({ usePathname: () => nav.pathname }));

import { Breadcrumbs } from "./breadcrumbs";

describe("Breadcrumbs", () => {
  it("links the sections of an app page", () => {
    nav.pathname = "/admin/orgs";
    render(<Breadcrumbs />);
    expect(screen.getByRole("navigation", { name: "Breadcrumb" })).toBeInTheDocument();
  });

  it("stays out of the way on a path without a page", () => {
    nav.pathname = "/this/page/does-not-exist";
    const { container } = render(<Breadcrumbs />);
    expect(container).toBeEmptyDOMElement();
  });
});
