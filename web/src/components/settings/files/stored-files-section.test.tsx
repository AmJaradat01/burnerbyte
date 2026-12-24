import { describe, it, expect, vi, beforeEach } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn(), prefetch: vi.fn(), back: vi.fn() }),
}));
vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), getConditional: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { api, ApiError } from "@/lib/api";
import { toast } from "sonner";
import { useAuthStore } from "@/stores/auth-store";
import type { User } from "@/types";
import type { MigrationProgress, StorageMigration, StoredFile } from "@/lib/stored-files";
import { StoredFilesSection } from "./stored-files-section";

const P_LOCAL = "11111111-1111-4111-8111-111111111111";
const P_ARCHIVE = "22222222-2222-4222-8222-222222222222";
const P_BROKEN = "33333333-3333-4333-8333-333333333333";
const providers = [
  { id: P_LOCAL, kind: "local", name: "Local disk", active: true, managed_by_config: false, last_test: { at: "2026-12-01T00:00:00Z", ok: true, message: "" }, usage: { objects: 3, bytes: 600, pending_deletion: 0 } },
  { id: P_ARCHIVE, kind: "minio", name: "Archive", active: false, managed_by_config: false, last_test: { at: "2026-12-01T00:00:00Z", ok: true, message: "" }, usage: { objects: 0, bytes: 0, pending_deletion: 0 } },
  { id: P_BROKEN, kind: "s3", name: "Broken", active: false, managed_by_config: false, last_test: { at: "2026-12-01T00:00:00Z", ok: false, message: "denied" } },
];
const file = (n: number): StoredFile => ({
  id: `aaaaaaaa-aaaa-4aaa-8aaa-00000000000${n}`, kind: "attachment", org_id: "o1", org_name: "Acme", inbox_id: "i1", inbox_address: "box@acme.test",
  email_id: "e1", email_subject: `Mail ${n}`, email_sender: "a@b.test", filename: `file-${n}.pdf`, content_type: "application/pdf",
  type_group: "pdf", size_bytes: 100 * n, created_at: "2026-12-20T10:00:00Z", provider_id: P_LOCAL, move: null,
});
const job = (over: Partial<StorageMigration> = {}): StorageMigration => ({
  id: "m1", mode: "move", state: "running", target_provider_id: P_ARCHIVE, target_provider_name: "Archive", selection_kind: "filter",
  include_new_files: false, activated_target: false, catchup_passes: 0, source_deletion: "keep", concurrency: 4, bandwidth_bytes_per_sec: 0,
  total_items: 3, total_bytes: 600, moved_items: 1, moved_bytes: 100, failed_items: 0, skipped_items: 0, cancelled_items: 0,
  created_at: "2026-12-20T10:00:00Z", updated_at: "2026-12-20T10:00:00Z", version: 1, ...over,
});
const progressOf = (j: StorageMigration): MigrationProgress => ({
  job: j, stats: { in_flight: 1, pending: 1, remaining_bytes: 500, bytes_last_minute: 6000, kept_sources: 0, scheduled_source_deletions: 0 },
  rate_bytes_per_sec: 100, eta_seconds: 5, moved_files_stay_moved: false,
});

const get = vi.mocked(api.get);
const post = vi.mocked(api.post);

function serve({ owner = true, files = [file(1), file(2), file(3)], active = null as StorageMigration | null, failFiles = false } = {}) {
  get.mockImplementation(async (path: string) => {
    switch (path) {
      case "/admin/storage/owner": return { you_are_owner: owner, owner: { email: "owner@acme.test" } };
      case "/admin/storage/providers": return { providers };
      case "/admin/storage/migrations": return { migrations: active ? [active] : [], has_more: false, active, default_concurrency: 4 };
      case "/admin/storage/files/orgs": return { orgs: [{ id: "o1", name: "Acme" }], type_groups: ["pdf"] };
      case "/admin/storage/files":
        if (failFiles) throw new ApiError("boom", 500, {});
        return { entries: files, next_cursor: undefined };
      case "/admin/storage/files/totals": return { count: files.length + 40, bytes: 123456, by_provider: [{ provider_id: P_LOCAL, count: files.length + 40, bytes: 123456 }] };
      case "/auth/datetime-settings": return { timezone: "UTC", date_format: "YYYY-MM-DD", time_format: "24h" };
      case "/auth/me/sso": return [{ provider: "okta", email: "o@acme.test" }];
      case "/auth/sso-status": return { providers: [{ name: "okta", label: "Okta", enabled: true }] };
      default: throw new Error(`unexpected GET ${path}`);
    }
  });
  if (active) vi.mocked(api.getConditional).mockResolvedValue({ modified: true, data: progressOf(active), etag: '"e"' });
}

