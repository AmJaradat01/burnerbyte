import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, waitFor, fireEvent } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

const nav = vi.hoisted(() => ({ params: new URLSearchParams(), replace: vi.fn(), push: vi.fn() }));
vi.mock("next/navigation", () => ({
  usePathname: () => "/",
  useRouter: () => ({ replace: nav.replace, push: nav.push, prefetch: vi.fn(), back: vi.fn() }),
  useSearchParams: () => nav.params,
}));
vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, API_BASE: "https://api.example.com/api/v1", api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));
vi.mock("@/components/layout/auth-shell", () => ({ AuthShell: ({ children }: { children: React.ReactNode }) => <div>{children}</div> }));

import { api, ApiError } from "@/lib/api";
import { useAuthStore, REAUTH_REVOKED_NOTICE } from "@/stores/auth-store";
import RegisterPage from "./register/page";
import InvitePage from "./invite/page";
import LoginPage from "./login/page";

const mocked = api as unknown as Record<"get" | "post", ReturnType<typeof vi.fn>>;
const ssoStatus = {
  enabled: true, allow_registration: true,
  providers: [{ name: "okta", provider_type: "okta", label: "Okta", enabled: true }],
};

beforeEach(() => {
  vi.clearAllMocks();
  nav.params = new URLSearchParams();
  useAuthStore.setState({ user: null, loading: false, reconnecting: false, sessionConflict: null, signedOutNotice: null });
  mocked.get.mockImplementation(async (path: string) => {
    if (path === "/auth/sso-status") return ssoStatus;
    if (path.startsWith("/invites/")) {
      return { email: "new@corp.com", org_name: "Corp", org_role: "member", allowed_auth: [], team_assignments: [] };
    }
    return {};
  });
});

describe("register page", () => {
  it("starts SSO on the API server, not a relative path", async () => {
    renderWithClient(<RegisterPage />);
    const link = await screen.findByRole("link", { name: /continue with okta/i });
    expect(link).toHaveAttribute("href", "https://api.example.com/api/v1/auth/sso/okta");
  });

  it("offers to resend the verification email after signing up", async () => {
    mocked.post.mockImplementation(async (path: string) => {
      if (path === "/auth/register") return { user: null, tokens: null, verification_required: true, message: "Check your inbox." };
      if (path === "/auth/resend-verification") return { message: "if this address has an account…" };
      return {};
    });
    renderWithClient(<RegisterPage />);
    await screen.findByLabelText("Email");
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "N" } });
    fireEvent.change(screen.getByLabelText("Email"), { target: { value: "new@corp.com" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "Str0ng-Passw0rd!" } });
    fireEvent.change(screen.getByLabelText("Confirm password"), { target: { value: "Str0ng-Passw0rd!" } });
    const agree = screen.queryByRole("checkbox");
    if (agree) fireEvent.click(agree);
    fireEvent.submit(screen.getByLabelText("Email").closest("form")!);

    const resend = await screen.findByRole("button", { name: /resend verification email/i });
    expect(screen.getByText(/if you already have an account with this address/i)).toBeInTheDocument();
    fireEvent.click(resend);
    await waitFor(() => expect(mocked.post).toHaveBeenCalledWith("/auth/resend-verification", { email: "new@corp.com" }));
  });
});

describe("invite page", () => {
  it("guides an address that may already have an account to sign in", async () => {
    nav.params = new URLSearchParams("token=inv1");
    mocked.post.mockResolvedValue({ user: null, tokens: null, verification_required: true });
    renderWithClient(<InvitePage />);
    const form = (await screen.findByRole("button", { name: /create account & join/i })).closest("form")!;
    fireEvent.change(screen.getByLabelText(/display name/i), { target: { value: "N" } });
    fireEvent.change(form.querySelector('input[type="password"]')!, { target: { value: "Str0ng-Passw0rd!" } });
    fireEvent.submit(form);

    expect(await screen.findByText(/if you already have an account with this address, just sign in below/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /sign in & join/i })).toBeInTheDocument();
  });
});

describe("login page", () => {
  it("offers to resend the verification link when the address is unverified", async () => {
    mocked.post.mockImplementation(async (path: string) => {
      if (path === "/auth/login") throw new ApiError("email address not verified", 403, { code: "email_unverified" });
      return { message: "on its way" };
    });
    renderWithClient(<LoginPage />);
    fireEvent.change(await screen.findByLabelText("Email"), { target: { value: "u@corp.com" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "pw" } });
    fireEvent.submit(screen.getByLabelText("Email").closest("form")!);

    fireEvent.click(await screen.findByRole("button", { name: /resend verification email/i }));
    await waitFor(() => expect(mocked.post).toHaveBeenCalledWith("/auth/resend-verification", { email: "u@corp.com" }));
  });

  it("starts SSO on the API server", async () => {
    renderWithClient(<LoginPage />);
    const button = await screen.findByRole("button", { name: /sign in with okta/i });
    expect(button.closest("a")).toHaveAttribute("href", "https://api.example.com/api/v1/auth/sso/okta");
  });
});

describe("login page: signed out for repeated wrong passwords", () => {
  it("explains why the user was signed out", async () => {
    useAuthStore.setState({ signedOutNotice: REAUTH_REVOKED_NOTICE });
    renderWithClient(<LoginPage />);
    expect(await screen.findByRole("alert")).toHaveTextContent(/signed out because the password was entered incorrectly too many times/i);
  });

  it("shows no notice otherwise", async () => {
    renderWithClient(<LoginPage />);
    await screen.findByLabelText("Email");
    expect(screen.queryByText(/entered incorrectly too many times/i)).not.toBeInTheDocument();
  });
});
