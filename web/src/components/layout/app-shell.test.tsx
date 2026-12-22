import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, waitFor, act } from "@testing-library/react";
import { NextIntlClientProvider } from "next-intl";
import type { ReactNode } from "react";
import { renderWithClient as renderWithQuery } from "@/test/query";

// Shell components translate their labels; any message lookup is fine here.
function renderWithClient(ui: ReactNode) {
  return renderWithQuery(
    <NextIntlClientProvider locale="en" messages={{}} onError={() => {}} getMessageFallback={({ key }) => key}>
      {ui}
    </NextIntlClientProvider>
  );
}

const nav = vi.hoisted(() => ({
  pathname: "/",
  replace: vi.fn(),
  push: vi.fn(),
}));

vi.mock("next/navigation", () => ({
  usePathname: () => nav.pathname,
  useRouter: () => ({ replace: nav.replace, push: nav.push, prefetch: vi.fn(), back: vi.fn() }),
  useSearchParams: () => new URLSearchParams(),
}));

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

// The chrome itself is irrelevant here; stub it so the test is about routing.
vi.mock("./sidebar", () => ({ Sidebar: () => <nav data-testid="sidebar" /> }));
vi.mock("./top-nav", () => ({ TopNav: () => <nav data-testid="top-nav" /> }));
vi.mock("./footer", () => ({ Footer: () => <footer /> }));
vi.mock("@/components/breadcrumbs", () => ({ Breadcrumbs: () => null }));
vi.mock("@/components/command-palette", () => ({ CommandPalette: () => null }));
vi.mock("@/components/notification-center", () => ({ NotificationCenter: () => null }));
vi.mock("@/components/shortcut-help", () => ({ ShortcutHelp: () => null }));
vi.mock("@/hooks/use-org-bootstrap", () => ({ useOrgBootstrap: () => {} }));

import { api } from "@/lib/api";
import { AppShell } from "./app-shell";
import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";
import type { User } from "@/types";

const get = api.get as unknown as ReturnType<typeof vi.fn>;

function setPath(path: string) {
  nav.pathname = path;
  window.history.pushState({}, "", path);
}

