import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

const params = vi.hoisted(() => ({ value: {} as Record<string, string> }));
const replace = vi.fn();
vi.mock("next/navigation", () => ({
  useParams: () => params.value,
  useRouter: () => ({ push: vi.fn(), replace, back: vi.fn() }),
  usePathname: () => "/",
  useSearchParams: () => new URLSearchParams(),
}));
vi.mock("@/hooks/use-inbox-socket", () => ({ useInboxSocket: () => "idle" }));

import { api, ApiError } from "@/lib/api";
import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";
import InboxDetailPage from "./inboxes/[id]/page";
import EmailDetailPage from "./email/[emailId]/page";
import DomainDetailPage from "./domains/[domainId]/page";

const get = vi.mocked(api.get);

// The test client does not retry; these pages set their own retry rule, so
// the number of calls shows whether a missing item is asked for again.
function failWith(err: ApiError, path: RegExp) {
  get.mockImplementation(async (p: string) => {
    if (path.test(p)) throw err;
    return { data: [], total: 0, total_pages: 1, page: 1, per_page: 30 } as never;
  });
}
const calls = (path: RegExp) => get.mock.calls.filter(([p]) => path.test(String(p))).length;

describe("pages for an item that does not exist", () => {
  beforeEach(() => {
    get.mockReset();
    replace.mockReset();
    useAuthStore.setState({ user: { id: "u1", email: "a@b.c", is_system_admin: false } as never });
    useOrgStore.setState({ currentOrg: { id: "o1", name: "Acme", slug: "acme" } as never, roleLoaded: true, permissions: ["org.view", "org.domains.view"], teamPermissions: {} });
  });

  it("shows a deleted inbox as not found, once, without leaving the page", async () => {
    params.value = { id: "6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60" };
    failWith(new ApiError("not found", 404, { code: "not_found" }), /^\/inboxes\/[^/]+$/);
    renderWithClient(<InboxDetailPage />);
    expect(await screen.findByRole("heading", { level: 1, name: "Inbox not found" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Go to your inboxes" })).toHaveAttribute("href", "/");
    expect(replace).not.toHaveBeenCalled();
    await new Promise((r) => setTimeout(r, 1200));
    expect(calls(/^\/inboxes\/[^/]+$/)).toBe(1);
  });

  it("shows an inbox id that is not an id as not found", async () => {
    params.value = { id: "nope" };
    failWith(new ApiError("invalid inbox ID", 400, { code: "validation_error" }), /^\/inboxes\/nope/);
    renderWithClient(<InboxDetailPage />);
    expect(await screen.findByText("Inbox not found")).toBeInTheDocument();
  });

  it("explains an inbox the caller may not open", async () => {
    params.value = { id: "6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60" };
    failWith(new ApiError("forbidden", 403), /^\/inboxes\//);
    renderWithClient(<InboxDetailPage />);
    expect(await screen.findByText("No access to this inbox")).toBeInTheDocument();
  });

  it("keeps a retry for other inbox failures", async () => {
    params.value = { id: "6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60" };
    failWith(new ApiError("internal error", 500), /^\/inboxes\/[^/]+$/);
    renderWithClient(<InboxDetailPage />);
    expect(await screen.findByText("Failed to load this inbox", {}, { timeout: 4000 })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
  });

  it("shows a deleted email as not found", async () => {
    params.value = { emailId: "6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f61" };
    failWith(new ApiError("not found", 404), /^\/emails\//);
    renderWithClient(<EmailDetailPage />);
    expect(await screen.findByRole("heading", { level: 1, name: "Email not found" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
    expect(calls(/^\/emails\//)).toBe(1);
  });

  it("shows a domain of another organization as not found", async () => {
    params.value = { domainId: "6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f62" };
    failWith(new ApiError("domain not found", 404), /\/domains\//);
    renderWithClient(<DomainDetailPage />);
    expect(await screen.findByRole("heading", { level: 1, name: "Domain not found" })).toBeInTheDocument();
    expect(screen.getByText(/not part of Acme/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Go to domains" })).toHaveAttribute("href", "/domains");
    expect(calls(/\/domains\//)).toBe(1);
  });
});
