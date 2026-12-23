import { describe, it, expect, vi, beforeEach } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";

const back = vi.fn();
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn(), back }),
  usePathname: () => "/no/such/page",
}));

import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";
import { OPEN_COMMAND_PALETTE_EVENT } from "@/components/command-palette";
import { NotFoundState } from "./not-found-state";
import { NotFoundPage } from "@/app/not-found-page";

function signIn(permissions: string[]) {
  useAuthStore.setState({ user: { id: "u1", email: "a@b.c", is_system_admin: false } as never });
  useOrgStore.setState({ currentOrg: { id: "o1", name: "Acme", slug: "acme" } as never, roleLoaded: true, permissions, teamPermissions: {} });
}

describe("NotFoundState", () => {
  beforeEach(() => {
    back.mockReset();
    useAuthStore.setState({ user: null });
    useOrgStore.setState({ currentOrg: null, permissions: [], teamPermissions: {}, roleLoaded: false });
  });

  it("sends signed-out visitors to the home page and offers no command palette", () => {
    render(<NotFoundPage />);
    expect(screen.getByRole("heading", { level: 1, name: "Page not found" })).toBeInTheDocument();
    expect(screen.getByText("/no/such/page")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Go to the home page" })).toHaveAttribute("href", "/");
    expect(screen.queryByRole("button", { name: /search pages/i })).not.toBeInTheDocument();
  });

  it("sends members who can use the dashboard there", () => {
    signIn(["org.view", "org.analytics.view"]);
    render(<NotFoundPage />);
    expect(screen.getByRole("link", { name: "Go to the dashboard" })).toHaveAttribute("href", "/dashboard");
  });

  it("sends other members to their inboxes", () => {
    signIn(["org.view"]);
    render(<NotFoundPage />);
    expect(screen.getByRole("link", { name: "Go to your inboxes" })).toHaveAttribute("href", "/");
  });

  it("opens the command palette when signed in", () => {
    signIn(["org.view"]);
    const opened = vi.fn();
    window.addEventListener(OPEN_COMMAND_PALETTE_EVENT, opened);
    render(<NotFoundPage />);
    const btn = screen.getByRole("button", { name: /search pages/i });
    expect(btn).toHaveAttribute("aria-keyshortcuts");
    fireEvent.click(btn);
    expect(opened).toHaveBeenCalledTimes(1);
    window.removeEventListener(OPEN_COMMAND_PALETTE_EVENT, opened);
  });

  it("goes back when there is a page to go back to", () => {
    window.history.pushState({}, "", "/somewhere");
    render(<NotFoundState title="Gone" description="x" />);
    fireEvent.click(screen.getByRole("button", { name: "Go back" }));
    expect(back).toHaveBeenCalled();
  });

  it("uses a given link and heading level", () => {
    render(<NotFoundState title="Domain not found" description="x" primary={{ href: "/domains", label: "Go to domains" }} />);
    expect(screen.getByRole("heading", { level: 2, name: "Domain not found" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Go to domains" })).toHaveAttribute("href", "/domains");
  });
});
