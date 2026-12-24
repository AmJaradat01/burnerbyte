import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, fireEvent, screen } from "@testing-library/react";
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

import { api } from "@/lib/api";
import { useAuthStore } from "@/stores/auth-store";
import { GeneralSection } from "./general-section";
import { UnsavedChangesProvider } from "./unsaved-changes";
import type { Organization, User } from "@/types";

const org = { id: "o1", name: "Acme", slug: "acme", logo_url: "", settings: {}, updated_at: "2026-12-01T00:00:00Z" } as unknown as Organization;

function renderPage(onSaved = vi.fn()) {
  return renderWithClient(
    <UnsavedChangesProvider>
      <GeneralSection org={org} onSaved={onSaved} />
      {/* eslint-disable-next-line @next/next/no-html-link-for-pages */}
      <a href="/domains">Domains</a>
    </UnsavedChangesProvider>,
  );
}

describe("GeneralSection autosave", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.useFakeTimers({ shouldAdvanceTime: false });
    window.history.replaceState(null, "", "/settings?section=general");
    useAuthStore.setState({ user: { id: "u1", email: "a@acme.test", is_system_admin: false, has_password: true } as User } as never);
    vi.mocked(api.get).mockResolvedValue({});
    vi.mocked(api.patch).mockResolvedValue({});
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("saves an edit two seconds later", async () => {
    renderPage();
    fireEvent.change(screen.getByLabelText("Name", { exact: true }), { target: { value: "Acme Labs" } });
    await act(async () => { await vi.advanceTimersByTimeAsync(2100); });
    expect(api.patch).toHaveBeenCalledWith("/orgs/o1", { name: "Acme Labs" });
  });

  it("does not save while asking whether to discard the edit", async () => {
    renderPage();
    fireEvent.change(screen.getByLabelText("Name", { exact: true }), { target: { value: "Acme Labs" } });
    fireEvent.click(screen.getByRole("link", { name: "Domains" }));
    expect(screen.getByRole("alertdialog", { name: "Discard unsaved changes?" })).toBeInTheDocument();
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
    expect(api.patch).not.toHaveBeenCalled();

    // Keep editing: the edit is still there and saves two seconds later.
    fireEvent.click(screen.getByRole("button", { name: "Keep editing" }));
    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(api.patch).not.toHaveBeenCalled();
    await act(async () => { await vi.advanceTimersByTimeAsync(1100); });
    expect(api.patch).toHaveBeenCalledWith("/orgs/o1", { name: "Acme Labs" });
  });
});
