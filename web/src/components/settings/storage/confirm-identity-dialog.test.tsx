import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { screen, waitFor, fireEvent } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { api, ApiError } from "@/lib/api";
import { useAuthStore } from "@/stores/auth-store";
import { ConfirmIdentityDialog } from "./confirm-identity-dialog";
import type { User } from "@/types";

const mocked = api as unknown as Record<"get" | "post", ReturnType<typeof vi.fn>>;
const ssoOnly = { id: "u1", email: "sso@example.com", sso_provider: "okta", has_password: false } as User;

describe("ConfirmIdentityDialog", () => {
  const original = window.location;
  const assign = vi.fn();

  beforeEach(() => {
    vi.clearAllMocks();
    window.history.replaceState(null, "", "/settings?section=storage");
    mocked.get.mockImplementation(async (path: string) => {
      if (path === "/auth/me/sso") return [{ provider: "okta", email: "sso@example.com" }];
      if (path === "/auth/sso-status") return { providers: [{ name: "okta", label: "Okta", enabled: true }] };
      return {};
    });
  });
  afterEach(() => {
    Object.defineProperty(window, "location", { configurable: true, value: original });
  });

  it("sends an SSO account through its identity provider back to the storage section", async () => {
    useAuthStore.setState({ user: ssoOnly } as never);
    mocked.post.mockResolvedValue({ redirect_url: "https://idp.example.com/authorize" });
    Object.defineProperty(window, "location", { configurable: true, value: { ...original, assign } });
    const onConfirm = vi.fn().mockRejectedValue(new ApiError("sign in again", 403, { code: "reauth_required", max_age_seconds: 600 }));
    renderWithClient(
      <ConfirmIdentityDialog
        open
        onOpenChange={vi.fn()}
        title="Make Archive active?"
        description="New mail is stored there."
        actionLabel="Make active"
        pendingLabel="Switching…"
        pendingAction={{ action: "activate", providerId: "p1" }}
        onConfirm={onConfirm}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "Make active" }));
    fireEvent.click(await screen.findByRole("button", { name: /sign in again with okta/i }));
    // The section style the settings page uses, not the /settings/storage redirect.
    await waitFor(() => expect(mocked.post).toHaveBeenCalledWith("/auth/sso/okta/reauth", { return_to: "/settings?section=storage" }));
    expect(assign).toHaveBeenCalledWith("https://idp.example.com/authorize");
  });
});
