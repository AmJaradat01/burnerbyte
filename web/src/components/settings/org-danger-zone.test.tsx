import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, waitFor, fireEvent } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

const nav = vi.hoisted(() => ({ push: vi.fn() }));
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: nav.push, replace: vi.fn(), prefetch: vi.fn(), back: vi.fn() }),
}));
vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { api, ApiError } from "@/lib/api";
import { useAuthStore } from "@/stores/auth-store";
import { OrgDangerZone } from "./org-danger-zone";
import type { Organization, User } from "@/types";

const mocked = api as unknown as Record<"get" | "post" | "del", ReturnType<typeof vi.fn>>;
const org = { id: "o1", name: "Acme" } as Organization;
const ssoOnly = { id: "u1", email: "sso@example.com", sso_provider: "okta", has_password: false } as User;
// A password account that has also linked SSO must still give its password.
const pwLinked = { id: "u2", email: "pw@example.com", sso_provider: "okta", has_password: true } as User;

function openDialog() {
  fireEvent.click(screen.getByRole("button", { name: /delete organization/i }));
  fireEvent.change(screen.getByLabelText(/to confirm/i), { target: { value: "Acme" } });
}

describe("OrgDangerZone", () => {
  let assign: ReturnType<typeof vi.fn>;
  const original = window.location;

  beforeEach(() => {
    vi.clearAllMocks();
    window.history.replaceState(null, "", "/settings");
    assign = vi.fn();
    mocked.get.mockImplementation(async (path: string) => {
      if (path === "/auth/me/sso") return [{ provider: "okta", email: "sso@example.com" }];
      if (path === "/auth/sso-status") return { providers: [{ name: "okta", label: "Okta", enabled: true }] };
      return {};
    });
    return () => Object.defineProperty(window, "location", { configurable: true, value: original });
  });

  it("asks a password account with SSO linked for its password", async () => {
    useAuthStore.setState({ user: pwLinked } as never);
    mocked.del.mockResolvedValue(undefined);
    renderWithClient(<OrgDangerZone org={org} onDeleted={vi.fn()} />);
    openDialog();

    const submit = screen.getAllByRole("button", { name: /delete organization/i }).at(-1)!;
    expect(submit).toBeDisabled();
    fireEvent.change(screen.getByLabelText(/enter your password/i), { target: { value: "hunter2" } });
    fireEvent.click(submit);
    await waitFor(() => expect(mocked.del).toHaveBeenCalledWith("/orgs/o1", { password: "hunter2" }));
    expect(nav.push).toHaveBeenCalledWith("/");
  });

  it("explains a delete that lost to concurrent changes", async () => {
    useAuthStore.setState({ user: pwLinked } as never);
    mocked.del.mockRejectedValue(new ApiError("the data being changed kept changing while the operation ran; try again", 409, { code: "concurrent_changes" }));
    renderWithClient(<OrgDangerZone org={org} onDeleted={vi.fn()} />);
    openDialog();
    fireEvent.change(screen.getByLabelText(/enter your password/i), { target: { value: "hunter2" } });
    fireEvent.click(screen.getAllByRole("button", { name: /delete organization/i }).at(-1)!);
    expect(await screen.findByText("Someone else changed this at the same time; try again.")).toBeInTheDocument();
    expect(nav.push).not.toHaveBeenCalled();
  });

  it("offers a passwordless account a re-authentication that returns to settings", async () => {
    useAuthStore.setState({ user: ssoOnly } as never);
    mocked.del.mockRejectedValue(new ApiError("sign in again", 403, { code: "reauth_required", max_age_seconds: 600 }));
    mocked.post.mockResolvedValue({ redirect_url: "https://idp.example.com/authorize" });
    Object.defineProperty(window, "location", { configurable: true, value: { ...original, assign } });
    renderWithClient(<OrgDangerZone org={org} onDeleted={vi.fn()} />);
    openDialog();

    expect(screen.queryByLabelText(/enter your password/i)).not.toBeInTheDocument();
    fireEvent.click(screen.getAllByRole("button", { name: /delete organization/i }).at(-1)!);
    await waitFor(() => expect(mocked.del).toHaveBeenCalledWith("/orgs/o1", { password: "" }));

    fireEvent.click(await screen.findByRole("button", { name: /sign in again with okta/i }));
    await waitFor(() => expect(mocked.post).toHaveBeenCalledWith("/auth/sso/okta/reauth", { return_to: "/settings?section=general" }));
    expect(assign).toHaveBeenCalledWith("https://idp.example.com/authorize");
  });

  it("reopens the dialog after a successful re-authentication and clears the query", async () => {
    useAuthStore.setState({ user: ssoOnly } as never);
    window.history.replaceState(null, "", "/settings?section=general&reauth=ok");
    renderWithClient(<OrgDangerZone org={org} onDeleted={vi.fn()} />);

    expect(await screen.findByText(/identity confirmed/i)).toBeInTheDocument();
    // The section stays; only the outcome is removed.
    expect(window.location.search).toBe("?section=general");
  });

  it("shows a re-authentication error", async () => {
    useAuthStore.setState({ user: ssoOnly } as never);
    window.history.replaceState(null, "", "/settings?reauth_error=you+signed+in+with+a+different+account");
    renderWithClient(<OrgDangerZone org={org} onDeleted={vi.fn()} />);

    expect(await screen.findByText("you signed in with a different account")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: /sign in again with okta/i })).toBeInTheDocument();
    expect(window.location.search).toBe("");
  });
});
