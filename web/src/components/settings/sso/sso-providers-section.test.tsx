import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

// Mock the API module but keep everything except `api` real, so importing the
// SSO section module (which uses other api helpers transitively) is safe.
vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return {
    ...actual,
    api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() },
  };
});

import { api } from "@/lib/api";
import { SSOProvidersSection } from "./sso-providers-section";

function provider(over: Record<string, unknown> = {}) {
  return {
    id: "p1",
    name: "Okta",
    provider_type: "oidc",
    client_id: "cid",
    client_secret: "sec",
    redirect_url: "https://app.example.com/sso/callback",
    auto_provision: false,
    default_org_role: "member",
    default_team_role: "member",
    enabled: true,
    linked_user_count: 3,
    ...over,
  };
}

describe("SSOProvidersSection", () => {
  beforeEach(() => vi.clearAllMocks());

  it("renders the provider list with header summary stats and card info (Bugs 1.9, 1.4)", async () => {
    // Path-aware mock: provider list for the providers query, empty for the
    // per-card domain-mappings query.
    vi.mocked(api.get).mockImplementation(async (path: string) => {
      if (path.includes("domain-mappings")) return [] as never;
      return [provider()] as never;
    });
    const { container } = renderWithClient(<SSOProvidersSection />);

    // Wait for the query to resolve and the provider card to render.
    expect(await screen.findByText("Okta")).toBeInTheDocument();

    // Summary stats are present in the header (Bug 1.9).
    expect(container.textContent).toContain("enabled provider");
    expect(container.textContent).toContain("linked user");

    // Card surfaces at-a-glance info: the redirect URL (Bug 1.4).
    expect(container.textContent).toContain("app.example.com/sso/callback");

    // Status is shown as a labelled badge (enabled provider).
    expect(screen.getByText("Enabled")).toBeInTheDocument();

    // The redirect URL has a copy affordance (admins paste it into their IdP).
    expect(screen.getByLabelText("Copy redirect URL")).toBeInTheDocument();
  });

  it("renders the empty state when no providers are configured", async () => {
    vi.mocked(api.get).mockResolvedValue([]);
    renderWithClient(<SSOProvidersSection />);
    expect(await screen.findByText("No SSO providers configured")).toBeInTheDocument();
  });
});
