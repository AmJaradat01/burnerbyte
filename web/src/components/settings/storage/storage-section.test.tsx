import { describe, it, expect, vi, beforeEach, beforeAll } from "vitest";
import { screen, waitFor, fireEvent, within } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn(), prefetch: vi.fn(), back: vi.fn() }),
}));
vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { api, ApiError } from "@/lib/api";
import { toast } from "sonner";
import { useAuthStore } from "@/stores/auth-store";
import type { User } from "@/types";
import type { StorageProvider } from "@/lib/storage-providers";
import { StorageSection } from "./storage-section";

const mocked = api as unknown as Record<"get" | "post" | "patch" | "del", ReturnType<typeof vi.fn>>;

beforeAll(() => {
  // Radix Select measures and scrolls; jsdom does neither.
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.releasePointerCapture ??= () => {};
  Element.prototype.scrollIntoView ??= () => {};
});

const OWNER = { user_id: "u-owner", email: "owner@acme.test", display_name: "Olive Owner", since: "2026-12-01T00:00:00Z", assigned_via: "setup" };
const SECRET = "do-not-show-this-secret";

function provider(over: Partial<StorageProvider>): StorageProvider {
  return {
    id: "p", kind: "minio", name: "P", config: {}, secret_set: [], active: false, managed_by_config: false,
    created_at: "2026-12-01T00:00:00Z", updated_at: "2026-12-01T00:00:00Z", last_test: null,
    usage: { objects: 0, bytes: 0, pending_deletion: 0 }, ...over,
  };
}

const BOOT = provider({
  id: "boot", name: "Bundled storage", active: true, managed_by_config: true,
  config: { endpoint: "minio:9000", bucket: "burnerbyte", access_key_id: "burnerbyte-app", auth_mode: "access_key" },
  last_test: { at: new Date().toISOString(), ok: true, message: "Connected" },
  usage: { objects: 12, bytes: 4096, pending_deletion: 0 },
});
const SPARE = provider({
  id: "spare", name: "Archive", config: { endpoint: "minio:9000", bucket: "archive", access_key_id: "root", auth_mode: "access_key" },
  secret_set: ["secret_access_key"],
});
const FULL = provider({ id: "full", name: "Old bucket", kind: "s3", config: { bucket: "old", region: "eu-west-1", auth_mode: "access_key", access_key_id: "AKIA" }, usage: { objects: 7, bytes: 2048, pending_deletion: 2 } });

let youAreOwner = true;
let providers: StorageProvider[] = [];

function serve() {
  mocked.get.mockImplementation(async (path: string) => {
    switch (path) {
      case "/admin/storage/owner":
        return { owner: OWNER, you_are_owner: youAreOwner };
      case "/admin/storage/providers":
        return { providers };
      case "/admin/storage/usage":
        return { providers: providers.map((p) => ({ id: p.id, name: p.name, kind: p.kind, active: p.active, ...p.usage, objects: p.id === "boot" ? 13 : p.usage.objects })) };
      case "/admin/storage/kinds":
        return { kinds: [] };
      case "/admin/storage/owner/candidates":
        return { candidates: [{ user_id: "u-next", email: "next@acme.test", display_name: "Ned Next" }] };
      case "/auth/me/sso":
        return [];
      default:
        return {};
    }
  });
}

const card = (name: string) => screen.getByRole("heading", { name }).closest("li") as HTMLElement;

