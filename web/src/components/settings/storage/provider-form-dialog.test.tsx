import { describe, it, expect, vi, beforeEach, beforeAll } from "vitest";
import { screen, waitFor, fireEvent, within, render } from "@testing-library/react";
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
import { useAuthStore } from "@/stores/auth-store";
import type { User } from "@/types";
import { emptyProviderForm, type StorageProvider } from "@/lib/storage-providers";
import { ProviderFields } from "@/components/storage/provider-fields";
import { ProviderFormDialog } from "./provider-form-dialog";

const mocked = api as unknown as Record<"get" | "post" | "patch", ReturnType<typeof vi.fn>>;

beforeAll(() => {
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.scrollIntoView ??= () => {};
});

const PASS = { ok: true, message: "Connected", steps: ["bucket", "put", "get", "list", "delete"].map((name) => ({ name, ok: true, duration_ms: 3 })) };

const SAVED: StorageProvider = {
  id: "p1", kind: "minio", name: "Archive", active: false, managed_by_config: false,
  config: { endpoint: "minio:9000", bucket: "archive", access_key_id: "root", auth_mode: "access_key" },
  secret_set: ["secret_access_key"], created_at: "", updated_at: "", last_test: null,
  usage: { objects: 0, bytes: 0, pending_deletion: 0 },
};

function dialog() {
  return screen.getAllByRole("dialog")[0];
}

describe("ProviderFormDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useAuthStore.setState({ user: { id: "u", email: "o@acme.test", is_system_admin: true, has_password: true } as User } as never);
    mocked.get.mockResolvedValue({ kinds: [] });
  });

  it("offers Save only after a passing test of exactly the current settings", async () => {
    mocked.post.mockImplementation(async (path: string) => (path === "/admin/storage/providers/test" ? PASS : { provider: { ...SAVED, name: "Second" }, test: PASS }));
    const onClose = vi.fn();
    renderWithClient(<ProviderFormDialog mode={{ type: "add" }} onClose={onClose} />);
    const d = dialog();
    fireEvent.click(within(d).getByRole("radio", { name: /MinIO/ }));
    const save = within(d).getByRole("button", { name: "Save provider" });
    expect(save).toBeDisabled();

    // Testing an incomplete form shows the field messages instead of sending it.
    fireEvent.click(within(d).getByRole("button", { name: "Test connection" }));
    expect(await within(d).findAllByText("Required.")).not.toHaveLength(0);
    expect(mocked.post).not.toHaveBeenCalled();

    fireEvent.change(within(d).getByLabelText("Name"), { target: { value: "Second" } });
    fireEvent.change(within(d).getByLabelText("Endpoint"), { target: { value: "minio:9000" } });
    fireEvent.change(within(d).getByLabelText("Bucket"), { target: { value: "second" } });
    fireEvent.change(within(d).getByLabelText("Access key ID"), { target: { value: "root" } });
    fireEvent.change(within(d).getByLabelText("Secret access key"), { target: { value: "rootsecret" } });
    expect(within(d).queryAllByText("Required.")).toHaveLength(0);
    fireEvent.click(within(d).getByRole("button", { name: "Test connection" }));
    await within(d).findByText("Connection test passed");
    expect(mocked.post).toHaveBeenCalledWith("/admin/storage/providers/test", {
      kind: "minio", name: "Second",
      config: { auth_mode: "access_key", endpoint: "minio:9000", bucket: "second", access_key_id: "root" },
      secret: { secret_access_key: "rootsecret" },
    });
    expect(save).toBeEnabled();

    // Any change to the settings needs a new test; the name does not.
    fireEvent.change(within(d).getByLabelText("Bucket"), { target: { value: "third" } });
    expect(save).toBeDisabled();
    expect(within(d).getByText(/changed after this test/)).toBeInTheDocument();
    fireEvent.change(within(d).getByLabelText("Bucket"), { target: { value: "second" } });
    fireEvent.change(within(d).getByLabelText("Name"), { target: { value: "Second bucket" } });
    expect(save).toBeEnabled();

    fireEvent.click(save);
    const confirm = screen.getAllByRole("dialog").at(-1)!;
    fireEvent.change(within(confirm).getByLabelText("Your password"), { target: { value: "pw" } });
    fireEvent.click(within(confirm).getByRole("button", { name: "Confirm and save" }));
    await waitFor(() => expect(mocked.post).toHaveBeenCalledWith("/admin/storage/providers", expect.objectContaining({
      kind: "minio", name: "Second bucket", password: "pw", secret: { secret_access_key: "rootsecret" },
    })));
    await waitFor(() => expect(onClose).toHaveBeenCalled());
  });

  it("edits without showing secrets; a blank secret keeps the stored one, and tests use it", async () => {
    mocked.post.mockResolvedValue(PASS);
    mocked.patch.mockResolvedValue({ provider: SAVED });
    renderWithClient(<ProviderFormDialog mode={{ type: "edit", provider: SAVED }} onClose={vi.fn()} />);
    const d = dialog();
    const secret = within(d).getByLabelText("Secret access key") as HTMLInputElement;
    expect(secret.value).toBe("");
    expect(secret.placeholder).toMatch(/Secret set — leave blank to keep it/);

    // A rename alone needs no connection test.
    fireEvent.change(within(d).getByLabelText("Name"), { target: { value: "Archive 2" } });
    expect(within(d).queryByRole("button", { name: "Test connection" })).not.toBeInTheDocument();
    fireEvent.click(within(d).getByRole("button", { name: "Save changes" }));
    const confirm = screen.getAllByRole("dialog").at(-1)!;
    fireEvent.change(within(confirm).getByLabelText("Your password"), { target: { value: "pw" } });
    fireEvent.click(within(confirm).getByRole("button", { name: "Confirm and save" }));
    await waitFor(() => expect(mocked.patch).toHaveBeenCalledWith("/admin/storage/providers/p1", { name: "Archive 2", password: "pw" }));
  });

  it("tests changed settings with the stored secret and sends no secret when none was typed", async () => {
    mocked.post.mockResolvedValue(PASS);
    mocked.patch.mockRejectedValue(new ApiError("the connection test failed", 422, {
      code: "storage_test_failed", test: { ok: false, message: "The bucket step failed: no such bucket", steps: [{ name: "bucket", ok: false, duration_ms: 2, error: "no such bucket" }] },
    }));
    renderWithClient(<ProviderFormDialog mode={{ type: "edit", provider: SAVED }} onClose={vi.fn()} />);
    const d = dialog();
    fireEvent.change(within(d).getByLabelText("Bucket"), { target: { value: "archive2" } });
    fireEvent.click(within(d).getByRole("button", { name: "Test connection" }));
    await within(d).findByText("Connection test passed");
    expect(mocked.post).toHaveBeenCalledWith("/admin/storage/providers/test", expect.objectContaining({ provider_id: "p1", secret: {} }));
    fireEvent.click(within(d).getByRole("button", { name: "Save changes" }));
    const confirm = screen.getAllByRole("dialog").at(-1)!;
    fireEvent.change(within(confirm).getByLabelText("Your password"), { target: { value: "pw" } });
    fireEvent.click(within(confirm).getByRole("button", { name: "Confirm and save" }));
    await waitFor(() => expect(mocked.patch).toHaveBeenCalledWith("/admin/storage/providers/p1", expect.objectContaining({
      kind: "minio", config: expect.objectContaining({ bucket: "archive2" }), secret: {}, password: "pw",
    })));
    expect(await within(confirm).findByText("no such bucket")).toBeInTheDocument();
  });
});