describe("AppShell routing", () => {
  beforeEach(() => {
    nav.replace.mockReset();
    nav.push.mockReset();
    get.mockReset();
    get.mockImplementation(async (path: string) => {
      if (path === "/setup/status") return { completed: true };
      if (path === "/auth/sso-status") return { allow_registration: true };
      return {};
    });
    useAuthStore.setState({ user: null, loading: false, reconnecting: false });
    useOrgStore.setState({ currentOrg: null, currentRole: null, permissions: [], roleLoaded: false });
  });

  it("serves /try to anonymous visitors with no app chrome and no login redirect", async () => {
    setPath("/try");
    renderWithClient(<AppShell><p>demo inbox</p></AppShell>);
    expect(await screen.findByText("demo inbox")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /sign in/i })).not.toBeInTheDocument();
    expect(screen.queryByTestId("top-nav")).not.toBeInTheDocument();
    expect(nav.replace).not.toHaveBeenCalled();
  });

  it("does not treat look-alike paths as public", async () => {
    setPath("/tryout");
    renderWithClient(<AppShell><p>x</p></AppShell>);
    await waitFor(() => expect(nav.replace).toHaveBeenCalledWith("/login?redirect=%2Ftryout"));
  });

  it("sends anonymous visitors on protected pages to login, remembering the page", async () => {
    setPath("/inboxes/abc?tab=raw");
    renderWithClient(<AppShell><p>secret</p></AppShell>);
    await waitFor(() =>
      expect(nav.replace).toHaveBeenCalledWith(`/login?redirect=${encodeURIComponent("/inboxes/abc?tab=raw")}`)
    );
  });

  it("waits for role and permissions before rendering an org admin's page", async () => {
    setPath("/dashboard");
    useAuthStore.setState({ user: { id: "u1", is_system_admin: false } as User, loading: false });
    useOrgStore.setState({ currentOrg: { id: "o1" } as never, currentRole: null, permissions: [], roleLoaded: false });

    renderWithClient(<AppShell><p>admin dashboard</p></AppShell>);
    // Still loading: the page (and its permission redirect) must not mount.
    await waitFor(() => expect(screen.getByRole("status")).toBeInTheDocument());
    expect(screen.queryByText("admin dashboard")).not.toBeInTheDocument();

    act(() => {
      useOrgStore.setState({ currentRole: "admin", permissions: ["org.settings.manage"], roleLoaded: true });
    });
    expect(await screen.findByText("admin dashboard")).toBeInTheDocument();
    expect(screen.getByTestId("sidebar")).toBeInTheDocument();
    expect(nav.replace).not.toHaveBeenCalled();
  });

  it("gives an org member with permitted pages the sidebar, not just Home and Docs", async () => {
    setPath("/teams");
    useAuthStore.setState({ user: { id: "u1", is_system_admin: false } as User, loading: false });
    useOrgStore.setState({
      currentOrg: { id: "o1" } as never,
      currentRole: "member",
      permissions: ["org.view", "org.analytics.view"],
      teamPermissions: {},
      roleLoaded: true,
    });
    renderWithClient(<AppShell><p>teams page</p></AppShell>);
    expect(await screen.findByText("teams page")).toBeInTheDocument();
    expect(screen.getByTestId("sidebar")).toBeInTheDocument();
  });

  it("renders a minimal shell without management navigation while the role cannot be loaded", async () => {
    setPath("/");
    useAuthStore.setState({ user: { id: "u1", is_system_admin: false } as User, loading: false });
    useOrgStore.setState({ currentOrg: { id: "o1" } as never, currentRole: null, permissions: [], teamPermissions: {}, roleLoaded: false, roleError: true });
    renderWithClient(<AppShell><p>home</p></AppShell>);
    expect(await screen.findByText("home")).toBeInTheDocument();
    expect(screen.getByTestId("top-nav")).toBeInTheDocument();
    expect(screen.queryByTestId("sidebar")).not.toBeInTheDocument();
    expect(screen.getByText(/could not load your permissions/i)).toBeInTheDocument();
  });

  it("keeps the top navigation for a user with no management page", async () => {
    setPath("/profile");
    useAuthStore.setState({ user: { id: "u1", is_system_admin: false } as User, loading: false });
    useOrgStore.setState({ currentOrg: { id: "o1" } as never, currentRole: "custom", permissions: [], teamPermissions: {}, roleLoaded: true });
    renderWithClient(<AppShell><p>profile</p></AppShell>);
    expect(await screen.findByText("profile")).toBeInTheDocument();
    expect(screen.getByTestId("top-nav")).toBeInTheDocument();
  });

  it("waits on a protected page while the session cannot be confirmed, instead of sending the user to login", async () => {
    setPath("/inboxes");
    useAuthStore.setState({ user: null, loading: false, reconnecting: true });
    renderWithClient(<AppShell><p>inboxes</p></AppShell>);
    expect(await screen.findByText(/reconnecting to the server/i)).toBeInTheDocument();
    expect(screen.queryByText("inboxes")).not.toBeInTheDocument();
    expect(nav.replace).not.toHaveBeenCalled();

    // A definitive refusal ends the wait and the guard redirects as usual.
    act(() => useAuthStore.setState({ reconnecting: false }));
    await waitFor(() => expect(nav.replace).toHaveBeenCalledWith("/login?redirect=%2Finboxes"));
  });

  it("keeps a signed-in user on the page while reconnecting", async () => {
    setPath("/inboxes");
    useAuthStore.setState({ user: { id: "u1", is_system_admin: false } as User, loading: false, reconnecting: true });
    useOrgStore.setState({ currentOrg: { id: "o1" } as never, currentRole: "member", permissions: [], roleLoaded: true });
    renderWithClient(<AppShell><p>inboxes</p></AppShell>);
    expect(await screen.findByText("inboxes")).toBeInTheDocument();
    expect(screen.getByText(/you are still signed in/i)).toBeInTheDocument();
    expect(nav.replace).not.toHaveBeenCalled();
  });
});