describe("StorageSection", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    youAreOwner = true;
    providers = [BOOT, SPARE, FULL];
    useAuthStore.setState({ user: { id: "u-owner", email: OWNER.email, is_system_admin: true, has_password: true } as User } as never);
    serve();
  });

  it("is read-only for a system admin who is not the owner, and says who is", async () => {
    youAreOwner = false;
    renderWithClient(<StorageSection />);
    expect(await screen.findByText(/Read-only\./)).toBeInTheDocument();
    expect(screen.getAllByText(OWNER.email).length).toBeGreaterThan(0);
    await screen.findByRole("heading", { name: "Archive" });
    expect(screen.queryByRole("button", { name: /add provider/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^(edit|activate|remove|test)$/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /transfer ownership/i })).not.toBeInTheDocument();
    // Usage comes from the usage endpoint; secrets are never shown, only that one is set.
    await waitFor(() => expect(within(card("Bundled storage")).getByText("13")).toBeInTheDocument());
    expect(within(card("Archive")).getByText("Secret set: secret access key")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain(SECRET);
  });

  it("activates a provider after explaining it, with the name typed back and the password", async () => {
    mocked.post.mockResolvedValue({ provider: { ...SPARE, active: true }, test: { ok: true, message: "ok", steps: [] } });
    renderWithClient(<StorageSection />);
    await screen.findByRole("heading", { name: "Archive" });
    fireEvent.click(within(card("Archive")).getByRole("button", { name: "Activate" }));

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/New files go here\./)).toBeInTheDocument();
    expect(within(dialog).getByText(/Existing files stay where they are\./)).toBeInTheDocument();
    expect(within(dialog).getByRole("link", { name: "Stored files" })).toHaveAttribute("href", "/settings?section=files");
    const go = within(dialog).getByRole("button", { name: "Activate" });
    expect(go).toBeDisabled();
    fireEvent.change(within(dialog).getByLabelText(/to confirm/), { target: { value: "archive" } });
    fireEvent.change(within(dialog).getByLabelText("Your password"), { target: { value: "pw" } });
    expect(go).toBeDisabled(); // case-sensitive
    fireEvent.change(within(dialog).getByLabelText(/to confirm/), { target: { value: "Archive" } });
    expect(go).toBeEnabled();
    fireEvent.click(go);
    await waitFor(() => expect(mocked.post).toHaveBeenCalledWith("/admin/storage/providers/spare/activate", { password: "pw", confirm: "Archive" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Archive is now active", expect.anything()));
  });

  it("shows which step failed when activation's connection test fails, and announces it", async () => {
    mocked.post.mockRejectedValue(new ApiError("the connection test failed", 422, {
      code: "storage_test_failed",
      test: { ok: false, message: "The put step failed: Access Denied", steps: [{ name: "bucket", ok: true, duration_ms: 4 }, { name: "put", ok: false, duration_ms: 9, error: "Access Denied" }] },
    }));
    renderWithClient(<StorageSection />);
    await screen.findByRole("heading", { name: "Archive" });
    fireEvent.click(within(card("Archive")).getByRole("button", { name: "Activate" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText(/to confirm/), { target: { value: "Archive" } });
    fireEvent.change(within(dialog).getByLabelText("Your password"), { target: { value: "pw" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Activate" }));
    const alerts = await within(dialog).findAllByRole("alert");
    expect(alerts[0]).toHaveTextContent(/connection test failed/i);
    expect(within(dialog).getByText("Access Denied")).toBeInTheDocument();
    const steps = within(within(dialog).getByRole("list", { name: "Test steps" })).getAllByRole("listitem");
    expect(steps.map((li) => li.textContent?.replace(/\d+ ms$/, ""))).toEqual([
      "Check the bucket: passed", "Write a test object: failedAccess Denied", "Read it back: not run", "Find it in a listing: not run", "Delete it: not run",
    ]);
  });

  it("explains why a provider that holds files cannot be removed, with the counts", async () => {
    renderWithClient(<StorageSection />);
    await screen.findByRole("heading", { name: "Old bucket" });
    fireEvent.click(within(card("Old bucket")).getByRole("button", { name: "Remove" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/cannot be removed yet/)).toBeInTheDocument();
    expect(within(dialog).getByText(/7 files .* and 2 files waiting to be deleted/)).toBeInTheDocument();
    expect(within(dialog).getByRole("link", { name: "Stored files" })).toHaveAttribute("href", "/settings?section=files");
    expect(within(dialog).queryByRole("button", { name: /remove provider/i })).not.toBeInTheDocument();
  });

  it("removes an empty provider with the name typed back", async () => {
    mocked.del.mockResolvedValue(undefined);
    renderWithClient(<StorageSection />);
    await screen.findByRole("heading", { name: "Archive" });
    fireEvent.click(within(card("Archive")).getByRole("button", { name: "Remove" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText(/to confirm/), { target: { value: "Archive" } });
    fireEvent.change(within(dialog).getByLabelText("Your password"), { target: { value: "pw" } });
    fireEvent.click(within(dialog).getByRole("button", { name: /remove provider/i }));
    await waitFor(() => expect(mocked.del).toHaveBeenCalledWith("/admin/storage/providers/spare", { password: "pw", confirm: "Archive" }));
  });

  it("maps a refusal for not being the owner to a clear message", async () => {
    mocked.post.mockRejectedValue(new ApiError("only the platform owner can do this", 403, { code: "not_platform_owner" }));
    renderWithClient(<StorageSection />);
    await screen.findByRole("heading", { name: "Archive" });
    fireEvent.click(within(card("Archive")).getByRole("button", { name: "Test" }));
    expect(await within(card("Archive")).findByRole("alert")).toHaveTextContent(/Only the platform owner can change storage/);
  });

  it("transfers the owner role and turns read-only at once", async () => {
    mocked.post.mockImplementation(async () => {
      youAreOwner = false;
      return { owner: { ...OWNER, user_id: "u-next", email: "next@acme.test" } };
    });
    useAuthStore.setState({ fetchMe: vi.fn().mockResolvedValue(undefined) } as never);
    renderWithClient(<StorageSection />);
    fireEvent.click(await screen.findByRole("button", { name: /transfer ownership/i }));
    const dialog = await screen.findByRole("dialog");
    const trigger = await within(dialog).findByRole("combobox", { name: "New owner" });
    fireEvent.keyDown(trigger, { key: "Enter" });
    const option = await screen.findByRole("option", { name: /Ned Next/ });
    fireEvent.keyDown(option, { key: "Enter" });
    await waitFor(() => expect(within(dialog).getByLabelText(/to confirm/)).toBeInTheDocument());
    fireEvent.change(within(dialog).getByLabelText(/to confirm/), { target: { value: "NEXT@acme.test" } });
    fireEvent.change(within(dialog).getByLabelText("Your password"), { target: { value: "pw" } });
    fireEvent.click(within(dialog).getByRole("button", { name: /transfer ownership/i }));
    await waitFor(() => expect(mocked.post).toHaveBeenCalledWith("/admin/storage/owner/transfer", { user_id: "u-next", password: "pw", confirm: "NEXT@acme.test" }));
    expect(await screen.findByText(/Read-only\./)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /add provider/i })).not.toBeInTheDocument();
  });
});