describe("ProviderFields: Google service-account key", () => {
  const KEY = JSON.stringify({ type: "service_account", project_id: "p", client_email: "bb@p.iam.gserviceaccount.com", private_key: "-----BEGIN PRIVATE KEY-----SECRETBYTES" });

  it("reads an uploaded key in the browser and never shows it again", async () => {
    const onSecretChange = vi.fn();
    const form = { ...emptyProviderForm("gcs", "G"), bucket: "bb_mail" };
    const { container, rerender } = render(
      <ProviderFields form={form} onChange={vi.fn()} onSecretChange={onSecretChange} errors={{}} />,
    );
    const input = container.querySelector('input[type="file"]') as HTMLInputElement;
    const file = new File([KEY], "key.json", { type: "application/json" });
    fireEvent.change(input, { target: { files: [file] } });
    await waitFor(() => expect(onSecretChange).toHaveBeenCalledWith("service_account_json", KEY));

    rerender(<ProviderFields form={{ ...form, secrets: { ...form.secrets, service_account_json: KEY } }} onChange={vi.fn()} onSecretChange={onSecretChange} errors={{}} />);
    expect(screen.getByText(/bb@p.iam.gserviceaccount.com/)).toBeInTheDocument();
    expect(container.textContent).not.toContain("SECRETBYTES");
    expect(container.querySelector("textarea")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /Remove/ }));
    expect(onSecretChange).toHaveBeenLastCalledWith("service_account_json", "");
  });

  it("says a key is stored when editing, without showing it", () => {
    const form = { ...emptyProviderForm("gcs", "G"), bucket: "bb_mail" };
    render(<ProviderFields form={form} onChange={vi.fn()} onSecretChange={vi.fn()} errors={{}} secretSet={["service_account_json"]} />);
    expect((screen.getByLabelText("Service-account JSON key") as HTMLTextAreaElement).placeholder).toMatch(/A key is stored/);
  });

  it("shows each sign-in method's own fields", () => {
    const azure = { ...emptyProviderForm("azure", "A"), authMode: "connection_string" };
    const { rerender } = render(<ProviderFields form={azure} onChange={vi.fn()} onSecretChange={vi.fn()} errors={{}} />);
    expect(screen.getByLabelText("Connection string")).toBeInTheDocument();
    expect(screen.queryByLabelText("Storage account")).not.toBeInTheDocument();
    rerender(<ProviderFields form={{ ...azure, authMode: "default_credential" }} onChange={vi.fn()} onSecretChange={vi.fn()} errors={{}} />);
    expect(screen.getByLabelText("Storage account")).toBeInTheDocument();
    expect(screen.queryByLabelText(/key|token|string/i, { selector: "input,textarea" })).not.toBeInTheDocument();
    rerender(<ProviderFields form={emptyProviderForm("r2", "R")} onChange={vi.fn()} onSecretChange={vi.fn()} errors={{ accountId: "The 32-character account ID" }} />);
    const acct = screen.getByLabelText("Account ID");
    expect(acct).toHaveAttribute("aria-invalid", "true");
    expect(acct.getAttribute("aria-describedby")).toMatch(/error/);
  });
});
