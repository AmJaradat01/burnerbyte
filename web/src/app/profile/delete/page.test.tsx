import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, waitFor, fireEvent } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { api, ApiError } from "@/lib/api";
import { useAuthStore } from "@/stores/auth-store";
import DeleteAccountPage from "./page";
import type { User } from "@/types";

const mocked = api as unknown as Record<"get" | "post" | "del", ReturnType<typeof vi.fn>>;
const ssoUser = { id: "u1", email: "sso@example.com", sso_provider: "okta", has_password: false } as User;
const pwUser = { id: "u2", email: "pw@example.com", sso_provider: "okta", has_password: true } as User;

describe("delete account", () => {
  let logout: ReturnType<typeof vi.fn>;
  let assign: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    vi.clearAllMocks();
    logout = vi.fn();
    assign = vi.fn();
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...window.location, assign, pathname: "/profile/delete", search: "" },
    });
    mocked.get.mockImplementation(async (path: string) => {
      if (path === "/auth/me/sso") return [{ provider: "okta", email: "sso@example.com" }];
      if (path === "/auth/sso-status") return { providers: [{ name: "okta", label: "Okta", enabled: true }] };
      return {};
    });
  });

  it("an SSO-only account confirms with its email, not a password", async () => {
    useAuthStore.setState({ user: ssoUser, logout } as never);
    mocked.del.mockResolvedValue(undefined);
    renderWithClient(<DeleteAccountPage />);

    expect(screen.queryByLabelText("Password")).not.toBeInTheDocument();
    const button = screen.getByRole("button", { name: /delete my account/i });
    const input = screen.getByLabelText(/type your email address/i);
    fireEvent.change(input, { target: { value: "someone@else.com" } });
    expect(button).toBeDisabled();
    fireEvent.change(input, { target: { value: "SSO@example.com " } });
    expect(button).toBeEnabled();
    fireEvent.click(button);

    await waitFor(() => expect(mocked.del).toHaveBeenCalledWith("/auth/me", { password: "", confirm_email: "SSO@example.com" }));
    expect(logout).toHaveBeenCalled();
  });

  it("asks a stale SSO session to re-authenticate with its provider", async () => {
    useAuthStore.setState({ user: ssoUser, logout } as never);
    mocked.del.mockRejectedValue(new ApiError("sign in again", 403, { code: "reauth_required", max_age_seconds: 600 }));
    mocked.post.mockResolvedValue({ redirect_url: "https://idp.example.com/authorize?x=1" });
    renderWithClient(<DeleteAccountPage />);

    fireEvent.change(screen.getByLabelText(/type your email address/i), { target: { value: ssoUser.email } });
    fireEvent.click(screen.getByRole("button", { name: /delete my account/i }));

    const reauth = await screen.findByRole("button", { name: /sign in again with okta/i });
    expect(logout).not.toHaveBeenCalled();
    fireEvent.click(reauth);
    await waitFor(() => expect(mocked.post).toHaveBeenCalledWith("/auth/sso/okta/reauth", { return_to: "/profile/delete" }));
    expect(assign).toHaveBeenCalledWith("https://idp.example.com/authorize?x=1");
  });

  it("a password account still confirms with its password", async () => {
    useAuthStore.setState({ user: pwUser, logout } as never);
    mocked.del.mockResolvedValue(undefined);
    renderWithClient(<DeleteAccountPage />);
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "hunter2" } });
    fireEvent.change(screen.getByLabelText(/to confirm/i), { target: { value: "DELETE" } });
    fireEvent.click(screen.getByRole("button", { name: /delete my account/i }));
    await waitFor(() => expect(mocked.del).toHaveBeenCalledWith("/auth/me", { password: "hunter2" }));
  });

  it("lists what to hand over when the deletion is refused", async () => {
    useAuthStore.setState({ user: pwUser, logout } as never);
    mocked.del.mockRejectedValue(new ApiError("this account cannot be deleted yet", 409, {
      code: "account_deletion_blocked",
      blockers: { orgs: [{ id: "o1", name: "Acme" }], teams: [{ id: "t1", name: "Ops", org_id: "o1", org_name: "Acme" }], last_system_admin: false },
    }));
    renderWithClient(<DeleteAccountPage />);
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "hunter2" } });
    fireEvent.change(screen.getByLabelText(/to confirm/i), { target: { value: "DELETE" } });
    fireEvent.click(screen.getByRole("button", { name: /delete my account/i }));

    expect(await screen.findByText(/hand these over before deleting your account/i)).toBeInTheDocument();
    expect(screen.getByText(/last owner of Acme/)).toBeInTheDocument();
    expect(screen.getByText(/last lead of Ops \(Acme\)/)).toBeInTheDocument();
    expect(logout).not.toHaveBeenCalled();
  });

  it("says how long to wait when password attempts are locked", async () => {
    const { toast } = await import("sonner");
    useAuthStore.setState({ user: pwUser, logout } as never);
    mocked.del.mockRejectedValue(new ApiError("too many failed password attempts", 423, { code: "locked", retry_after: 840 }));
    renderWithClient(<DeleteAccountPage />);
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "hunter2" } });
    fireEvent.change(screen.getByLabelText(/to confirm/i), { target: { value: "DELETE" } });
    fireEvent.click(screen.getByRole("button", { name: /delete my account/i }));

    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Too many failed password attempts",
      expect.objectContaining({ description: "Try again in 14 minutes." })));
    expect(logout).not.toHaveBeenCalled();
  });
});