describe("StoredFilesSection", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.history.replaceState(null, "", "/settings?section=files");
    useAuthStore.setState({ user: { id: "u1", email: "owner@acme.test", is_system_admin: true, has_password: true } as User } as never);
  });

  it("lets other admins browse but not select or move", async () => {
    serve({ owner: false });
    renderWithClient(<StoredFilesSection />);
    expect((await screen.findAllByText("file-1.pdf")).length).toBeGreaterThan(0);
    expect(screen.getByRole("note")).toHaveTextContent(/Read-only\. Only the platform owner, owner@acme\.test, can move stored files/);
    expect(screen.queryAllByRole("checkbox")).toHaveLength(0);
    expect(screen.queryByRole("button", { name: /new files only/i })).not.toBeInTheDocument();
    expect(await screen.findByText(/43 stored files · 120\.6 KB/)).toBeInTheDocument();
  });

  it("selects a page, then every matching file, and starts a move of the filter", async () => {
    serve();
    post.mockResolvedValue({ migration: job({ state: "queued", total_items: 43 }) });
    renderWithClient(<StoredFilesSection />);
    await screen.findAllByText("file-1.pdf");
    fireEvent.click(screen.getAllByRole("checkbox", { name: "Select this page" })[0]);
    expect(await screen.findByText(/3 files selected · 600 B/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /select all 43 matching files/i }));
    expect(screen.getByText(/all 43 matching files selected/i)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /move…/i }));
    const dialog = await screen.findByRole("dialog");
    // Only providers whose connection test passed can be chosen.
    expect(within(dialog).getByRole("radio", { name: /broken/i })).toBeDisabled();
    fireEvent.click(within(dialog).getByRole("radio", { name: /archive/i }));
    const submit = within(dialog).getByRole("button", { name: /move 43 files/i });
    expect(submit).toBeDisabled();
    fireEvent.change(within(dialog).getByLabelText(/to confirm/i), { target: { value: "Archive" } });
    fireEvent.change(within(dialog).getByLabelText(/your password/i), { target: { value: "hunter2" } });
    fireEvent.click(within(dialog).getByRole("radio", { name: /keep the old copy/i }));
    expect(submit).toBeEnabled();
    fireEvent.click(submit);

    await waitFor(() => expect(post).toHaveBeenCalledWith("/admin/storage/migrations", {
      mode: "move", target_provider_id: P_ARCHIVE, selection: { filter: {} }, include_new_files: false, activate_target: false,
      source_deletion: { mode: "keep" }, password: "hunter2", confirm: "Archive",
    }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("switches new files to another provider the way Activate does, linking to the providers", async () => {
    serve();
    post.mockResolvedValue({ migration: job({ mode: "new_files_only", state: "completed", total_items: 0, activated_target: true }) });
    renderWithClient(<StoredFilesSection />);
    await screen.findAllByText("file-1.pdf");
    expect(screen.getByRole("link", { name: "Storage" })).toHaveAttribute("href", "/settings?section=storage");

    fireEvent.click(screen.getByRole("button", { name: /new files only/i }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByRole("link", { name: "Storage" })).toHaveAttribute("href", "/settings?section=storage");
    expect(within(dialog).getByText(/tested again first/)).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("radio", { name: /archive/i }));
    const submit = within(dialog).getByRole("button", { name: "Activate" });
    expect(submit).toBeDisabled();
    fireEvent.change(within(dialog).getByLabelText(/to confirm/i), { target: { value: "Archive" } });
    fireEvent.change(within(dialog).getByLabelText(/your password/i), { target: { value: "hunter2" } });
    expect(submit).toBeEnabled();
    fireEvent.click(submit);

    await waitFor(() => expect(post).toHaveBeenCalledWith("/admin/storage/migrations", {
      mode: "new_files_only", target_provider_id: P_ARCHIVE, include_new_files: false, activate_target: true, password: "hunter2", confirm: "Archive",
    }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Archive is now active", expect.anything()));
  });

  it("shows an empty state, and an error state that retries", async () => {
    serve({ files: [] });
    const { unmount } = renderWithClient(<StoredFilesSection />);
    expect(await screen.findByText("No stored files yet")).toBeInTheDocument();
    unmount();

    serve({ failFiles: true });
    renderWithClient(<StoredFilesSection />);
    expect(await screen.findByText("Couldn't load stored files")).toBeInTheDocument();
    serve();
    fireEvent.click(screen.getByRole("button", { name: /try again/i }));
    expect((await screen.findAllByText("file-1.pdf")).length).toBeGreaterThan(0);
  });

  it("shows the running move with live numbers and pauses it after confirmation", async () => {
    const active = job();
    serve({ active });
    post.mockResolvedValue({ migration: job({ state: "paused" }), count: 0, moved_files_stay_moved: false });
    renderWithClient(<StoredFilesSection />);
    expect(await screen.findByText("Move to Archive")).toBeInTheDocument();
    expect(screen.getByRole("progressbar", { name: /move progress/i })).toHaveAttribute("aria-valuenow", "16");
    expect(screen.getByText("1 of 3")).toBeInTheDocument();
    // A second move cannot start while one runs.
    fireEvent.click((await screen.findAllByRole("checkbox", { name: "Select this page" }))[0]);
    expect(screen.getByRole("button", { name: /move…/i })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: /^pause$/i }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText(/to confirm/i), { target: { value: "pause" } });
    fireEvent.change(within(dialog).getByLabelText(/your password/i), { target: { value: "pw" } });
    fireEvent.click(within(dialog).getByRole("button", { name: /^pause$/i }));
    await waitFor(() => expect(post).toHaveBeenCalledWith("/admin/storage/migrations/m1/pause", { password: "pw", confirm: "pause" }));
  });

  it("offers an SSO-only owner a fresh sign-in that comes back to this section", async () => {
    useAuthStore.setState({ user: { id: "u1", email: "o@acme.test", is_system_admin: true, has_password: false, sso_provider: "okta" } as User } as never);
    serve();
    post.mockRejectedValue(new ApiError("reauth", 403, { code: "reauth_required" }));
    renderWithClient(<StoredFilesSection />);
    fireEvent.click(await screen.findByRole("button", { name: /new files only/i }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("radio", { name: /archive/i }));
    fireEvent.change(within(dialog).getByLabelText(/to confirm/i), { target: { value: "Archive" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Activate" }));
    await waitFor(() => expect(post).toHaveBeenCalledWith("/admin/storage/migrations", expect.objectContaining({ mode: "new_files_only", password: "" })));
    expect(await within(dialog).findByRole("button", { name: /sign in again with okta/i })).toBeInTheDocument();
    post.mockResolvedValueOnce({ redirect_url: "https://idp.example/x" });
    const assign = vi.fn();
    const original = window.location;
    Object.defineProperty(window, "location", { configurable: true, value: { ...original, assign } });
    fireEvent.click(within(dialog).getByRole("button", { name: /sign in again with okta/i }));
    await waitFor(() => expect(post).toHaveBeenCalledWith("/auth/sso/okta/reauth", { return_to: "/settings?section=files" }));
    Object.defineProperty(window, "location", { configurable: true, value: original });
  });
});
